"use strict";
KB.register("nodes", (ctx) => {
  const { byId, load, adminRequest, state: S, fmt, labels } = ctx;
  const { dash, gib, ctxLabel } = fmt;
  const { states, modelErrors } = labels;
  let scalingStreaks = {};
  const backendLabels = {
    cpu: "CPU",
    cuda: "NVIDIA CUDA",
    rocm: "AMD ROCm",
    metal: "Apple Metal",
    vulkan: "Vulkan",
  };
  const ctxOptions = [
    [0, "Automatisch (empfohlen)"],
    [8192, "8k (kurze Anfragen)"],
    [16384, "16k"],
    [32768, "32k (Claude Code, Agenten)"],
    [65536, "64k"],
    [131072, "128k"],
  ];
  const slotOptions = [
    [0, "Automatisch"],
    [1, "1"],
    [2, "2"],
    [4, "4"],
    [8, "8"],
    [16, "16"],
  ];
  const launchHelp =
    "Mehr Kontext oder mehr Slots benötigen mehr Speicher. Claude Code braucht mindestens 32k Kontext pro Slot.";
  function launchSelect(aria, options, key, planned) {
    const select = document.createElement("select");
    select.setAttribute("aria-label", aria);
    for (const [value, label] of options) {
      const option = document.createElement("option");
      option.value = String(value);
      option.textContent = label;
      select.append(option);
    }
    select.value = String(gpuChoices.get(key) ?? planned ?? 0);
    if (select.selectedIndex < 0) select.value = "0";
    select.addEventListener("change", () => gpuChoices.set(key, select.value));
    return select;
  }
  function labelled(text, control) {
    const wrap = document.createElement("label");
    wrap.className = "launch-field";
    wrap.append(document.createTextNode(text + " "), control);
    return wrap;
  }
  function renderScaling(nodes) {
    const result = scalingUpdate(scalingStreaks, nodes);
    scalingStreaks = result.streaks;
    const box = byId("scaling");
    box.replaceChildren();
    byId("scaling-panel").hidden = !result.rows.length;
    const cc = claudeCodeReadiness(nodes);
    for (const m of result.rows) {
      const row = document.createElement("div");
      row.className = "model-row";
      const name = document.createElement("div");
      name.className = "model-name";
      const label = document.createElement("strong");
      label.className = "mono";
      label.textContent = m.model;
      name.append(label);
      if (m.ready > 0) {
        const ok = cc.get(m.model) === true;
        const tag = document.createElement("span");
        tag.className = "tag " + (ok ? "ok" : "warn");
        tag.textContent = ok ? "Claude Code bereit" : "Claude Code: unter 32k Kontext";
        if (!ok) tag.title = "Kontext pro Slot unter 32k – Claude Code-Anfragen werden abgelehnt (400 context_too_large)";
        name.append(tag);
      }
      const load = document.createElement("div");
      load.className = "model-load";
      const pct = m.capacity > 0 ? Math.round(m.util * 100) : 0;
      const bar = document.createElement("div");
      bar.className = "util-bar" + (pct >= 80 ? " high" : "");
      bar.setAttribute("role", "meter");
      bar.setAttribute("aria-valuemin", "0");
      bar.setAttribute("aria-valuemax", "100");
      bar.setAttribute("aria-valuenow", String(pct));
      bar.setAttribute("aria-label", "Auslastung von " + m.model);
      const fill = document.createElement("span");
      fill.style.width = pct + "%";
      bar.append(fill);
      const util = document.createElement("span");
      util.className = "model-util";
      util.textContent = m.capacity > 0 ? pct + " % ausgelastet" : "Keine Kapazität";
      load.append(bar, util);
      const ready = document.createElement("div");
      ready.className = "model-ready" + (m.ready === 0 ? " none" : "");
      ready.textContent = m.ready + " von " + m.total + " Server bereit";
      const queued = document.createElement("div");
      queued.className = "model-queued" + (m.queued > 0 ? " some" : "");
      queued.textContent = m.queued + " wartend";
      row.append(name, load, ready, queued);
      box.append(row);
    }
    // Hints (no server ready, queue building up) are listed under "Braucht Aufmerksamkeit" on the overview.
    ctx.emit("scaling", result.rows);
  }
  // How much of the model the running engine really put on the GPU (from its startup log); "" while unknown.
  function offloadLabel(report) {
    if (!(report.total_layers > 0)) return "";
    const gpu = report.gpu_layers || 0;
    return " (" + gpu + "/" + report.total_layers + " Schichten auf GPU)";
  }
  const gpuChoices = new Map();
  // "Bei Bedarf laden": the choice per node survives re-renders; every action sends the value shown here, so a click
  // never resets what the plan (or, before the first plan, the choice stored with the model) has.
  const demandChoices = new Map();
  const idleOptions = [
    [300, "5 Minuten"],
    [900, "15 Minuten"],
    [3600, "1 Stunde"],
    [14400, "4 Stunden"],
  ];
  function demandControl(key, plan, defaultOn) {
    const planned = plan ? { on: Boolean(plan.on_demand), idle: plan.idle_seconds || 900 } : { on: defaultOn, idle: 900 };
    const saved = demandChoices.get(key) || planned;
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = saved.on;
    const select = document.createElement("select");
    select.setAttribute("aria-label", "Entladen nach");
    const options = idleOptions.some(([s]) => s === saved.idle)
      ? idleOptions
      : [...idleOptions, [saved.idle, Math.round(saved.idle / 60) + " Minuten"]];
    for (const [value, label] of options) {
      const option = document.createElement("option");
      option.value = String(value);
      option.textContent = label;
      select.append(option);
    }
    select.value = String(saved.idle);
    const body = () => ({ on_demand: box.checked, idle_seconds: Number(select.value) });
    const sync = () => {
      select.disabled = !box.checked;
      demandChoices.set(key, { on: box.checked, idle: Number(select.value) });
    };
    box.addEventListener("change", sync);
    select.addEventListener("change", sync);
    select.disabled = !box.checked;
    const label = document.createElement("label");
    label.className = "check-label";
    label.append(box, " Bei Bedarf laden (spart Speicher, erste Anfrage dauert länger)");
    const wrap = document.createElement("div");
    wrap.append(label, labelled("Entladen nach", select));
    return { el: wrap, body };
  }
  const pendingActions = new Set();
  function renderNodes(data) {
      byId("nodes").replaceChildren();
      byId("nodes").className = "";
      if (!data.nodes.length) {
        byId("nodes").className = "empty";
        byId("nodes").textContent =
          "Noch keine Modellserver angemeldet. Öffnen Sie unten „Server hinzufügen“.";
      }
      for (const node of data.nodes) {
        const row = document.createElement("div");
        row.className = "node-row";
        const name = document.createElement("div");
        name.className = "node-name";
        name.textContent = node.id;
        const model = document.createElement("span");
        model.className = "node-model";
        model.textContent = node.model;
        name.append(model);
        const capacity = document.createElement("span");
        capacity.textContent =
          node.active + " / " + node.capacity + " Anfragen";
        const state = document.createElement("span");
        state.className =
          "node-state" + (node.state === "ready" ? " ready" : "");
        state.textContent =
          {
            ready: "Bereit",
            unavailable: "Nicht verfügbar",
            configured: "Statisch konfiguriert",
          }[node.state] || "Unbekannt";
        row.append(name, capacity, state);
        const report =
          S.latestOverview?.devices?.find((d) => d.id === node.id)?.report || {};
        const detail = document.createElement("div");
        detail.className = "node-detail muted";
        detail.textContent = [
          "Backend: " + (backendLabels[report.backend] || dash) + offloadLabel(report),
          "GPU: " + (report.gpu || dash),
          "RAM: " + gib(report.ram_bytes),
          "VRAM: " + gib(report.vram_bytes),
          "Slots × Kontext: " +
            (report.slots > 0 && report.ctx_per_slot > 0
              ? report.slots + " × " + ctxLabel(report.ctx_per_slot)
              : node.ctx_per_slot > 0
                ? ctxLabel(node.ctx_per_slot) + " pro Slot"
                : dash),
          "Freigabe " + node.capacity + ", genutzt " + node.active + " (Engine-Slots)",
          "Wartend: " + (node.queued || 0),
          "Tempo: " +
            (node.tokens_per_second > 0
              ? node.tokens_per_second.toFixed(1) + " Token/s"
              : dash),
          "Engine: " + (report.engine_version || dash),
        ].join(" · ");
        row.append(detail);
        // The engine runs but put nothing on the GPU: the node silently works on the CPU.
        if (report.total_layers > 0 && !(report.gpu_layers > 0)) {
          const warn = document.createElement("p");
          warn.className = "scaling-hint";
          warn.setAttribute("role", "alert");
          warn.textContent = "läuft auf CPU – 0/" + report.total_layers + " Schichten auf GPU";
          row.append(warn);
        }
        const skew = versionSkew(report.agent_version, S.latestOverview?.central_version);
        if (skew) {
          const warn = document.createElement("div");
          warn.className = "node-detail error";
          warn.textContent = skew;
          row.append(warn);
        }
        byId("nodes").append(row);
      }
  }
  function capacityControl(device) {
    const wrap = document.createElement("div");
    wrap.className = "launch-field";
    const input = document.createElement("input");
    input.type = "number";
    input.min = "1";
    input.max = "128";
    input.step = "1";
    input.value = String(device.capacity || 1);
    input.setAttribute("aria-label", "Kapazität von " + device.id);
    const save = document.createElement("button");
    save.type = "button";
    save.className = "secondary";
    save.textContent = "Kapazität speichern";
    save.addEventListener("click", async () => {
      const value = Number(input.value);
      if (!Number.isInteger(value) || value < 1 || value > 128) {
        byId("admin-message").textContent =
          "Kapazität: ganze Zahl von 1 bis 128.";
        return;
      }
      save.disabled = true;
      try {
        await adminRequest(
          "/admin/nodes/" + encodeURIComponent(device.id) + "/capacity",
          { capacity: value },
        );
        byId("admin-message").textContent = "Kapazität gespeichert.";
        void load();
      } catch (e) {
        byId("admin-message").textContent = e.message;
      } finally {
        save.disabled = false;
      }
    });
    const hint = document.createElement("small");
    hint.textContent =
      "Mehr Slots werden nach dem nächsten Start des Modells genutzt.";
    wrap.append(
      document.createTextNode("Kapazität (Slots) "),
      input,
      save,
      hint,
    );
    return wrap;
  }
  // Adds the embedding companion (RAG) next to the chat node of this computer; approval and start reuse the setup step.
  function embeddingControl(device) {
    const wrap = document.createElement("div");
    wrap.className = "launch-field";
    const path = document.createElement("input");
    path.setAttribute("aria-label", "Pfad der Embedding-GGUF-Datei");
    path.placeholder = "Pfad der Embedding-GGUF-Datei";
    const add = document.createElement("button");
    add.type = "button";
    add.className = "secondary";
    add.textContent = "Embedding-Modell hinzufügen (für Dokumentensuche/RAG)";
    const note = document.createElement("small");
    note.setAttribute("role", "status");
    add.addEventListener("click", async () => {
      add.disabled = true;
      try {
        const id = device.id + "-embedding";
        const result = await ctx.setup.localAgentRequest("/admin/local-agent/embedding", {
          id,
          gateway: byId("gateway-address").value.replace(/\/$/, ""),
          model: path.value.trim(),
        });
        if (!result.ok) throw Error(embeddingErrors[result.code] || "Embedding-Modell konnte nicht hinzugefügt werden.");
        S.setupNode = result.data.node_id;
        byId("server-name").value = result.data.node_id;
        byId("setup-finish").hidden = true;
        byId("setup-test-result").textContent = "";
        byId("add-server").open = true;
        ctx.setup.showStep(3);
        void load();
        ctx.router?.go("/server/neu");
      } catch (e) {
        note.textContent = e.message;
      } finally {
        add.disabled = false;
      }
    });
    wrap.append(path, add, note);
    return wrap;
  }
  // Removes the embedding companion: the agent drops it and restarts the chat engine, then its node access is revoked.
  function embeddingRemoveControl(device) {
    const wrap = document.createElement("div");
    wrap.className = "launch-field";
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "secondary danger";
    remove.textContent = "Embedding-Modell entfernen";
    const note = document.createElement("small");
    note.setAttribute("role", "status");
    remove.addEventListener("click", async () => {
      if (!confirm("Embedding-Modell " + device.id + " entfernen? Die Dokumentensuche (RAG) funktioniert dann nicht mehr.")) return;
      remove.disabled = true;
      try {
        const result = await ctx.setup.localAgentRequest("/admin/local-agent/embedding/disconnect", {});
        if (!result.ok) throw Error(embeddingErrors[result.code] || "Embedding-Modell konnte nicht entfernt werden.");
        void load();
      } catch (e) {
        note.textContent = e.message;
        remove.disabled = false;
      }
    });
    wrap.append(remove, note);
    return wrap;
  }
  const embeddingErrors = {
    local_agent_disconnect_failed: "Der Agent konnte das Embedding-Modell nicht entfernen.",
    local_agent_revoke_failed: "Das Embedding-Modell wurde entfernt, der Knoten aber nicht widerrufen. Bitte manuell widerrufen.",
    embedding_model_required: "Bitte den Pfad der Embedding-GGUF-Datei eintragen.",
    local_agent_unavailable: "Auf diesem Rechner läuft kein Agent.",
    local_agent_not_connected: "Der Agent dieses Rechners ist noch nicht verbunden.",
    local_agent_requires_loopback: "Diese Funktion geht nur direkt am Rechner der Zentrale.",
    local_agent_enrollment_failed: "Der Agent hat das Embedding-Modell abgelehnt (Pfad oder bereits vorhanden).",
  };
  // Form state per machine survives every re-render (also the one after another action), the open form pauses the refresh.
  const addForms = new Map();
  const slotAcks = new Set();
  const grantErrors = {
    join_failed: "Der Server konnte sich nicht anmelden.",
    start_failed: "Das Modell konnte nicht gestartet werden.",
    invalid_slot_grant: "Der Server hat die Anfrage abgelehnt.",
    expired: "Der Server hat sich nicht rechtzeitig gemeldet.",
    slot_failed: "Das Modell konnte nicht hinzugefügt werden.",
  };
  // A grant the agent has not turned into a running slot yet (or failed to): visible with a way out.
  function grantRow(grant, data) {
    const row = document.createElement("div");
    row.className = "slot-row slot-grant";
    const head = document.createElement("p");
    const name = document.createElement("strong");
    name.textContent = grant.model;
    const state = document.createElement("span");
    state.className = "slot-state";
    state.textContent =
      grant.state === "failed" ? "Fehlgeschlagen: " + (grantErrors[grant.error] || grantErrors.slot_failed) : "Ausstehend";
    head.append(name, " · Platz " + grant.slot + " · ", state);
    const note = document.createElement("small");
    note.setAttribute("role", "status");
    const actions = document.createElement("div");
    actions.className = "actions";
    for (const [label, action, danger] of [
      ["Erneut versuchen", "retry", false],
      ["Verwerfen", "discard", true],
    ]) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "secondary" + (danger ? " danger" : "");
      button.textContent = label;
      button.addEventListener("click", async () => {
        button.disabled = true;
        try {
          await adminRequest("/admin/slot-grants/" + encodeURIComponent(grant.node_id) + "/" + action, {});
          void load();
        } catch (e) {
          note.textContent = e.message;
          button.disabled = false;
        }
      });
      actions.append(button);
    }
    row.append(head, actions, note);
    return row;
  }
  function modelsSection(parent, slots, data) {
    const box = document.createElement("section");
    box.className = "slot-models";
    const title = document.createElement("h4");
    title.textContent = "Modelle auf diesem Server";
    box.append(title);
    const grants = (data.slot_grants || []).filter(
      (g) => g.device_id === parent.id && !slots.some((s) => s.id === g.node_id),
    );
    for (const grant of grants) box.append(grantRow(grant, data));
    if (!slots.length && !grants.length) {
      const none = document.createElement("p");
      none.className = "muted";
      none.textContent = "Keine weiteren Modelle.";
      box.append(none);
    }
    for (const slot of slots) box.append(slotRow(slot, parent, data));
    box.append(addModelForm(parent, data));
    return box;
  }
  function slotRow(slot, parent, data) {
    const row = document.createElement("div");
    row.className = "slot-row";
    const report = slot.report || {};
    const live = data.nodes.find((n) => n.id === slot.id);
    const head = document.createElement("p");
    const name = document.createElement("strong");
    name.textContent = slot.model;
    const state = document.createElement("span");
    state.className = "slot-state";
    const needsStart = report.os && !["downloading", "verifying", "copying", "starting", "running", "standby"].includes(report.state);
    state.textContent = report.error
      ? modelErrors[report.error] || "Agent meldet einen Fehler."
      : report.os
        ? states[report.state] || (live?.state === "ready" ? "Bereit" : "Verbunden")
        : "Ausstehend – wartet auf den Agenten";
    head.append(name, " · Platz " + slot.slot + " · ", state);
    row.append(head);
    const actions = document.createElement("div");
    actions.className = "actions";
    const note = document.createElement("small");
    note.setAttribute("role", "status");
    const local = Boolean(ctx.catalogProfile(slot.model)?.local);
    if (needsStart && live?.state !== "ready" && (!local || report.local_sha256)) {
      const demand = demandControl("slot:" + slot.id, slot.plan || slot.demand, true);
      row.append(demand.el);
      let ack;
      if (local) {
        ack = document.createElement("input");
        ack.type = "checkbox";
        ack.checked = slotAcks.has(slot.id);
        ack.addEventListener("change", () => slotAcks[ack.checked ? "add" : "delete"](slot.id));
        const label = document.createElement("label");
        label.className = "slot-ack";
        label.append(ack, " Prüfsumme " + report.local_sha256.slice(0, 12) + "… geprüft und Datei freigegeben");
        row.append(label);
      }
      const start = document.createElement("button");
      start.type = "button";
      start.className = "secondary";
      start.textContent = "Starten";
      start.addEventListener("click", async () => {
        if (local && !ack.checked) {
          note.textContent = "Bitte die Freigabe der Datei bestätigen.";
          return;
        }
        start.disabled = true;
        try {
          await adminRequest("/admin/nodes/" + encodeURIComponent(slot.id) + "/action", {
            action: "start",
            gpu: gpuChoices.get(parent.id) || parent.plan?.gpu || "auto",
            ...demand.body(),
            ...(local ? { approve_sha256: report.local_sha256 } : {}),
          });
          slotAcks.delete(slot.id);
          void load();
        } catch (e) {
          note.textContent = e.message;
          start.disabled = false;
        }
      });
      actions.append(start);
    }
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "secondary danger";
    remove.textContent = "Modell entfernen";
    remove.addEventListener("click", async () => {
      if (!confirm("Modell " + slot.model + " von diesem Server entfernen? Anfragen an dieses Modell werden dann abgelehnt.")) return;
      remove.disabled = true;
      try {
        await adminRequest("/admin/nodes/" + encodeURIComponent(slot.id) + "/revoke", {});
        slotAcks.delete(slot.id);
        void load();
      } catch (e) {
        note.textContent = e.message;
        remove.disabled = false;
      }
    });
    actions.append(remove);
    row.append(actions, note);
    return row;
  }
  function addModelForm(parent, data) {
    if (!parent.can_add_model) {
      const unsupported = document.createElement("p");
      unsupported.className = "muted";
      unsupported.textContent = "Dieser Server unterstützt weitere Modelle erst nach einem Update.";
      return unsupported;
    }
    const form = document.createElement("details");
    form.className = "add-model";
    const saved = addForms.get(parent.id) || { open: false, model: "", path: "" };
    form.open = saved.open;
    form.addEventListener("toggle", () => addForms.set(parent.id, { ...saved, ...addForms.get(parent.id), open: form.open }));
    const summary = document.createElement("summary");
    summary.textContent = "Modell hinzufügen";
    form.append(summary);
    const ledger = parent.report?.ledger;
    for (const r of ledgerRows(ledger)) {
      const bar = document.createElement("div");
      bar.className = "ledger-row";
      const meter = document.createElement("progress");
      meter.max = 100;
      meter.value = r.pct;
      meter.setAttribute("aria-label", r.label + " belegt");
      const text = document.createElement("small");
      text.textContent = r.label + ": " + r.text;
      bar.append(text, meter);
      form.append(bar);
    }
    const select = document.createElement("select");
    select.setAttribute("aria-label", "Modell für " + parent.id);
    // A server that switched off the open library is not offered its models.
    const noHub = Boolean(parent.report?.no_hub_models);
    const catalog = (data.catalog || []).filter((p) => !p.embedding && !(noHub && p.source === "huggingface"));
    for (const p of catalog) {
      const option = document.createElement("option");
      option.value = p.alias;
      option.textContent = ctx.describeProfile(p);
      select.append(option);
    }
    if (saved.model) select.value = saved.model;
    const path = document.createElement("input");
    path.setAttribute("aria-label", "Pfad einer vorhandenen GGUF-Datei auf diesem Server");
    path.placeholder = "Pfad der GGUF-Datei auf diesem Server";
    path.value = saved.path;
    const hint = document.createElement("small");
    const note = document.createElement("small");
    note.setAttribute("role", "status");
    const demand = demandControl("add:" + parent.id, null, true);
    const sync = () => {
      const p = ctx.catalogProfile(select.value);
      path.hidden = !p?.local;
      hint.textContent = modelSizeHint(p, ledger);
      addForms.set(parent.id, { open: form.open, model: select.value, path: path.value });
    };
    const removeSlot = document.createElement("span");
    const syncRemove = () => {
      const p = ctx.catalogProfile(select.value);
      removeSlot.replaceChildren(
        ...(p?.source === "huggingface"
          ? [ctx.hubRemoveButton(p, () => void load(), (text) => (note.textContent = text))]
          : []),
      );
    };
    select.addEventListener("change", syncRemove);
    select.addEventListener("change", sync);
    path.addEventListener("input", sync);
    sync();
    const add = document.createElement("button");
    add.type = "button";
    add.className = "secondary";
    add.textContent = "Modell hinzufügen";
    add.addEventListener("click", async () => {
      const p = ctx.catalogProfile(select.value);
      if (!p) return;
      if (p.local && !path.value.trim()) {
        note.textContent = "Bitte den Pfad der GGUF-Datei auf diesem Server eintragen.";
        return;
      }
      add.disabled = true;
      try {
        const granted = await adminRequest("/admin/devices/" + encodeURIComponent(parent.id) + "/models", {
          model: p.alias,
          ...(p.local ? { existing_model: path.value.trim() } : {}),
          ...demand.body(),
        });
        // The slot's own start button offers the same choice.
        demandChoices.set("slot:" + granted.node_id, demandChoices.get("add:" + parent.id));
        demandChoices.delete("add:" + parent.id);
        addForms.delete(parent.id);
        void load();
      } catch (e) {
        note.textContent = e.message;
        add.disabled = false;
      }
    });
    // An approved library model is preselected after the reload; the open form keeps the periodic refresh from rebuilding it.
    const hub = ctx.hubForm((alias) => {
      addForms.set(parent.id, { open: true, model: alias, path: path.value });
      void load();
    });
    syncRemove();
    form.append(select, removeSlot, path, hint, demand.el, add, note, hub);
    return form;
  }
  function renderDevices(data) {
    const container = byId("managed-devices");
    container.replaceChildren();
    container.className = "device-grid";
    if (!data.devices.length)
      container.textContent =
        "Noch keine Server angemeldet. Beginnen Sie mit „Server hinzufügen“.";
    for (const { device, slots } of groupDevices(data.devices)) {
      const card = document.createElement("article");
      card.className = "device-card";
      const title = document.createElement("h3");
      title.textContent = device.id;
      card.append(title);
      const info = document.createElement("p");
      const report = device.report || {};
      const liveNode = data.nodes.find((n) => n.id === device.id);
      info.textContent =
        device.model +
        " · " +
        (device.connection === "outbound"
          ? "Ausgehende Verbindung"
          : "Direkte Verbindung");
      card.append(info);
      const version = document.createElement("p");
      version.className = "muted";
      const pinned = device.plan?.model?.commit;
      version.textContent = "Version: " + (pinned?.startsWith("local-") ? pinned : device.revision);
      card.append(version);
      const replicate = document.createElement("button");
      replicate.type = "button";
      replicate.className = "secondary";
      replicate.textContent = "Weiteren Server für dieses Modell hinzufügen";
      replicate.addEventListener("click", () => {
        byId("add-server").open = true;
        ctx.router?.go("/server/neu");
        byId("server-name").value = "";
        byId("server-model").value = device.model;
        byId("server-revision").value = device.revision;
        byId("server-capacity").value = "1";
        ctx.setup.showStep(0);
        byId("server-name").focus();
      });
      card.append(replicate);
      const state = document.createElement("p");
      state.textContent = device.revoked
        ? "Zugang gesperrt"
        : states[report.state] || (liveNode?.state === "ready" ? "Bereit (Direktbetrieb)" : "Warte auf Agentenmeldung");
      card.append(state);
      const waiting = !device.revoked && device.connection === "outbound" && liveNode?.state !== "ready";
      if (waiting && !report.os && ctx.setup.isThisHost(device.id)) {
        const start = document.createElement("button");
        start.type = "button";
        start.className = "secondary agent-start";
        start.textContent = "Agent auf diesem Rechner starten";
        const note = document.createElement("p");
        note.className = "muted";
        note.setAttribute("role", "status");
        start.addEventListener("click", async () => {
          start.disabled = true;
          note.textContent = (await ctx.setup.startAgent((text) => (note.textContent = text), device.id)) || "";
          start.disabled = false;
        });
        card.append(start, note);
      }
      if (
        !device.revoked && device.connection === "outbound" && liveNode?.state === "ready" &&
        device.model !== "local-embedding-gguf" && ctx.setup.isThisHost(device.id) &&
        !data.devices.some((d) => d.model === "local-embedding-gguf" && !d.revoked)
      )
        card.append(embeddingControl(device));
      if (!device.revoked && device.model === "local-embedding-gguf" && ctx.setup.isThisHost(device.id))
        card.append(embeddingRemoveControl(device));
      if (waiting && !(ctx.setup.isThisHost(device.id) && !report.os)) {
        const resume = document.createElement("button");
        resume.type = "button";
        resume.className = "secondary";
        resume.textContent = "Einrichtung fortsetzen";
        resume.addEventListener("click", () => {
          S.setupNode = device.id;
          byId("server-name").value = device.id;
          byId("setup-finish").hidden = true;
          byId("setup-test-result").textContent = "";
          byId("add-server").open = true;
          ctx.setup.showStep(
            data.nodes.find((n) => n.id === device.id)?.state === "ready"
              ? 4
              : 3,
          );
          ctx.setup.update(data);
          ctx.router?.go("/server/neu");
        });
        card.append(resume);
      }
      if (report.os) {
        const hardware = document.createElement("p");
        hardware.className = "muted";
        hardware.textContent =
          report.os +
          " / " +
          report.arch +
          " · " +
          report.cpus +
          " vom System gemeldete CPU-Threads" +
          (report.gpu
            ? " · Erkannt: " +
              report.gpu +
              " (" +
              (report.vram_bytes / 1e9).toFixed(1) +
              " GB VRAM)"
            : " · Keine NVIDIA-GPU erkannt") +
          (report.free_bytes
            ? " · " + (report.free_bytes / 1e9).toFixed(1) + " GB frei"
            : "");
        card.append(hardware);
        const fit = ctx.modelFitWarning(ctx.catalogProfile(device.model), report);
        if (fit) {
          const w = document.createElement("p");
          w.className = "error";
          w.textContent = fit;
          card.append(w);
        }
        const badges = document.createElement("p");
        if (report.constrained) {
          const c = document.createElement("span");
          c.className = "badge";
          c.textContent = "Speicher knapp – Profil reduziert";
          badges.append(c);
        }
        if (report.instances > 1) {
          const c = document.createElement("span");
          c.className = "badge purple";
          c.textContent = report.instances + " Instanzen (pro GPU)";
          badges.append(c);
        }
        if (badges.childNodes.length) card.append(badges);
      }
      if (report.total) {
        const progress = document.createElement("progress");
        progress.max = report.total;
        progress.value = report.downloaded;
        progress.setAttribute("aria-label", "Downloadfortschritt");
        card.append(progress);
        const size = document.createElement("p");
        size.textContent =
          (report.downloaded / 1e9).toFixed(2) +
          " / " +
          (report.total / 1e9).toFixed(2) +
          " GB";
        card.append(size);
      }
      if (report.error) {
        const error = document.createElement("p");
        error.className = "error";
        error.textContent =
          modelErrors[report.error] || "Agent meldet einen Fehler.";
        card.append(error);
      }
      if (report.vision_note) {
        const note = document.createElement("p");
        note.textContent =
          "Bildunterstützung fehlt: Der Projektor konnte nicht geladen oder geprüft werden. Das Modell läuft nur mit Text. " +
          "Aktion wiederholen, um es erneut zu versuchen.";
        card.append(note);
      }
      const node = data.nodes.find((n) => n.id === device.id);
      if (node) {
        const ready = document.createElement("p");
        ready.textContent =
          "API: " +
          ({
            ready: "Bereit",
            unavailable: "Nicht verfügbar",
            configured: "Konfiguriert",
          }[node.state] || node.state);
        card.append(ready);
      }
      if (!device.revoked) {
        if (device.connection === "outbound") {
          const mode = document.createElement("select");
          mode.setAttribute("aria-label", "Ausführung auf " + device.id);
          for (const [value, label] of [
            ["auto", "GPU verwenden, falls unterstützt"],
            ["cpu", "Nur CPU"],
          ]) {
            const option = document.createElement("option");
            option.value = value;
            option.textContent = label;
            mode.append(option);
          }
          mode.value = gpuChoices.get(device.id) || device.plan?.gpu || "auto";
          mode.addEventListener("change", () =>
            gpuChoices.set(device.id, mode.value),
          );
          card.append(mode);
          const ctxSel = launchSelect(
            "Kontext pro Slot auf " + device.id,
            ctxOptions,
            "ctx:" + device.id,
            plannedCtx(device.plan),
          );
          const slotSel = launchSelect(
            "Parallele Anfragen (Slots) auf " + device.id,
            slotOptions,
            "slots:" + device.id,
            device.plan?.slots,
          );
          const help = document.createElement("p");
          help.className = "muted";
          const rec = ctx.catalogProfile(device.model)?.recommended_ctx_per_slot;
          help.textContent =
            launchHelp +
            (rec ? " Empfehlung für dieses Modell: " + ctxLabel(rec) + "." : "");
          const demand = demandControl("device:" + device.id, device.plan || device.demand, false);
          card.append(
            labelled("Kontext pro Slot", ctxSel),
            labelled("Parallele Anfragen (Slots)", slotSel),
            help,
            demand.el,
          );
          const actions = document.createElement("div");
          actions.className = "actions";
          for (const [action, label] of [
            ["download", "Nur herunterladen"],
            ["start", "Herunterladen und starten"],
            ["stop", "Stoppen"],
          ]) {
            const button = document.createElement("button");
            button.type = "button";
            button.className = "secondary";
            button.textContent = label;
            button.disabled = pendingActions.has(device.id);
            button.addEventListener("click", async () => {
              button.disabled = true;
              pendingActions.add(device.id);
              const s = S.session;
              try {
                await adminRequest(
                  "/admin/nodes/" + encodeURIComponent(device.id) + "/action",
                  {
                    action,
                    gpu: mode.value,
                    ctx_per_slot: Number(ctxSel.value),
                    slots: Number(slotSel.value),
                    ...demand.body(),
                  },
                );
                if (s === S.session)
                  byId("admin-message").textContent =
                    "Auftrag gespeichert. Der Agent übernimmt ihn bei der nächsten Verbindung.";
              } catch (e) {
                if (s === S.session)
                  byId("admin-message").textContent = e.message;
              } finally {
                if (s === S.session) {
                  button.disabled = false;
                  pendingActions.delete(device.id);
                  void load();
                }
              }
            });
            actions.append(button);
          }
          card.append(actions);
          const test = document.createElement("button");
          test.type = "button";
          test.className = "secondary";
          test.textContent = "Testantwort prüfen";
          test.disabled = node?.state !== "ready";
          test.addEventListener("click", async () => {
            test.disabled = true;
            try {
              const result = await adminRequest(
                "/admin/nodes/" + encodeURIComponent(device.id) + "/test",
                {},
              );
              byId("admin-message").textContent =
                device.id + ": " + result.message;
            } catch (error) {
              byId("admin-message").textContent = error.message;
            } finally {
              test.disabled = false;
            }
          });
          card.append(test);
        }
        card.append(capacityControl(device));
        const revoke = document.createElement("button");
        revoke.type = "button";
        revoke.className = "secondary danger";
        revoke.textContent = "Serverzugang sperren";
        revoke.addEventListener("click", async () => {
          if (
            !confirm(
              "Zugang von " +
                device.id +
                " sperren? Neue Anfragen an diesen Server werden verhindert.",
            )
          )
            return;
          try {
            await adminRequest(
              "/admin/nodes/" + encodeURIComponent(device.id) + "/revoke",
              {},
            );
            void load();
          } catch (e) {
            byId("admin-message").textContent = e.message;
          }
        });
        const danger = document.createElement("details");
        danger.className = "danger-zone";
        const summary = document.createElement("summary");
        summary.textContent = "Zugang verwalten";
        danger.append(summary, revoke);
        card.append(danger);
        if (device.connection === "outbound" && report.os && device.model !== "local-embedding-gguf")
          card.append(modelsSection(device, slots, data));
      }
      container.append(card);
    }
  }
  ctx.on("status", (data) => {
    renderNodes(data);
    renderScaling(data.nodes);
  });
  ctx.on("admin", renderDevices);
  ctx.on("clear", () => {
    gpuChoices.clear();
    demandChoices.clear();
    pendingActions.clear();
    addForms.clear();
    slotAcks.clear();
    byId("nodes").replaceChildren();
    byId("nodes").className = "empty";
    byId("nodes").textContent =
      "Verbinden Sie sich mit dem Gateway, um die registrierten Knoten zu sehen.";
    byId("refresh").disabled = true;
    byId("managed-devices").replaceChildren();
  });
});
