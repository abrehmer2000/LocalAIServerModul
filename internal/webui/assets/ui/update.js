"use strict";
// Owns #update-panel: the signed-manifest update check (read-only; nothing is installed from here).
// UPDATE-BEGIN (pure helpers; also exercised by scripts/dashboard_scaling_test.cjs)
// Settings body for POST /admin/settings/update: keeps the custom URL and proxy of the last view unless changed.
function updateSettingBody(st, patch) {
  return { enabled: st.enabled, url: st.url || "", proxy: st.proxy || "", ...patch };
}
// Age of the signed manifest; an old one may be a replay that hides newer releases.
function manifestAgeNotes(st) {
  const notes = [];
  if (st.latest && st.latest.published) {
    notes.push("Stand der Versionsinformation: " + st.latest.published);
  }
  if (st.stale) notes.push("Versionsinformation veraltet – Update-Quelle prüfen");
  return notes;
}
// UPDATE-END
KB.register("update", (ctx) => {
  const { byId, state: S } = ctx;
  const panel = byId("update-panel");
  const labels = {
    "windows-msi": "Windows (MSI)",
    "macos-pkg": "macOS (pkg)",
    "linux-amd64-deb": "Linux x86-64 (deb)",
    "linux-arm64-deb": "Linux ARM64 (deb)",
  };
  const el = (tag, text, attrs = {}) => {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    Object.assign(node, attrs);
    return node;
  };
  async function call(path, body) {
    const response = await fetch(path, {
      method: body ? "POST" : "GET",
      headers: { Authorization: "Bearer " + S.apiKey, "X-User-ID": S.userId, "Content-Type": "application/json" },
      body: body ? JSON.stringify(body) : undefined,
      cache: "no-store",
      signal: AbortSignal.timeout(45000),
    });
    if (!response.ok) throw Error("HTTP " + response.status);
    return response.json();
  }
  function link(text, href) {
    return el("a", text, { href, target: "_blank", rel: "noopener noreferrer" });
  }
  function render(st) {
    const enabled = el("input", "", { type: "checkbox", checked: st.enabled });
    const toggle = el("label", " Automatisch prüfen (höchstens einmal täglich)", { className: "check-label" });
    toggle.prepend(enabled);
    enabled.addEventListener("change", async () => {
      try {
        render(await call("/admin/settings/update", updateSettingBody(st, { enabled: enabled.checked })));
      } catch {
        note.textContent = "Einstellung konnte nicht gespeichert werden.";
      }
    });
    const proxy = el("input", "", { type: "text", value: st.proxy || "", placeholder: "Proxy (optional), z. B. http://proxy:3128" });
    proxy.setAttribute("aria-label", "Proxy für die Update-Prüfung");
    const saveProxy = el("button", "Proxy speichern", { type: "button", className: "secondary" });
    saveProxy.addEventListener("click", async () => {
      try {
        render(await call("/admin/settings/update", updateSettingBody(st, { proxy: proxy.value.trim() })));
      } catch {
        note.textContent = "Proxy ungültig (erwartet: http(s)://Host:Port).";
      }
    });
    const check = el("button", "Jetzt prüfen", { type: "button", className: "secondary", disabled: !st.configured || !st.enabled });
    const note = el("p", "", { className: "muted", role: "status" });
    check.addEventListener("click", async () => {
      check.disabled = true;
      try {
        render(await call("/admin/update/check", {}));
      } catch {
        note.textContent = "Prüfung nicht möglich.";
        check.disabled = false;
      }
    });
    const parts = [el("div", "", { className: "panel-heading" })];
    parts[0].append(el("h2", "Updates"));
    if (!st.configured) {
      note.textContent = "Update-Prüfung nicht eingerichtet.";
    } else if (!st.enabled) {
      note.textContent = "Update-Prüfung ausgeschaltet.";
    } else if (st.available) {
      parts.push(el("p", "Version " + st.latest.version + " verfügbar (installiert: " + st.current + ").", { className: "badge" }));
      const list = el("ul");
      for (const [key, asset] of Object.entries(st.latest.assets || {})) {
        const item = el("li");
        item.append(link(labels[key] || key, asset.url));
        list.append(item);
      }
      parts.push(list);
      if (st.latest.notes_url) {
        const notes = el("p");
        notes.append(link("Versionshinweise", st.latest.notes_url));
        parts.push(notes);
      }
    } else {
      note.textContent = "Installiert: " + st.current + (st.latest ? " (aktuell)." : ".");
    }
    for (const text of manifestAgeNotes(st)) parts.push(el("p", text, { className: text.includes("veraltet") ? "error" : "muted" }));
    if (st.error) note.textContent += " Letzte Prüfung nicht möglich (" + st.error + ").";
    parts.push(toggle, proxy, saveProxy, check, note);
    panel.replaceChildren(...parts);
    ctx.emit("update-status", st);
  }
  let shownFor = -1;
  // The dashboard refreshes every 10 s; ask once per login, the server throttles the real check anyway.
  ctx.on("admin", async () => {
    const current = S.session;
    if (shownFor === current) return;
    shownFor = current;
    try {
      const st = await call("/admin/update");
      if (current === S.session) {
        panel.hidden = false;
        render(st);
      }
    } catch {
      panel.hidden = true;
      shownFor = -1;
      ctx.emit("update-status", null);
    }
  });
  ctx.on("admin-denied", () => (panel.hidden = true));
  ctx.on("clear", () => (panel.hidden = true));
});
