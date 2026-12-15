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
  const owner = el("input", "", { id: "key-owner", maxLength: 128, placeholder: "z. B. team-a", autocomplete: "off" });
  const admin = el("input", "", { id: "key-admin", type: "checkbox" });
  const create = el("button", "Schlüssel erstellen", { type: "submit" });
  const form = el("form", "", { className: "dialog-form" });
  const dialogNote = el("p", "", { id: "key-dialog-note", className: "inline-note error", role: "alert" });
  const note = el("p", "", { id: "keys-note", className: "inline-note", role: "status" });
  const secret = el("div", "", { id: "key-secret", className: "secret-box", hidden: true });
  const dialog = el("dialog", "", { id: "key-dialog", className: "dialog-wide" });
  dialog.setAttribute("aria-labelledby", "key-dialog-title");
  const body = el("tbody");
  const empty = el("p", "Noch keine Schlüssel. Erstellen Sie den ersten, damit sich Anwendungen verbinden können.", {
    className: "empty",
    hidden: true,
  });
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
    const tr = el("tr", "", { className: key.revoked ? "is-revoked" : "" });
    const source = key.source === "config" ? "Konfiguration" : "Datenbank";
    tr.append(el("td", key.id, { className: "mono" }), el("td", key.owner), el("td", key.admin ? "Administrator" : "Anwendung"), el("td", source));
    const state = el("td");
    state.append(el("span", key.revoked ? "Widerrufen" : "Aktiv", { className: "pill " + (key.revoked ? "" : "ok") }));
    tr.append(state);
    const cell = el("td", "", { className: "c-action" });
    if (!key.revoked && key.source !== "config") {
      const button = el("button", "Widerrufen", { type: "button", className: "link-button danger" });
      button.setAttribute("aria-label", "Schlüssel " + key.id + " widerrufen");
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
      // Active keys first; the server's order (newest first) is kept within each group.
      const keys = [...data.keys].sort((a, b) => Number(Boolean(a.revoked)) - Number(Boolean(b.revoked)));
      body.replaceChildren(...keys.map(row));
      table.hidden = keys.length === 0;
      empty.hidden = keys.length !== 0;
      ctx.emit("keys-changed", data.keys);
    } catch (error) {
      if (current === S.session) note.textContent = error.message;
    }
  }
  async function revoke(id, button) {
    if (!confirm("Schlüssel " + id + " widerrufen? Clients mit diesem Schlüssel verlieren sofort den Zugang.")) return;
    button.disabled = true;
    note.textContent = "";
    try {
      await call("/admin/keys/" + encodeURIComponent(id) + "/revoke", {});
      note.textContent = "Schlüssel " + id + " widerrufen.";
    } catch (error) {
      note.textContent = error.message;
    }
    void refresh();
  }
  // Step 2 of the dialog: the key is shown exactly once, so the only way out is the explicit confirmation.
  function showSecret(data) {
    const copy = el("button", "Kopieren", { type: "button", className: "secondary" });
    copy.addEventListener("click", () => {
      navigator.clipboard?.writeText(data.key).then(
        () => (copy.textContent = "Kopiert"),
        () => (copy.textContent = "Kopieren nicht möglich"),
      );
    });
    const done = el("button", "Gespeichert, schließen", { type: "button" });
    done.addEventListener("click", () => closeDialog());
    const line = el("div", "", { className: "secret-line" });
    line.append(el("code", data.key, { className: "mono secret-key" }), copy);
    secret.replaceChildren(
      el("p", "Schlüssel " + data.id + " für " + data.owner_label, { className: "secret-title" }),
      line,
      el("p", "Dieser Schlüssel wird nie wieder angezeigt. Speichern Sie ihn jetzt an einem sicheren Ort.", { className: "inline-note" }),
    );
    form.hidden = true;
    secret.hidden = false;
    dialogTitle.textContent = "Schlüssel erstellt";
    const actions = el("div", "", { className: "actions" });
    actions.append(done);
    secret.append(actions);
    done.focus();
  }
  function openDialog() {
    form.reset();
    form.hidden = false;
    secret.hidden = true;
    secret.replaceChildren();
    dialogNote.textContent = "";
    dialogTitle.textContent = "Schlüssel erstellen";
    create.disabled = false;
    if (!dialog.open) dialog.showModal();
    owner.focus();
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    create.disabled = true;
    dialogNote.textContent = "";
    try {
      const label = owner.value.trim();
      const data = await call("/admin/keys", { owner: label, admin: admin.checked });
      showSecret({ ...data, owner_label: label });
      void refresh();
    } catch (error) {
      dialogNote.textContent = error.message;
      create.disabled = false;
    }
  });
  // The secret must not outlive the dialog: closing (also with Esc) wipes it.
  // The close event fires asynchronously, so every close path wipes first; the event covers Esc.
  const wipe = () => {
    secret.hidden = true;
    secret.replaceChildren();
    form.reset();
    form.hidden = false;
  };
  const closeDialog = () => {
    wipe();
    dialog.close();
  };
  dialog.addEventListener("close", wipe);
  const dialogTitle = el("h2", "Schlüssel erstellen", { id: "key-dialog-title" });
  const closeX = el("button", "\u00d7", { type: "button", className: "icon-button" });
  closeX.setAttribute("aria-label", "Dialog schließen");
  closeX.addEventListener("click", () => {
    if (!secret.hidden && !confirm("Der Schlüssel wird nie wieder angezeigt. Wirklich schließen?")) return;
    closeDialog();
  });
  // Esc on the reveal step asks the same question instead of silently losing the key.
  dialog.addEventListener("cancel", (event) => {
    if (!secret.hidden && !confirm("Der Schlüssel wird nie wieder angezeigt. Wirklich schließen?")) event.preventDefault();
  });
  const cancel = el("button", "Abbrechen", { type: "button", className: "secondary" });
  cancel.addEventListener("click", () => closeDialog());
  const dialogHead = el("div", "", { className: "dialog-head" });
  dialogHead.append(dialogTitle, closeX);
  const ownerField = el("div", "", { className: "field" });
  ownerField.append(el("label", "Besitzer", { htmlFor: "key-owner" }), owner,
    el("span", "Wer oder was den Schlüssel nutzt, z. B. ein Team oder eine Anwendung.", { className: "field-hint" }));
  const adminRow = el("label", " Administratorschlüssel (darf die Zentrale verwalten)", { className: "check-label" });
  adminRow.prepend(admin);
  const formActions = el("div", "", { className: "actions" });
  formActions.append(create, cancel);
  form.append(ownerField, adminRow, dialogNote, formActions);
  dialog.append(dialogHead, form, secret);
  const openButton = el("button", "Schlüssel erstellen", { type: "button", id: "key-new" });
  openButton.addEventListener("click", openDialog);
  const head = el("tr");
  for (const text of ["ID", "Besitzer", "Rolle", "Quelle", "Status", ""]) head.append(el("th", text));
  const table = el("table", "", { className: "key-table", hidden: true });
  table.append(el("thead"), body);
  table.firstChild.append(head);
  const scroll = el("div", "", { className: "table-scroll" });
  scroll.append(table);
  const viewHead = el("div", "", { className: "view-head" });
  viewHead.append(
    el("p", "Schlüssel werden nur als Prüfsumme gespeichert und nach dem Erstellen einmalig angezeigt.", { className: "section-lead" }),
    openButton,
  );
  panel.append(viewHead, note, empty, scroll, dialog);
  ctx.on("admin", () => {
    panel.hidden = false;
    void refresh();
  });
  const hide = () => {
    if (dialog.open) dialog.close();
    panel.hidden = true;
    body.replaceChildren();
    note.textContent = "";
  };
  ctx.on("admin-denied", hide);
  ctx.on("clear", hide);
});
