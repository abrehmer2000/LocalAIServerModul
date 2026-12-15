"use strict";
// Owns everything inside #keys-panel.
KB.register("keys", (ctx) => {
  const { byId, state: S } = ctx;
  const panel = byId("keys-panel");
  const messages = {
    key_managed_by_config:
      "Dieser Schlüssel steht in der Konfigurationsdatei und kann hier nicht widerrufen werden.",
    last_admin_key: "Der letzte Administratorschlüssel kann nicht widerrufen werden.",
    key_not_found: "Schlüssel nicht gefunden oder bereits widerrufen.",
    invalid_key_request: "Besitzer: 1–128 Zeichen aus Buchstaben, Ziffern, . _ : -.",
  };
  const el = (tag, text, attrs = {}) => {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    Object.assign(node, attrs);
    return node;
  };
  const checkRow = (box, text) => {
    const row = el("label", " " + text, { className: "check-label" });
    row.prepend(box);
    return row;
  };
  const owner = el("input", "", { id: "key-owner", maxLength: 128, placeholder: "Besitzer, z. B. team-a" });
  const admin = el("input", "", { id: "key-admin", type: "checkbox" });
  const create = el("button", "Schlüssel erstellen", { type: "submit" });
  const form = el("form");
  const note = el("p", "", { id: "keys-note", role: "status" });
  const secret = el("div", "", { id: "key-secret", hidden: true });
  const body = el("tbody");
  async function call(path, payload) {
    const response = await fetch(path, {
      method: payload ? "POST" : "GET",
      headers: {
        Authorization: "Bearer " + S.apiKey,
        "X-User-ID": S.userId,
        "Content-Type": "application/json",
      },
      body: payload ? JSON.stringify(payload) : undefined,
      cache: "no-store",
      signal: AbortSignal.timeout(30000),
    });
    const data = await response.json();
    if (!response.ok) {
      const code = typeof data.error === "string" ? data.error : data.error?.code;
      throw Error(messages[code] || "Aktion fehlgeschlagen (HTTP " + response.status + ").");
    }
    return data;
  }
  function row(key) {
    const tr = el("tr");
    const state = key.revoked ? "widerrufen" : "aktiv";
    const source = key.source === "config" ? "Konfiguration" : "Datenbank";
    for (const text of [key.id, key.owner, key.admin ? "Administrator" : "Anwendung", source, state]) {
      tr.append(el("td", text));
    }
    const cell = el("td");
    if (!key.revoked && key.source !== "config") {
      const button = el("button", "Widerrufen", { type: "button", className: "secondary" });
      button.addEventListener("click", () => revoke(key.id, button));
      cell.append(button);
    }
    tr.append(cell);
    return tr;
  }
  async function refresh() {
    const current = S.session;
    try {
      const data = await call("/admin/keys");
      if (current !== S.session) return;
      body.replaceChildren(...data.keys.map(row));
      ctx.emit("keys-changed", data.keys);
    } catch (error) {
      if (current === S.session) note.textContent = error.message;
    }
  }
  async function revoke(id, button) {
    if (!confirm("Schlüssel " + id + " widerrufen? Clients mit diesem Schlüssel verlieren sofort den Zugang.")) return;
    button.disabled = true;
    try {
      await call("/admin/keys/" + encodeURIComponent(id) + "/revoke", {});
      note.textContent = "Schlüssel " + id + " widerrufen.";
    } catch (error) {
      note.textContent = error.message;
    }
    void refresh();
  }
  function showSecret(data) {
    const value = el("code", data.key);
    const copy = el("button", "Kopieren", { type: "button", className: "secondary" });
    copy.addEventListener("click", () => {
      navigator.clipboard?.writeText(data.key).then(
        () => (copy.textContent = "Kopiert"),
        () => (copy.textContent = "Kopieren nicht möglich"),
      );
    });
    const done = el("button", "Ausblenden", { type: "button", className: "secondary" });
    done.addEventListener("click", () => {
      secret.hidden = true;
      secret.replaceChildren();
    });
    secret.replaceChildren(
      el("p", "Neuer Schlüssel " + data.id + " – wird nur jetzt angezeigt. Jetzt sicher speichern."),
      value,
      el("div", "", { className: "actions" }),
    );
    secret.lastChild.append(copy, done);
    secret.hidden = false;
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    create.disabled = true;
    try {
      const data = await call("/admin/keys", { owner: owner.value.trim(), admin: admin.checked });
      showSecret(data);
      owner.value = "";
      admin.checked = false;
      note.textContent = "";
    } catch (error) {
      note.textContent = error.message;
    } finally {
      create.disabled = false;
    }
    void refresh();
  });
  const head = el("tr");
  for (const text of ["ID", "Besitzer", "Rolle", "Quelle", "Status", ""]) head.append(el("th", text));
  form.append(
    el("label", "Besitzer", { htmlFor: "key-owner" }),
    owner,
    checkRow(admin, "Administratorschlüssel"),
    create,
  );
  const heading = el("div", "", { className: "panel-heading" });
  heading.append(el("h2", "API-Schlüssel"));
  const table = el("table");
  table.append(el("thead"), body);
  table.firstChild.append(head);
  panel.append(
    heading,
    el("p", "Schlüssel werden nur als Prüfsumme gespeichert und nach dem Erstellen einmalig angezeigt.", {
      className: "muted",
    }),
    form,
    secret,
    note,
    table,
  );
  ctx.on("admin", () => {
    panel.hidden = false;
    void refresh();
  });
  const hide = () => {
    panel.hidden = true;
    secret.hidden = true;
    secret.replaceChildren();
    body.replaceChildren();
  };
  ctx.on("admin-denied", hide);
  ctx.on("clear", hide);
});
