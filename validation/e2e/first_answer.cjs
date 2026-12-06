'use strict';
// E2E: first answer on one machine with a local GGUF model, then the API key, network release,
// clients snippet and capacity flows in the same real stack (central + agent + llama-server).
const assert = require('node:assert/strict');
const { execFileSync, spawn } = require('node:child_process');
const path = require('node:path');
const { chromium } = require('playwright');
const { env, startStack } = require('./harness.cjs');
const flows = require('./flows.cjs');

async function main() {
  const engine = path.resolve(env('KI_ENGINE_BIN'));
  const model = path.resolve(env('KI_TEST_MODEL'));
  const stack = await startStack();
  const browser = await chromium.launch({ args: ['--no-sandbox'] });
  const errors = [];
  let page;
  const step = (name) => console.log(`ok - ${name}`);
  try {
    page = await browser.newPage({ viewport: { width: 1400, height: 1200 } });
    page.on('pageerror', (e) => errors.push(String(e)));
    await flows.login(page, stack);
    step('login with API key only (no user ID)');
    const answer = await flows.firstAnswer(browser, page, stack, { engine, model, name: 'buero-pc' });
    step(`first answer on one machine: ${answer}`);
    const key = await flows.createApiKey(page, stack, 'e2e-app');
    step('API key created and used against /v1/chat/completions');
    step(`Open WebUI payloads replayed: ${await flows.replayOpenWebUI(stack, key, 'local-gguf')}`);
    await flows.checkCapacity(page, stack, 'buero-pc');
    step('capacity change is saved');
    await flows.checkClientsSnippet(page, stack, key);
    step('clients snippet points to the gateway and a ready model');
    await flows.checkNetworkRelease(page, stack);
    step('network release page shows hosts and CA download');
    // The command line client reads address, key and CA from the central's data directory (KI_BASIS_DIR) like an installation.
    const cli = (...args) => execFileSync(stack.binary, args, { encoding: 'utf8', timeout: 120000,
      env: { ...process.env, KI_BASIS_DIR: path.join(stack.root, 'central') } });
    assert.match(cli('ls'), /^NAME\s+GRÖSSE\s+STATUS\n.*local-gguf/m);
    step('ki-basis ls lists the model');
    // The answer has no length limit like with ollama run, so it is read until the first words and then interrupted.
    const spoken = await new Promise((resolve, reject) => {
      const child = spawn(stack.binary, ['run', 'local-gguf', 'Once upon a time'],
        { env: { ...process.env, KI_BASIS_DIR: path.join(stack.root, 'central') } });
      child.stdin.end(); // a pipe is read to its end as part of the prompt, like with ollama run
      let text = '';
      let errText = '';
      const timer = setTimeout(() => { child.kill('SIGKILL'); reject(new Error('ki-basis run: no answer')); }, 120000);
      child.stdout.on('data', (d) => { text += d; if (text.length >= 20) child.kill('SIGINT'); });
      child.stderr.on('data', (d) => { errText += d; });
      child.on('close', (code, signal) => {
        clearTimeout(timer);
        code === 0 ? resolve(text) : reject(new Error(`ki-basis run exit ${code} ${signal || ''}: ${errText.trim()} (stdout: ${text.trim()})`));
      });
    });
    assert.ok(spoken.trim().length > 0);
    step('ki-basis run streams an answer');
    assert.match(cli('ps'), /local-gguf/);
    step('ki-basis ps lists the loaded model');
  } catch (e) {
    console.error(await page.locator('[data-server-step="3"]').innerText().catch(() => 'no step 3'));
    console.error(require('node:fs').readFileSync(path.join(stack.root, 'agent.log'), 'utf8').slice(-1500));
    throw e;
  } finally {
    await browser.close();
    await stack.stop();
  }
  assert.deepEqual(errors, []);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
