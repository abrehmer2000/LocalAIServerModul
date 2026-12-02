"use strict";
KB.register("backup", (ctx) => {
  const { byId, state: S } = ctx;
  byId("backup-central").addEventListener("click", async () => {
    byId("backup-central").disabled = true;
    const current = S.session;
    try {
      const response = await fetch("/admin/backup", {
        headers: { Authorization: "Bearer " + S.apiKey, "X-User-ID": S.userId },
        cache: "no-store",
        signal: AbortSignal.timeout(60000),
      });
      if (!response.ok) throw Error("Sicherung konnte nicht erstellt werden.");
      const blob = await response.blob();
      if (current !== S.session) return;
      const url = URL.createObjectURL(blob),
        link = document.createElement("a");
      link.href = url;
      link.download = "ki-basis-zentrale-backup.zip";
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 60000);
      byId("backup-central-result").textContent =
        "Sicherung heruntergeladen. Vertraulich aufbewahren und zusätzlich die Agent-Einstellungen sichern.";
    } catch (error) {
      if (current === S.session)
        byId("backup-central-result").textContent = error.message;
    } finally {
      byId("backup-central").disabled = false;
    }
  });
  ctx.on("admin", () => {
    byId("backup-panel").hidden = false;
  });
  ctx.on("admin-denied", () => {
    byId("backup-panel").hidden = true;
  });
  ctx.on("clear", () => {
    byId("backup-panel").hidden = true;
  });
});
