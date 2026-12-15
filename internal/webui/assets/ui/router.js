"use strict";
// Hash routing and view switching. Owns which view, tab and nav item is active; exposes ctx.router and emits "route".
// Addresses: #/uebersicht · #/server · #/server/neu · #/server/<id>/<reiter> · #/zugang/<reiter> · #/netzwerk · #/system
// ROUTER-BEGIN (pure; also exercised by scripts/dashboard_router_test.cjs)
const ROUTE_TABS = {
  zugang: ["schluessel", "anwendungen", "testen"],
  "server-detail": ["ueberblick", "betrieb", "modelle", "einstellungen"],
};
const ROUTE_TITLES = {
  uebersicht: "Übersicht",
  server: "Server & Modelle",
  "server-neu": "Server hinzufügen",
  zugang: "Zugang & Anwendungen",
  netzwerk: "Netzwerk",
  system: "System",
};
const ROUTE_ADMIN_VIEWS = ["server", "server-detail", "server-neu", "netzwerk", "system"];
// Parses a location hash into a route; anything unknown is the overview. Without admin rights the key tab is not offered.
function parseRoute(hash, adminDenied) {
  const parts = String(hash || "")
    .replace(/^#\/?/, "")
    .split("/")
    .filter(Boolean)
    .map((part) => {
      try {
        return decodeURIComponent(part);
      } catch {
        return part;
      }
    });
  const make = (view, extra = {}) => {
    const route = { view, nav: view.startsWith("server") ? "server" : view, id: "", tab: "", section: "", ...extra };
    route.title = view === "server-detail" ? route.id : ROUTE_TITLES[view];
    const path = "/" + (view === "server-detail" ? "server/" + encodeURIComponent(route.id) : view === "server-neu" ? "server/neu" : view);
    route.path = route.tab ? path + "/" + route.tab + (route.section ? "/" + route.section : "") : path;
    return route;
  };
  let route = make("uebersicht");
  const [head, second, third, fourth] = parts;
  if (head === "server") {
    if (!second) route = make("server");
    else if (second === "neu") route = make("server-neu");
    else {
      const tabs = ROUTE_TABS["server-detail"];
      const tab = tabs.includes(third) ? third : tabs[0];
      // #/server/<id>/betrieb/erweitert opens the "Erweitert" details of the Betrieb tab.
      route = make("server-detail", { id: second, tab, section: tab === "betrieb" && fourth === "erweitert" ? "erweitert" : "" });
    }
  } else if (head === "zugang") {
    const tabs = ROUTE_TABS.zugang;
    route = make("zugang", { tab: tabs.includes(second) ? second : adminDenied ? "anwendungen" : "schluessel" });
  } else if (head === "netzwerk" || head === "system") {
    route = make(head);
  }
  if (adminDenied && ROUTE_ADMIN_VIEWS.includes(route.view)) route = make("uebersicht");
  if (adminDenied && route.view === "zugang" && route.tab === "schluessel") route = make("zugang", { tab: "anwendungen" });
  return route;
}
// ROUTER-END
KB.register("router", (ctx) => {
  const { byId, state: S } = ctx;
  let adminDenied = false;
  let current = null;
  let lastKey = "";

  function applyAdminVisibility() {
    for (const el of document.querySelectorAll("[data-admin]")) el.hidden = adminDenied;
  }
  function show(route, moved) {
    for (const view of document.querySelectorAll(".view")) view.hidden = view.dataset.view !== route.view;
    document.body.dataset.view = route.view; // the server name in the top bar is set in mono (style.css)
    byId("page-title").textContent = route.title;
    for (const link of document.querySelectorAll("#main-nav [data-nav]")) {
      if (link.dataset.nav === route.nav) link.setAttribute("aria-current", "page");
      else link.removeAttribute("aria-current");
    }
    if (ROUTE_TABS[route.view]) {
      const base = route.view === "zugang" ? "/zugang/" : "/server/" + encodeURIComponent(route.id) + "/";
      const tabBar = byId(route.view === "zugang" ? "zugang-tabs" : "detail-tabs");
      for (const link of tabBar.querySelectorAll("[data-tab]")) {
        link.href = "#" + base + link.dataset.tab;
        const on = link.dataset.tab === route.tab;
        if (on) link.setAttribute("aria-current", "page");
        else link.removeAttribute("aria-current");
        if (link.getAttribute("role") === "tab") {
          link.setAttribute("aria-selected", String(on));
          link.tabIndex = on ? 0 : -1; // arrow keys move between tabs (ui/server-detail.js)
        }
      }
    }
    for (const panel of document.querySelectorAll("#view-zugang [data-tab-panel]"))
      panel.hidden = route.view !== "zugang" || panel.dataset.tabPanel !== route.tab;
    if (route.view === "server-neu") byId("add-server").open = true;
    if (moved) {
      window.scrollTo(0, 0);
      byId("page-title").focus({ preventScroll: true });
    }
  }
  // moved: a real navigation (focus the title, scroll up); otherwise a state sync (login, admin result) that must not.
  function apply(moved) {
    const connected = Boolean(S.connected);
    document.body.classList.toggle("is-login", !connected);
    byId("login-page").hidden = connected;
    byId("app").hidden = !connected;
    applyAdminVisibility();
    if (!connected) {
      document.title = "Anmelden · KI-Basis";
      current = null;
      lastKey = "";
      return;
    }
    const route = parseRoute(location.hash, adminDenied);
    if (location.hash !== "#" + route.path)
      history.replaceState(null, "", location.pathname + location.search + "#" + route.path);
    const key = route.path;
    const changedView = !current || current.view !== route.view;
    current = route;
    if (key === lastKey) return;
    lastKey = key;
    show(route, moved && changedView);
    ctx.emit("route", route);
  }
  function normalize(path) {
    const clean = String(path).replace(/^#/, "");
    return clean.startsWith("/") ? clean : "/" + clean;
  }
  ctx.router = {
    go(path) {
      const hash = "#" + normalize(path);
      if (location.hash !== hash) location.hash = hash;
      apply(true); // synchronous, so callers can focus fields of the new view right away; the hashchange that follows is a no-op
    },
    replace(path) {
      history.replaceState(null, "", location.pathname + location.search + "#" + normalize(path));
      apply(false);
    },
    current: () => current,
    sync: () => apply(false),
    parse: (hash) => parseRoute(hash, adminDenied),
  };
  window.addEventListener("hashchange", () => apply(true));
  ctx.on("admin-denied", () => {
    adminDenied = true;
    apply(false);
  });
  ctx.on("admin", () => {
    if (!adminDenied) return;
    adminDenied = false;
    lastKey = "";
    apply(false);
  });
  ctx.on("clear", () => {
    adminDenied = false;
  });
  apply(false);
});
