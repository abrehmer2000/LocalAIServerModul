"use strict";
// Server & Modelle, part 2: the detail page #/server/<id>/<tab> with the tabs ueberblick, betrieb, modelle and einstellungen.
// The 10 s refresh must not disturb the page, so every tab is a list of blocks. A block is rebuilt only when the data it
// shows changed (its signature); open <details>, unsent select values, inline notes and focus survive the rebuild.
KB.register("server-detail", (ctx) => {
  const { byId, adminRequest, load, state: S, labels } = ctx;
  const { states, modelErrors } = labels;
  const { el, pillEl } = ctx.servers;
  const { ctxLabel } = ctx.fmt;
  const head = byId("detail-head");
  const host = byId("detail-panel");
  const tabsEl = byId("detail-tabs");
  const dialog = byId("model-dialog");

  const ctxOptions = [
    [0, "Automatisch (empfohlen)"],
    [8192, "8k (kurze Anfragen)"],
    [16384, "16k"],
    [32768, "32k (Claude Code, Agenten)"],
    [65536, "64k"],
    [131072, "128k"],
  ];
  const slotOptions = [[0, "Automatisch"], ...[1, 2, 4, 8, 16].map((n) => [n, String(n)])];
  const idleOptions = [
    [300, "5 Minuten"],
    [900, "15 Minuten"],
    [3600, "1 Stunde"],
    [14400, "4 Stunden"],
  ];
  const launchHelp = "Mehr Kontext oder mehr Slots benötigen mehr Speicher. Claude Code braucht mindestens 32k Kontext pro Slot.";
  const grantErrors = {
    join_failed: "Der Server konnte sich nicht anmelden.",
    start_failed: "Das Modell konnte nicht gestartet werden.",
    invalid_slot_grant: "Der Server hat die Anfrage abgelehnt.",
    expired: "Der Server hat sich nicht rechtzeitig gemeldet.",
    slot_failed: "Das Modell konnte nicht hinzugefügt werden.",
  };
  const embeddingErrors = {
    local_agent_disconnect_failed: "Der Agent konnte das Embedding-Modell nicht entfernen.",
    local_agent_revoke_failed: "Das Embedding-Modell wurde entfernt, der Knoten aber nicht widerrufen. Bitte manuell widerrufen.",
    embedding_model_required: "Bitte den Pfad der Embedding-GGUF-Datei eintragen.",
    local_agent_unavailable: "Auf diesem Rechner läuft kein Agent.",
    local_agent_not_connected: "Der Agent dieses Rechners ist noch nicht verbunden.",
    local_agent_requires_loopback: "Diese Funktion geht nur direkt am Rechner der Zentrale.",
    local_agent_enrollment_failed: "Der Agent hat das Embedding-Modell abgelehnt (Pfad oder bereits vorhanden).",
  };

  // ---------- State that outlives every rebuild ----------
  const gpuChoices = new Map(); // "ctx:<id>", "slots:<id>" and <id> (GPU/CPU): values chosen but not yet sent
  const demandChoices = new Map(); // "Bei Bedarf laden" per node: every action sends what is shown, never a stale plan
  const addForms = new Map(); // add-model form per machine: { model, path }
  const slotAcks = new Set();
  const pendingActions = new Set();
  const testing = new Set();
  const notes = new Map(); // inline messages next to their control, keyed "<id>:<what>"
  const openDetails = new Map(); // "<id>:<key>" -> open
  let current = { id: "", tab: "" };
  let renderedKey = "";
  let dialogCtl = null;

  const button = (text, className, onClick, fk) => {
    const b = el("button", className, text);
    b.type = "button";
    if (fk) b.dataset.fk = fk;
    if (onClick) b.addEventListener("click", onClick);
    return b;
  };
  const noteEl = (key) => {
    const p = el("small", "inline-note");
    p.setAttribute("role", "status");
    p.dataset.note = key;
    paintNote(p, notes.get(key));
    return p;
  };
  function paintNote(p, note) {
    p.textContent = note?.text || "";
    p.classList.toggle("error", Boolean(note?.error));
  }
  // Errors stay next to the control until the next action; successes also go to the top bar (ctx.message).
  function setNote(key, text, error = false) {
    if (text) notes.set(key, { text, error });
    else notes.delete(key);
    for (const p of document.querySelectorAll('[data-note="' + CSS.escape(key) + '"]')) paintNote(p, notes.get(key));
  }
  function disclosure(key, title) {
    const details = el("details", "advanced");
    const full = current.id + ":" + key;
    details.open = openDetails.get(full) === true;
    details.addEventListener("toggle", () => openDetails.set(full, details.open));
    details.append(el("summary", "", title));
    return details;
  }
  const block = (title, lead) => {
    const section = el("section", "block");
    if (title) section.append(el("h2", "", title));
    if (lead) section.append(el("p", "section-lead", lead));
    return section;
  };

  // ---------- Block regions ----------
  function region(container) {
    const blocks = new Map();
    return {
      clear() {
        blocks.clear();
        container.replaceChildren();
      },
      sync(list, row) {
        const seen = new Set();
        let prev = null;
        for (const def of list) {
          if (def.show && !def.show(row)) continue;
          seen.add(def.key);
          const sig = def.sig(row);
          const old = blocks.get(def.key);
          if (old && old.sig === sig) {
            prev = old.el;
            continue;
          }
          const focus = old && old.el.contains(document.activeElement) ? document.activeElement.dataset.fk : "";
          const node = def.build(row);
          node.dataset.block = def.key;
          if (old) old.el.replaceWith(node);
          else if (prev) prev.after(node);
          else container.prepend(node);
          blocks.set(def.key, { el: node, sig });
          prev = node;
          if (focus) node.querySelector('[data-fk="' + focus + '"]')?.focus();
        }
        for (const [key, entry] of blocks)
          if (!seen.has(key)) {
            entry.el.remove();
            blocks.delete(key);
          }
      },
    };
  }
  const headRegion = region(head);
  const panelRegion = region(host);

  // ---------- Launch settings (same request bodies as before) ----------
  function launchValue(options, key, planned) {
    const value = String(gpuChoices.get(key) ?? planned ?? 0);
    return options.some(([v]) => String(v) === value) ? value : "0";
  }
  function demandState(key, plan, defaultOn) {
    const planned = plan ? { on: Boolean(plan.on_demand), idle: plan.idle_seconds || 900 } : { on: defaultOn, idle: 900 };
    return demandChoices.get(key) || planned;
  }
  function launchBody(device) {
    const id = device.id;
    const demand = demandState("device:" + id, device.plan || device.demand, false);
    return {
      gpu: gpuChoices.get(id) || device.plan?.gpu || "auto",
      ctx_per_slot: Number(launchValue(ctxOptions, "ctx:" + id, plannedCtx(device.plan))),
      slots: Number(launchValue(slotOptions, "slots:" + id, device.plan?.slots)),
      on_demand: demand.on,
      idle_seconds: demand.idle,
    };
  }
  function field(text, control, hint) {
    const wrap = el("div", "field");
    const label = el("label", "", text);
    label.append(control);
    wrap.append(label);
    if (hint) wrap.append(el("small", "field-hint", hint));
    return wrap;
  }
  function launchSelect(aria, options, key, planned) {
    const select = document.createElement("select");
    select.setAttribute("aria-label", aria);
    select.dataset.fk = key;
    for (const [value, label] of options) select.append(new Option(label, String(value)));
    select.value = launchValue(options, key, planned);
    select.addEventListener("change", () => gpuChoices.set(key, select.value));
    return select;
  }
  function demandControl(key, plan, defaultOn) {
    const saved = demandState(key, plan, defaultOn);
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = saved.on;
    box.dataset.fk = key + ":on";
    const select = document.createElement("select");
    select.setAttribute("aria-label", "Entladen nach");
    select.dataset.fk = key + ":idle";
    const options = idleOptions.some(([s]) => s === saved.idle) ? idleOptions : [...idleOptions, [saved.idle, Math.round(saved.idle / 60) + " Minuten"]];
    for (const [value, label] of options) select.append(new Option(label, String(value)));
    select.value = String(saved.idle);
    const sync = () => {
      select.disabled = !box.checked;
      demandChoices.set(key, { on: box.checked, idle: Number(select.value) });
    };
    box.addEventListener("change", sync);
    select.addEventListener("change", sync);
    select.disabled = !box.checked;
    const label = el("label", "check-label");
    label.append(box, " Bei Bedarf laden (spart Speicher, erste Anfrage dauert länger)");
    const wrap = el("div", "demand");
    wrap.append(label, field("Entladen nach", select));
    return { el: wrap, body: () => ({ on_demand: box.checked, idle_seconds: Number(select.value) }) };
  }

  // ---------- Actions ----------
  async function runAction(device, action) {
    const id = device.id;
    const session = S.session;
    pendingActions.add(id);
    setNote(id + ":action", "");
    render();
    try {
      await adminRequest("/admin/nodes/" + encodeURIComponent(id) + "/action", { action, ...launchBody(device) });
      if (session === S.session) ctx.message("Auftrag gespeichert. Der Agent übernimmt ihn bei der nächsten Verbindung.");
    } catch (e) {
      if (session === S.session) setNote(id + ":action", e.message, true);
    } finally {
      if (session === S.session) {
        pendingActions.delete(id);
        render();
        void load();
      }
    }
  }
  async function runTest(row) {
    const key = row.id + ":test";
    const session = S.session;
    testing.add(row.id);
    setNote(key, "Testanfrage läuft …");
    render();
    try {
      const result = await adminRequest("/admin/nodes/" + encodeURIComponent(row.id) + "/test", {});
      if (session !== S.session) return;
      setNote(key, result.message);
      ctx.message("Testantwort von " + row.id + " erhalten.");
    } catch (e) {
      if (session === S.session) setNote(key, e.message, true);
    } finally {
      testing.delete(row.id);
      render();
    }
  }
  const running = (row) => ["ready", "cpu", "standby", "starting", "loading", "checking"].includes(ctx.servers.pill(row).key);

  // ---------- Header ----------
  const headDef = [
    {
      key: "head",
      sig: (row) => JSON.stringify([ctx.servers.pill(row), row.model, primaryAction(row), current.tab === "betrieb", pendingActions.has(row.id), testing.has(row.id), row.outbound, row.report.os, row.node?.state]),
      build(row) {
        const pill = ctx.servers.pill(row);
        const box = el("div", "detail-head");
        const id = el("div", "detail-id");
        id.append(pillEl(pill), el("span", "mono detail-model", row.model), el("span", "cell-meta", row.outbound ? "Ausgehend" : "Direkt"));
        const actions = el("div", "detail-actions");
        const kind = primaryAction(row);
        if (kind === "waiting") actions.append(...ctx.servers.waitingControls(row, true));
        else if (kind && current.tab !== "betrieb") {
          if (kind === "test") {
            const test = button("Testantwort prüfen", "primary", () => void runTest(row), "head-primary");
            test.disabled = testing.has(row.id) || row.node?.state !== "ready";
            actions.append(test, noteEl(row.id + ":test"));
          } else if (kind === "settings") {
            // Memory, disk or engine errors: starting again fails the same way, so the primary leads to the settings.
            const fix = el("a", "button primary head-primary", "Einstellungen anpassen");
            fix.href = ctx.servers.hrefFor(row.id, "betrieb/erweitert");
            actions.append(fix);
          } else {
            const start = button(kind === "restart" ? "Erneut starten" : "Modell starten", "primary", () => void runAction(row.device, "start"), "head-primary");
            start.disabled = pendingActions.has(row.id);
            actions.append(start, noteEl(row.id + ":action"));
          }
        }
        box.append(id, actions);
        return box;
      },
    },
  ];

  // ---------- Tab "Überblick" ----------
  const warningDeps = (row) => ({
    modelErrors,
    central: S.latestOverview?.central_version,
    fit: (report) => ctx.modelFitWarning(ctx.catalogProfile(row.model), report),
  });
  const overviewBlocks = [
    {
      key: "summary",
      sig: (row) => ctx.servers.pill(row).label + statusSentence(row),
      build: (row) => {
        const box = el("section", "block");
        box.append(el("p", "status-sentence", statusSentence(row)));
        return box;
      },
    },
    {
      key: "warnings",
      show: (row) => serverWarnings(row, warningDeps(row)).length > 0,
      sig: (row) => JSON.stringify(serverWarnings(row, warningDeps(row))),
      build(row) {
        const list = el("ul", "alerts");
        list.setAttribute("aria-label", "Hinweise");
        for (const w of serverWarnings(row, warningDeps(row))) {
          const item = el("li", "alert " + w.tone);
          item.append(el("span", "alert-text", w.text));
          if (w.tab) {
            const link = el("a", "alert-link", w.action + " →");
            link.href = ctx.servers.hrefFor(row.id, w.tab);
            item.append(link);
          }
          list.append(item);
        }
        return list;
      },
    },
    {
      key: "progress",
      show: (row) => row.report.total > 0,
      sig: (row) => JSON.stringify([row.report.downloaded, row.report.total, row.report.state]),
      build(row) {
        const r = row.report;
        const box = block("Modelldownload");
        const bar = document.createElement("progress");
        bar.max = r.total;
        bar.value = r.downloaded || 0;
        bar.setAttribute("aria-label", "Downloadfortschritt");
        box.append(bar, el("p", "progress-text", gbDecimal(r.downloaded, true) + " von " + gbDecimal(r.total, true)));
        return box;
      },
    },
    {
      key: "facts",
      sig: (row) => JSON.stringify(serverFacts(row)),
      build(row) {
        const box = block(row.report.os ? "Hardware und Versionen" : "Verbindung");
        const dl = el("dl", "facts");
        for (const [label, value] of serverFacts(row)) {
          const item = el("div", "fact");
          item.append(el("dt", "", label), el("dd", "", value));
          dl.append(item);
        }
        box.append(dl);
        return box;
      },
    },
  ];

  // ---------- Tab "Betrieb" ----------
  const launchBlock = {
    key: "launch",
    sig: (row) => JSON.stringify([row.device.plan, row.device.demand, running(row), row.node?.state, pendingActions.has(row.id), testing.has(row.id), ctx.catalogProfile(row.model)?.recommended_ctx_per_slot]),
    build(row) {
      const device = row.device;
      const id = row.id;
      const box = block("Modell starten und stoppen", "Aufträge übernimmt der Agent bei seiner nächsten Verbindung.");
      const mode = document.createElement("select");
      mode.setAttribute("aria-label", "Ausführung auf " + id);
      mode.dataset.fk = id;
      mode.append(new Option("GPU verwenden, falls unterstützt", "auto"), new Option("Nur CPU", "cpu"));
      mode.value = gpuChoices.get(id) || device.plan?.gpu || "auto";
      mode.addEventListener("change", () => gpuChoices.set(id, mode.value));
      box.append(field("Ausführung", mode));
      const busy = pendingActions.has(id);
      const bar = el("div", "action-bar");
      for (const [action, label, primary] of [
        ["start", running(row) ? "Mit diesen Einstellungen neu starten" : "Herunterladen und starten", !running(row)],
        ["download", "Nur herunterladen", false],
        ["stop", "Stoppen", false],
      ]) {
        const b = button(label, primary ? "primary" : "secondary", () => void runAction(device, action), "act-" + action);
        b.disabled = busy;
        bar.append(b);
      }
      box.append(bar, noteEl(id + ":action"));
      const test = el("div", "test-row");
      const testButton = button("Testantwort prüfen", "secondary", () => void runTest(row), "act-test");
      testButton.disabled = testing.has(id) || row.node?.state !== "ready";
      test.append(testButton, noteEl(id + ":test"));
      box.append(test);
      const more = disclosure("betrieb-erweitert", "Erweitert");
      const rec = ctx.catalogProfile(row.model)?.recommended_ctx_per_slot;
      const demand = demandControl("device:" + id, device.plan || device.demand, false);
      more.append(
        field("Kontext pro Slot", launchSelect("Kontext pro Slot auf " + id, ctxOptions, "ctx:" + id, plannedCtx(device.plan))),
        field("Parallele Anfragen (Slots)", launchSelect("Parallele Anfragen (Slots) auf " + id, slotOptions, "slots:" + id, device.plan?.slots)),
        el("p", "muted", launchHelp + (rec ? " Empfehlung für dieses Modell: " + ctxLabel(rec) + "." : "")),
        demand.el,
      );
      box.append(more);
      return box;
    },
  };

  // ---------- Tab "Modelle" ----------
  // The pill says the state in one word; a server-reported error is spelled out below it.
  function slotState(slot, live) {
    const report = slot.report || {};
    if (report.error) return { tone: "err", text: "Fehler", detail: modelErrors[report.error] || "Agent meldet einen Fehler." };
    if (!report.os) return { tone: "neutral", text: "Ausstehend", detail: "Der Agent hat dieses Modell noch nicht übernommen." };
    const text = states[report.state] || (live?.state === "ready" ? "Bereit" : "Verbunden");
    const tone = live?.state === "ready" ? "ok" : ["downloading", "verifying", "copying", "starting"].includes(report.state) ? "active" : "neutral";
    return { tone, text, detail: "" };
  }
  function modelItem(name, meta, state) {
    const item = el("div", "model-item");
    const headLine = el("div", "model-item-head");
    const title = el("div", "model-item-title");
    title.append(el("span", "mono", name), el("span", "cell-meta", meta));
    headLine.append(title);
    if (state) headLine.append(el("span", "pill " + (state.tone === "neutral" ? "" : state.tone), state.text));
    item.append(headLine);
    return { item, headLine };
  }
  function grantRow(grant) {
    const state = { tone: grant.state === "failed" ? "err" : "neutral", text: grant.state === "failed" ? "Fehlgeschlagen" : "Ausstehend" };
    const { item } = modelItem(grant.model, "Platz " + grant.slot, state);
    if (grant.state === "failed") item.append(el("p", "model-item-note error", grantErrors[grant.error] || grantErrors.slot_failed));
    const note = noteEl("grant:" + grant.node_id);
    const actions = el("div", "model-item-actions");
    for (const [label, action, danger] of [["Erneut versuchen", "retry", false], ["Verwerfen", "discard", true]]) {
      const b = button(label, "secondary" + (danger ? " danger" : ""), async () => {
        b.disabled = true;
        try {
          await adminRequest("/admin/slot-grants/" + encodeURIComponent(grant.node_id) + "/" + action, {});
          void load();
        } catch (e) {
          setNote("grant:" + grant.node_id, e.message, true);
          b.disabled = false;
        }
      }, "grant-" + action + ":" + grant.node_id);
      actions.append(b);
    }
    item.append(actions, note);
    return item;
  }
  function slotRow(slot, parent) {
    const report = slot.report || {};
    const live = (S.latestOverview?.nodes || []).find((n) => n.id === slot.id);
    const status = slotState(slot, live);
    const { item } = modelItem(slot.model, "Platz " + slot.slot, status);
    if (status.detail) item.append(el("p", "model-item-note" + (report.error ? " error" : ""), status.detail));
    const needsStart = report.os && !["downloading", "verifying", "copying", "starting", "running", "standby"].includes(report.state);
    const note = noteEl("slot:" + slot.id);
    const actions = el("div", "model-item-actions");
    const local = Boolean(ctx.catalogProfile(slot.model)?.local);
    if (needsStart && live?.state !== "ready" && (!local || report.local_sha256)) {
      const demand = demandControl("slot:" + slot.id, slot.plan || slot.demand, true);
      item.append(demand.el);
      let ack;
      if (local) {
        ack = document.createElement("input");
        ack.type = "checkbox";
        ack.checked = slotAcks.has(slot.id);
        ack.dataset.fk = "ack:" + slot.id;
        ack.addEventListener("change", () => slotAcks[ack.checked ? "add" : "delete"](slot.id));
        const label = el("label", "check-label");
        label.append(ack, " Prüfsumme " + report.local_sha256.slice(0, 12) + "… geprüft und Datei freigegeben");
        item.append(label);
      }
      const start = button("Starten", "secondary", async () => {
        if (local && !ack.checked) {
          setNote("slot:" + slot.id, "Bitte die Freigabe der Datei bestätigen.", true);
          return;
        }
        start.disabled = true;
        setNote("slot:" + slot.id, "");
        try {
          await adminRequest("/admin/nodes/" + encodeURIComponent(slot.id) + "/action", {
            action: "start",
            gpu: gpuChoices.get(parent.id) || parent.plan?.gpu || "auto",
            ...demand.body(),
            ...(local ? { approve_sha256: report.local_sha256 } : {}),
          });
          slotAcks.delete(slot.id);
          ctx.message("Modell " + slot.model + " wird gestartet.");
          void load();
        } catch (e) {
          setNote("slot:" + slot.id, e.message, true);
          start.disabled = false;
        }
      }, "slot-start:" + slot.id);
      actions.append(start);
    }
    actions.append(
      button("Modell entfernen", "secondary danger", async function () {
        if (!confirm("Modell " + slot.model + " von diesem Server entfernen? Anfragen an dieses Modell werden dann abgelehnt.")) return;
        this.disabled = true;
        try {
          await adminRequest("/admin/nodes/" + encodeURIComponent(slot.id) + "/revoke", {});
          slotAcks.delete(slot.id);
          ctx.message("Modell " + slot.model + " entfernt.");
          void load();
        } catch (e) {
          setNote("slot:" + slot.id, e.message, true);
          this.disabled = false;
        }
      }, "slot-remove:" + slot.id),
    );
    item.append(actions, note);
    return item;
  }
  const modelsBlock = {
    key: "models",
    sig: (row) => {
      const grants = (S.latestOverview?.slot_grants || []).filter((g) => g.device_id === row.id);
      return JSON.stringify([
        row.model, ctx.servers.pill(row).label, row.device.can_add_model, row.report.os, grants,
        row.slots.map((s) => [s.id, s.model, s.slot, s.report, s.plan, s.demand, (S.latestOverview?.nodes || []).find((n) => n.id === s.id)?.state]),
      ]);
    },
    build(row) {
      const device = row.device;
      const box = block("Modelle auf diesem Server", "Das Hauptmodell und weitere Modelle, die sich diesen Rechner teilen.");
      const list = el("div", "model-list");
      list.append(modelItem(row.model, "Hauptmodell", { tone: ctx.servers.pill(row).tone, text: ctx.servers.pill(row).label }).item);
      const grants = (S.latestOverview?.slot_grants || []).filter((g) => g.device_id === row.id && !row.slots.some((s) => s.id === g.node_id));
      for (const g of grants) list.append(grantRow(g));
      for (const slot of row.slots) list.append(slotRow(slot, device));
      box.append(list);
      if (!row.slots.length && !grants.length) box.append(el("p", "muted", "Keine weiteren Modelle."));
      if (device.can_add_model) box.append(button("Modell hinzufügen", "secondary add-model-button", () => openModelDialog(row.id), "open-model-dialog"));
      else box.append(el("p", "muted", "Dieser Server unterstützt weitere Modelle erst nach einem Update."));
      return box;
    },
  };
  // Adds the embedding companion (RAG) next to the chat node of this computer; approval and start reuse the setup step.
  function embeddingControl(row) {
    const wrap = block("Dokumentensuche (RAG)", "Ein zusätzliches Embedding-Modell auf diesem Rechner macht Ihre Dokumente durchsuchbar.");
    const path = document.createElement("input");
    path.setAttribute("aria-label", "Pfad der Embedding-GGUF-Datei");
    path.placeholder = "Pfad der Embedding-GGUF-Datei";
    path.dataset.fk = "embedding-path";
    const add = button("Embedding-Modell hinzufügen", "secondary", async () => {
      add.disabled = true;
      setNote(row.id + ":embedding", "");
      try {
        const result = await ctx.setup.localAgentRequest("/admin/local-agent/embedding", {
          id: row.id + "-embedding",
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
        setNote(row.id + ":embedding", e.message, true);
      } finally {
        add.disabled = false;
      }
    });
    const line = el("div", "inline-form");
    line.append(path, add);
    wrap.append(line, noteEl(row.id + ":embedding"));
    return wrap;
  }
  // Removes the embedding companion: the agent drops it and restarts the chat engine, then its node access is revoked.
  function embeddingRemoveControl(row) {
    const wrap = block("Dokumentensuche (RAG)", "Dieser Server liefert die Embeddings für die Dokumentensuche.");
    const remove = button("Embedding-Modell entfernen", "secondary danger", async () => {
      if (!confirm("Embedding-Modell " + row.id + " entfernen? Die Dokumentensuche (RAG) funktioniert dann nicht mehr.")) return;
      remove.disabled = true;
      setNote(row.id + ":embedding", "");
      try {
        const result = await ctx.setup.localAgentRequest("/admin/local-agent/embedding/disconnect", {});
        if (!result.ok) throw Error(embeddingErrors[result.code] || "Embedding-Modell konnte nicht entfernt werden.");
        ctx.message("Embedding-Modell entfernt.");
        void load();
      } catch (e) {
        setNote(row.id + ":embedding", e.message, true);
        remove.disabled = false;
      }
    });
    wrap.append(remove, noteEl(row.id + ":embedding"));
    return wrap;
  }
  const embeddingDef = {
    key: "embedding",
    show: (row) => embeddingOffer(row) !== "",
    sig: (row) => embeddingOffer(row),
    build: (row) => (embeddingOffer(row) === "add" ? embeddingControl(row) : embeddingRemoveControl(row)),
  };
  // "add": a ready chat server on this computer without an embedding companion; "remove": this is the companion.
  function embeddingOffer(row) {
    if (!row.device || row.revoked || !row.outbound || !ctx.setup.isThisHost(row.id)) return "";
    if (row.model === "local-embedding-gguf") return "remove";
    const others = (S.latestOverview?.devices || []).some((d) => d.model === "local-embedding-gguf" && !d.revoked);
    return row.node?.state === "ready" && !others ? "add" : "";
  }

  // ---------- The add-model dialog (a native <dialog>: focus trap, Esc; built once per opening, never by the refresh) ----------
  function openModelDialog(id) {
    const row = ctx.servers.row(id);
    if (!row?.device) return;
    byId("model-dialog-title").textContent = "Modell zu " + id + " hinzufügen";
    byId("model-dialog-body").replaceChildren(addModelForm(row));
    if (!dialog.open) dialog.showModal();
  }
  function addModelForm(row) {
    const parent = row.device;
    const saved = addForms.get(parent.id) || { model: "", path: "" };
    const form = el("div", "add-model-form");
    const ledger = parent.report?.ledger;
    for (const r of ledgerRows(ledger)) {
      const bar = el("div", "ledger-row");
      const meter = document.createElement("progress");
      meter.max = 100;
      meter.value = r.pct;
      meter.setAttribute("aria-label", r.label + " belegt");
      bar.append(el("small", "", r.label + ": " + r.text), meter);
      form.append(bar);
    }
    const select = document.createElement("select");
    select.setAttribute("aria-label", "Modell für " + parent.id);
    const path = document.createElement("input");
    path.setAttribute("aria-label", "Pfad einer vorhandenen GGUF-Datei auf diesem Server");
    path.placeholder = "Pfad der GGUF-Datei auf diesem Server";
    path.value = saved.path;
    const hint = el("small", "field-hint");
    const note = el("small", "inline-note");
    note.setAttribute("role", "status");
    const demand = demandControl("add:" + parent.id, null, true);
    const removeSlot = el("span");
    let optionKey = "";
    const remember = () => addForms.set(parent.id, { model: select.value, path: path.value });
    const sync = () => {
      const p = ctx.catalogProfile(select.value);
      path.hidden = !p?.local;
      hint.textContent = modelSizeHint(p, ledger);
      removeSlot.replaceChildren(...(p?.source === "huggingface" ? [ctx.hubRemoveButton(p, () => void load(), (text) => ((note.textContent = text), note.classList.add("error")))] : []));
      remember();
    };
    // A server that switched off the open library is not offered its models. Re-filled when the catalog changes (an approved library model).
    function fillOptions() {
      const noHub = Boolean(ctx.servers.row(parent.id)?.report?.no_hub_models);
      const catalog = (S.latestOverview?.catalog || []).filter((p) => !p.embedding && !(noHub && p.source === "huggingface"));
      const key = catalog.map((p) => p.alias).join("|");
      if (key === optionKey) return;
      optionKey = key;
      const wanted = addForms.get(parent.id)?.model || select.value;
      select.replaceChildren(...catalog.map((p) => new Option(ctx.describeProfile(p), p.alias)));
      if (wanted) select.value = wanted;
      sync();
    }
    select.addEventListener("change", sync);
    path.addEventListener("input", sync);
    const add = button("Modell hinzufügen", "primary", async () => {
      const p = ctx.catalogProfile(select.value);
      if (!p) return;
      note.classList.add("error");
      if (p.local && !path.value.trim()) {
        note.textContent = "Bitte den Pfad der GGUF-Datei auf diesem Server eintragen.";
        return;
      }
      add.disabled = true;
      note.textContent = "";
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
        dialog.close();
        ctx.message("Modell " + p.name + " wird hinzugefügt. Der Agent richtet es ein.");
        void load();
      } catch (e) {
        note.textContent = e.message;
        add.disabled = false;
      }
    });
    // An approved library model is preselected after the reload; the open dialog is not rebuilt by the refresh.
    const hub = ctx.hubForm((alias) => {
      addForms.set(parent.id, { model: alias, path: path.value });
      void load();
    });
    dialogCtl = { refresh: fillOptions };
    fillOptions();
    if (saved.model) select.value = saved.model;
    sync();
    const actions = el("div", "actions");
    actions.append(add, button("Abbrechen", "secondary", () => dialog.close()));
    form.append(field("Modell", select), removeSlot, path, hint, demand.el, hub, note, actions);
    return form;
  }
  byId("model-dialog-close").addEventListener("click", () => dialog.close());
  dialog.addEventListener("close", () => {
    dialogCtl = null;
    byId("model-dialog-body").replaceChildren();
    document.querySelector('[data-fk="open-model-dialog"]')?.focus();
  });

  // ---------- Tab "Einstellungen" ----------
  const capacityBlock = {
    key: "capacity",
    sig: (row) => String(row.device.capacity),
    build(row) {
      const device = row.device;
      const box = block("Kapazität", "Wie viele Anfragen dieser Server gleichzeitig bearbeiten darf.");
      const input = document.createElement("input");
      input.type = "number";
      input.min = "1";
      input.max = "128";
      input.step = "1";
      input.value = String(device.capacity || 1);
      input.dataset.fk = "capacity";
      input.setAttribute("aria-label", "Kapazität von " + device.id);
      input.className = "narrow";
      const save = button("Kapazität speichern", "secondary", async () => {
        const value = Number(input.value);
        if (!Number.isInteger(value) || value < 1 || value > 128) {
          setNote(device.id + ":capacity", "Kapazität: ganze Zahl von 1 bis 128.", true);
          return;
        }
        save.disabled = true;
        setNote(device.id + ":capacity", "");
        try {
          await adminRequest("/admin/nodes/" + encodeURIComponent(device.id) + "/capacity", { capacity: value });
          ctx.message("Kapazität gespeichert.");
          void load();
        } catch (e) {
          setNote(device.id + ":capacity", e.message, true);
        } finally {
          save.disabled = false;
        }
      });
      const line = el("div", "inline-form");
      line.append(field("Gleichzeitige Anfragen (Slots)", input), save);
      box.append(line, el("small", "field-hint", "Mehr Slots werden nach dem nächsten Start des Modells genutzt."), noteEl(device.id + ":capacity"));
      return box;
    },
  };
  const replicateBlock = {
    key: "replicate",
    sig: (row) => JSON.stringify([row.model, row.device.revision, row.device.plan?.model?.commit]),
    build(row) {
      const device = row.device;
      const pinned = device.plan?.model?.commit;
      const box = block("Modell", "Dasselbe Modell läuft auf mehreren Servern, wenn eine Anwendung mehr Anfragen schickt, als einer bearbeitet.");
      const dl = el("dl", "facts");
      for (const [label, value] of [["Modell", row.model], ["Modellversion", pinned?.startsWith("local-") ? pinned : device.revision]]) {
        const item = el("div", "fact");
        item.append(el("dt", "", label), el("dd", "", value));
        dl.append(item);
      }
      const replicate = button("Weiteren Server für dieses Modell hinzufügen", "secondary", () => {
        S.setupNode = "";
        byId("add-server").open = true;
        ctx.router?.go("/server/neu");
        byId("server-name").value = nextServerName(device.id, (S.latestOverview?.devices || []).map((d) => d.id));
        byId("server-model").value = device.model;
        byId("server-revision").value = device.revision;
        byId("server-capacity").value = "1";
        ctx.setup.showStep(0);
        byId("server-name").focus();
      });
      box.append(dl, replicate);
      return box;
    },
  };
  const dangerBlock = {
    key: "danger",
    sig: (row) => row.id,
    build(row) {
      const box = el("section", "block danger-zone");
      box.append(el("h2", "", "Serverzugang sperren"));
      box.append(el("p", "", "Neue Anfragen an diesen Server werden verhindert. Der Server verschwindet aus der Liste der aktiven Server und erscheint unter „Gesperrte Server“."));
      const revoke = button("Serverzugang sperren", "secondary danger", async () => {
        if (!confirm("Zugang von " + row.id + " sperren? Neue Anfragen an diesen Server werden verhindert.")) return;
        revoke.disabled = true;
        setNote(row.id + ":revoke", "");
        try {
          await adminRequest("/admin/nodes/" + encodeURIComponent(row.id) + "/revoke", {});
          ctx.message("Zugang von " + row.id + " gesperrt.");
          ctx.router?.go("/server");
          void load();
        } catch (e) {
          setNote(row.id + ":revoke", e.message, true);
          revoke.disabled = false;
        }
      });
      box.append(revoke, noteEl(row.id + ":revoke"));
      return box;
    },
  };

  // ---------- Which blocks a tab shows ----------
  // Text instead of controls when a tab does not apply (static node, revoked, direct connection).
  function unavailable(row, tab) {
    if (tab === "ueberblick") return "";
    if (!row.device) return "Dieser Server ist in der Konfiguration der Zentrale eingetragen. Hier gibt es keine Aktionen.";
    if (row.revoked) return "Der Zugang dieses Servers ist gesperrt. Es gibt keine Aktionen mehr.";
    if (!row.outbound && (tab === "betrieb" || tab === "modelle"))
      return "Dieser Server verwendet noch den direkten Verbindungsmodus. Für die Modellverwaltung melden Sie einen neuen Agenten im ausgehenden Modus an.";
    return "";
  }
  const notApplicable = {
    key: "na",
    show: (row) => unavailable(row, current.tab) !== "",
    sig: (row) => unavailable(row, current.tab),
    build: (row) => {
      const box = el("section", "block");
      box.append(el("p", "muted", unavailable(row, current.tab)));
      return box;
    },
  };
  const applies = (row) => unavailable(row, current.tab) === "";
  const withShow = (def) => ({ ...def, show: (row) => applies(row) && (def.show ? def.show(row) : true) });
  const TAB_BLOCKS = {
    ueberblick: overviewBlocks,
    betrieb: [notApplicable, withShow(launchBlock)],
    modelle: [
      notApplicable,
      withShow({ ...modelsBlock, show: (row) => row.model !== "local-embedding-gguf" && Boolean(row.report.os) }),
      withShow({
        key: "models-wait",
        show: (row) => row.model !== "local-embedding-gguf" && !row.report.os,
        sig: () => "wait",
        build: () => block("Modelle auf diesem Server", "Weitere Modelle lassen sich hinzufügen, sobald der Agent dieses Servers verbunden ist."),
      }),
      withShow(embeddingDef),
    ],
    einstellungen: [notApplicable, withShow(capacityBlock), withShow(replicateBlock), withShow(dangerBlock)],
  };

  // ---------- Rendering ----------
  function showMessage(mode, node) {
    if (host.dataset.mode === mode && mode !== "missing") return;
    headRegion.clear();
    panelRegion.clear();
    host.dataset.mode = mode;
    host.replaceChildren(node);
    renderedKey = "";
  }
  function render() {
    if (!current.id) return;
    tabsEl.hidden = true;
    if (!ctx.servers.loaded() || !S.latestOverview) {
      showMessage("loading", el("p", "muted", "Server wird geladen …"));
      return;
    }
    const row = ctx.servers.row(current.id);
    if (!row) {
      const empty = el("div", "empty");
      empty.append(el("h2", "", "Server nicht gefunden"));
      empty.append(el("p", "", "Einen Server mit dem Namen „" + current.id + "“ gibt es nicht. Er wurde nie angemeldet, oder der Name stimmt nicht."));
      const back = el("a", "button secondary", "Zu Server & Modelle");
      back.href = "#/server";
      empty.append(back);
      showMessage("missing", empty);
      return;
    }
    tabsEl.hidden = false;
    const key = current.id + "/" + current.tab;
    if (host.dataset.mode !== "ok" || key !== renderedKey) {
      headRegion.clear();
      panelRegion.clear();
      host.dataset.mode = "ok";
      renderedKey = key;
    }
    host.setAttribute("aria-labelledby", "tab-" + current.tab);
    headRegion.sync(headDef, row);
    panelRegion.sync(TAB_BLOCKS[current.tab] || [], row);
  }

  // Arrow keys move between the tabs (the tabs are links; the route drives the content).
  tabsEl.addEventListener("keydown", (event) => {
    const tabs = [...tabsEl.querySelectorAll("[role=tab]")];
    const index = tabs.indexOf(document.activeElement);
    if (index < 0) return;
    const next = { ArrowRight: (index + 1) % tabs.length, ArrowLeft: (index + tabs.length - 1) % tabs.length, Home: 0, End: tabs.length - 1 }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    ctx.router.go("/server/" + encodeURIComponent(current.id) + "/" + tabs[next].dataset.tab);
    tabs[next].focus();
  });

  ctx.on("route", (route) => {
    if (dialog.open) dialog.close();
    if (route.view !== "server-detail") {
      current = { id: "", tab: "" };
      return;
    }
    current = { id: route.id, tab: route.tab };
    if (route.section === "erweitert") openDetails.set(route.id + ":betrieb-erweitert", true);
    render();
    if (route.section === "erweitert") {
      // Already built (same tab, new section): open it now and bring it into view.
      const more = [...host.querySelectorAll("details.advanced")].find((d) => d.querySelector("summary")?.textContent === "Erweitert");
      if (more) {
        more.open = true;
        more.scrollIntoView({ block: "center" });
      }
    }
  });
  ctx.on("servers", () => {
    render();
    dialogCtl?.refresh();
  });
  ctx.on("clear", () => {
    for (const map of [gpuChoices, demandChoices, addForms, notes, openDetails]) map.clear();
    for (const set of [slotAcks, pendingActions, testing]) set.clear();
    if (dialog.open) dialog.close();
    headRegion.clear();
    panelRegion.clear();
    host.dataset.mode = "";
    renderedKey = "";
  });
  ctx.serverDetail = { launchBody };
});
