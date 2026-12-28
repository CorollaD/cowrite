// Runs a packaged app the way a person would, on a workspace of its own:
// starts it, writes an article, takes a screenshot, and closes the window.
//   node scripts/smoke.js screenshot.png /opt/cowrite/cowrite-desktop
const { spawn } = require('node:child_process');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const DEBUG_PORT = 19333, PORT = 18380;
const [shot, command, ...args] = process.argv.slice(2);
const sleep = ms => new Promise(r => setTimeout(r, ms));

async function until(what, seconds, check) {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(300)) {
    const got = await Promise.resolve().then(check).catch(() => null);
    if (got) return got;
  }
  throw new Error(`timed out waiting for ${what}`);
}

// Just enough of the DevTools protocol.
async function connect(url) {
  const ws = new WebSocket(url), waiting = new Map();
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let last = 0;
  ws.onmessage = e => {
    const m = JSON.parse(e.data);
    waiting.get(m.id)?.(m);
    waiting.delete(m.id);
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    waiting.set(++last, m => (m.error ? reject(new Error(m.error.message)) : resolve(m.result)));
    ws.send(JSON.stringify({ id: last, method, params }));
  });
  const run = async expression => {
    const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
    return r.result.value;
  };
  return { send, run };
}

async function main() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cowrite-smoke-'));
  const workspace = path.join(dir, 'articles'), data = path.join(dir, 'data');
  fs.mkdirSync(data);
  fs.writeFileSync(path.join(data, 'desktop.json'), JSON.stringify({ workspace, port: PORT }));

  let output = '', exit = null;
  const app = spawn(command, [...args, `--user-data-dir=${data}`, `--remote-debugging-port=${DEBUG_PORT}`], {
    stdio: ['ignore', 'pipe', 'pipe'],
    // Keeps the pairing code out of the keyring.
    env: { ...process.env, BRIDGE_PAIRING_API_KEY: 'ab'.repeat(24) },
  });
  for (const s of [app.stdout, app.stderr]) s.on('data', d => { output = (output + d).slice(-6000); });
  app.on('error', err => { exit = err.message; });
  app.on('exit', (code, signal) => { exit = signal || `code ${code}`; });

  try {
    const page = await until('the window', 90, async () => {
      if (exit) return { failed: exit };
      const pages = await (await fetch(`http://127.0.0.1:${DEBUG_PORT}/json/list`)).json();
      return pages.find(p => p.type === 'page' && p.url.startsWith(`http://127.0.0.1:${PORT}/`));
    });
    assert.ok(!page.failed, `the app stopped: ${page.failed}`);
    const { send, run } = await connect(page.webSocketDebuggerUrl);
    await until('the page', 30, () => run(`document.readyState === 'complete' && !!document.querySelector('#aiSettings')`));
    assert.equal(await run('typeof require'), 'undefined');

    await run(`fetch('/api/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ title: '安装包检查', body: '能写中文。' }) }).then(r => { if (!r.ok) throw new Error(r.status); })`);
    // The list follows what the page itself does and files changed on disk,
    // not a request made behind its back.
    await send('Page.reload');
    await until('the article in the list', 30, () => run(`document.body.innerText.includes('安装包检查')`));
    const files = fs.readdirSync(path.join(workspace, 'posts'), { recursive: true });
    assert.ok(files.some(f => String(f).endsWith('.md')), 'the article is not on disk');

    const { data: png } = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(shot, Buffer.from(png, 'base64'));

    run('window.close()').catch(() => {});
    await until('the app to quit', 30, () => exit || process.platform === 'darwin');
    if (process.platform === 'darwin') app.kill();   // it stays open without a window
    else assert.equal(exit, 'code 0');
    await until('the server to stop', 15, () => fetch(`http://127.0.0.1:${PORT}/api/health`).then(() => false, () => true));
    console.log('ok');
  } catch (err) {
    console.error(output);
    app.kill();
    throw err;
  }
}

main().then(() => process.exit(0), err => { console.error(err); process.exit(1); });
