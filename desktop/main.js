// The cowrite desktop app: a window around the local Go server.
//
// The page is the same one the browser version serves. It gets no Node
// access and no bridge into this process; everything native happens here.
const { app, BrowserWindow, Menu, dialog, screen, session, shell, systemPreferences } = require('electron');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pickPort, startServer } = require('./server');
const { openSettings } = require('./settings');
const { T, setLanguage } = require('./i18n');

const isMac = process.platform === 'darwin';
const exe = process.platform === 'win32' ? 'cowrite.exe' : 'cowrite';
const BINARY = app.isPackaged
  ? path.join(process.resourcesPath, 'server', exe)
  : path.join(__dirname, 'build', 'server', `${process.platform}-${process.arch}`, exe);

let settings, server, win;
let quitting = false;   // quitting the app, not only closing the window
let relaunch = false;
let stopped = false;

const ownURL = url => {
  try { return new URL(url).origin === server?.origin; } catch { return false; }
};

function openExternal(url) {
  // Only what belongs in a browser or mail app: a link in an article must
  // not be able to launch other programs or open local files.
  if (/^(https?|mailto):/i.test(url)) shell.openExternal(url).catch(() => {});
}

// ---- window --------------------------------------------------------------

function visibleBounds() {
  const b = settings.get('bounds');
  if (!b) return { width: 1360, height: 860 };
  // The monitor it was on may be gone.
  const a = screen.getDisplayMatching(b).workArea;
  const seen = b.x < a.x + a.width - 80 && b.x + b.width > a.x + 80 &&
    b.y >= a.y - 10 && b.y < a.y + a.height - 40;
  return seen ? b : { width: b.width, height: b.height };
}

function createWindow() {
  const w = new BrowserWindow({
    ...visibleBounds(),
    minWidth: 760, minHeight: 480,
    title: 'cowrite',
    backgroundColor: '#fcfbf8',
    ...(isMac ? { titleBarStyle: 'hiddenInset', trafficLightPosition: { x: 16, y: 15 } } : {}),
    show: false,
    webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false },
  });
  win = w;
  w.once('ready-to-show', () => w.show());
  if (isMac) {
    const syncFull = on => w.webContents.executeJavaScript(
      `document.documentElement.classList.toggle('mac-fs', ${on}); 0`).catch(() => {});
    w.on('enter-full-screen', () => syncFull(true));
    w.on('leave-full-screen', () => syncFull(false));
  }

  // A page with unsaved text refuses to close and saves instead. A browser
  // would show a prompt; Electron just does nothing, so closing is retried
  // until the save is through.
  let closing = false, tries = 0;
  w.on('close', () => { closing = true; settings.set({ bounds: w.getNormalBounds() }); });
  w.webContents.on('will-prevent-unload', () => {
    if (!closing) return;
    closing = false;
    if (++tries <= 10) {
      setTimeout(() => { if (!w.isDestroyed()) w.close(); }, 200);
      return;
    }
    tries = 0;
    const choice = dialog.showMessageBoxSync(w, {
      type: 'warning',
      message: T('还有内容没保存'),
      detail: T('自动保存没有成功。返回后可以查看原因，或先把内容复制出来。'),
      buttons: [T('返回编辑'), T('放弃改动并关闭')],
      defaultId: 0, cancelId: 0,
    });
    if (choice === 1) w.destroy();
    else quitting = relaunch = false;
  });
  w.on('closed', () => {
    if (win === w) win = null;
    if (quitting) app.quit();
  });

  w.webContents.on('context-menu', (_e, p) => {
    const items = [];
    if (p.linkURL && !ownURL(p.linkURL)) {
      items.push({ label: T('在浏览器中打开链接'), click: () => openExternal(p.linkURL) });
    }
    if (p.isEditable) {
      items.push({ role: 'cut', label: T('剪切') }, { role: 'copy', label: T('复制') },
        { role: 'paste', label: T('粘贴') }, { role: 'selectAll', label: T('全选') });
    } else if (p.selectionText) {
      items.push({ role: 'copy', label: T('复制') });
    }
    if (items.length) Menu.buildFromTemplate(items).popup({ window: w });
  });

  w.loadURL(server.origin + '/');
}

function showWindow() {
  if (!server) return;
  if (!win) return createWindow();
  if (win.isMinimized()) win.restore();
  win.show();
  win.focus();
}

