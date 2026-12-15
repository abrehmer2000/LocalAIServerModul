"use strict";
KB.register("setup", (ctx) => {
  const { byId, adminRequest, load, state: S, fmt, labels } = ctx;
  const { gib } = fmt;
  const { states, modelErrors } = labels;
  const classLabels = { standard: "Standard", gross: "Groß" };
  // Warns (German) when a reported server is below a catalog entry's minimum memory.
  function modelFitWarning(profile, report) {
    if (!profile || !report || !report.os) return "";
    const lowRAM =
      profile.min_ram_bytes > 0 &&
      report.ram_bytes > 0 &&
      report.ram_bytes < profile.min_ram_bytes;
    const lowVRAM =
      profile.min_vram_bytes > 0 &&
      report.gpu &&
      report.vram_bytes < profile.min_vram_bytes;
    return lowRAM || lowVRAM
      ? "Dieser Server erfüllt die Mindestanforderungen für " +
          profile.name +
          " nicht."
      : "";
  }
  function catalogProfile(alias) {
    return (S.latestOverview?.catalog || []).find((p) => p.alias === alias);
  }
  // The catalog is judged only against the server being set up, once it has reported.
  function targetReport() {
    const d = (S.latestOverview?.devices || []).find((x) => x.id === S.setupNode && x.report?.os);
    return d?.report || null;
  }
  function describeProfile(p) {
    const req = [];
    if (p.min_ram_bytes) req.push("RAM ≥ " + gib(p.min_ram_bytes));
    if (p.min_vram_bytes) req.push("VRAM ≥ " + gib(p.min_vram_bytes));
    return p.name + " (" + p.alias + ")" + (req.length ? " · " + req.join(", ") : "") + " · Lizenz: " + p.license;
  }
  function renderModelChoice() {
    const choice = byId("model-choice");
    const p = catalogProfile(byId("server-model").value);
    const ref = targetReport();
    choice.setAttribute("aria-live", "polite");
    choice.textContent = p
      ? "Ausgewählt: " + describeProfile(p) + " · " + (ref ? (modelFitWarning(p, ref) ? "zu groß" : "passt") : "Eignung wird nach Anmeldung geprüft")
      : "Eigener Modellname: keine Katalogangaben.";
  }
  function renderCatalog() {
    const box = byId("model-catalog");
    if (!box) return;
    box.replaceChildren();
    // A server that switched off the open library is not offered its models.
    const noHub = Boolean(targetReport()?.no_hub_models);
    const list = (S.latestOverview?.catalog || []).filter((p) => !(noHub && p.source === "huggingface"));
    const chosen = byId("server-model").value;
    for (const cls of ["standard", "gross"]) {
      const items = list.filter((p) => p.class === cls);
      if (!items.length) continue;
      const h = document.createElement("h4");
      h.textContent = classLabels[cls];
      box.append(h);
      for (const p of items) {
        const b = document.createElement("button");
        b.type = "button";
        b.className = "secondary";
        const ref = targetReport();
        const fit = ref ? (modelFitWarning(p, ref) ? " · zu groß" : " · passt") : "";
        const on = p.alias === chosen;
        b.setAttribute("aria-pressed", String(on));
        b.classList.toggle("chosen", on);
        b.textContent = describeProfile(p) + fit;
        b.addEventListener("click", () => {
          byId("server-model").value = p.alias;
          S.modelTouched = true;
          updateModelWarning();
        });
        box.append(b);
        if (p.source === "huggingface") {
          box.append(
            ctx.hubRemoveButton(
              p,
              () => void load(),
              (text) => (byId("model-warning").textContent = text),
            ),
          );
        }
      }
    }
  }
  // The open library: an approved model joins the catalog and is chosen for this server.
  byId("model-hub").append(
    ctx.hubForm((alias) => {
      byId("server-model").value = alias;
      S.modelTouched = true;
      void load();
    }),
  );
  // CPU-only servers start with a small model unless the model field was edited.
  function preselectModel() {
    const ref = (S.latestOverview?.devices || []).find((x) => x.report?.os && !x.revoked)?.report;
    const field = byId("server-model");
    if (!ref || ref.gpu || S.modelTouched || S.setupStep > 1) return;
    if (field.value === "gemma-4-26b-a4b") field.value = "gemma-4-e4b";
  }
  function updateModelWarning() {
    renderCatalog();
    renderModelChoice();
    const el = byId("model-warning");
    if (!el) return;
    const device = S.latestOverview?.devices?.find((d) => d.id === S.setupNode);
    const text = modelFitWarning(
      catalogProfile(byId("server-model").value),
      device?.report,
    );
    el.textContent = text;
    el.hidden = !text;
  }
  function showServerStep(step) {
    S.setupStep = step;
    document
      .querySelectorAll("[data-server-step]")
      .forEach(
        (panel) => (panel.hidden = Number(panel.dataset.serverStep) !== step),
      );
    [...byId("server-steps").children].forEach((item, index) => {
      item.classList.toggle("complete", index < step);
      if (index === step) item.setAttribute("aria-current", "step");
      else item.removeAttribute("aria-current");
    });
    byId("server-back").hidden = step === 0 || step >= 3;
    byId("server-next").hidden = step === 4 || (step === 2 && !S.setupNode);
    byId("server-next").disabled = step === 3;
    byId("server-next").textContent =
      [
        "Weiter zur Modellauswahl",
        "Weiter zur Anmeldung",
        "Weiter zum Verbindungsstatus",
        "Weiter zum Funktionstest",
      ][step] || "Weiter";
    byId("enroll-summary").textContent =
      byId("server-name").value + " · " + byId("server-model").value;
  }
  const isLoopbackURL = (u) => {
    try {
      return ["127.0.0.1", "localhost", "[::1]"].includes(new URL(u).hostname);
    } catch {
      return false;
    }
  };
  // Pre-fills the central address from the network panel until the user typed one.
  function suggestAddress() {
    const view = S.networkView;
    const field = byId("gateway-address");
    if (!view || S.addressTouched || S.setupNode) return;
    const urls = view.urls || [];
    const kind = byId("connection-kind").value;
    const local = kind === "local" || kind === "thishost";
    const pick = local ? urls.find(isLoopbackURL) || "https://127.0.0.1:" + view.port : urls.find((u) => !isLoopbackURL(u)) || "";
    field.value = pick;
    byId("loopback-ack").checked = local && !!pick;
    updateConnectionHelp();
  }
  function updateConnectionHelp() {
    const kind = byId("connection-kind").value;
    const thisHost = kind === "thishost";
    byId("enroll-intro").textContent = thisHost
      ? "Die Zentrale meldet den Agenten dieses Rechners direkt an. Es ist keine Datei und kein zweites Fenster nötig."
      : "Erstellen Sie eine einmalige Verbindungsdatei und öffnen Sie sie im Agent-Assistenten auf dem gewünschten Rechner. Dort werden Laufzeit und Verbindung geprüft.";
    byId("enroll-button").textContent = thisHost ? "Diesen Rechner verbinden" : "Verbindungsdatei erstellen";
    byId("enroll-file-note").hidden = thisHost;
    byId("local-agent-start").hidden = true;
    byId("connection-help").textContent =
      thisHost
        ? "Der Agent dieses Rechners wird automatisch angemeldet. Läuft er noch nicht, kann er im Anmeldeschritt gestartet werden."
        : kind === "ssh"
        ? "Öffnen Sie den KI-Basis-Manager auf Ihrem Rechner und wählen Sie „Anderen Linux-Server über SSH einrichten“. Zugang und Laufzeitpaket werden dort ausgewählt; erstellen Sie die Verbindungsdatei hier im nächsten Schritt."
        : kind === "headless"
          ? "Cloud-VM oder eigener Linux-Server: Das Agent-Paket einmalig über SSH oder Cloud-init starten. Danach erfolgt die Einrichtung im Browser. Alternativ den SSH-Assistenten im KI-Basis-Manager verwenden."
          : kind === "local"
            ? "Öffnen Sie das Agent-Paket auf dem Rechner der Zentrale. Die Laufzeit wird im Agent-Assistenten geprüft."
            : "Öffnen Sie das Agent-Paket auf dem gewünschten Windows-, Linux- oder macOS-Rechner. Der Agent verbindet sich ausgehend; ein öffentlich erreichbarer Agent-Port ist nicht nötig.";
    let loopback = false;
    try {
      loopback = ["127.0.0.1", "localhost", "[::1]"].includes(
        new URL(byId("gateway-address").value).hostname,
      );
    } catch {}
    byId("loopback-confirm").hidden = !loopback || thisHost;
  }
  // Approval of the agent's own GGUF file: required for local entries, optional fallback when Hugging Face is unreachable.
  function ensureLocalBox() {
    let box = byId("setup-local");
    if (box) return box;
    box = document.createElement("div");
    box.id = "setup-local";
    box.hidden = true;
    const text = document.createElement("p");
    text.id = "setup-local-text";
    text.className = "pre-line";
    const label = document.createElement("label");
    label.className = "check-label";
    const check = document.createElement("input");
    check.type = "checkbox";
    check.id = "setup-local-ack";
    check.addEventListener("change", () => updateSetup(S.latestOverview));
    label.append(check, " Ich habe die Prüfsumme geprüft und gebe diese Datei frei.");
    box.append(text, label);
    byId("setup-start").before(box);
    return box;
  }
  function renderLocalOffer(device) {
    const box = ensureLocalBox();
    const r = device?.report || {};
    box.hidden = !r.local_name;
    if (!r.local_name) return false;
    const required = Boolean(catalogProfile(device?.model)?.local);
    const mb = r.local_size ? Math.round(r.local_size / 1048576) + " MB" : "";
    byId("setup-local-text").textContent = r.local_error
      ? "Eigene GGUF-Datei „" + r.local_name + "“ ist nicht verwendbar (" + r.local_error + ")."
      : r.local_sha256
        ? "Eigene GGUF-Datei „" + r.local_name + "“ (" + mb + ")\nSHA-256: " + r.local_sha256 +
          (required
            ? "\nNicht gegen Hugging Face geprüft: Die Freigabe legt genau diese Datei fest."
            : "\nOptional: Ist Hugging Face nicht erreichbar, kann diese Datei freigegeben werden (nicht gegen Hugging Face geprüft).")
        : "Eigene GGUF-Datei „" + r.local_name + "“: Prüfsumme wird berechnet (" +
          (r.local_size ? Math.floor((100 * (r.local_checked || 0)) / r.local_size) : 0) + " %) …";
    return required && !(r.local_sha256 && byId("setup-local-ack").checked);
  }
  const gpuKey = (id) => "ki-basis-gpu:" + id;
  function rememberGPU() {
    try {
      if (S.setupNode) localStorage.setItem(gpuKey(S.setupNode), byId("setup-gpu").value);
    } catch {}
  }
  // Restores the GPU choice made in step 2 once per node: stored plan first, then the browser's note.
  function restoreGPU(device) {
    if (S.gpuRestored === S.setupNode) return;
    S.gpuRestored = S.setupNode;
    let saved = device?.plan?.gpu || "";
    try {
      saved ||= localStorage.getItem(gpuKey(S.setupNode)) || "";
    } catch {}
    if (saved === "auto" || saved === "cpu") byId("setup-gpu").value = saved;
    // Without plan: the stored choice, else the default (main model fixed, further models on demand); never the
    // previous node's checkbox.
    const stored = device?.plan || device?.demand || { on_demand: (device?.slot || 0) >= 1 };
    byId("setup-ondemand").checked = Boolean(stored.on_demand);
    const idle = String(stored.idle_seconds || 900);
    byId("setup-idle").value = [...byId("setup-idle").options].some((o) => o.value === idle) ? idle : "900";
    byId("setup-idle").disabled = !byId("setup-ondemand").checked;
  }
  function updateSetup(data) {
    if (!S.setupNode) return;
    const device = data.devices.find((d) => d.id === S.setupNode);
    restoreGPU(device);
    const node = data.nodes.find((n) => n.id === S.setupNode);
    const report = device?.report || {};
    byId("setup-node-name").textContent = S.setupNode;
    const fitText = modelFitWarning(
      catalogProfile(device?.model),
      device?.report,
    );
    byId("setup-model-warning").textContent = fitText;
    byId("setup-model-warning").hidden = !fitText;
    byId("setup-progress").textContent = device?.revoked
      ? "Zugang gesperrt. Einen neuen Server anmelden."
      : report.error
        ? modelErrors[report.error] ||
          "Einrichtung fehlgeschlagen. Agent-Einstellungen prüfen."
        : report.os
          ? states[report.state] || "Agent verbunden"
          : isThisHost(S.setupNode)
            ? "Warte auf den Agenten dieses Rechners. Starten Sie ihn in der Serverliste oder auf der Seite des Servers."
            : "Warte auf den Agenten. Verbindungsdatei auf dem gewünschten Rechner öffnen.";
    const needsApproval = renderLocalOffer(device);
    byId("setup-start").disabled =
      !report.os ||
      device?.revoked ||
      needsApproval ||
      ["downloading", "verifying", "copying", "starting", "running", "standby"].includes(
        report.state,
      );
    byId("setup-download").hidden = !report.total;
    byId("setup-download").max = report.total || 1;
    byId("setup-download").value = report.downloaded || 0;
    if (S.setupStep === 3) byId("server-next").disabled = node?.state !== "ready";
  }
  byId("server-next").addEventListener("click", () => {
    if (S.setupStep === 0) {
      updateConnectionHelp();
      for (const id of ["server-name", "gateway-address"])
        if (!byId(id).reportValidity()) return;
      if (!byId("loopback-confirm").hidden && !byId("loopback-ack").checked) {
        byId("loopback-ack").focus();
        return;
      }
      const existing = S.latestOverview?.devices.find(
        (d) => !d.revoked && d.model === byId("server-model").value,
      );
      if (existing) byId("server-revision").value = existing.revision;
    }
    if (S.setupStep === 1)
      for (const id of ["server-model", "server-revision", "server-capacity"])
        if (!byId(id).reportValidity()) return;
    if (S.setupStep < 4) showServerStep(S.setupStep + 1);
    if (S.latestOverview) updateSetup(S.latestOverview);
  });
  byId("server-back").addEventListener("click", () =>
    showServerStep(Math.max(0, S.setupStep - 1)),
  );
  byId("server-model").addEventListener("input", (e) => {
    if (e.isTrusted) S.modelTouched = true;
    updateModelWarning();
  });
  byId("connection-kind").addEventListener("change", () => {
    updateConnectionHelp();
    suggestAddress();
  });
  byId("gateway-address").addEventListener("input", (e) => {
    if (e.isTrusted) S.addressTouched = true;
    updateConnectionHelp();
  });
  ctx.on("network-changed", (view) => {
    S.networkView = view;
    suggestAddress();
  });
  byId("setup-renew").addEventListener("click", () => showServerStep(2));
  function localApproval() {
    const device = S.latestOverview?.devices.find((d) => d.id === S.setupNode);
    const hash = device?.report?.local_sha256;
    return hash && byId("setup-local-ack")?.checked ? { approve_sha256: hash } : {};
  }
  byId("setup-gpu").addEventListener("change", rememberGPU);
  byId("setup-ondemand").addEventListener("change", () => {
    byId("setup-idle").disabled = !byId("setup-ondemand").checked;
  });
  byId("setup-start").addEventListener("click", async () => {
    byId("setup-start").disabled = true;
    try {
      await adminRequest(
        "/admin/nodes/" + encodeURIComponent(S.setupNode) + "/action",
        {
          action: "start",
          gpu: byId("setup-gpu").value,
          on_demand: byId("setup-ondemand").checked,
          idle_seconds: Number(byId("setup-idle").value),
          ...localApproval(),
        },
      );
      byId("setup-progress").textContent =
        "Auftrag gespeichert. Der Agent beginnt mit Download und Start.";
    } catch (error) {
      byId("setup-progress").textContent = error.message;
      byId("setup-start").disabled = false;
    }
  });
  byId("setup-test").addEventListener("click", async () => {
    const current = S.session;
    byId("setup-test").disabled = true;
    byId("setup-test-result").textContent = "Testanfrage läuft …";
    try {
      const result = await adminRequest(
        "/admin/nodes/" + encodeURIComponent(S.setupNode) + "/test",
        {},
      );
      if (current !== S.session) return;
      byId("setup-test-result").textContent = result.message;
      byId("setup-finish").hidden = false;
    } catch (error) {
      if (current === S.session)
        byId("setup-test-result").textContent = error.message;
    } finally {
      byId("setup-test").disabled = false;
    }
  });
  // The finished server opens on its own page; the wizard is reset for the next one.
  byId("setup-finish").addEventListener("click", () => {
    const id = S.setupNode;
    byId("add-server").open = false;
    ctx.router?.go(id ? "/server/" + encodeURIComponent(id) + "/ueberblick" : "/server");
    S.setupNode = "";
    showServerStep(0);
  });
  byId("new-server").addEventListener("click", () => {
    if (!S.setupNode && S.setupStep === 0) {
      const existing = new Set(
        (S.latestOverview?.devices || []).map((d) => d.id),
      );
      let number = 1;
      while (existing.has("server-" + String(number).padStart(2, "0")))
        number++;
      byId("server-name").value = "server-" + String(number).padStart(2, "0");
    }
    byId("add-server").open = true;
    ctx.router?.go("/server/neu");
  });
  for (const id of [
    "server-name",
    "gateway-address",
    "server-model",
    "server-revision",
    "server-capacity",
  ])
    byId(id).addEventListener("input", () => {
      if (S.setupStep >= 3 || !S.setupNode) return;
      S.setupNode = "";
      byId("bundle-download").hidden = true;
      if (S.bundleURL) {
        URL.revokeObjectURL(S.bundleURL);
        S.bundleURL = "";
      }
      byId("enroll-result").textContent =
        "Angaben geändert. Eine neue Verbindungsdatei erstellen.";
      if (S.setupStep === 2) byId("server-next").hidden = true;
    });
  const localAgentErrors = {
    local_agent_unavailable: "Auf diesem Rechner läuft kein Agent.",
    local_agent_already_connected:
      "Der Agent dieses Rechners ist bereits mit einer Zentrale verbunden. Zum Neuanmelden den Agent-Assistenten öffnen.",
    local_agent_requires_loopback: "Diese Funktion geht nur direkt am Rechner der Zentrale.",
    local_agent_enrollment_failed: "Der Agent hat die Anmeldung abgelehnt. Bitte erneut versuchen.",
    local_agent_start_failed: "Der Agent konnte nicht gestartet werden. Bitte den Agent-Assistenten manuell öffnen.",
    gateway_certificate_host_mismatch: "Die Adresse passt nicht zum Zertifikat der Zentrale.",
    node_or_revision_conflict: "Servername bereits vorhanden oder Modellversion stimmt nicht mit vorhandenen Replikaten überein.",
  };
  // Posts to the local-agent endpoints; the error code decides between retry, start button and message.
  async function localAgentRequest(path, body) {
    const headers = { Authorization: "Bearer " + S.apiKey, "Content-Type": "application/json" };
    if (S.userId) headers["X-User-ID"] = S.userId;
    const response = await fetch(path, {
      method: "POST",
      headers,
      body: JSON.stringify(body || {}),
      cache: "no-store",
      signal: AbortSignal.timeout(40000),
    });
    const data = await response.json().catch(() => ({}));
    const code = typeof data.error === "string" ? data.error : data.error?.code;
    return { ok: response.ok, code, data };
  }
  const thisHostKey = (id) => "ki-basis:thishost:" + id;
  function rememberThisHost(id) {
    try {
      localStorage.setItem(thisHostKey(id), "1");
    } catch (_) {}
  }
  // The server only starts agents for loopback peers, so a loopback dashboard may offer the button for any waiting server.
  function isThisHost(id) {
    try {
      if (localStorage.getItem(thisHostKey(id)) === "1") return true;
    } catch (_) {}
    return ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
  }
  // Starts the agent of this computer and waits until the node reports; returns a message for the user.
  // The start call knows no node, so the caller names the one to wait for; another ready node must not end the wait.
  async function startThisHostAgent(show, nodeId = S.setupNode) {
    const started = await localAgentRequest("/admin/local-agent/start");
    if (!started.ok) return localAgentErrors[started.code] || "Der Agent konnte nicht gestartet werden.";
    show("Agent wird gestartet …");
    for (let attempt = 0; attempt < 40; attempt++) {
      await new Promise((resolve) => setTimeout(resolve, 1500));
      await load();
      if (S.latestOverview?.nodes?.some((n) => n.id === nodeId && n.state === "ready")) return "";
    }
    return "Der Agent hat sich noch nicht gemeldet. Bitte in einigen Sekunden erneut versuchen.";
  }
  async function enrollThisHost() {
    return localAgentRequest("/admin/local-agent", {
      id: byId("server-name").value,
      gateway: byId("gateway-address").value.replace(/\/$/, ""),
      model: byId("server-model").value,
      revision: byId("server-revision").value,
      capacity: Number(byId("server-capacity").value),
    });
  }
  async function connectThisHost() {
    await applyLocalResult(await enrollThisHost());
  }
  function showAutostartNote(enabled) {
    let note = byId("local-autostart-note");
    if (!note) {
      note = document.createElement("p");
      note.id = "local-autostart-note";
      note.className = "muted";
      byId("setup-progress").after(note);
    }
    note.textContent = enabled
      ? "Der Agent startet künftig mit diesem Rechner."
      : "Läuft jetzt; startet nach einem Neustart nicht automatisch – bitte Dienst einrichten (siehe BETRIEB.md).";
  }
  async function applyLocalResult(result) {
    if (result.code === "local_agent_unavailable") {
      byId("local-agent-start").hidden = false;
      byId("enroll-result").textContent =
        "Auf diesem Rechner läuft kein Agent. Starten Sie ihn mit dem Knopf, oder öffnen Sie das Agent-Paket.";
      return;
    }
    if (!result.ok) throw Error(localAgentErrors[result.code] || "Anmeldung fehlgeschlagen (Code " + (result.code || "unbekannt") + ").");
    S.setupNode = result.data.node_id;
    rememberThisHost(S.setupNode);
    showAutostartNote(result.data.autostart);
    byId("setup-finish").hidden = true;
    byId("setup-test-result").textContent = "";
    byId("local-agent-start").hidden = true;
    byId("enroll-result").textContent = "";
    showServerStep(3);
    if (S.latestOverview) updateSetup(S.latestOverview);
  }
  byId("local-agent-start").addEventListener("click", async () => {
    const session = S.session;
    byId("local-agent-start").disabled = true;
    byId("enroll-result").textContent = "Agent wird gestartet …";
    try {
      const started = await localAgentRequest("/admin/local-agent/start");
      if (!started.ok) throw Error(localAgentErrors[started.code] || "Der Agent konnte nicht gestartet werden.");
      for (let attempt = 0; attempt < 20 && session === S.session; attempt++) {
        await new Promise((resolve) => setTimeout(resolve, 1500));
        const probe = await enrollThisHost();
        if (probe.code === "local_agent_unavailable") continue;
        if (session === S.session) await applyLocalResult(probe);
        return;
      }
      byId("enroll-result").textContent = "Der Agent hat sich nicht gemeldet. Bitte erneut versuchen.";
    } catch (error) {
      byId("enroll-result").textContent = error.message;
    } finally {
      byId("local-agent-start").disabled = false;
    }
  });
  byId("enroll-server").noValidate = true;
  showServerStep(0);
  updateConnectionHelp();
  byId("enroll-server").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!S.adminAllowed) return;
    const s = S.session;
    byId("enroll-button").disabled = true;
    try {
      if (S.setupStep !== 2) return;
      if (byId("connection-kind").value === "thishost") {
        await connectThisHost();
        return;
      }
      const bundle = await adminRequest("/admin/enroll", {
        id: byId("server-name").value,
        gateway: byId("gateway-address").value.replace(/\/$/, ""),
        model: byId("server-model").value,
        revision: byId("server-revision").value,
        capacity: Number(byId("server-capacity").value),
      });
      if (s !== S.session) return;
      S.setupNode = bundle.node_id;
      S.gpuRestored = bundle.node_id;
      rememberGPU();
      byId("setup-finish").hidden = true;
      byId("setup-test-result").textContent = "";
      byId("server-next").hidden = false;
      if (S.bundleURL) URL.revokeObjectURL(S.bundleURL);
      S.bundleURL = URL.createObjectURL(
        new Blob([JSON.stringify(bundle, null, 2)], {
          type: "application/json",
        }),
      );
      byId("bundle-download").href = S.bundleURL;
      byId("bundle-download").hidden = false;
      byId("enroll-result").textContent =
        "Datei erstellt. Gültig bis " +
        new Date(bundle.expires_at).toLocaleTimeString("de-DE") +
        ". Vertraulich behandeln und nur auf dem gewünschten Rechner importieren.";
    } catch (error) {
      if (s === S.session) byId("enroll-result").textContent = error.message;
    } finally {
      byId("enroll-button").disabled = false;
    }
  });
  ctx.catalogProfile = catalogProfile;
  ctx.describeProfile = describeProfile;
  ctx.modelFitWarning = modelFitWarning;
  ctx.setup = { showStep: showServerStep, update: updateSetup, isThisHost, localAgentRequest, startAgent: startThisHostAgent };
  ctx.on("admin", (data) => {
    preselectModel();
    renderCatalog();
    updateModelWarning();
    updateSetup(data);
    suggestAddress();
    if (!byId("gateway-address").value && !S.networkView && location.protocol === "https:")
      byId("gateway-address").value = location.origin;
  });
  ctx.on("clear", () => {
    byId("bundle-download").hidden = true;
    S.setupNode = "";
    showServerStep(0);
    if (S.bundleURL) {
      URL.revokeObjectURL(S.bundleURL);
      S.bundleURL = "";
    }
  });
});
