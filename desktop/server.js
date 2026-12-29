// Runs the cowrite Go server as a child process of the desktop app.
const { spawn } = require('node:child_process');
const { randomBytes } = require('node:crypto');
const http = require('node:http');
const net = require('node:net');
const { T } = require('./i18n');

const HOST = '127.0.0.1';
const START_TIMEOUT = 30000; // the first index of a large workspace takes a while
const STOP_TIMEOUT = 7000;   // the server gives open requests 5s to finish

function portFree(port) {
  return new Promise(resolve => {
    const probe = net.createServer();
    probe.once('error', () => resolve(false));
    probe.listen({ port, host: HOST, exclusive: true }, () => probe.close(() => resolve(true)));
  });
}

// The port is kept stable where possible: the page's preferences are stored
// per address, and the browser extension is paired with a port.
async function pickPort(preferred) {
  for (let port = preferred; port < preferred + 50 && port <= 65535; port++) {
    if (await portFree(port)) return port;
  }
  throw new Error(T`端口 ${preferred} 及其后 50 个端口都被占用`);
}

function healthy(port) {
  return new Promise(resolve => {
    const req = http.get({ host: HOST, port, path: '/api/health', timeout: 1000 }, res => {
      res.resume();
      resolve(res.statusCode === 200);
    });
    req.on('timeout', () => req.destroy());
    req.on('error', () => resolve(false));
  });
}

const sleep = ms => new Promise(r => setTimeout(r, ms));

// Starts the server and resolves once it answers. onExit is called if it
// later stops without stop() having been called.
async function startServer({ binary, workspace, port, onExit }) {
  // Lets this app, and not the page, open files outside the workspace.
  const key = randomBytes(24).toString('hex');
  const child = spawn(binary,
    ['--exit-with-stdin', '--host', HOST, '--port', String(port), '--workspace', workspace],
    {
      stdio: ['pipe', 'ignore', 'pipe'], windowsHide: true,
      env: { ...process.env, COWRITE_DESKTOP_KEY: key },
    });

  let stopping = false, ready = false, stderr = '', spawnError = null;
  child.stderr.setEncoding('utf8');
  child.stderr.on('data', d => { stderr = (stderr + d).slice(-4000); });
  child.stdin.on('error', () => {}); // the server is already gone
  const exited = new Promise(resolve => {
    child.once('error', err => { spawnError = err; resolve(); });
    child.once('exit', () => resolve());
  });
  let gone = false;
  exited.then(() => {
    gone = true;
    if (ready && !stopping) onExit(stderr);
  });

  async function stop() {
    stopping = true;
    if (gone) return;
    child.stdin.end();
    const kill = setTimeout(() => child.kill('SIGKILL'), STOP_TIMEOUT);
    await exited;
    clearTimeout(kill);
  }

  async function open(file) {
    const res = await fetch(`http://${HOST}:${port}/api/opened`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cowrite-Desktop': key },
      body: JSON.stringify({ path: file }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || res.statusText);
    return data;
  }

  const deadline = Date.now() + START_TIMEOUT;
  while (!gone && Date.now() < deadline) {
    // Checked again after the answer: it only counts if our own process is
    // still there to have given it.
    if (await healthy(port) && !gone) {
      ready = true;
      return { origin: `http://${HOST}:${port}`, port, stop, open };
    }
    await Promise.race([exited, sleep(100)]);
  }
  if (!gone) {
    await stop();
    throw new Error(T('写作服务启动超时\n') + stderr);
  }
  throw new Error(spawnError ? T`无法运行 ${binary}：${spawnError.message}`
    : stderr.trim() || T('写作服务启动后立即退出'));
}

module.exports = { pickPort, startServer };
