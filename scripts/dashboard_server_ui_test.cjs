#!/usr/bin/env node
"use strict";
// Browser check of the server detail page against the preview server: the 10 s refresh must not disturb it.
// Run with: node scripts/dashboard_server_ui_test.cjs   (needs playwright, like scripts/ui_preview/shoot.cjs)
const { spawn } = require("child_process");
const path = require("path");
const assert = require("node:assert/strict");
const { chromium } = require("playwright");

const port = 4175;
const base = `http://127.0.0.1:${port}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function main() {
  const srv = spawn(process.execPath, [path.join(__dirname, "ui_preview", "server.cjs"), "--port", String(port), "--scenario", "busy"], { stdio: "inherit" });
  await sleep(600);
  const browser = await chromium.launch();
  try {
    const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "de-DE" })).newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    let statusRequests = 0;
    page.on("request", (r) => { if (r.url().endsWith("/v1/status")) statusRequests++; });
    await page.goto(base + "/");
    await page.fill("#api-key", "kb_preview");
    await page.click("#connect-button");
    await page.waitForFunction(() => document.body.classList.contains("connected-dashboard"));

    // list: one row per server, whole row is a link target
    await page.evaluate(() => (location.hash = "#/server"));
    await page.waitForSelector("tr.server-row");
    assert.equal(await page.locator("#managed-devices tr.server-row").count(), 5);
    assert.equal(await page.locator("#revoked-summary").textContent(), "Gesperrte Server (1)");
    await page.locator("tr.server-row", { hasText: "cpu-01" }).locator("td.c-hw").click();
    assert.equal(await page.evaluate(() => location.hash), "#/server/cpu-01/ueberblick");

    // betrieb: open "Erweitert", choose a context, let the refresh run
    await page.evaluate(() => (location.hash = "#/server/buero-gpu-01/betrieb"));
    await page.getByText("Erweitert", { exact: true }).click();
    const ctxSelect = page.locator('select[aria-label^="Kontext pro Slot"]');
    await ctxSelect.selectOption("65536");
    await page.evaluate(() => document.activeElement.blur()); // a focused field pauses the refresh on purpose
    const before = statusRequests;
    await sleep(11000);
    assert.ok(statusRequests > before, "the refresh did not run");
    assert.equal(await page.evaluate(() => location.hash), "#/server/buero-gpu-01/betrieb");
    assert.equal(await page.locator("#tab-betrieb").getAttribute("aria-selected"), "true");
    assert.equal(await page.locator("#detail-panel details").first().evaluate((d) => d.open), true, "Erweitert closed");
    assert.equal(await ctxSelect.inputValue(), "65536", "unsent selection lost");

    // modelle: the dialog stays open and keeps its input
    await page.evaluate(() => (location.hash = "#/server/buero-gpu-01/modelle"));
    await page.getByRole("button", { name: "Modell hinzufügen", exact: true }).click();
    assert.equal(await page.locator("#model-dialog").evaluate((d) => d.open), true);
    await page.locator("#model-dialog select").first().selectOption("gemma-4-e2b");
    await page.evaluate(() => document.activeElement.blur());
    await sleep(11000);
    assert.equal(await page.locator("#model-dialog").evaluate((d) => d.open), true, "dialog closed by the refresh");
    assert.equal(await page.locator("#model-dialog select").first().inputValue(), "gemma-4-e2b");
    await page.keyboard.press("Escape");
    assert.equal(await page.locator("#model-dialog").evaluate((d) => d.open), false);

    // unknown server: friendly page
    await page.evaluate(() => (location.hash = "#/server/gibtsnicht/ueberblick"));
    await page.getByText("Server nicht gefunden").waitFor();
    assert.deepEqual(errors, []);
    console.log("dashboard_server_ui_test: ok");
  } finally {
    await browser.close();
    srv.kill();
  }
}
main().catch((e) => { console.error(e); process.exit(1); });
