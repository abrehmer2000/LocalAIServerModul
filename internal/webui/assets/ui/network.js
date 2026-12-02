"use strict";
// Owns everything inside #network-panel.
KB.register("network", (ctx) => {
  const { byId, state: S } = ctx;
  const panel = byId("network-panel");
  const messages = {
    managed_by_config_file: "Die Freigabe wird in der Konfigurationsdatei gesteuert und kann hier nicht geändert werden.",
    port_in_use: "Der Port ist belegt. Bitte einen anderen Port wählen.",
    invalid_network_settings: "Ungültige Eingabe: mindestens ein Host (IP oder Name) und ein Port von 1 bis 65535.",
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
  async function call(payload) {
    const response = await fetch("/admin/settings/network", {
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
    exposed.checked = view.exposed;
    exposed.disabled = view.mode !== "managed";
    apply.disabled = view.mode !== "managed";
    port.value = view.port;
    const known = [...new Set([...view.suggestions, ...view.hosts])];
    hostList.replaceChildren(...known.map((h) => hostBox(h, view.hosts.includes(h))));
    extra.value = "";
    caPem = view.ca_pem || "";
    const parts = [];
    if (view.mode !== "managed") parts.push(el("p", messages.managed_by_config_file, { className: "muted" }));
    parts.push(el("p", view.exposed ? "Erreichbar unter:" : "Nur lokal erreichbar unter:"));
    const list = el("ul");
    for (const url of view.urls) list.append(el("li", url));
    parts.push(list);
    if (caPem) {
      const download = el("button", "CA-Zertifikat herunterladen", { type: "button", className: "secondary" });
      download.addEventListener("click", saveCA);
      parts.push(download);
    }
    result.replaceChildren(...parts);
    document.dispatchEvent(new CustomEvent("network-changed", { detail: view }));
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
    try {
      const view = await call();
      if (current === S.session) render(view);
    } catch (error) {
      if (current === S.session) note.textContent = error.message;
    }
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    apply.disabled = true;
    note.textContent = "";
    try {
      render(await call({ exposed: exposed.checked, port: Number(port.value) || 0, hosts: selectedHosts() }));
      note.textContent = "Gespeichert. Hinweis: Firewall des Rechners für den Port öffnen und das CA-Zertifikat auf Clients verteilen.";
    } catch (error) {
      note.textContent = error.message;
      apply.disabled = false;
    }
  });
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
  ctx.on("admin", () => {
    panel.hidden = false;
    void refresh();
  });
  const hide = () => {
    panel.hidden = true;
    result.replaceChildren();
    note.textContent = "";
    caPem = "";
  };
  ctx.on("admin-denied", hide);
  ctx.on("clear", hide);
});
