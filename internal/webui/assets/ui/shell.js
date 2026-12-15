"use strict";
// App shell behaviour: the heartbeat in the top bar, the "gateway unreachable" band, the mobile navigation sheet and
// the sidebar counters. It only reads events (loaded, load-failed, health, attention, route, clear) and ctx.editing.
// SHELL-BEGIN (pure; also exercised by scripts/dashboard_overview_test.cjs)
// Browser tab title: the page, with the number of open hints in front so a background tab signals problems.
function pageTitle({ title, count = 0, down = false }) {
  if (down) return "Gateway nicht erreichbar · KI-Basis";
  return (count > 0 ? "(" + count + ") " : "") + title + " · KI-Basis";
}
// SHELL-END
KB.register("shell", (ctx) => {
  const { byId, state: S } = ctx;
  const beat = byId("heartbeat");
  const beatText = byId("heartbeat-text");
  const sidebar = byId("sidebar");
  const menu = byId("menu-button");
  let lastLoad = 0;
  let loadFailed = false;
  let gatewayDown = false;
  let attentionCount = 0;

  function paintTitle() {
    const route = ctx.router?.current();
    if (!S.connected || !route) return;
    const title = pageTitle({ title: route.title, count: attentionCount, down: gatewayDown });
    if (document.title !== title) document.title = title;
  }

  function ago(ms) {
    const s = Math.max(0, Math.round(ms / 1000));
    return s < 60 ? "vor " + s + " s" : "vor " + Math.floor(s / 60) + " min";
  }
  function paintHeartbeat() {
    let state = "idle";
    let text = "Verbinde …";
    if (S.apiKey && gatewayDown) {
      state = "down";
      text = "Gateway nicht erreichbar";
    } else if (S.apiKey && ctx.editing()) {
      state = "paused";
      text = "Pausiert, während Sie bearbeiten";
    } else if (lastLoad && loadFailed) {
      state = "stale";
      text = "Aktualisierung fehlgeschlagen · Stand " + ago(Date.now() - lastLoad);
    } else if (lastLoad) {
      state = "live";
      text = "Live · " + ago(Date.now() - lastLoad) + " aktualisiert";
    }
    if (beat.dataset.state !== state) beat.dataset.state = state;
    if (beatText.textContent !== text) beatText.textContent = text;
  }
  function pulse() {
    beat.classList.remove("pulse");
    void beat.offsetWidth; // restart the animation on every successful load
    beat.classList.add("pulse");
  }
  ctx.on("loaded", ({ at }) => {
    lastLoad = at;
    loadFailed = false;
    pulse();
    paintHeartbeat();
  });
  ctx.on("load-failed", () => {
    loadFailed = true;
    paintHeartbeat();
  });
  ctx.on("health", (ok) => {
    gatewayDown = !ok;
    byId("offline-band").hidden = ok || !S.connected;
    document.body.classList.toggle("gateway-down", !ok && Boolean(S.connected));
    paintHeartbeat();
    paintTitle();
  });
  ctx.on("route", paintTitle);
  ctx.on("clear", () => {
    attentionCount = 0;
    document.title = "Anmelden · KI-Basis";
    lastLoad = 0;
    loadFailed = false;
    byId("offline-band").hidden = true;
    document.body.classList.remove("gateway-down");
    setSheet(false);
    paintHeartbeat();
  });
  setInterval(paintHeartbeat, 1000);
  paintHeartbeat();

  // Mobile: the sidebar becomes a top bar; its menu button toggles the navigation sheet.
  function setSheet(open, restoreFocus = false) {
    sidebar.classList.toggle("open", open);
    menu.setAttribute("aria-expanded", String(open));
    if (!open && restoreFocus) menu.focus();
  }
  menu.addEventListener("click", () => setSheet(menu.getAttribute("aria-expanded") !== "true"));
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && sidebar.classList.contains("open")) setSheet(false, true);
  });
  document.addEventListener("click", (event) => {
    if (sidebar.classList.contains("open") && !sidebar.contains(event.target)) setSheet(false);
  });
  ctx.on("route", () => setSheet(false));

  // Sidebar counters: open server problems and an available update (computed in overview.js).
  ctx.on("attention", ({ items, serverCount, serverTone, updateAvailable }) => {
    attentionCount = items.length;
    paintTitle();
    const badge = byId("nav-count-server");
    badge.hidden = serverCount === 0;
    badge.classList.toggle("warn", serverTone === "warn");
    if (serverCount > 0) {
      const number = document.createElement("span");
      number.setAttribute("aria-hidden", "true");
      number.textContent = String(serverCount);
      const hidden = document.createElement("span");
      hidden.className = "sr-only";
      hidden.textContent = " offene Hinweise";
      badge.replaceChildren(number, hidden);
    }
    byId("nav-dot-system").hidden = !updateAvailable;
  });
});
