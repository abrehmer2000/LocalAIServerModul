#!/usr/bin/env node
"use strict";
// Screenshots des Dashboards gegen den Mock-Server (wird hier im Prozess gestartet).
// Aufruf: node scripts/ui_preview/shoot.cjs [Zielordner] [--label x] [--scenario busy|empty] [--routes "#/a,#/b"] [--port 4174] [--agent no]
const { spawn } = require("child_process");
const fs = require("fs");
const path = require("path");
const { chromium } = require("playwright");

const argv = process.argv.slice(2);
const flag = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 && argv[i + 1] ? argv[i + 1] : d; };
const valueFlags = new Set(["--label", "--scenario", "--routes", "--port", "--agent"]);
const positional = argv.filter((a, i) => !a.startsWith("--") && !valueFlags.has(argv[i - 1]));
const scenario = flag("scenario", "busy");
const label = flag("label", scenario);
const outDir = positional[0] || path.join("/tmp/ui-shots", label);
const port = Number(flag("port", 4174));
const routes = flag("routes", "").split(",").map((r) => r.trim()).filter(Boolean);
const base = `http://127.0.0.1:${port}`;
const sizes = [["desktop", 1440, 900], ["mobil", 390, 844]];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function main() {
  fs.mkdirSync(outDir, { recursive: true });
  const srv = spawn(process.execPath, [path.join(__dirname, "server.cjs"), "--port", String(port), "--scenario", scenario], { stdio: "inherit" });
  await sleep(600);
  const browser = await chromium.launch();
  const problems = [];
  try {
    for (const [name, width, height] of sizes) {
      const ctx = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, locale: "de-DE" });
      const page = await ctx.newPage();
      page.on("console", (m) => { if (m.type() === "error") problems.push(`[${name}] console: ${m.text()}`); });
      page.on("pageerror", (e) => problems.push(`[${name}] pageerror: ${e.message}`));
      await page.addInitScript(() => {
        document.addEventListener("securitypolicyviolation", (e) =>
          console.error(`CSP-Verstoß: ${e.violatedDirective} ${e.blockedURI}`));
      });
      await page.goto(base + "/", { waitUntil: "load" });
      await page.screenshot({ path: path.join(outDir, `${name}-abgemeldet.png`), fullPage: true });
      await page.fill("#api-key", "kb_preview");
      await page.fill("#user-id", "admin");
      await page.click("#connect-form [type=submit], #connect-button");
      await page.waitForLoadState("load");
      await page.waitForFunction(() => document.body.classList.contains("connected-dashboard"), null, { timeout: 10000 }).catch(() => problems.push(`[${name}] Anmeldung nicht abgeschlossen`));
      await sleep(1200);
      if (!routes.length) {
        await page.screenshot({ path: path.join(outDir, `${name}-angemeldet.png`), fullPage: true });
        // Audit-Tabelle laden, falls vorhanden, und erneut aufnehmen.
        if (await page.locator("#load-audit").isVisible().catch(() => false)) {
          await page.click("#load-audit");
          await sleep(500);
          await page.screenshot({ path: path.join(outDir, `${name}-audit.png`), fullPage: true });
        }
      } else {
        for (const route of routes) {
          await page.evaluate((h) => { location.hash = h; }, route);
          await sleep(600);
          const slug = route.replace(/^#\/?/, "").replace(/[^\w-]+/g, "_") || "start";
          await page.screenshot({ path: path.join(outDir, `${name}-${slug}.png`), fullPage: true });
        }
      }
      await ctx.close();
    }
    // Agent-Seite (nutzt dasselbe Stylesheet): kein Login nötig.
    if (flag("agent", "") !== "no") {
      for (const [name, width, height] of sizes) {
        const ctx = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1, locale: "de-DE" });
        const page = await ctx.newPage();
        page.on("pageerror", (e) => problems.push(`[${name}] agent pageerror: ${e.message}`));
        await page.goto(base + "/agent", { waitUntil: "load" });
        await sleep(300);
        await page.screenshot({ path: path.join(outDir, `${name}-agent.png`), fullPage: true });
        await ctx.close();
      }
    }
  } finally {
    await browser.close();
    srv.kill();
  }
  console.log(`Screenshots: ${outDir}`);
  for (const f of fs.readdirSync(outDir)) console.log("  " + path.join(outDir, f));
  console.log(problems.length ? "Probleme:\n" + [...new Set(problems)].join("\n") : "Keine Konsolenfehler oder CSP-Verstöße.");
  process.exitCode = problems.length ? 1 : 0;
}
main().catch((e) => { console.error(e); process.exit(2); });
