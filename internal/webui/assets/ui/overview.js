"use strict";
// Owns the content of #view-uebersicht: status strip numbers, "Braucht Aufmerksamkeit", first steps and quick access.
// Everything is derived from data other modules already load; nothing is fetched here. The computed attention list
// is exposed as ctx.attention (and emitted as "attention") for the sidebar counters.
// OVERVIEW-BEGIN (pure; also exercised by scripts/dashboard_overview_test.cjs)
const SEVERITY_ORDER = { error: 0, warn: 1, info: 2 };
// input: { status, admin, update, network, ollama, scaling, errorTexts, skew, now }
function attentionItems(input) {
  const { status, admin, update, network, ollama, scaling, errorTexts = {}, skew = () => "", now = Date.now() } = input;
  const items = [];
  const add = (sev, scope, text, href, action) => items.push({ sev, scope, text, href, action });
  const nodes = status?.nodes || [];
  const link = (id, tab) => "/server/" + encodeURIComponent(id) + "/" + tab;
  for (const device of admin?.devices || []) {
    if (device.revoked) continue;
    const id = device.id;
    const report = device.report || {};
    const live = nodes.find((n) => n.id === id);
    if (report.state === "error" || report.error) {
      add("error", "server", id + ": " + (errorTexts[report.error] || "Die letzte Aktion ist fehlgeschlagen."), link(id, errorTab(report.error)),
        needsSettings(report.error) ? "Einstellungen anpassen" : "Server prüfen");
    } else if (report.total_layers > 0 && !(report.gpu_layers > 0)) {
      add("warn", "server", id + " läuft auf der CPU: 0 von " + report.total_layers + " Schichten auf der GPU.", link(id, "betrieb"), "Betrieb prüfen");
    }
    // A server that has not reported yet has no version to compare; it only waits for its agent (below).
    const version = report.os || report.agent_version ? skew(report.agent_version, admin?.central_version) : "";
    if (version) add("warn", "server", id + ": " + version + ".", link(id, "ueberblick"), "Version ansehen");
    if (!report.state && live?.state !== "ready") add("warn", "server", id + " wartet auf den Agenten.", link(id, "ueberblick"), "Einrichtung fortsetzen");
  }
  for (const row of scaling || []) {
    if (!row.hint) continue;
    if (row.ready === 0) add("error", "server", row.hint, "/server", "Server ansehen");
    else add("warn", "server", row.hint, "/server/neu", "Server hinzufügen");
  }
  if (ollama?.enabled && !ollama.running) add("warn", "network", "Der Ollama-Zugang ist eingeschaltet, läuft aber nicht.", "/netzwerk", "Zugang prüfen");
  const caEnd = network?.ca_expires_at ? new Date(network.ca_expires_at) : null;
  if (caEnd && caEnd - now < 365 * 864e5) {
    const date = caEnd.toLocaleDateString("de-DE");
    add(caEnd - now < 90 * 864e5 ? "warn" : "info", "network",
      caEnd < now ? "Das CA-Zertifikat ist am " + date + " abgelaufen." : "Das CA-Zertifikat läuft am " + date + " ab.",
      "/netzwerk", "Zertifikat prüfen");
  }
  if (update?.available && update.latest)
    add("info", "system", "Version " + update.latest.version + " ist verfügbar (installiert: " + update.current + ").", "/system", "Update ansehen");
  return items.map((item, i) => ({ item, i })).sort((a, b) => SEVERITY_ORDER[a.item.sev] - SEVERITY_ORDER[b.item.sev] || a.i - b.i).map((x) => x.item);
}
// Sidebar badge of "Server & Modelle": one number per server-related item, red only if one of them is an error.
function serverBadge(items) {
  const own = items.filter((i) => i.scope === "server");
  return { count: own.length, tone: own.some((i) => i.sev === "error") ? "err" : own.length ? "warn" : "" };
}
// Checklist of a fresh installation, ticked from real state.
function firstSteps(status, admin, keys) {
  const devices = (admin?.devices || []).filter((d) => !d.revoked);
  const nodes = status?.nodes || [];
  const hasServer = devices.length > 0 || nodes.length > 0;
  const hasModel = nodes.some((n) => n.state === "ready");
  const hasApp = (keys || []).some((k) => !k.admin && !k.revoked);
  return [
    { done: hasServer, text: "Server hinzufügen", detail: "Ein Rechner, auf dem Modelle laufen.", href: "/server/neu", action: "Server hinzufügen" },
    {
      done: hasModel,
      text: "Modell starten",
      detail: "Das Modell wird geladen und beantwortet Anfragen.",
      href: devices.length ? "/server/" + encodeURIComponent(devices[0].id) + "/modelle" : "",
      action: "Modell starten",
    },
    { done: hasApp, text: "Anwendung verbinden", detail: "Mit eigenem Schlüssel, zum Beispiel Claude Code.", href: "/zugang/anwendungen", action: "Anwendung verbinden" },
  ];
}
// OVERVIEW-END
KB.register("overview", (ctx) => {
  const { byId, state: S } = ctx;
  const data = { status: null, admin: null, update: undefined, network: null, ollama: null, scaling: [], keys: null };
  let adminDenied = false;
  let settling = false;
  let settleTimer = 0;
  let lastSignature = "";
  let lastStepsSignature = "";

  const el = (tag, className, text) => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text) node.textContent = text;
    return node;
  };
  const hashFor = (path) => "#" + path;

  function renderStrip() {
    const rows = scalingUpdate({}, data.status?.nodes || []).rows;
    const active = rows.reduce((sum, m) => sum + m.active, 0);
    const queued = rows.reduce((sum, m) => sum + m.queued, 0);
    byId("load-now").textContent = data.status ? active + " aktiv" : "—";
    byId("load-note").textContent = data.status ? queued + " wartend" : "Aktiv · wartend";
  }

  function renderAttention(items) {
    const list = byId("attention-list");
    const clear = byId("attention-clear");
    const nodes = data.status?.nodes || [];
    const ready = nodes.filter((n) => n.state === "ready").length;
    const pending = !data.status || (!data.admin && !adminDenied) || settling;
    const noServers = !nodes.length && !(data.admin?.devices || []).length;
    byId("attention").hidden = !pending && !items.length && noServers;
    const signature = JSON.stringify([pending, items, ready, nodes.length]);
    if (signature === lastSignature) return; // keep focus and hover state across the 10 s refresh
    lastSignature = signature;
    list.replaceChildren();
    clear.className = "all-clear";
    if (pending) {
      clear.hidden = false;
      clear.classList.add("loading");
      clear.textContent = "Wird geprüft …";
      return;
    }
    clear.hidden = items.length > 0;
    if (!items.length)
      clear.textContent =
        ready === nodes.length
          ? nodes.length === 1
            ? "Alles in Ordnung. Der Server ist bereit."
            : "Alles in Ordnung. Alle " + nodes.length + " Server bereit."
          : "Alles in Ordnung. " + ready + " von " + nodes.length + " Servern bereit.";
    for (const item of items) {
      const li = el("li", "attention-item " + item.sev);
      const label = { error: "Fehler: ", warn: "Hinweis: ", info: "Information: " }[item.sev];
      const text = el("span", "attention-text");
      text.append(el("span", "sr-only", label), document.createTextNode(item.text));
      const go = el("a", "attention-link", item.action);
      go.href = hashFor(item.href);
      li.append(el("span", "sev-dot"), text, go);
      list.append(li);
    }
  }

  function renderSteps() {
    const admin = Boolean(data.admin);
    const steps = firstSteps(data.status, data.admin, data.keys);
    const fresh = admin && !(steps[0].done && steps[1].done);
    byId("first-steps").hidden = !fresh;
    byId("quick-access").hidden = fresh;
    const signature = JSON.stringify([fresh, steps]);
    if (signature === lastStepsSignature) return;
    lastStepsSignature = signature;
    const list = byId("first-steps-list");
    list.replaceChildren();
    const next = steps.findIndex((s) => !s.done);
    steps.forEach((step, index) => {
      const li = el("li", "todo-item" + (step.done ? " done" : ""));
      const mark = el("span", "todo-mark");
      mark.setAttribute("aria-hidden", "true");
      mark.textContent = step.done ? "✓" : String(index + 1);
      const body = el("div", "todo-body");
      body.append(el("strong", "", step.text), el("span", "todo-detail", step.detail));
      li.append(mark, body);
      if (step.done) {
        li.append(el("span", "sr-only", "Erledigt"));
      } else if (step.href) {
        const go = el("a", index === next ? "button primary" : "button secondary", step.action);
        go.href = hashFor(step.href);
        li.append(go);
      } else {
        li.append(el("span", "todo-wait", "Zuerst Server hinzufügen"));
      }
      list.append(li);
    });
  }

  function render() {
    renderStrip();
    const items = attentionItems({
      status: data.status,
      admin: data.admin,
      update: data.update,
      network: data.network,
      ollama: data.ollama,
      scaling: data.scaling,
      errorTexts: ctx.labels.modelErrors,
      skew: versionSkew,
    });
    const badge = serverBadge(items);
    ctx.attention = {
      items,
      serverCount: badge.count,
      serverTone: badge.tone,
      updateAvailable: Boolean(data.update?.available),
    };
    renderAttention(items);
    renderSteps();
    ctx.emit("attention", ctx.attention);
  }

  function settled() {
    if (!settling) return;
    if (data.update !== undefined && data.network && data.ollama) {
      settling = false;
      clearTimeout(settleTimer);
    }
  }
  ctx.on("status", (status) => {
    data.status = status;
    render();
  });
  ctx.on("admin", (admin) => {
    adminDenied = false;
    if (!data.admin) {
      // First answer of this login: give the slower sources (update, network, Ollama) a moment so the list does not jump.
      settling = true;
      clearTimeout(settleTimer);
      settleTimer = setTimeout(() => {
        settling = false;
        render();
      }, 1500);
    }
    data.admin = admin;
    render();
  });
  ctx.on("admin-denied", () => {
    adminDenied = true;
    data.admin = null;
    render();
  });
  ctx.on("update-status", (update) => {
    data.update = update;
    settled();
    render();
  });
  ctx.on("network-changed", (network) => {
    data.network = network;
    settled();
    render();
  });
  ctx.on("ollama-changed", (ollama) => {
    data.ollama = ollama;
    settled();
    render();
  });
  ctx.on("scaling", (rows) => {
    data.scaling = rows;
    render();
  });
  ctx.on("keys-changed", (keys) => {
    data.keys = keys;
    render();
  });
  ctx.on("clear", () => {
    Object.assign(data, { status: null, admin: null, update: undefined, network: null, ollama: null, scaling: [], keys: null });
    adminDenied = false;
    settling = false;
    clearTimeout(settleTimer);
    lastSignature = "";
    lastStepsSignature = "";
    byId("attention-list").replaceChildren();
    byId("first-steps-list").replaceChildren();
    ctx.attention = { items: [], serverCount: 0, serverTone: "", updateAvailable: false };
    ctx.emit("attention", ctx.attention);
  });
  ctx.attention = { items: [], serverCount: 0, serverTone: "", updateAvailable: false };
});
