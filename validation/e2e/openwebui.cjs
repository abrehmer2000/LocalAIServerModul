'use strict';
// E2E (optional): a real Open WebUI instance chats through the central. Needs OPEN_WEBUI_BIN
// (pip install open-webui, Python 3.11/3.12); the recorded payload replay runs in first_answer.cjs without it.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { chromium } = require('playwright');
const { env, waitFor, startStack, freePort, get } = require('./harness.cjs');
const flows = require('./flows.cjs');

async function main() {
  const owui = path.resolve(env('OPEN_WEBUI_BIN'));
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  let proc;
  try {
    const admin = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    await flows.login(admin, stack);
    await flows.firstAnswer(browser, admin, stack, { engine, model, name: 'buero-pc' });
    const key = await flows.createApiKey(admin, stack, 'open-webui');
    const port = await freePort();
    const data = path.join(stack.root, 'owui-data');
    fs.mkdirSync(data);
    const log = fs.openSync(path.join(stack.root, 'owui.log'), 'w');
    proc = spawn(owui, ['serve', '--port', String(port), '--host', '127.0.0.1'], {
      stdio: ['ignore', log, log],
      env: {
        ...process.env, DATA_DIR: data, WEBUI_AUTH: 'False', ENABLE_OLLAMA_API: 'False', ENABLE_SIGNUP: 'False',
        OPENAI_API_BASE_URL: `https://127.0.0.1:${stack.ports.gateway}/v1`, OPENAI_API_KEY: key,
        SSL_CERT_FILE: path.join(stack.root, 'central', 'pki', 'ca.crt'),
        REQUESTS_CA_BUNDLE: path.join(stack.root, 'central', 'pki', 'ca.crt'),
        HF_HUB_OFFLINE: '1', RAG_EMBEDDING_MODEL_AUTO_UPDATE: 'False', ENABLE_VERSION_UPDATE_CHECK: 'False',
        ENABLE_TITLE_GENERATION: 'True', ENABLE_TAGS_GENERATION: 'True', ENABLE_FOLLOW_UP_GENERATION: 'True',
      },
    });
    await waitFor(async () => (await get(`http://127.0.0.1:${port}/health`)) === 200, 'Open WebUI', 240000);
    const page = await browser.newPage({ viewport: { width: 1400, height: 1000 } });
    await page.goto(`http://127.0.0.1:${port}/`);
    const input = page.locator('#chat-input');
    await input.waitFor({ state: 'visible', timeout: 120000 });
    for (let i = 0; i < 3; i++) {
      await page.keyboard.press('Escape'); // closes the "What's New" dialog of a fresh instance
      await page.waitForTimeout(500);
    }
    await input.click();
    await page.keyboard.type('Once upon a time');
    await page.keyboard.press('Enter');
    await page.locator('#response-content-container, .chat-assistant').first().waitFor({ timeout: 120000 });
    await waitFor(async () => (await page.locator('.chat-assistant').first().innerText()).trim().length > 0, 'assistant text', 120000);
    console.log('ok - Open WebUI chat answered through the central');
  } catch (e) {
    console.error(fs.existsSync(path.join(stack.root, 'owui.log')) ? fs.readFileSync(path.join(stack.root, 'owui.log'), 'utf8').slice(-2500) : '');
    throw e;
  } finally {
    if (proc) proc.kill('SIGTERM');
    await browser.close();
    await stack.stop();
  }
  assert.ok(true);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
