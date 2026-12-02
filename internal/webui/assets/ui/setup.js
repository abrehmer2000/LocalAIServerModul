"use strict";
KB.register("setup", (ctx) => {
  const { byId, adminRequest, state: S, fmt, labels } = ctx;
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
  function renderCatalog() {
    const box = byId("model-catalog");
    if (!box) return;
    box.replaceChildren();
    const list = S.latestOverview?.catalog || [];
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
        const req = [];
        if (p.min_ram_bytes) req.push("RAM ≥ " + gib(p.min_ram_bytes));
        if (p.min_vram_bytes) req.push("VRAM ≥ " + gib(p.min_vram_bytes));
        b.textContent =
          p.name +
          " (" +
          p.alias +
          ")" +
          (req.length ? " · " + req.join(", ") : "") +
          " · Lizenz: " +
          p.license;
        b.addEventListener("click", () => {
          byId("server-model").value = p.alias;
          updateModelWarning();
        });
        box.append(b);
      }
    }
  }
  function updateModelWarning() {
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
  function updateConnectionHelp() {
    const kind = byId("connection-kind").value;
    byId("connection-help").textContent =
      kind === "ssh"
        ? "Öffne den KI-Basis-Manager auf deinem Rechner und wähle „Anderen Linux-Server über SSH einrichten“. Zugang und Laufzeitpaket werden dort ausgewählt; die Verbindungsdatei erstellst du hier im nächsten Schritt."
        : kind === "headless"
          ? "Cloud-VM oder eigener Linux-Server: Das Agent-Paket einmalig über SSH oder Cloud-init starten. Danach erfolgt die Einrichtung im Browser. Alternativ den SSH-Assistenten im KI-Basis-Manager verwenden."
          : kind === "local"
            ? "Öffne das Agent-Paket auf dem Rechner der Zentrale. Die Laufzeit wird im Agent-Assistenten geprüft."
            : "Öffne das Agent-Paket auf dem gewünschten Windows-, Linux- oder macOS-Rechner. Der Agent verbindet sich ausgehend; ein öffentlich erreichbarer Agent-Port ist nicht nötig.";
    let loopback = false;
    try {
      loopback = ["127.0.0.1", "localhost", "[::1]"].includes(
        new URL(byId("gateway-address").value).hostname,
      );
    } catch {}
    byId("loopback-confirm").hidden = !loopback;
  }
  function updateSetup(data) {
    if (!S.setupNode) return;
    const device = data.devices.find((d) => d.id === S.setupNode);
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
          : "Warte auf den Agenten. Verbindungsdatei auf dem gewünschten Rechner öffnen.";
    byId("setup-start").disabled =
      !report.os ||
      device?.revoked ||
      ["downloading", "verifying", "starting", "running"].includes(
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
  byId("server-model").addEventListener("input", updateModelWarning);
  byId("connection-kind").addEventListener("change", updateConnectionHelp);
  byId("gateway-address").addEventListener("input", updateConnectionHelp);
  byId("setup-renew").addEventListener("click", () => showServerStep(2));
  byId("setup-start").addEventListener("click", async () => {
    byId("setup-start").disabled = true;
    try {
      await adminRequest(
        "/admin/nodes/" + encodeURIComponent(S.setupNode) + "/action",
        { action: "start", gpu: byId("setup-gpu").value },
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
  byId("setup-finish").addEventListener("click", () => {
    byId("add-server").open = false;
    byId("managed-devices").scrollIntoView({ behavior: "smooth" });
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
    byId("add-server").scrollIntoView({ behavior: "smooth" });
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
      const bundle = await adminRequest("/admin/enroll", {
        id: byId("server-name").value,
        gateway: byId("gateway-address").value.replace(/\/$/, ""),
        model: byId("server-model").value,
        revision: byId("server-revision").value,
        capacity: Number(byId("server-capacity").value),
      });
      if (s !== S.session) return;
      S.setupNode = bundle.node_id;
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
  ctx.modelFitWarning = modelFitWarning;
  ctx.setup = { showStep: showServerStep, update: updateSetup };
  ctx.on("admin", (data) => {
    renderCatalog();
    updateModelWarning();
    updateSetup(data);
    if (!byId("gateway-address").value && location.protocol === "https:")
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
