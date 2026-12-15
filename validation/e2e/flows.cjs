'use strict';
// Reusable user flows of the dashboard and the agent setup page, driven like a person would.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const https = require('node:https');
const path = require('node:path');
const { waitFor } = require('./harness.cjs');

// gatewayJSON posts JSON to the TLS gateway with the installation CA and returns {status, body}.
function gatewayJSON(stack, urlPath, key, payload, headers = {}) {
  const ca = fs.readFileSync(path.join(stack.root, 'central', 'pki', 'ca.crt'));
  return new Promise((resolve, reject) => {
    const data = JSON.stringify(payload);
    const req = https.request({
      host: '127.0.0.1', port: stack.ports.gateway, path: urlPath, method: 'POST', ca,
      headers: { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(data), ...headers(key) },
    }, (res) => {
      let text = '';
      res.on('data', (c) => (text += c));
      res.on('end', () => resolve({ status: res.statusCode, text, json: () => JSON.parse(text) }));
    });
    req.on('error', reject);
    req.end(data);
  });
}

const bearer = (key) => ({ Authorization: `Bearer ${key}` });
const xApiKey = (key) => ({ 'x-api-key': key, 'anthropic-version': '2023-06-01' });

// goto opens a dashboard route like a person following a link (#/server, #/server/neu, #/server/<id>/<tab>,
// #/zugang/<tab>, #/netzwerk, #/system, #/uebersicht) and waits until that view, and for tabs the selected tab, is shown.
async function goto(page, route) {
  const hash = route.startsWith('#') ? route : `#${route}`;
  const parts = hash.replace(/^#\/?/, '').split('/').filter(Boolean).map(decodeURIComponent);
  let ready;
  if (parts[0] === 'server' && parts[1] === 'neu') ready = ['#view-server-neu'];
  else if (parts[0] === 'server' && parts[1]) ready = ['#view-server-detail', `#detail-tabs [data-tab="${parts[2] || 'ueberblick'}"][aria-selected="true"]`, '#detail-panel[data-mode="ok"]'];
  else if (parts[0] === 'server') ready = ['#view-server'];
  else if (parts[0] === 'zugang') ready = ['#view-zugang', `#view-zugang [data-tab-panel="${parts[1] || 'schluessel'}"]:not([hidden])`];
  else if (parts[0] === 'netzwerk' || parts[0] === 'system') ready = [`#view-${parts[0]}`];
  else ready = ['#view-uebersicht'];
  await page.evaluate((h) => { location.hash = h; }, hash);
  for (const selector of ready) await page.locator(selector).waitFor({ state: 'visible' });
}

const serverTab = (page, id, tab) => goto(page, `#/server/${encodeURIComponent(id)}/${tab}`);

// serverRow is the row of one server in the table at #/server (active or, once opened, blocked servers).
const serverRow = (page, id) => page.locator(`tr.server-row[data-id="${id}"]`);

async function login(page, stack) {
  await page.goto(stack.uiUrl);
  assert.equal(await page.locator('#user-id').evaluate((e) => e.required), false, 'user ID must be optional');
  await page.locator('#api-key').fill(stack.key);
  await page.locator('#connect-button').click();
  // After the login the app lands on the overview; the server list lives in #/server and is hidden here.
  await page.locator('#view-uebersicht').waitFor({ state: 'visible' });
  assert.equal(await page.evaluate(() => location.hash), '#/uebersicht');
  await goto(page, '#/server');
  await page.locator('#admin-tools').waitFor({ state: 'visible' });
  await goto(page, '#/uebersicht');
}

// enrollLocal walks "Server hinzufügen" for a local-GGUF server and saves the connection file.
async function enrollLocal(page, stack, name, gpu = 'cpu') {
  await goto(page, '#/server/neu');
  assert.ok(await page.locator('#add-server').evaluate((e) => e.open), 'the wizard page shows the assistant open');
  await page.locator('#connection-kind').selectOption('local');
  await page.locator('#server-name').fill(name);
  assert.ok(await page.locator('#loopback-ack').isChecked(), 'same-machine address is prefilled and acknowledged');
  await page.locator('#server-next').click();
  await page.locator('#model-catalog button', { hasText: 'local-gguf' }).click();
  await page.locator('#setup-gpu').selectOption(gpu);
  await page.locator('#server-next').click();
  await page.locator('#enroll-button').click();
  await page.locator('#bundle-download').waitFor({ state: 'visible' });
  const download = page.waitForEvent('download');
  await page.locator('#bundle-download').click();
  const bundle = path.join(stack.root, 'connection.json');
  await (await download).saveAs(bundle);
  return bundle;
}

// setupAgent imports the bundle on the agent page, selects the engine and the local model file.
async function setupAgent(browser, stack, bundle, { engine, model, name, agentUrl }) {
  const agent = await browser.newPage();
  await agent.goto(agentUrl || stack.agentUrl);
  await agent.locator('#bundle').setInputFiles(bundle);
  await agent.waitForFunction((n) => document.getElementById('bundle-info').textContent.includes(n), name);
  await agent.locator('#agent-next').click();
  await agent.locator('#advanced-settings').evaluate((e) => (e.open = true));
  await agent.locator('#binary').fill(engine);
  await agent.locator('#existing-model').fill(model);
  await agent.locator('#agent-next').click();
  await agent.locator('#run-checks').click();
  await agent.waitForFunction(() => !document.getElementById('agent-next').disabled, null, { timeout: 30000 });
  await agent.locator('#agent-next').click();
  await agent.locator('#submit').click();
  await agent.waitForFunction(() => document.getElementById('result').textContent.includes('Verbunden'), null, { timeout: 30000 });
  return agent;
}

// firstAnswer enrolls this machine with the local model and returns the stop-reason text of the test answer.
async function firstAnswer(browser, page, stack, opts) {
  const bundle = await enrollLocal(page, stack, opts.name, opts.gpu);
  await setupAgent(browser, stack, bundle, opts);
  return finishLocalSetup(page);
}

// finishLocalSetup approves the local file, starts the model and returns the test-answer text.
async function finishLocalSetup(page) {
  if (await page.locator('#server-next').isVisible()) await page.locator('#server-next').click();
  await page.locator('#setup-local-text').waitFor({ state: 'visible', timeout: 60000 });
  await waitFor(async () => /SHA-256: [0-9a-f]{64}/.test(await page.locator('#setup-local-text').innerText()), 'local file hash', 60000);
  await waitFor(async () => {
    if (!(await page.locator('#setup-local-ack').isChecked())) {
      await page.locator('label.check-label', { has: page.locator('#setup-local-ack') }).click();
    }
    return page.locator('#setup-local-ack').isChecked();
  }, 'local file approval');
  await waitFor(() => page.locator('#setup-start').isEnabled(), 'start button');
  await page.locator('#setup-start').click();
  await waitFor(async () => {
    if (await page.locator('[data-server-step="4"]:not([hidden])').count()) return true;
    if (await page.locator('#server-next').isEnabled().catch(() => false)) await page.locator('#server-next').click();
    return false;
  }, 'test step', 120000);
  await page.locator('#setup-test').click();
  await page.waitForFunction(() => document.getElementById('setup-test-result').textContent.includes('Testantwort empfangen'), null, {
    timeout: 90000,
  });
  const text = await page.locator('#setup-test-result').innerText();
  assert.match(text, /Stoppgrund/);
  return text;
}

// newKey creates a key in the dialog at #/zugang/schluessel, reads the one-time secret and closes the dialog.
async function newKey(page, owner) {
  await goto(page, '#/zugang/schluessel');
  await page.locator('#key-new').click();
  await page.locator('#key-dialog').waitFor({ state: 'visible' });
  await page.locator('#key-owner').fill(owner);
  await page.locator('#key-dialog form button[type=submit]').click();
  const secret = page.locator('#key-secret code.secret-key');
  await secret.waitFor({ state: 'visible' });
  const value = (await secret.innerText()).trim();
  assert.match(await page.locator('#key-secret').innerText(), /nie wieder angezeigt/);
  await page.getByRole('button', { name: 'Gespeichert, schließen' }).click();
  await page.locator('#key-dialog').waitFor({ state: 'hidden' });
  assert.equal(await page.locator('#key-secret').evaluate((e) => e.textContent), '', 'the secret is wiped with the dialog');
  return value;
}

async function createApiKey(page, stack, owner) {
  const key = await newKey(page, owner);
  assert.match(key, /^kb_/);
  const model = (await (await fetchModels(stack, key)).models)[0];
  const r = await gatewayJSON(stack, '/v1/chat/completions', key, {
    model, max_tokens: 8, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, bearer);
  assert.equal(r.status, 200, r.text);
  assert.ok(r.json().choices[0].message.content.length > 0);
  const bad = await gatewayJSON(stack, '/v1/chat/completions', 'kb_wrong', { model, messages: [] }, bearer);
  assert.equal(bad.status, 401);
  return key;
}

function fetchModels(stack, key) {
  const ca = fs.readFileSync(path.join(stack.root, 'central', 'pki', 'ca.crt'));
  return new Promise((resolve, reject) => {
    https.get({ host: '127.0.0.1', port: stack.ports.gateway, path: '/v1/models', ca, headers: bearer(key) }, (res) => {
      let t = '';
      res.on('data', (c) => (t += c));
      res.on('end', () => resolve({ models: JSON.parse(t).data.map((m) => m.id) }));
    }).on('error', reject);
  });
}

async function checkCapacity(page, stack, name) {
  await serverTab(page, name, 'einstellungen');
  const input = page.locator(`input[aria-label="Kapazität von ${name}"]`);
  await input.fill('2');
  await page.getByRole('button', { name: 'Kapazität speichern' }).click();
  await page.waitForFunction(() => document.getElementById('dashboard-message').textContent.includes('Kapazität gespeichert'));
  await page.locator('#refresh-top').click();
  await waitFor(async () => (await input.inputValue()) === '2', 'saved capacity');
}

// checkClientsSnippet verifies the gateway address (not the dashboard port), the ready model and the Anthropic route.
async function checkClientsSnippet(page, stack, key) {
  await goto(page, '#/zugang/anwendungen');
  await page.locator('#clients-panel').waitFor({ state: 'visible' });
  // Address and model sit under "Anpassen".
  await page.locator('#cl-custom').evaluate((e) => (e.open = true));
  const base = await page.locator('#cl-base').inputValue();
  assert.equal(base, `https://127.0.0.1:${stack.ports.gateway}`);
  assert.notEqual(new URL(base).port, String(stack.ports.ui));
  const model = await page.locator('#cl-model').inputValue();
  assert.equal(model, 'local-gguf');
  await page.locator('#cl-key').fill(key);
  const settings = await page.locator('#cl-out pre').first().innerText();
  assert.ok(settings.includes(`"ANTHROPIC_BASE_URL": "${base}"`), settings);
  assert.ok(settings.includes(`"ANTHROPIC_MODEL": "${model}"`), settings);
  assert.ok(settings.includes('NODE_EXTRA_CA_CERTS'), 'private CA path is part of the snippet');
  await page.locator('#cl-tool').selectOption('openai');
  assert.ok((await page.locator('#cl-out').innerText()).includes(`${base}/v1`));
  const ok = await gatewayJSON(stack, '/v1/messages', key, {
    model, max_tokens: 8, messages: [{ role: 'user', content: 'Once upon a time' }],
  }, xApiKey);
  assert.equal(ok.status, 200, ok.text);
  assert.equal(ok.json().type, 'message');
  const bad = await gatewayJSON(stack, '/v1/messages', key, {
    model, max_tokens: 8, temperature: 9, messages: [{ role: 'user', content: 'x' }],
  }, xApiKey);
  assert.equal(bad.status, 400);
  assert.equal(bad.json().error.param, 'temperature');
}

// checkNetworkRelease exposes the gateway, checks the reachable URLs and the CA download.
async function checkNetworkRelease(page) {
  await goto(page, '#/netzwerk');
  await page.locator('#network-panel').waitFor({ state: 'visible' });
  // The form sits in the details "Ändern".
  await page.locator('#net-change').evaluate((e) => (e.open = true));
  await page.locator('#net-exposed').check();
  await page.locator('#net-hosts input').first().check();
  await page.locator('#network-panel button[type=submit]').first().click();
  await page.waitForFunction(() => document.getElementById('net-note').textContent.trim() !== '', null, { timeout: 60000 });
  const note = await page.locator('#net-note').innerText();
  assert.match(note, /Gespeichert/, note);
  // The result block is filled after the note, once the API listener has been rebound.
  await page.waitForFunction(() => /Clients im Netzwerk erreichen die Zentrale unter/.test(document.getElementById("net-result").innerText), null, { timeout: 30000 })
    .catch(async (e) => { throw new Error(`${e.message}; net-note: ${note}; net-result: ${await page.locator('#net-result').innerText()}`); });
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.getByRole('button', { name: 'CA-Zertifikat herunterladen' }).click(),
  ]);
  assert.equal(download.suggestedFilename(), 'ki-basis-ca.crt');
}

// replayOpenWebUI sends the recorded Open WebUI payloads (chat, tasks, continue, advanced parameters) to the real engine.
async function replayOpenWebUI(stack, key, model) {
  const dir = path.join(__dirname, '..', 'openwebui', 'payloads');
  const names = fs.readdirSync(dir).filter((f) => f.endsWith('.json')).sort();
  assert.ok(names.length >= 6);
  for (const name of names) {
    const payload = JSON.parse(fs.readFileSync(path.join(dir, name), 'utf8').replaceAll('__MODEL__', model));
    const r = await gatewayJSON(stack, '/v1/chat/completions', key, payload, bearer);
    assert.equal(r.status, 200, `${name}: ${r.status} ${r.text}`);
    if (payload.stream) assert.match(r.text, /data: \[DONE\]/, name);
    else assert.ok(r.json().choices[0].message.content.length > 0, name);
  }
  return names.length;
}

module.exports = {
  goto, serverTab, serverRow, newKey, finishLocalSetup, enrollLocal, setupAgent,
  replayOpenWebUI,
  login, firstAnswer, createApiKey, checkCapacity, checkClientsSnippet, checkNetworkRelease, gatewayJSON, bearer, xApiKey, fetchModels,
};
