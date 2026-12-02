"use strict";
KB.register("audit", (ctx) => {
  const { byId, adminRequest, message, state: S } = ctx;
  byId("load-audit").addEventListener("click", async () => {
    const s = S.session;
    try {
      const records = await adminRequest("/admin/audit");
      if (s !== S.session) return;
      const rows = byId("audit-rows");
      rows.replaceChildren();
      for (const r of records) {
        const row = document.createElement("tr");
        for (const value of [
          new Date(r.time).toLocaleString("de-DE"),
          r.event.type,
          r.event.user_id || r.event.actor || "—",
          r.event.node_id || "—",
          r.event.outcome || r.event.status || "—",
        ]) {
          const cell = document.createElement("td");
          cell.textContent = value;
          row.append(cell);
        }
        rows.append(row);
      }
    } catch (error) {
      message(error.message, true);
    }
  });
  ctx.on("admin", () => {
    byId("audit-panel").hidden = false;
  });
  ctx.on("admin-denied", () => {
    byId("audit-panel").hidden = true;
  });
  ctx.on("clear", () => {
    byId("audit-panel").hidden = true;
    byId("audit-rows").replaceChildren();
  });
});
