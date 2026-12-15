"use strict";
// Server & Modelle, part 1: the pure server model (merge of status nodes and admin devices, status pill, warnings,
// hardware rows), the server table at #/server and the "Modelle im Betrieb" block of the overview.
// The detail page lives in ui/server-detail.js and reads everything through ctx.servers.
// SERVERS-BEGIN (pure; also exercised by scripts/dashboard_servers_test.cjs; needs groupDevices and versionSkew from scaling.js)
const SERVER_BACKENDS = {
  cpu: "CPU",
  cuda: "NVIDIA CUDA",
  rocm: "AMD ROCm",
  metal: "Apple Metal",
  vulkan: "Vulkan",
};
const SERVER_DASH = "–";
const serverDecimal = (n, digits) => n.toFixed(digits).replace(".", ",");
// Decimal gigabytes for VRAM and disk, binary for RAM (that is how the sizes are sold).
const gbDecimal = (b, precise = false) => (b > 0 ? serverDecimal(b / 1e9, b >= 1e10 && !precise ? 0 : 1) + " GB" : SERVER_DASH);
const gbBinary = (b) => (b > 0 ? serverDecimal(b / 1073741824, b >= 10 * 1073741824 ? 0 : 1) + " GB" : SERVER_DASH);
const serverCtxLabel = (n) => (n >= 1024 ? Math.round(n / 1024) + "k" : n > 0 ? String(n) : SERVER_DASH);
// One row per machine: its status node and admin device merged by id. Model slots (device_id) belong to their machine;
// nodes without an admin device (static configuration) stay as status-only rows. Order is by name and never changes.
function serverRows(status, admin) {
  const nodes = status?.nodes || [];
  const devices = admin?.devices || [];
  const rows = groupDevices(devices).map(({ device, slots }) => ({
    id: device.id,
    device,
    slots,
    node: nodes.find((n) => n.id === device.id) || null,
    report: device.report || {},
    model: device.model,
    outbound: device.connection === "outbound",
    revoked: Boolean(device.revoked),
  }));
  const known = new Set(devices.map((d) => d.id));
  for (const node of nodes)
    if (!known.has(node.id))
      rows.push({ id: node.id, device: null, slots: [], node, report: {}, model: node.model, outbound: false, revoked: false });
  return rows.sort((a, b) => a.id.localeCompare(b.id, "de", { numeric: true }));
}
const cpuFallback = (report) => report.total_layers > 0 && !(report.gpu_layers > 0);
// The one status word of a server (vocabulary in docs/dashboard-design.md); key is stable, label is shown.
function serverPill(row) {
  const r = row.report || {};
  const ready = row.node?.state === "ready";
  const pill = (tone, label, key) => ({ tone, label, key });
  if (row.revoked) return pill("neutral", "Gesperrt", "revoked");
  if (r.error || r.state === "error") return pill("err", "Fehler", "error");
  if (r.state === "downloading") {
    const pct = r.total > 0 ? Math.min(100, Math.floor((100 * (r.downloaded || 0)) / r.total)) : 0;
    return pill("active", "Lädt " + pct + " %", "loading");
  }
  if (r.state === "verifying" || r.state === "copying") return pill("active", "Prüft", "checking");
  if (r.state === "starting") return pill("active", "Startet", "starting");
  if (r.os) {
    if (r.state === "standby") return pill("neutral", "Bereitschaft", "standby");
    if (ready) return cpuFallback(r) ? pill("warn", "Läuft auf CPU", "cpu") : pill("ok", "Bereit", "ready");
    if (r.state === "running") return pill("active", "Startet", "starting");
    if (r.state === "downloaded") return pill("neutral", "Heruntergeladen", "downloaded");
    if (r.state === "idle") return pill("neutral", "Verbunden", "idle");
    return pill("neutral", "Gestoppt", "stopped");
  }
  if (ready) return pill("ok", "Bereit", "ready");
  if (row.outbound) return pill("warn", "Wartet auf Agent", "waiting");
  if (row.node?.state === "configured") return pill("neutral", "Konfiguriert", "configured");
  return pill("err", "Nicht erreichbar", "unreachable");
}
// "RTX 4090 · 24 GB" or "CPU · 16 Threads"; a dash while the agent has not reported.
function hardwareShort(report) {
  const r = report || {};
  if (!r.os) return SERVER_DASH;
  if (!r.gpu) return "CPU · " + (r.cpus || SERVER_DASH) + " Threads";
  const name = r.gpu.replace(/^(NVIDIA|AMD|Intel)\s+/i, "").replace(/^(GeForce|Radeon)\s+/i, "");
  return r.vram_bytes > 0 ? name + " · " + Math.round(r.vram_bytes / 1e9) + " GB" : name;
}
function tempoLabel(tps) {
  return tps > 0 ? (tps >= 10 ? String(Math.round(tps)) : serverDecimal(tps, 1)) + " Token/s" : SERVER_DASH;
}
// Suggested name of a replica: the next free number behind the name, else "-2".
function nextServerName(id, taken) {
  const used = new Set(taken);
  const m = /^(.*?)(\d+)$/.exec(id);
  const base = m ? m[1] : id + "-";
  const width = m ? m[2].length : 0;
  for (let n = m ? Number(m[2]) + 1 : 2; ; n++) {
    const name = base + String(n).padStart(width, "0");
    if (!used.has(name)) return name;
  }
}
// What to say about the server in one sentence at the top of the overview tab.
function statusSentence(row) {
  const r = row.report || {};
  const node = row.node;
  const pill = serverPill(row);
  switch (pill.key) {
    case "revoked":
      return "Der Zugang dieses Servers ist gesperrt. Neue Anfragen werden abgelehnt.";
    case "error":
      return "Die letzte Aktion auf diesem Server ist fehlgeschlagen.";
    case "loading":
      return "Das Modell " + row.model + " wird heruntergeladen (" + gbDecimal(r.downloaded, true) + " von " + gbDecimal(r.total, true) + ").";
    case "checking":
      return "Die Modelldatei wird geprüft. Danach startet das Modell.";
    case "starting":
      return "Das Modell " + row.model + " wird gestartet und beantwortet gleich Anfragen.";
    case "standby":
      return "Das Modell lädt bei der ersten Anfrage und wird nach Leerlauf wieder entladen.";
    case "ready":
    case "cpu": {
      const queued = node?.queued > 0 ? ", " + node.queued + " wartend" : "";
      return row.model + " nimmt Anfragen an (" + (node?.active || 0) + " von " + (node?.capacity || 0) + " Plätzen belegt" + queued + ").";
    }
    case "waiting":
      return "Der Agent hat sich noch nicht gemeldet. Setzen Sie die Einrichtung fort, um ihn zu verbinden.";
    case "downloaded":
      return "Das Modell ist heruntergeladen, läuft aber nicht. Starten Sie es unter „Betrieb“.";
    case "unreachable":
      return "Der Server antwortet nicht. Prüfen Sie Netzwerk und Prozess auf dem Rechner.";
    case "configured":
      return "Dieser Server ist in der Konfiguration der Zentrale eingetragen und wird nicht von hier verwaltet.";
    default:
      return "Das Modell läuft nicht. Starten Sie es unter „Betrieb“.";
  }
}
// Hints about this server, each a calm alert: { tone, text, tab? } (tab = where it is fixed). deps: modelErrors, fit(report), central.
function serverWarnings(row, deps) {
  const r = row.report || {};
  const out = [];
  if (!r.os) return out;
  if (r.error) out.push({ tone: "err", text: deps.modelErrors[r.error] || "Der Agent meldet einen Fehler.", tab: errorTab(r.error), action: needsSettings(r.error) ? "Einstellungen anpassen" : "Zum Betrieb" });
  else if (cpuFallback(r))
    out.push({
      tone: "warn",
      text:
        "Das Modell läuft auf der CPU (0 von " + r.total_layers + " Schichten auf der GPU)." +
        (r.gpu ? " Eine GPU wurde erkannt: prüfen Sie die Ausführung unter „Betrieb“." : " Es wurde keine GPU erkannt."),
      tab: r.gpu ? "betrieb" : "",
      action: "Ausführung prüfen",
    });
  const fit = deps.fit ? deps.fit(r) : "";
  if (fit) out.push({ tone: "warn", text: fit });
  if (r.constrained) out.push({ tone: "warn", text: "Der Speicher ist knapp: Das Startprofil wurde reduziert." });
  if (r.instances > 1) out.push({ tone: "info", text: "Das Modell läuft mit " + r.instances + " Instanzen, eine pro GPU." });
  if (r.vision_note)
    out.push({
      tone: "warn",
      text: "Bildunterstützung fehlt: Der Projektor konnte nicht geladen oder geprüft werden. Das Modell läuft nur mit Text. Wiederholen Sie die Aktion, um es erneut zu versuchen.",
    });
  const skew = versionSkew(r.agent_version, deps.central);
  if (skew) out.push({ tone: "warn", text: skew + "." });
  return out;
}
// Facts about the machine and the connection as label/value pairs (definition list on the overview tab).
function serverFacts(row) {
  const r = row.report || {};
  const node = row.node;
  const device = row.device;
  const api = { ready: "Bereit", unavailable: "Nicht verfügbar", configured: "Konfiguriert" };
  const rows = [["Verbindung", row.outbound ? "Ausgehend vom Agenten" : "Direkt"]];
  rows.push(["API", node ? api[node.state] || node.state : SERVER_DASH]);
  if (!r.os) {
    rows.push(["Kapazität", node ? node.capacity + " Anfragen" : SERVER_DASH]);
    rows.push(["Kontext pro Slot", node?.ctx_per_slot > 0 ? serverCtxLabel(node.ctx_per_slot) : SERVER_DASH]);
    return rows;
  }
  const pinned = device?.plan?.model?.commit;
  rows.push(
    ["Betriebssystem", r.os + " / " + (r.arch || SERVER_DASH)],
    ["CPU-Threads", r.cpus > 0 ? String(r.cpus) : SERVER_DASH],
    ["GPU", r.gpu || "Keine erkannt"],
    ["VRAM", r.gpu ? gbDecimal(r.vram_bytes) : SERVER_DASH],
    ["Arbeitsspeicher", gbBinary(r.ram_bytes)],
    ["Freier Speicherplatz", gbDecimal(r.free_bytes)],
    ["Backend", SERVER_BACKENDS[r.backend] || SERVER_DASH],
    ["GPU-Schichten", r.total_layers > 0 ? (r.gpu_layers || 0) + " von " + r.total_layers : SERVER_DASH],
    [
      "Slots × Kontext",
      r.slots > 0 && r.ctx_per_slot > 0
        ? r.slots + " × " + serverCtxLabel(r.ctx_per_slot)
        : node?.ctx_per_slot > 0
          ? serverCtxLabel(node.ctx_per_slot) + " pro Slot"
          : SERVER_DASH,
    ],
    ["Engine-Version", r.engine_version || SERVER_DASH],
    ["Agent-Version", r.agent_version || SERVER_DASH],
    ["Modellversion", pinned?.startsWith("local-") ? pinned : device?.revision || SERVER_DASH],
  );
  return rows;
}
// What the header offers as the one primary action: test | start | restart | settings | waiting | "" (nothing sensible).
function primaryAction(row) {
  const key = serverPill(row).key;
  if (!row.outbound || !row.device) return "";
  if (key === "ready" || key === "cpu") return "test";
  if (key === "stopped" || key === "idle" || key === "downloaded") return "start";
  if (key === "error") return needsSettings(row.report?.error) ? "settings" : "restart";
  if (key === "waiting") return "waiting";
  return "";
}
// SERVERS-END
KB.register("nodes", (ctx) => {
  const { byId, state: S } = ctx;
  let scalingStreaks = {};
  let lastStatus = null;

  // ---------- Overview block "Modelle im Betrieb" ----------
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

  // ---------- Shared data for the list and the detail page ----------
  const rows = () => serverRows(lastStatus, S.latestOverview);
  const loaded = () => Boolean(lastStatus);
  const hrefFor = (id, tab = "ueberblick") => "#/server/" + encodeURIComponent(id) + "/" + tab;
  const el = (tag, className, text) => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text) node.textContent = text;
    return node;
  };
  const pillEl = (pill) => el("span", "pill " + (pill.tone === "neutral" ? "" : pill.tone), pill.label);
  // Waiting server: resume the setup at the right step, or (on this computer, before the agent ever reported) start the agent.
  // Same conditions as before; the two cases exclude each other.
  function waitingControls(row, primary = false) {
    // Only while the setup is unfinished: no agent yet, or the model still loads. A failed or stopped server is restarted instead.
    const waiting = !row.revoked && row.outbound && row.node?.state !== "ready" && ["waiting", "loading", "checking", "starting"].includes(serverPill(row).key);
    if (!waiting) return [];
    if (!row.report.os && ctx.setup.isThisHost(row.id)) {
      const start = el("button", "secondary agent-start", "Agent auf diesem Rechner starten");
      start.type = "button";
      const note = el("small", "inline-note");
      note.setAttribute("role", "status");
      start.addEventListener("click", async () => {
        start.disabled = true;
        note.textContent = (await ctx.setup.startAgent((text) => (note.textContent = text), row.id)) || "";
        start.disabled = false;
      });
      return [start, note];
    }
    const resume = el("button", primary ? "primary" : "secondary", "Einrichtung fortsetzen");
    resume.type = "button";
    resume.addEventListener("click", () => {
      S.setupNode = row.id;
      byId("server-name").value = row.id;
      byId("setup-finish").hidden = true;
      byId("setup-test-result").textContent = "";
      byId("add-server").open = true;
      ctx.setup.showStep(row.node?.state === "ready" ? 4 : 3);
      ctx.setup.update(S.latestOverview);
      ctx.router?.go("/server/neu");
    });
    return [resume];
  }
  ctx.servers = { rows, row: (id) => rows().find((r) => r.id === id) || null, loaded, pill: serverPill, hrefFor, el, pillEl, waitingControls };

  // ---------- Server table at #/server ----------
  const listBox = byId("managed-devices");
  const revokedBox = byId("revoked-body");
  const newButton = byId("new-server");
  let listSignature = "";

  function listCells(row) {
    const pill = serverPill(row);
    const cells = [];
    const name = el("td", "c-name");
    name.dataset.label = "Server";
    const link = el("a", "row-link mono", row.id);
    link.href = hrefFor(row.id);
    name.append(link, el("span", "cell-meta", row.outbound ? "Ausgehend" : "Direkt"));
    cells.push(name);
    const model = el("td", "c-model");
    model.dataset.label = "Modell";
    model.append(el("span", "mono", row.model));
    if (row.slots.length) model.append(el("span", "cell-meta", "+ " + row.slots.length + (row.slots.length > 1 ? " weitere Modelle" : " weiteres Modell")));
    cells.push(model);
    const status = el("td", "c-status");
    status.dataset.label = "Status";
    status.append(pillEl(pill));
    if (!row.revoked) {
      const extra = waitingControls(row);
      if (extra.length) status.append(...extra);
    }
    cells.push(status);
    const load = el("td", "c-load");
    load.dataset.label = "Last";
    const node = row.node;
    if (node && node.state === "ready" && node.capacity > 0) {
      const pct = Math.min(100, Math.round((100 * (node.active || 0)) / node.capacity));
      const bar = el("span", "util-bar" + (pct >= 80 ? " high" : ""));
      bar.setAttribute("role", "meter");
      bar.setAttribute("aria-valuemin", "0");
      bar.setAttribute("aria-valuemax", "100");
      bar.setAttribute("aria-valuenow", String(pct));
      bar.setAttribute("aria-label", "Auslastung von " + row.id);
      const fill = el("span");
      fill.style.width = pct + "%";
      bar.append(fill);
      load.append(el("span", "load-num", (node.active || 0) + " / " + node.capacity), bar);
      if (node.queued > 0) load.append(el("span", "cell-meta queued", node.queued + " wartend"));
    } else load.append(SERVER_DASH);
    cells.push(load);
    const tempo = el("td", "c-tempo", tempoLabel(node?.tokens_per_second));
    tempo.dataset.label = "Tempo";
    cells.push(tempo);
    const hardware = el("td", "c-hw", hardwareShort(row.report));
    hardware.dataset.label = "Hardware";
    cells.push(hardware);
    return cells;
  }
  function buildTable(list, caption) {
    const table = el("table", "server-table");
    table.append(el("caption", "sr-only", caption));
    const head = el("tr");
    for (const title of ["Server", "Modell", "Status", "Last", "Tempo", "Hardware"]) {
      const th = el("th", "", title);
      th.scope = "col";
      head.append(th);
    }
    const thead = el("thead");
    thead.append(head);
    table.append(thead);
    const body = el("tbody");
    for (const row of list) {
      const tr = el("tr", "server-row");
      tr.dataset.id = row.id;
      tr.append(...listCells(row));
      body.append(tr);
    }
    table.append(body);
    const wrap = el("div", "table-scroll");
    wrap.append(table);
    return wrap;
  }
  const listModel = (row) => [
    row.id, row.model, row.outbound, row.slots.length, serverPill(row), row.node?.state, row.node?.active, row.node?.capacity,
    row.node?.queued, row.node?.tokens_per_second, hardwareShort(row.report), Boolean(row.report.os), row.revoked,
  ];
  function renderList() {
    if (!lastStatus) return;
    const all = rows();
    const active = all.filter((r) => !r.revoked);
    const revoked = all.filter((r) => r.revoked);
    const signature = JSON.stringify([all.map(listModel), S.adminAllowed]);
    if (signature === listSignature) return; // nothing changed: keep nodes, notes, focus and scroll as they are
    listSignature = signature;
    newButton.hidden = !all.length;
    listBox.className = "";
    if (!active.length) {
      listBox.className = "empty";
      const text = el("p", "", all.length ? "Alle Server sind gesperrt. Fügen Sie einen neuen Server hinzu." : "Noch kein Server angemeldet. Ein Server ist ein Rechner, auf dem Ihre Modelle laufen.");
      const add = el("button", "primary", all.length ? "Server hinzufügen" : "Ersten Server hinzufügen");
      add.type = "button";
      add.addEventListener("click", () => newButton.click());
      listBox.replaceChildren(text, add);
    } else listBox.replaceChildren(buildTable(active, "Modellserver"));
    byId("revoked-servers").hidden = !revoked.length;
    byId("revoked-summary").textContent = "Gesperrte Server (" + revoked.length + ")";
    revokedBox.replaceChildren(...(revoked.length ? [buildTable(revoked, "Gesperrte Server")] : []));
  }
  // The whole row is the target; the real link in the first cell keeps it reachable by keyboard and screen reader.
  function rowClick(event) {
    const tr = event.target.closest("tr.server-row");
    if (!tr || event.target.closest("a, button, input, select, summary, small")) return;
    ctx.router?.go("/server/" + encodeURIComponent(tr.dataset.id) + "/ueberblick");
  }
  listBox.addEventListener("click", rowClick);
  revokedBox.addEventListener("click", rowClick);

  ctx.on("status", (data) => {
    lastStatus = data;
    renderScaling(data.nodes);
  });
  ctx.on("admin", () => {
    renderList();
    ctx.emit("servers");
  });
  ctx.on("clear", () => {
    lastStatus = null;
    listSignature = "";
    listBox.className = "empty";
    listBox.textContent = "Server werden geladen …";
    revokedBox.replaceChildren();
    byId("revoked-servers").hidden = true;
    newButton.hidden = false;
  });
});
