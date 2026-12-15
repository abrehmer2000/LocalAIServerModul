"use strict";
KB.register("audit", (ctx) => {
  const { byId, adminRequest, message, state: S } = ctx;
  let records = [];
  let loadedFor = -1;
  const FAIL = /fail|reject|denied|error|abgelehnt|not_found|limited|unready|invalid|forbidden|timeout/i;
  // The result column holds an outcome word or an HTTP status; both are reduced to ok / fail.
  function resultOf(event) {
    const value = event.outcome ?? event.status;
    if (value === undefined || value === null || value === "") return { text: "—", kind: "none" };
    const text = String(value);
    if (/^\d+$/.test(text)) return { text, kind: Number(text) >= 400 ? "fail" : "ok" };
    return { text, kind: FAIL.test(text) || FAIL.test(event.type || "") ? "fail" : "ok" };
  }
  const cells = (r) => {
    const e = r.event;
    return {
      time: new Date(r.time).toLocaleString("de-DE", { dateStyle: "short", timeStyle: "medium" }),
      type: e.type || "—",
      user: e.user_id || e.actor || "—",
      node: e.node_id || "—",
      result: resultOf(e),
    };
  };
  function draw() {
    const needle = byId("audit-filter").value.trim().toLowerCase();
    const want = byId("audit-result").value;
    const rows = byId("audit-rows");
    rows.replaceChildren();
    let shown = 0;
    for (const r of records) {
      const c = cells(r);
      if (want !== "all" && c.result.kind !== want) continue;
      if (needle && ![c.type, c.user, c.node].some((v) => v.toLowerCase().includes(needle))) continue;
      shown++;
      const row = document.createElement("tr");
      for (const [value, mono] of [[c.time], [c.type, true], [c.user], [c.node, true]]) {
        const cell = document.createElement("td");
        cell.textContent = value;
        if (mono) cell.className = "mono";
        row.append(cell);
      }
      const cell = document.createElement("td");
      const pill = document.createElement("span");
      pill.className = "pill " + (c.result.kind === "ok" ? "ok" : c.result.kind === "fail" ? "err" : "");
      pill.textContent = c.result.text;
      cell.append(pill);
      row.append(cell);
      rows.append(row);
    }
    const empty = byId("audit-empty");
    empty.hidden = shown > 0;
    byId("audit-rows").closest("table").hidden = shown === 0;
    empty.textContent = records.length
      ? "Kein Eintrag passt zu Ihrer Auswahl."
      : "Noch keine Einträge. Sobald Anfragen oder Verwaltungsaktionen stattfinden, erscheinen sie hier.";
    byId("audit-count").textContent = records.length ? shown + " von " + records.length + " Einträgen" : "";
  }
  async function load() {
    const s = S.session;
    loadedFor = s;
    byId("load-audit").disabled = true;
    try {
      const data = await adminRequest("/admin/audit");
      if (s !== S.session) return;
      records = data;
      draw();
    } catch (error) {
      loadedFor = -1;
      message(error.message, true);
    } finally {
      byId("load-audit").disabled = false;
    }
  }
  byId("load-audit").addEventListener("click", load);
  byId("audit-filter").addEventListener("input", draw);
  byId("audit-result").addEventListener("change", draw);
  // Loaded once when the system view opens (and once per login); "Neu laden" refreshes on demand.
  const maybeLoad = () => {
    if (S.adminAllowed && ctx.router?.current()?.view === "system" && loadedFor !== S.session) void load();
  };
  ctx.on("route", maybeLoad);
  ctx.on("admin", () => {
    byId("audit-panel").hidden = false;
    maybeLoad();
  });
  ctx.on("admin-denied", () => {
    byId("audit-panel").hidden = true;
  });
  ctx.on("clear", () => {
    byId("audit-panel").hidden = true;
    byId("audit-rows").replaceChildren();
    records = [];
    loadedFor = -1;
  });
});
