"use strict";
// Core: shared state, API access, login, status load and the feature-module registry (see ui/*.js).
window.KB = {
  modules: {},
  register(name, init) {
    this.modules[name] = init;
  },
};
(() => {
  const byId = (id) => document.getElementById(id);
  const S = {
    apiKey: "",
    userId: "",
    session: 0,
    adminAllowed: false,
    latestOverview: null,
    setupNode: "",
    setupStep: 0,
    bundleURL: "",
    inferenceController: null,
  };
  const handlers = {};
  const ctx = {
    byId,
    state: S,
    on(event, fn) {
      (handlers[event] ||= []).push(fn);
    },
    emit(event, data) {
      for (const fn of handlers[event] || []) fn(data);
    },
  };
  // Hash routes (#/uebersicht ...) belong to ui/router.js. Only the one-time login link (#access=...) is consumed
  // here and replaced by the default route, so the key never stays in the address bar or history.
  let startupFragment = location.hash.startsWith("#access=") ? location.hash : "";
  if (startupFragment)
    history.replaceState(null, "", location.pathname + location.search + "#/uebersicht");
  let loading = false;
  // A load asked for while one runs (e.g. right after a save) must not be dropped: it may carry the saved state.
  let reloadPending = false;
  const dash = "–";
  const gib = (b) => (b > 0 ? (b / 1073741824).toFixed(1) + " GiB" : dash);
  const ctxLabel = (n) =>
    n >= 1024 ? Math.round(n / 1024) + "k" : n > 0 ? String(n) : dash;
  ctx.fmt = { dash, gib, ctxLabel };
  // Success messages show briefly in the top bar; errors stay until the next action replaces them.
  let messageTimer = 0;
  let fadeTimer = 0;
  const message = (text, error = false) => {
    const top = byId("dashboard-message");
    byId("connection-message").textContent = text;
    byId("connection-message").classList.toggle("error", error);
    top.textContent = text;
    top.classList.toggle("error", error);
    top.classList.remove("fade");
    clearTimeout(messageTimer);
    clearTimeout(fadeTimer);
    if (text && !error) {
      messageTimer = setTimeout(() => {
        top.classList.add("fade");
        fadeTimer = setTimeout(() => {
          if (top.classList.contains("fade")) top.textContent = "";
        }, 200);
      }, 6000);
    }
  };
  async function health() {
    try {
      const response = await fetch("/healthz", {
        cache: "no-store",
        signal: AbortSignal.timeout(5000),
      });
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (data.status !== "ok") throw new Error();
      setGateway(true);
    } catch {
      setGateway(false);
    }
  }
  function setGateway(ok) {
    S.gatewayOk = ok;
    byId("gateway-status").textContent = ok ? "Erreichbar" : "Nicht erreichbar";
    byId("gateway-status").classList.toggle("bad", !ok);
    byId("gateway-note").textContent = ok ? "API-Prozess antwortet" : "Gateway-Verbindung prüfen";
    byId("login-gateway-text").textContent = ok ? "Gateway erreichbar" : "Gateway nicht erreichbar";
    byId("login-gateway").classList.toggle("down", !ok);
    ctx.emit("health", ok);
  }
  function clear() {
    document.body.classList.remove("connected-dashboard");
    S.connected = false;
    S.session += 1;
    S.apiKey = "";
    S.userId = "";
    forget();
    byId("api-key").value = "";
    byId("ready-count").textContent = "—";
    byId("model-count").textContent = "—";
    byId("node-note").textContent = "Zugang erforderlich";
    byId("signed-in-as").textContent = "";
    byId("admin-access-note").textContent = "";
    byId("admin-tools").hidden = true;
    S.latestOverview = null;
    S.adminAllowed = false;
    ctx.emit("clear");
    ctx.router?.sync();
    message("Zugangsdaten aus diesem Tab entfernt.");
  }
  // sessionStorage is per tab and dies with it; the admin key stays off disk and out of other tabs.
  // Reload survives, which is the point on a loopback dashboard; shared machines untick the box.
  const KEY_SLOT = "ki-basis.session";
  function authHeaders() {
    const h = { Authorization: "Bearer " + S.apiKey };
    if (S.userId) h["X-User-ID"] = S.userId;
    return h;
  }
  function remember() {
    try {
      if (byId("remember-key").checked)
        sessionStorage.setItem(KEY_SLOT, JSON.stringify({ key: S.apiKey, user: S.userId }));
      else sessionStorage.removeItem(KEY_SLOT);
    } catch {
      /* storage blocked: stay in-memory only */
    }
  }
  function forget() {
    try {
      sessionStorage.removeItem(KEY_SLOT);
    } catch {
      /* ignore */
    }
  }
  function restore() {
    try {
      const saved = JSON.parse(sessionStorage.getItem(KEY_SLOT) || "null");
      if (saved && typeof saved.key === "string" && saved.key) {
        S.apiKey = saved.key;
        S.userId = typeof saved.user === "string" ? saved.user : "";
        byId("user-id").value = S.userId;
        message("Verbindung wird hergestellt …");
        void load();
      }
    } catch {
      forget();
    }
  }
  async function load() {
    if (!S.apiKey) return;
    if (loading) {
      reloadPending = true;
      return;
    }
    loading = true;
    reloadPending = false;
    const currentSession = S.session;
    byId("connect-button").disabled = true;
    try {
      const response = await fetch("/v1/status", {
        cache: "no-store",
        headers: authHeaders(),
        signal: AbortSignal.timeout(10000),
      });
      if (!response.ok) {
        const messages = {
          401: "API-Key ungültig.",
          400: "Benutzer-ID ungültig.",
          503: "Gateway oder Audit-Speicherung nicht verfügbar.",
        };
        throw new Error(
          messages[response.status] || "Status konnte nicht geladen werden.",
        );
      }
      const data = await response.json();
      if (currentSession !== S.session) return;
      const firstLoad = !S.connected;
      S.connected = true;
      document.body.classList.add("connected-dashboard");
      byId("signed-in-as").textContent = S.userId || "Administrator-Zugang";
      remember();
      const ready = data.nodes.filter((node) => node.state === "ready").length;
      byId("ready-count").textContent = ready + " von " + data.nodes.length;
      byId("model-count").textContent = data.models.length;
      byId("node-note").textContent = !data.nodes.length
        ? "Noch kein Server angemeldet"
        : ready === data.nodes.length
          ? "Alle bereit"
          : data.nodes.length - ready + " nicht bereit";
      if (firstLoad) ctx.router?.sync();
      ctx.emit("status", data);
      await loadAdmin(currentSession);
      if (S.loadFailed || firstLoad) {
        S.loadFailed = false;
        message("");
      }
      ctx.emit("loaded", { at: Date.now() });
    } catch (error) {
      if (currentSession !== S.session) return;
      S.loadFailed = true;
      ctx.emit("load-failed");
      message(
        error.name === "TimeoutError"
          ? "Zeitüberschreitung beim Laden."
          : error.message,
        true,
      );
    } finally {
      loading = false;
      byId("connect-button").disabled = false;
    }
    await health();
    if (reloadPending) void load();
  }

  const errorMessages = {
    admin_required: "Dieser Zugang hat keine Administratorrechte.",
    gateway_certificate_host_mismatch:
      "Die Gateway-Adresse passt nicht zum Zertifikat. Verwenden Sie eine im Zertifikat enthaltene Adresse.",
    node_or_revision_conflict:
      "Servername bereits vorhanden oder Modellversion stimmt nicht mit vorhandenen Replikaten überein.",
    enrollment_not_created:
      "Anmeldung nicht erstellt. Verwenden Sie einen neuen Servernamen.",
    catalog_unreachable:
      "Modellquelle nicht erreichbar. Netzwerkzugang der Zentrale prüfen.",
    local_model_not_ready:
      "Der Agent hat noch keine geprüfte GGUF-Datei gemeldet. Auf dem Agenten eine Datei wählen und die Prüfsumme abwarten.",
    local_model_approval_required:
      "Die Prüfsumme der Datei muss zuerst freigegeben werden.",
    hub_ref_invalid:
      "Ungültige Referenz. Erlaubt ist hf.co/<Konto>/<Repository>:<Quantisierung>, z. B. hf.co/bartowski/gemma-2-2b-it-GGUF:Q4_K_M.",
    hub_not_found: "Das Repository wurde bei Hugging Face nicht gefunden.",
    hub_no_match: "Keine passende GGUF-Datei gefunden. Quantisierung oder Dateiname prüfen (geteilte Dateien werden nicht unterstützt).",
    hub_ambiguous: "Mehrere Dateien passen. Bitte eine auswählen.",
    hub_gated: "Das Repository verlangt eine Zustimmung bei Hugging Face und kann nicht geladen werden.",
    hub_missing_integrity: "Für diese Datei liefert Hugging Face keine Prüfsumme. Sie kann nicht freigegeben werden.",
    hub_approval_required: "Die Prüfsumme stimmt nicht mit der Freigabe überein. Bitte erneut prüfen.",
    hub_alias_taken: "Der Modellname ist bereits vergeben (anderes Modell oder andere Datei).",
    hub_private:
      "Das Repository ist privat oder existiert nicht. Nur öffentliche Repositories ohne Zustimmungspflicht können freigegeben werden.",
    hub_quant_mismatch:
      "Die gewählte Datei passt nicht zur angegebenen Quantisierung. Referenz oder Dateiname korrigieren.",
    hub_license_unconfirmed: "Die Lizenz ist unbekannt. Bitte ausdrücklich bestätigen, dass Sie die Nutzung geprüft haben.",
    hub_model_in_use:
      "Das Modell wird noch verwendet. Zuerst die Server oder Modellaufträge entfernen, die es nutzen.",
    hub_model_not_found: "Dieses Modell gehört nicht zur offenen Bibliothek.",
    hub_models_disabled:
      "Dieser Server nimmt keine Modelle aus der offenen Bibliothek an. Im lokalen Agenten unter ‚Erweiterte Einstellungen‘ erlauben oder ein Katalogmodell wählen.",
    catalog_invalid: "Hugging Face lieferte unerwartete Daten. Später erneut versuchen.",
    catalog_access_required:
      "Die Modellquelle verlangt eine Freigabe. Download wurde nicht gestartet.",
    outbound_agent_required:
      "Dieser Server verwendet noch den direkten Verbindungsmodus. Für Modellverwaltung einen neuen Agenten im ausgehenden Modus anmelden.",
    import_running:
      "Eine Anwendung importiert gerade Dokumente. Bitte warten oder die Aktion ausdrücklich bestätigen.",
    model_not_in_catalog:
      "Dieses Modell ist noch nicht im Downloadkatalog enthalten.",
    node_not_ready_or_busy:
      "Der Server ist noch nicht bereit oder bearbeitet gerade eine Anfrage. Kurz warten und erneut prüfen.",
    node_test_no_complete_answer:
      "Es kam keine Textantwort an. Laufzeit und Ausgabelimit prüfen und den Test wiederholen.",
    agent_update_required: "Dieser Server unterstützt weitere Modelle erst nach einem Update.",
    no_free_slot: "Auf diesem Server laufen bereits die maximal möglichen Modelle.",
    existing_model_required: "Für dieses Modell bitte den Pfad einer vorhandenen GGUF-Datei auf dem Server angeben.",
    existing_model_only_for_local_models: "Einen Dateipfad gibt es nur für Modelle, die vom Server selbst kommen.",
    model_hash_conflict:
      "Die Modelldatei stimmt nicht mit der Anmeldung überein.",
  };
  async function adminRequest(path, body, method = body ? "POST" : "GET") {
    const response = await fetch(path, {
      method,
      headers: {
        ...authHeaders(),
        "Content-Type": "application/json",
      },
      body: body ? JSON.stringify(body) : undefined,
      cache: "no-store",
      signal: AbortSignal.timeout(path.endsWith("/test") ? 60000 : 30000),
    });
    const data = await response.json();
    if (!response.ok) {
      const code =
        typeof data.error === "string" ? data.error : data.error?.code;
      // The central protects running imports; the operator may go ahead, e.g. after a crashed import.
      if (
        code === "import_running" &&
        !body?.override_import &&
        confirm(
          "Eine Anwendung importiert gerade Dokumente. Wird das Modell jetzt angehalten oder neu gestartet, kann der Import abbrechen. Trotzdem fortfahren?",
        )
      )
        return adminRequest(path, { ...body, override_import: true }, method);
      const failure = Error(
        errorMessages[code] ||
          "Verwaltungsaktion fehlgeschlagen (HTTP " + response.status + ").",
      );
      failure.data = data; // e.g. the file choices of hub_ambiguous, the users of hub_model_in_use
      throw failure;
    }
    return data;
  }
  const states = {
    idle: "Verbunden · noch kein Modellauftrag",
    external: "Externer Modellserver",
    downloading: "Wird heruntergeladen",
    verifying: "Prüfsumme wird geprüft",
    copying: "Wird kopiert",
    downloaded: "Heruntergeladen",
    starting: "Modell wird gestartet",
    running: "Modellprozess läuft",
    standby: "Bereitschaft – lädt bei Bedarf",
    stopped: "Gestoppt",
    error: "Aktion fehlgeschlagen",
  };
  const modelErrors = {
    download_failed:
      "Download fehlgeschlagen. Erneut versuchen setzt einen Teil-Download fort.",
    disk_full: "Nicht genügend Speicherplatz auf dem Server.",
    local_copy_disk_full: "Nicht genug Speicherplatz für die Kopie der Modelldatei.",
    local_copy_stalled: "Das Kopieren der Modelldatei steht still (Netzlaufwerk hängt?). Quelle prüfen und wiederholen.",
    local_copy_failed: "Die Modelldatei konnte nicht kopiert werden. Quelle und Zielordner prüfen.",
    hash_mismatch: "Prüfsumme stimmt nicht. Datei wurde nicht aktiviert.",
    engine_missing:
      "llama-server fehlt. Im lokalen Agenten eine passende Laufzeit einrichten.",
    engine_failed:
      "Modellprozess konnte nicht dauerhaft gestartet werden. Laufzeit und Speicher prüfen.",
    external_engine_running:
      "Der Modellserver-Port ist bereits belegt. Vorhandenen Prozess zunächst lokal beenden.",
    insufficient_memory_slot:
      "Nicht genug Arbeitsspeicher für ein weiteres Modell auf diesem Server.",
    invalid_model: "Modellauftrag ungültig.",
    hub_models_disabled:
      "Dieser Server nimmt keine Modelle aus der offenen Bibliothek an. Im lokalen Agenten unter ‚Erweiterte Einstellungen‘ erlauben oder ein Katalogmodell wählen.",
    model_not_downloaded: "Modell ist noch nicht heruntergeladen.",
    download_stalled:
      "Download kommt nicht voran. Der Agent versucht es erneut; Netzwerkverbindung zu Hugging Face prüfen.",
    engine_too_old:
      "llama-server ist zu alt für die Startparameter. Laufzeit auf die Mindestversion aktualisieren (siehe FEHLERCODES.md).",
    engine_out_of_memory:
      "Modell oder Kontext passt nicht in den Speicher. Kontext pro Slot oder Slots verringern oder kleineres Modell wählen.",
    model_load_failed:
      "llama-server konnte die Modelldatei nicht laden. Modell neu herunterladen oder Laufzeitversion prüfen.",
  };
  async function loadAdmin(currentSession) {
    let data;
    try {
      data = await adminRequest("/admin/overview");
    } catch {
      if (currentSession === S.session) {
        byId("admin-tools").hidden = true;
        byId("admin-access-note").textContent =
          "Die Verwaltung benötigt einen Administrator-Schlüssel und einen aktivierten Dashboard-Endpunkt. Dieser Schlüssel kann Anwendungen verbinden und die API testen.";
        ctx.emit("admin-denied");
      }
      return;
    }
    if (currentSession !== S.session) return;
    S.latestOverview = data;
    S.adminAllowed = true;
    byId("admin-access-note").textContent = "";
    byId("admin-tools").hidden = false;
    ctx.emit("admin", data);
  }
  byId("disconnect-top").addEventListener("click", clear);
  byId("refresh-top").addEventListener("click", () => void load());
  byId("offline-retry").addEventListener("click", () => void load());
  // The periodic refresh rebuilds parts of the server pages; skip it while the user has a field focused or a dialog open.
  // Exposed as ctx.editing so the heartbeat in the top bar can say why nothing updates.
  const editing = () =>
    (document.activeElement?.matches?.("input:not([type=checkbox]):not([type=radio]), textarea, select") ?? false) ||
    Boolean(document.querySelector("dialog[open]"));
  ctx.editing = editing;
  setInterval(() => {
    if (S.apiKey && !document.hidden && !editing()) void load();
  }, 10000);
  byId("connect-form").addEventListener("submit", (event) => {
    event.preventDefault();
    S.session += 1;
    S.apiKey = byId("api-key").value;
    S.userId = byId("user-id").value.trim();
    byId("api-key").value = "";
    message("Verbindung wird hergestellt …");
    void load();
  });
  byId("disconnect").addEventListener("click", clear);
  ctx.message = message;
  ctx.adminRequest = adminRequest;
  ctx.load = load;
  ctx.labels = { states, modelErrors };
  function start() {
    for (const init of Object.values(KB.modules)) init(ctx);
    restore();
    if (startupFragment.startsWith("#access=")) {
      try {
        const raw = startupFragment
          .slice(8)
          .replace(/-/g, "+")
          .replace(/_/g, "/");
        const login = JSON.parse(atob(raw));
        if (
          typeof login.key === "string" &&
          login.key.startsWith("kb_") &&
          typeof login.user === "string"
        ) {
          S.apiKey = login.key;
          S.userId = login.user;
          byId("user-id").value = S.userId;
          void load();
        }
      } catch {
        message(
          "Lokaler Zugang konnte nicht geöffnet werden. Zugangsdaten erneut eingeben.",
          true,
        );
      }
      startupFragment = "";
    }
    void health();
  }
  // Deferred scripts run while readyState is "interactive"; all have registered by DOMContentLoaded.
  if (document.readyState !== "complete")
    document.addEventListener("DOMContentLoaded", start);
  else start();
})();