// Applies to every page the app creates.
app.on('web-contents-created', (_e, contents) => {
  contents.setWindowOpenHandler(({ url }) => {
    if (ownURL(url)) {
      const u = new URL(url);
      if (/^\/api\/posts\/[^/]+\/export$/.test(u.pathname) && u.searchParams.get('format') === 'pdf') {
        exportPDF(url);
      }
      // The page can ask for the dialog, but never name a file.
      if (u.pathname === '/desktop/open-file') pickAndOpen(false);
      if (u.pathname === '/desktop/open-folder') pickAndOpen(true);
      if (u.pathname === '/desktop/language') changeLanguage(u.searchParams.get('set'));
    } else {
      openExternal(url);
    }
    return { action: 'deny' };
  });
  // Links in the preview would otherwise replace the page they are in.
  contents.on('will-frame-navigate', e => {
    if (ownURL(e.url) || e.url === 'about:srcdoc') return;
    e.preventDefault();
    openExternal(e.url);
  });
  contents.on('will-attach-webview', e => e.preventDefault());
});

async function exportPDF(url) {
  // Without JavaScript the page does not open its own print dialog.
  const page = new BrowserWindow({
    show: false,
    webPreferences: { sandbox: true, javascript: false },
  });
  try {
    await page.loadURL(url);
    const name = page.webContents.getTitle().replace(/[\\/:*?"<>|\n]/g, '-').slice(0, 80).trim() || 'untitled';
    const data = await page.webContents.printToPDF({ printBackground: true, preferCSSPageSize: true, pageSize: 'A4' });
    const options = {
      defaultPath: path.join(app.getPath('downloads'), name + '.pdf'),
      filters: [{ name: 'PDF', extensions: ['pdf'] }],
    };
    const { filePath } = await (win ? dialog.showSaveDialog(win, options) : dialog.showSaveDialog(options));
    if (filePath) await fs.promises.writeFile(filePath, data);
  } catch (err) {
    dialog.showErrorBox(T('导出 PDF 失败'), String(err.message || err));
  } finally {
    page.destroy();
  }
}

// ---- permissions ---------------------------------------------------------

// The editor records speech and writes the clipboard; nothing else is granted.
const ALLOWED = new Set(['media', 'clipboard-sanitized-write', 'fullscreen']);

function setupPermissions() {
  const ses = session.defaultSession;
  ses.setPermissionCheckHandler((_wc, permission, origin, details) =>
    ALLOWED.has(permission) && ownURL(origin) && details.mediaType !== 'video');
  ses.setPermissionRequestHandler(async (_wc, permission, done, details) => {
    if (!ALLOWED.has(permission) || !ownURL(details.requestingUrl)) return done(false);
    if (permission !== 'media') return done(true);
    if (details.mediaTypes?.includes('video')) return done(false);
    if (!isMac) return done(true);
    const ok = await systemPreferences.askForMediaAccess('microphone').catch(() => false);
    if (!ok) {
      dialog.showMessageBox({
        type: 'info', message: T('没有麦克风权限'),
        detail: T('在「系统设置 → 隐私与安全性 → 麦克风」里允许 cowrite，然后重新打开。'),
      });
    }
    done(ok);
  });
}

// ---- menu ----------------------------------------------------------------

async function click(selector) {
  showWindow();
  // Not while a dialog is open: the page's own buttons are blocked then too.
  await win?.webContents.executeJavaScript(
    `document.querySelector('dialog[open]') || document.querySelector(${JSON.stringify(selector)})?.click(); 0`,
    true).catch(() => {});
}

// The article keeps its own history (undo.js in the page). Anywhere else,
// such as a title or a search box, the browser's undo does.
async function undo(which) {
  const contents = win?.webContents;
  const left = await contents?.executeJavaScript(
    `dispatchEvent(new CustomEvent('cowrite-undo', { detail: '${which}', cancelable: true }))`).catch(() => false);
  if (left) contents[which]();
}

function restart() {
  relaunch = true;
  app.quit();
}

// ---- opening files -------------------------------------------------------

const TEXT_FILE = /\.(md|markdown|txt)$/i;

async function pickAndOpen(folder) {
  const options = folder
    ? { title: T('打开文件夹'), message: T('直接编辑里面的 Markdown 文件，不会复制'), properties: ['openDirectory'] }
    : {
      title: T('打开文件'), message: T('直接编辑原文件，不会复制'),
      properties: ['openFile', 'multiSelections'],
      filters: [{ name: T('Markdown 和文本'), extensions: ['md', 'markdown', 'txt'] }],
    };
  showWindow();
  const { filePaths } = await (win ? dialog.showOpenDialog(win, options) : dialog.showOpenDialog(options));
  await openFiles(filePaths);
}

// Files asked for before the server is up, as when one is double-clicked to
// start the app.
let waiting = [];

async function openFiles(files) {
  if (!files.length) return;
  if (!server) { waiting.push(...files); return; }
  let last = null;
  const failed = [];
  for (const file of files) {
    try { last = await server.open(file); } catch (err) { failed.push(inPageLanguage(err.message).then(why => `${file}\n${why}`)); }
  }
  if (last) await showOpened(last);
  if (failed.length) dialog.showErrorBox(T('有文件没能打开'), (await Promise.all(failed)).join('\n\n'));
}

// The server speaks Chinese; the page has the English for what it says.
async function inPageLanguage(text) {
  const said = await win?.webContents.executeJavaScript(
    `import('/i18n.js').then(m => m.fromServer(${JSON.stringify(text)}))`).catch(() => null);
  return said || text;
}

async function showOpened(opened) {
  showWindow();
  const page = win.webContents;
  if (page.isLoadingMainFrame()) await new Promise(r => page.once('did-finish-load', r));
  await page.executeJavaScript(
    `dispatchEvent(new CustomEvent('cowrite-opened', { detail: ${JSON.stringify(opened)} })); 0`).catch(() => {});
}

// On Windows and Linux, files to open arrive on the command line.
const filesIn = (argv, cwd) => argv.slice(1)
  .filter(a => !a.startsWith('-') && TEXT_FILE.test(a)).map(a => path.resolve(cwd, a));

async function changeWorkspace() {
  const { filePaths: [dir] } = await dialog.showOpenDialog({
    title: T('选择文章目录'),
    message: T('选择存放文章的目录'),
    defaultPath: settings.get('workspace'),
    properties: ['openDirectory', 'createDirectory'],
  });
  if (!dir || dir === settings.get('workspace')) return;
  const { response } = await dialog.showMessageBox({
    type: 'question',
    message: T('切换文章目录？'),
    detail: T`${dir}\n\ncowrite 会在里面建 posts/ 和 .cowrite/，然后重新打开。原目录里的文章不会移动。`,
    buttons: [T('切换并重新打开'), T('取消')], defaultId: 0, cancelId: 1,
  });
  if (response !== 0) return;
  settings.set({ workspace: dir });
  restart();
}

// The one chosen in the page, or else the system's, as the page does it.
function useLanguage() {
  setLanguage(settings.get('language') || (app.getLocale().toLowerCase().startsWith('zh') ? 'zh' : 'en'));
  Menu.setApplicationMenu(buildMenu());
}

function changeLanguage(to) {
  settings.set({ language: ['zh', 'en'].includes(to) ? to : undefined });
  useLanguage();
}

function buildMenu() {
  const openPath = dir => async () => {
    const err = await shell.openPath(dir);
    if (err) dialog.showErrorBox(T('打不开目录'), `${dir}\n${err}`);
  };
  const workspace = settings.get('workspace');
  const settingsItem = { label: T('设置…'), accelerator: 'CmdOrCtrl+,', click: () => click('#aiSettings') };
  return Menu.buildFromTemplate([
    ...(isMac ? [{
      label: 'cowrite',
      submenu: [
        { role: 'about', label: T('关于 cowrite') }, { type: 'separator' },
        settingsItem, { type: 'separator' },
        { role: 'hide', label: T('隐藏 cowrite') }, { role: 'hideOthers', label: T('隐藏其他') },
        { role: 'unhide', label: T('全部显示') }, { type: 'separator' },
        { role: 'quit', label: T('退出 cowrite') },
      ],
    }] : []),
    {
      label: T('文件'),
      submenu: [
        { label: T('新建文章'), accelerator: 'CmdOrCtrl+N', click: () => click('#new') },
        { label: T('新建文件夹…'), accelerator: 'CmdOrCtrl+Shift+N', click: () => click('#newFolder') },
        { label: T('打开文件…'), accelerator: 'CmdOrCtrl+O', click: () => pickAndOpen(false) },
        { label: T('打开文件夹…'), accelerator: 'CmdOrCtrl+Shift+O', click: () => pickAndOpen(true) },
        { type: 'separator' },
        { label: T('导入文件…'), click: () => click('#importFiles') },
        { label: T('导入文件夹…'), click: () => click('#importFolder') },
        { type: 'separator' },
        { label: T('导出…'), accelerator: 'CmdOrCtrl+Shift+E', click: () => click('#export') },
        { label: T('发布…'), click: () => click('#pub') },
        { type: 'separator' },
        { label: T('打开文章目录'), click: openPath(path.join(workspace, 'posts')) },
        { label: T('更换文章目录…'), click: changeWorkspace },
        { type: 'separator' },
        ...(isMac ? [{ role: 'close', label: T('关闭窗口') }]
          : [settingsItem, { type: 'separator' }, { role: 'quit', label: T('退出') }]),
      ],
    },
    {
      label: T('编辑'),
      submenu: [
        { label: T('撤销'), accelerator: 'CmdOrCtrl+Z', click: () => undo('undo') },
        { label: T('重做'), accelerator: isMac ? 'Cmd+Shift+Z' : 'Ctrl+Y', click: () => undo('redo') },
        { type: 'separator' },
        { role: 'cut', label: T('剪切') }, { role: 'copy', label: T('复制') }, { role: 'paste', label: T('粘贴') },
        { role: 'pasteAndMatchStyle', label: T('粘贴为纯文本') }, { role: 'selectAll', label: T('全选') },
      ],
    },
    {
      label: T('显示'),
      submenu: [
        { label: T('显示 / 隐藏预览'), click: () => click('#toggle') }, { type: 'separator' },
        { role: 'resetZoom', label: T('实际大小') }, { role: 'zoomIn', label: T('放大') },
        { role: 'zoomOut', label: T('缩小') }, { type: 'separator' },
        { role: 'togglefullscreen', label: T('全屏') },
      ],
    },
    { role: 'windowMenu', label: T('窗口') },
    {
      role: 'help', label: T('帮助'),
      submenu: [
        { label: T('打开日志目录'), click: openPath(path.join(workspace, '.cowrite', 'logs')) },
        { role: 'toggleDevTools', label: T('开发者工具') },
      ],
    },
  ]);
}

// ---- lifecycle -----------------------------------------------------------

async function launchServer() {
  const port = await pickPort(settings.get('port'));
  server = await startServer({
    binary: BINARY, workspace: settings.get('workspace'), port, onExit: serverDied,
  });
  if (port !== settings.get('port')) settings.set({ port });
}

// The window stays open: it holds whatever was typed since the last save,
// and saves again by itself once the server is back.
async function serverDied(stderr) {
  const { port } = server;
  for (;;) {
    const { response } = await dialog.showMessageBox({
      type: 'error', message: T('写作服务意外停止'),
      detail: T('重新启动后，没保存的内容会自动再保存一次。\n\n') + stderr.slice(-600),
      buttons: [T('重新启动'), T('退出')], defaultId: 0, cancelId: 0,
    });
    if (response === 1) return app.quit();
    try {
      // Same port, or the open page could not reach it.
      server = await startServer({
        binary: BINARY, workspace: settings.get('workspace'), port, onExit: serverDied,
      });
      return;
    } catch (err) {
      stderr = err.message;
    }
  }
}

async function start() {
  settings = openSettings(app.getPath('userData'),
    { workspace: path.join(os.homedir(), 'cowrite'), port: 8080 });
  useLanguage();
  setupPermissions();
  for (;;) {
    try {
      await launchServer();
      break;
    } catch (err) {
      const choice = dialog.showMessageBoxSync({
        type: 'error', message: T('cowrite 启动失败'),
        detail: T`文章目录：${settings.get('workspace')}\n\n${String(err.message).slice(-1000)}`,
        buttons: [T('重试'), T('更换文章目录…'), T('退出')], defaultId: 0, cancelId: 2,
      });
      if (choice === 2) return app.quit();
      if (choice === 1) {
        const [dir] = dialog.showOpenDialogSync({ properties: ['openDirectory', 'createDirectory'] }) || [];
        if (dir) {
          settings.set({ workspace: dir });
          Menu.setApplicationMenu(buildMenu());
        }
      }
    }
  }
  createWindow();
  openFiles([...waiting.splice(0), ...filesIn(process.argv, process.cwd())]);
}

// A second copy would run a second server on the same files.
if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on('second-instance', (_e, argv, cwd) => {
    showWindow();
    openFiles(filesIn(argv, cwd));
  });
  app.on('open-file', (e, file) => {
    e.preventDefault();
    openFiles([file]);
  });
  app.on('activate', showWindow);
  app.on('before-quit', () => { quitting = true; });
  app.on('window-all-closed', () => { if (!isMac || quitting) app.quit(); });
  // Windows are closed by now, so their last save has reached the server.
  app.on('will-quit', e => {
    if (stopped) return;
    e.preventDefault();
    Promise.resolve(server?.stop()).finally(() => {
      stopped = true;
      if (relaunch) app.relaunch();
      app.quit();
    });
  });
  app.whenReady().then(start);
}
