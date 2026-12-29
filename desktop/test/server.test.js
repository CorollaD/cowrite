// Runs against the real Go server: `node scripts/build-server.js` first.
const test = require('node:test');
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');
const { pickPort, startServer } = require('../server');
const { openSettings } = require('../settings');
const { T, en, setLanguage } = require('../i18n');

const binary = path.join(__dirname, '..', 'build', 'server',
  `${process.platform}-${process.arch}`, process.platform === 'win32' ? 'cowrite.exe' : 'cowrite');

// Keeps the tests off the developer's keyring. It must be a valid token (24
// bytes in hex): given a bad one, the server replaces the stored token.
process.env.BRIDGE_PAIRING_API_KEY = 'ab'.repeat(24);

function tempDir(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cowrite-desktop-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true, maxRetries: 5 }));
  return dir;
}

test('pickPort skips a port in use', async t => {
  const busy = net.createServer();
  await new Promise(r => busy.listen(0, '127.0.0.1', r));
  t.after(() => busy.close());
  const { port } = busy.address();
  assert.ok(await pickPort(port) > port);
});

test('server starts, serves the page, and stops cleanly', async t => {
  let died = false;
  const port = await pickPort(18080);
  const s = await startServer({ binary, workspace: tempDir(t), port, onExit: () => { died = true; } });
  assert.match(await (await fetch(s.origin)).text(), /<title>cowrite<\/title>/);
  // Only this app can open a file elsewhere; a request without its key cannot.
  const outside = path.join(tempDir(t), 'note.md');
  fs.writeFileSync(outside, 'hello');
  assert.ok((await s.open(outside)).postId);
  assert.equal(fs.readFileSync(outside, 'utf8'), 'hello');
  await assert.rejects(s.open(outside + '.zip'), /找不到/);
  const refused = await fetch(s.origin + '/api/opened', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: outside }),
  });
  assert.equal(refused.status, 403);
  const start = Date.now();
  await s.stop();
  assert.ok(Date.now() - start < 5000, 'stopped without being killed');
  await assert.rejects(fetch(s.origin));
  assert.equal(died, false);
});

test('a failed start reports why', async t => {
  const file = path.join(tempDir(t), 'file');
  fs.writeFileSync(file, '');
  const port = await pickPort(18180);
  await assert.rejects(startServer({ binary, workspace: file, port, onExit() {} }), /cowrite:/);
  await assert.rejects(startServer({ binary: file + '-none', workspace: file, port, onExit() {} }), /无法运行/);
});

test('server does not outlive a parent that crashes', async t => {
  const port = await pickPort(18280);
  const parent = spawn(process.execPath, ['-e', `
    require(${JSON.stringify(path.join(__dirname, '..', 'server.js'))}).startServer({
      binary: ${JSON.stringify(binary)}, workspace: ${JSON.stringify(tempDir(t))}, port: ${port}, onExit() {},
    }).then(() => console.log('up'));
  `], { stdio: ['ignore', 'pipe', 'inherit'] });
  await new Promise(r => parent.stdout.once('data', r));
  parent.kill('SIGKILL');
  for (let i = 0; i < 50; i++) {
    const up = await fetch(`http://127.0.0.1:${port}/api/health`).then(() => true, () => false);
    if (!up) return;
    await new Promise(r => setTimeout(r, 100));
  }
  assert.fail('server is still running');
});

test('settings survive a restart and ignore bad values', t => {
  const dir = tempDir(t), defaults = { workspace: path.join(dir, 'w'), port: 8080 };
  openSettings(dir, defaults).set({ port: 8081 });
  assert.equal(openSettings(dir, defaults).get('port'), 8081);
  fs.writeFileSync(path.join(dir, 'desktop.json'), '{"port":"x","workspace":"relative"}');
  const s = openSettings(dir, defaults);
  assert.equal(s.get('port'), 8080);
  assert.equal(s.get('workspace'), defaults.workspace);
});

test('every text of the desktop app has its English', t => {
  const used = new Set();
  for (const f of ['main.js', 'server.js']) {
    const src = fs.readFileSync(path.join(__dirname, '..', f), 'utf8');
    for (const [, s] of src.matchAll(/\bT\('((?:[^'\\]|\\.)*)'\)/g)) used.add(s.replaceAll('\\n', '\n'));
    for (const [, s] of src.matchAll(/\bT`([^`]*)`/g)) {
      let i = 0;
      used.add(s.replace(/\$\{(?:[^{}]|\{[^}]*\})*\}/g, () => `{${i++}}`).replaceAll('\\n', '\n'));
    }
    const rest = src.replace(/\bT\('(?:[^'\\]|\\.)*'\)|\bT`[^`]*`/g, '');
    assert.doesNotMatch(rest, /\p{Script=Han}/u, `${f} has Chinese outside T()`);
  }
  assert.deepEqual([...used].sort(), Object.keys(en).sort());
  t.after(() => setLanguage('zh'));
  assert.equal(T('文件'), '文件');
  setLanguage('en');
  assert.equal(T`端口 ${80} 及其后 50 个端口都被占用`, 'Port 80 and the 50 after it are all in use');
});
