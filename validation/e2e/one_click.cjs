'use strict';
// E2E: one machine, one dashboard tab. "Diesen Rechner verwenden" enrolls the local agent without a
// connection file or agent window, then a local GGUF answers through the gateway;
// the one-click embedding companion is added and removed again.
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
  await flows.goto(page, '#/server');
  // the revoked companion is still listed (collapsed), so match the row of the server by its exact name
  const card = flows.serverRow(page, 'dieser-rechner');
  assert.doesNotMatch(await card.innerText(), /Verbindungsdatei/);
  await flows.serverTab(page, 'dieser-rechner', 'einstellungen');
  const settings = page.locator('#detail-panel');
  assert.match(await settings.innerText(), /Modellversion\s*local-[0-9a-f]{12}/);
  assert.doesNotMatch(await settings.innerText(), /Verbindungsdatei/);
  await flows.goto(page, '#/server');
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

// embeddingScene: the one-click RAG companion (slot 1 of the same agent). It must serve embeddings next to the chat
// model, and removing it must leave chat working.
async function embeddingScene(page, stack, model) {
  await flows.serverTab(page, 'dieser-rechner', 'modelle');
  const card = page.locator('#detail-panel');
  // The control appears with the next periodic refresh; filling it focuses it, which pauses further refreshes.
  const pathInput = card.locator('input[aria-label="Pfad der Embedding-GGUF-Datei"]');
  await pathInput.waitFor({ state: 'visible', timeout: 30000 });
  await pathInput.fill(model);
  await card.locator('button:has-text("Embedding-Modell hinzufügen")').click();
  await page.locator('#setup-local-text').waitFor({ state: 'visible', timeout: 15000 }).catch(async (e) => {
    console.error('embedding note:', await page.locator('#detail-panel [role=status]').allInnerTexts().catch(() => []));
    console.error('node:', await page.locator('#setup-node-name').innerText().catch(() => '?'), '|', await page.locator('#setup-progress').innerText().catch(() => '?'));
    console.error((await page.locator('#view-server-detail, #view-server-neu').first().innerText().catch(() => '')).slice(0, 1500));
    console.error(require('node:fs').readFileSync(path.join(stack.root, 'central.log'), 'utf8').slice(-800));
    await page.screenshot({ path: path.join(stack.root, 'embedding-fail.png') });
    throw e;
  });
  await waitFor(async () => /SHA-256: [0-9a-f]{64}/.test(await page.locator('#setup-local-text').innerText()),
    'embedding file hash', 60000);
  await waitFor(async () => {
    if (!(await page.locator('#setup-local-ack').isChecked())) {
      await page.locator('label.check-label', { has: page.locator('#setup-local-ack') }).click();
    }
    return page.locator('#setup-local-ack').isChecked();
  }, 'embedding file approval');
  await waitFor(() => page.locator('#setup-start').isEnabled(), 'embedding start button');
  await page.locator('#setup-start').click();
  const ready = async () => (await flows.fetchModels(stack, stack.key)).models.includes('local-embedding-gguf');
  await waitFor(ready, 'embedding model listed', 120000);
  await flows.goto(page, '#/server');
  const card2 = flows.serverRow(page, 'dieser-rechner-embedding');
  await waitFor(async () => {
    await page.locator('#refresh-top').click();
    return /Bereit/.test(await card2.innerText());
  }, 'second node ready', 60000).catch(async (e) => {
    console.error('card:', await card2.innerText().catch(() => '?'));
    const ov = await page.evaluate((k) => fetch('/admin/overview', { headers: { Authorization: 'Bearer ' + k } }).then((r) => r.text()), stack.key).catch((x) => String(x));
    console.error('overview:', ov.slice(0, 8000));
    throw e;
  });
  const embed = () => flows.gatewayJSON(stack, '/v1/embeddings', stack.key, {
    model: 'local-embedding-gguf', input: 'Once upon a time',
  }, flows.bearer);
  const emb = await embed();
  assert.equal(emb.status, 200, emb.text);
  const vec = emb.json().data[0].embedding;
  assert.ok(Array.isArray(vec) && vec.length > 0 && vec.some((v) => v !== 0), 'non-empty vector');
  const ollama = await flows.gatewayJSON(stack, '/api/embed', stack.key, {
    model: 'local-embedding-gguf', input: 'Once upon a time',
  }, flows.bearer);
  assert.equal(ollama.status, 200, ollama.text);
  assert.ok(ollama.json().embeddings[0].length > 0, '/api/embed vector');
  const chat = () => flows.gatewayJSON(stack, '/v1/chat/completions', stack.key, {
    model: 'local-gguf', max_tokens: 8, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, flows.bearer);
  await waitFor(async () => (await chat()).status === 200, 'chat answers next to the companion', 60000);
  console.log(`ok - embedding companion ready, ${vec.length}-dim vector, /api/embed works, chat still answers`);

  await flows.serverTab(page, 'dieser-rechner-embedding', 'modelle');
  page.once('dialog', (d) => d.accept());
  await page.locator('#detail-panel').locator('button:has-text("Embedding-Modell entfernen")').click();
  // /v1/models keeps listing the model of a registered node; what counts is that nobody can reach it any more.
  await waitFor(async () => (await embed()).status !== 200, 'embedding node unreachable', 30000);
  await flows.goto(page, '#/server');
  await page.locator('#revoked-servers').evaluate((e) => (e.open = true));
  await page.locator('#revoked-servers').locator('tr.server-row[data-id="dieser-rechner-embedding"]').locator('text=/Gesperrt/').waitFor({ timeout: 30000 });
  // the chat engine restarts without the companion
  await waitFor(async () => (await chat()).status === 200, 'chat answers after removal', 90000);
  console.log('ok - companion removed, chat still answers');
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
    await flows.goto(page, '#/server/neu');
    assert.ok(await page.locator('#add-server').evaluate((e) => e.open), 'the wizard page shows the assistant open');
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
    await embeddingScene(page, stack, model);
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
