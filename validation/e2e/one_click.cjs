'use strict';
// E2E: one machine, one dashboard tab. "Diesen Rechner verwenden" enrolls the local agent without a
// connection file or agent window, then a local GGUF answers through the gateway.
// Env: KI_BASIS_BIN (ki-basis binary), KI_ENGINE_BIN (llama-server), KI_TEST_MODEL (.gguf); optional E2E_TMP.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const { spawnSync } = require('node:child_process');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, freePort, startStack, waitFor } = require('./harness.cjs');
const flows = require('./flows.cjs');

// killAgents ends the agents the central started; `--` keeps the pattern from being read as a pkill option.
function killAgents(stack) {
  spawnSync('pkill', ['-f', '--', `--dir ${path.join(stack.root, 'agent')}`]);
}

// restartScene: everything stops, only the central comes back; one click on the server card brings the model back.
async function restartScene(browser, stack) {
  killAgents(stack);
  await waitFor(() => spawnSync('pgrep', ['-f', '--', `--dir ${path.join(stack.root, 'agent')}`]).status !== 0, 'agent gone', 15000);
  await stack.restartCentral();
  const page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
  await flows.login(page, stack);
  const card = page.locator('.device-card', { hasText: 'dieser-rechner' });
  assert.match(await card.innerText(), /Version: local-[0-9a-f]{12}/);
  assert.doesNotMatch(await card.innerText(), /Verbindungsdatei/);
  const t0 = Date.now();
  await card.locator('button:has-text("Agent auf diesem Rechner starten")').click();
  await card.locator('text=/Bereit/').waitFor({ timeout: 60000 });
  const r = await flows.gatewayJSON(stack, '/v1/chat/completions', stack.key, {
    model: 'local-gguf', max_tokens: 8, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, flows.bearer);
  assert.equal(r.status, 200, r.text);
  assert.ok(r.json().choices[0].message.content.length > 0);
  await page.screenshot({ path: path.join(stack.root, 'restart-card.png') });
  console.log(`ok - after restart one click, ready in ${Math.round((Date.now() - t0) / 1000)} s, model answers`);
}

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const root = fs.mkdtempSync(path.join(process.env.E2E_TMP || os.tmpdir(), 'ki-agentcfg-'));
  const agentSettings = {
    engine: `http://127.0.0.1:${await freePort()}`,
    binary: engine,
    models: path.join(root, 'models'),
    existing_model: model,
  };
  // The agent is not started: the dashboard has to offer to start it.
  const stack = await startStack({ agent: false, agentSettings });
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  let clicks = 0;
  const click = async (page, selector) => {
    clicks++;
    await page.locator(selector).click();
  };
  let page;
  try {
    page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    const downloads = [];
    page.on('download', (d) => downloads.push(d.suggestedFilename()));
    await flows.login(page, stack);
    await page.locator('#add-server').evaluate((e) => (e.open = true));
    assert.equal(await page.locator('#connection-kind').inputValue(), 'thishost');
    await page.locator('#server-name').fill('dieser-rechner');
    await click(page, '#server-next');
    await click(page, '#model-catalog button:has-text("local-gguf")');
    await page.locator('#setup-gpu').selectOption('cpu');
    await click(page, '#server-next');
    await click(page, '#enroll-button');
    await page.locator('#local-agent-start').waitFor({ state: 'visible' });
    await click(page, '#local-agent-start');
    await page.locator('#setup-local-text').waitFor({ state: 'visible', timeout: 90000 });
    await waitFor(async () => /SHA-256: [0-9a-f]{64}/.test(await page.locator('#setup-local-text').innerText()), 'local file hash', 60000);
    await page.locator('label.check-label', { has: page.locator('#setup-local-ack') }).click();
    clicks++;
    await waitFor(() => page.locator('#setup-start').isEnabled(), 'start button');
    await click(page, '#setup-start');
    await waitFor(async () => {
      if (await page.locator('[data-server-step="4"]:not([hidden])').count()) return true;
      if (await page.locator('#server-next').isEnabled().catch(() => false)) await page.locator('#server-next').click();
      return false;
    }, 'test step', 120000);
    await click(page, '#setup-test');
    await page.waitForFunction(() => document.getElementById('setup-test-result').textContent.includes('Testantwort empfangen'), null, {
      timeout: 90000,
    });
    assert.match(await page.locator('#setup-test-result').innerText(), /Stoppgrund/);
    assert.equal(downloads.length, 0, 'no file download');
    assert.equal(browser.contexts()[0].pages().length, 1, 'no second tab');
    console.log(`ok - one tab, no file, ${clicks} clicks incl. start-agent and file approval`);
    await restartScene(browser, stack);
  } catch (e) {
    console.error(await page.locator('#enroll-result').innerText().catch(() => ''));
    console.error(await page.locator('#setup-progress').innerText().catch(() => ''));
    console.error(fs.readFileSync(path.join(stack.root, 'central.log'), 'utf8').slice(-1200));
    throw e;
  } finally {
    await browser.close();
    await stack.stop();
    // the agent was started by the central, not by the harness
    killAgents(stack);
  }
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
