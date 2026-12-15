"use strict";
// Owns everything inside #network-panel.
KB.register("network", (ctx) => {
  const { byId, state: S } = ctx;
  const panel = byId("network-panel");
  const messages = {
    managed_by_config_file: "Die Freigabe wird in der Konfigurationsdatei gesteuert und kann hier nicht geändert werden.",
    port_in_use: "Der Port ist belegt. Bitte einen anderen Port wählen.",
    invalid_network_settings: "Ungültige Eingabe: mindestens ein Host (IP oder Name) und ein Port von 1 bis 65535.",
    invalid_ollama_settings:
      "Ungültige Eingabe: mindestens ein Client-Netz (z. B. 192.168.1.0/24, nicht 0.0.0.0/0) und ein Schlüssel ohne Administratorrechte.",
  };
  const el = (tag, text, attrs = {}) => {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    Object.assign(node, attrs);
    return node;
  };
  const exposed = el("input", "", { id: "net-exposed", type: "checkbox" });
  const port = el("input", "", { id: "net-port", type: "number", min: 1, max: 65535 });
  const extra = el("input", "", { id: "net-extra", placeholder: "weitere Hosts, durch Komma getrennt" });
  const hostList = el("div", "", { id: "net-hosts" });
  const apply = el("button", "Übernehmen", { type: "submit" });
  const note = el("p", "", { id: "net-note", role: "status" });
  const result = el("div", "", { id: "net-result" });
  const form = el("form");
  let caPem = "";
  // A slow GET started before a save must not overwrite the saved view: only the newest answer renders.
  let latest = 0;
  // A GET that lands after the user started editing must not reset the form under their hands.
  let edited = false;
  async function call(payload, path = "network") {
    const response = await fetch("/admin/settings/" + path, {
      method: payload ? "POST" : "GET",
      headers: { Authorization: "Bearer " + S.apiKey, "X-User-ID": S.userId, "Content-Type": "application/json" },
      body: payload ? JSON.stringify(payload) : undefined,
      cache: "no-store",
      signal: AbortSignal.timeout(45000),
    });
    const data = await response.json();
    if (!response.ok) {
      const code = typeof data.error === "string" ? data.error : data.error?.code;
      throw Error(messages[code] || "Aktion fehlgeschlagen (HTTP " + response.status + ").");
    }
    return data;
  }
  function hostBox(host, checked) {
    const box = el("input", "", { type: "checkbox", value: host, checked });
    const label = el("label", " " + host, { className: "check-label net-host" });
    label.prepend(box);
    return label;
  }
  function render(view) {
    exposed.disabled = view.mode !== "managed";
    apply.disabled = view.mode !== "managed";
    if (!edited) {
      exposed.checked = view.exposed;
      port.value = view.port;
      const known = [...new Set([...view.suggestions, ...view.hosts])];
      hostList.replaceChildren(...known.map((h) => hostBox(h, view.hosts.includes(h))));
      extra.value = "";
    }
    caPem = view.ca_pem || "";
    const parts = [];
    if (view.mode !== "managed") parts.push(el("p", messages.managed_by_config_file, { className: "muted" }));
    parts.push(el("p", view.exposed ? "Erreichbar unter:" : "Nur lokal erreichbar unter:"));
    const list = el("ul");
    for (const url of view.urls) list.append(el("li", url));
    parts.push(list);
    const caEnd = view.ca_expires_at ? new Date(view.ca_expires_at) : null;
    if (caEnd && caEnd - Date.now() < 365 * 864e5)
      parts.push(el("p", "CA läuft am " + caEnd.toLocaleDateString("de-DE") + " ab.", { className: "muted" }));
    if (caPem) {
      const download = el("button", "CA-Zertifikat herunterladen", { type: "button", className: "secondary" });
      download.addEventListener("click", saveCA);
      parts.push(download);
    }
    result.replaceChildren(...parts);
    ctx.emit("network-changed", view);
  }
  function saveCA() {
    const link = el("a", "", {
      href: URL.createObjectURL(new Blob([caPem], { type: "application/x-pem-file" })),
      download: "ki-basis-ca.crt",
    });
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }
  function selectedHosts() {
    const checked = [...hostList.querySelectorAll("input:checked")].map((box) => box.value);
    const typed = extra.value.split(",").map((h) => h.trim()).filter(Boolean);
    return [...new Set([...checked, ...typed])];
  }
  async function refresh() {
    const current = S.session;
    const seq = ++latest;
    try {
      const view = await call();
      if (current === S.session && seq === latest) render(view);
    } catch (error) {
      if (current === S.session) note.textContent = error.message;
    }
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    apply.disabled = true;
    note.textContent = "";
    try {
      const seq = ++latest;
      const view = await call({ exposed: exposed.checked, port: Number(port.value) || 0, hosts: selectedHosts() });
      edited = false;
      if (seq === latest) render(view);
      note.textContent = "Gespeichert. Hinweis: Firewall des Rechners für den Port öffnen und das CA-Zertifikat auf Clients verteilen.";
    } catch (error) {
      note.textContent = error.message;
      apply.disabled = false;
    }
  });
  form.addEventListener("input", () => (edited = true));
  const heading = el("div", "", { className: "panel-heading" });
  heading.append(el("h2", "Im Netzwerk freigeben"));
  form.append(
    (() => {
      const row = el("label", " Zentrale im Netzwerk freigeben", { className: "check-label" });
      row.prepend(exposed);
      return row;
    })(),
    el("label", "Port", { htmlFor: "net-port" }),
    port,
    el("p", "Hosts im Zertifikat (IP-Adressen oder Namen, unter denen Clients die Zentrale erreichen):"),
    hostList,
    extra,
    apply,
  );
  panel.append(
    heading,
    el("p", "Die Verbindung ist immer per TLS gesichert; die Oberfläche selbst bleibt nur lokal erreichbar.", {
      className: "muted",
    }),
    form,
    note,
    result,
  );
  // Ollama-compatible access: plain HTTP for tools that can neither send a header nor trust a CA.
  const ollamaOn = el("input", "", { id: "ollama-enabled", type: "checkbox" });
  const ollamaNets = el("input", "", { id: "ollama-cidrs", placeholder: "z. B. 192.168.1.0/24, durch Komma getrennt" });
  const ollamaKey = el("select", "", { id: "ollama-key" });
  const ollamaApply = el("button", "Übernehmen", { type: "submit" });
  const ollamaNote = el("p", "", { id: "ollama-note", role: "status" });
  const ollamaForm = el("form");
  let ollamaEdited = false;
  ollamaForm.addEventListener("input", () => (ollamaEdited = true));
  function renderOllama(view) {
    if (!ollamaEdited) {
      ollamaOn.checked = view.enabled;
      ollamaNets.value = view.cidrs.join(", ");
      const options = view.keys.map((k) => el("option", k.id + " (" + k.owner + ")", { value: k.id }));
      ollamaKey.replaceChildren(el("option", "Schlüssel wählen", { value: "" }), ...options);
      ollamaKey.value = view.key_id;
    }
    ollamaNote.classList.toggle("error", view.enabled && !view.running);
    ctx.emit("ollama-changed", view);
    if (view.enabled && !view.running) {
      ollamaNote.textContent =
        view.error === "listener_failed"
          ? "Der Zugang auf Port " + view.port + " ist unerwartet beendet worden – Zugang ist NICHT aktiv. " +
            "„Übernehmen“ startet ihn neu."
          : "Port " + view.port + " ist belegt (läuft evtl. ein echtes Ollama?) – Zugang ist NICHT aktiv. " +
            "Nach dem Beenden des anderen Programms „Übernehmen“ erneut drücken.";
    } else {
      ollamaNote.textContent = view.enabled
        ? view.key_active
          ? "Aktiv auf Port " + view.port + "."
          : "Der zugeordnete Schlüssel ist widerrufen: Anfragen werden mit 401 abgelehnt."
        : "";
    }
  }
  let latestOllama = 0;
  async function refreshOllama() {
    const current = S.session;
    const seq = ++latestOllama;
    try {
      const view = await call(undefined, "ollama");
      if (current === S.session && seq === latestOllama) renderOllama(view);
    } catch (error) {
      if (current === S.session) ollamaNote.textContent = error.message;
    }
  }
  ollamaForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    ollamaApply.disabled = true;
    ollamaNote.textContent = "";
    const cidrs = ollamaNets.value.split(",").map((n) => n.trim()).filter(Boolean);
    try {
      const seq = ++latestOllama;
      const view = await call({ enabled: ollamaOn.checked, cidrs, key_id: ollamaKey.value }, "ollama");
      ollamaEdited = false;
      if (seq === latestOllama) renderOllama(view);
    } catch (error) {
      ollamaNote.textContent = error.message;
    }
    ollamaApply.disabled = false;
  });
  const ollamaHeading = el("div", "", { className: "panel-heading" });
  ollamaHeading.append(el("h2", "Ollama-kompatibler Zugang (HTTP, Port 11434)"));
  ollamaForm.append(
    (() => {
      const row = el("label", " Zugang ohne Schlüssel-Header und ohne CA erlauben", { className: "check-label" });
      row.prepend(ollamaOn);
      return row;
    })(),
    el("label", "Erlaubte Client-Netze", { htmlFor: "ollama-cidrs" }),
    ollamaNets,
    el("label", "Alle Anfragen zählen auf diesen API-Schlüssel", { htmlFor: "ollama-key" }),
    ollamaKey,
    ollamaApply,
  );
  panel.append(
    ollamaHeading,
    el(
      "p",
      "Warnung: unverschlüsselt. Jeder Rechner in den erlaubten Netzen nutzt diesen Schlüssel ohne weitere Anmeldung; " +
        "Kontingent, Audit und Widerruf gelten für diesen einen Schlüssel. Nur Ollama-Pfade (/api/*) sind erreichbar. " +
        "Von Clients gesendete Schlüssel werden hier ignoriert (sie würden unverschlüsselt übertragen); " +
        "im Audit erscheint die Client-IP als Unterbenutzer. " +
        "Standardmäßig aus. Firewall des Rechners für den Port nur für diese Netze öffnen.",
      { className: "muted" },
    ),
    ollamaForm,
    ollamaNote,
  );
  ctx.on("admin", () => {
    panel.hidden = false;
    void refresh();
    void refreshOllama();
  });
  const hide = () => {
    panel.hidden = true;
    edited = false;
    ollamaEdited = false;
    result.replaceChildren();
    note.textContent = "";
    ollamaNote.textContent = "";
    caPem = "";
  };
  ctx.on("admin-denied", hide);
  ctx.on("clear", hide);
});
