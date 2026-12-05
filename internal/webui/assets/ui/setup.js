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
    const list = S.latestOverview?.catalog || [];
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
        if (on) Object.assign(b.style, { borderColor: "#3f6b3a", background: "#dcebd7", color: "#1f3d1b", fontWeight: "700" });
        b.textContent = describeProfile(p) + fit;
        b.addEventListener("click", () => {
          byId("server-model").value = p.alias;
          S.modelTouched = true;
          updateModelWarning();
        });
        box.append(b);
      }
    }
  }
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
    const local = byId("connection-kind").value === "local";
    const pick = local ? urls.find(isLoopbackURL) || "https://127.0.0.1:" + view.port : urls.find((u) => !isLoopbackURL(u)) || "";
    field.value = pick;
    byId("loopback-ack").checked = local && !!pick;
    updateConnectionHelp();
  }
  function updateConnectionHelp() {
    const kind = byId("connection-kind").value;
    byId("connection-help").textContent =
      kind === "ssh"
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
    byId("loopback-confirm").hidden = !loopback;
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
          : "Warte auf den Agenten. Verbindungsdatei auf dem gewünschten Rechner öffnen.";
    const needsApproval = renderLocalOffer(device);
    byId("setup-start").disabled =
      !report.os ||
      device?.revoked ||
      needsApproval ||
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
  byId("setup-start").addEventListener("click", async () => {
    byId("setup-start").disabled = true;
    try {
      await adminRequest(
        "/admin/nodes/" + encodeURIComponent(S.setupNode) + "/action",
        {
          action: "start",
          gpu: byId("setup-gpu").value,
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
  ctx.modelFitWarning = modelFitWarning;
  ctx.setup = { showStep: showServerStep, update: updateSetup };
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
