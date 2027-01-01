// Around the articles: the sidebar, quick switcher, organizing the tree,
// trash, templates, properties and the publishing board.

import * as app from './app.js';
import { T, fromServer, locale } from './i18n.js';
import { choose, el, icon, isMod, place, pointRect, showMenu, toggleSetting, widthHandle } from './ui.js';

const { $, api, ask, askInput, confirmPublish, hooks, PLATFORMS, listEl, toast, POSTS_ROOT } = app;
const nameOf = path => path.split(/[\\/]/).pop();
const stem = name => name.replace(/\.[^.]+$/, '');
const parentOf = path => path.replace(/[\\/][^\\/]*$/, '');
const slashed = path => path.replaceAll('\\', '/');
const post = id => app.allPosts.find(p => p.id === id);
const titleOf = p => p.title || T('无标题');
const day = t => new Date(t * 1000).toLocaleDateString(locale);

// Runs something that may fail, and says why if it does.
async function attempt(fn) {
  try { await fn(); return true; } catch (err) { toast(err.message); return false; }
}

// ---- 侧栏与右栏 ---------------------------------------------------------

widthHandle($('#sideResize'), { key: 'cw.side', name: '--side', min: 200, max: () => 480 });
toggleSetting($('#sideToggle'), 'cw.noside', 'noside', false);
$('#sideCollapse')?.addEventListener('click', () => $('#sideToggle').click());

const sidebarEl = $('#sidebar');
$('#sideSearchBtn')?.addEventListener('click', () => {
  const open = !sidebarEl.classList.contains('search-open');
  if (open) {
    sidebarEl.classList.add('search-open');
    app.searchEl.focus();
    app.searchEl.select();
  } else {
    if (app.searchEl.value) {
      app.searchEl.value = '';
      app.refreshList();
    }
    if (app.listView === 'tree') sidebarEl.classList.remove('search-open');
  }
});
app.searchEl.addEventListener('keydown', e => {
  if (e.key !== 'Escape' || e.isComposing) return;
  if (app.searchEl.value) {
    e.preventDefault();
    app.searchEl.value = '';
    app.refreshList();
  } else if (app.listView === 'tree') {
    sidebarEl.classList.remove('search-open');
    app.searchEl.blur();
  }
});

$('#footJump')?.addEventListener('click', () => palette());
if (!/Mac/.test(navigator.platform)) {
  const k = $('#footJumpKey'), ico = $('#footJump .ico');
  if (k) k.textContent = 'Ctrl K';
  if (ico) ico.style.display = 'none';
}

const partnerToggle = $('#partnerToggle');
if (partnerToggle) {
  const setPartner = hidden => {
    document.body.classList.toggle('nopartner', hidden);
    partnerToggle.setAttribute('aria-pressed', String(!hidden));
    localStorage.setItem('cw.nopartner', hidden ? '1' : '0');
  };
  partnerToggle.onclick = () => setPartner(!document.body.classList.contains('nopartner'));
  $('#partnerHide')?.addEventListener('click', () => setPartner(true));
  setPartner(localStorage.getItem('cw.nopartner') === '1');
}
if ($('#partnerResize')) {
  widthHandle($('#partnerResize'), { key: 'cw.partner', name: '--partner-w', min: 240, max: () => 460, right: true });
}

// ---- 面包屑 -------------------------------------------------------------

const STAGE_LABELS = { draft: T('草稿'), ready: T('待发布'), sent: T('待确认'), published: T('已发布') };

function drawCrumbs() {
  const p = app.current && post(app.current.id);
  const box = $('#crumbs');
  const pill = $('#docStage');
  if (!p) {
    box.replaceChildren();
    if (pill) pill.hidden = true;
    return;
  }
  const dirs = app.treePath(p).filter(d => d.path !== POSTS_ROOT);
  box.replaceChildren(...dirs.flatMap(d => {
    const page = app.pageAt(d.path);
    const b = el('button', { type: 'button', textContent: app.dirTitle(d), title: page ? T('打开') : T('在目录中显示') });
    b.onclick = () => page ? app.open(page.id) : showInTree(p);
    return [b, el('span', { textContent: '/' })];
  }), el('strong', { textContent: titleOf(p), title: p.path }));
  if (pill) {
    const st = p.stage || 'draft';
    pill.textContent = STAGE_LABELS[st] || STAGE_LABELS.draft;
    pill.dataset.stage = st;
    pill.hidden = false;
  }
}
for (const name of ['opened', 'left', 'list']) hooks.addEventListener(name, drawCrumbs);
$('#docStage')?.addEventListener('click', e => {
  const p = app.current && post(app.current.id);
  if (!p) return;
  showMenu(e.currentTarget.getBoundingClientRect(), [
    ...STAGES.map(([s, label]) => ({
      label: (p.stage === s ? '✓ ' : '') + label,
      icon: 'board',
      run: () => setStage(p, s),
    })),
    null,
    { label: T('打开发布看板…'), icon: 'send', run: () => $('#pub').click() },
  ]);
});

function showInTree(p) {
  if (document.body.classList.contains('noside')) $('#sideToggle').click();
  for (const d of app.treePath(p)) app.setExpanded(d.path, true);
  $('#listView [data-view="tree"]').click();
}

// ---- 快速跳转 -----------------------------------------------------------

let recent = [];
try { recent = JSON.parse(localStorage.getItem('cw.recent')) || []; } catch { /* start afresh */ }
hooks.addEventListener('opened', () => {
  if (!app.current) return;
  recent = [app.current.id, ...recent.filter(id => id !== app.current.id)].slice(0, 12);
  localStorage.setItem('cw.recent', JSON.stringify(recent));
});
hooks.addEventListener('moved', ({ ids }) => {
  recent = recent.map(id => ids[id] || id);
  localStorage.setItem('cw.recent', JSON.stringify(recent));
});

const press = sel => () => $(sel).click();
const COMMANDS = [
  [T('新建文章'), 'plus', 'new xinjian', () => app.newPost()],
  [T('从模板新建…'), 'file', 'template moban', () => chooseTemplate()],
  [T('新建文件夹'), 'folder', 'folder wenjianjia', () => makeFolder(POSTS_ROOT)],
  [T('新建一级目录'), 'folder', 'section mulu yiji', () => makeFolder(POSTS_ROOT, true)],
  [T('打开或导入…'), 'folder', 'open import daoru', press('#add')],
  [T('发布看板'), 'board', 'board kanban', () => showBoard()],
  [T('回收站'), 'trash', 'trash huishouzhan', () => showTrash()],
  [T('收起 / 展开侧栏'), 'side', 'sidebar celan', press('#sideToggle')],
  [T('收起 / 展开本页目录'), 'toc', 'outline toc mulu dagang', press('#outlineToggle')],
  [T('格式工具栏'), 'brush', 'format geshi', press('#fmtToggle')],
  [T('分栏预览'), 'columns', 'preview yulan', press('#toggle')],
  [T('外观：字体和风格'), 'brush', 'appearance font theme waiguan ziti fengge peise', () => app.openSettings('look')],
  [T('开始 / 结束语音操作'), 'wave', 'voice yuyin caozuo huanxing', () => hooks.dispatchEvent(new Event('voice-session'))],
  [T('设置…'), 'sliders', 'settings shezhi ai skill mcp 语音 yuyin language yuyan', press('#aiSettings')],
];
const HERE = [
  [T('新建子页面'), 'plus', 'subpage ziyemian', () => newSubpage(post(app.current.id))],
  [T('从素材库插图…'), 'image', 'material sucai image tupian', () => pickBodyImage()],
  [T('选择文档分栏对照…'), 'columns', 'reference duizhao split fenlan', () => chooseReference()],
  [T('在文件管理器中显示'), 'folder', 'reveal finder explorer wenjian', () => revealPost(post(app.current.id))],
  [T('发布…'), 'send', 'publish fabu', press('#pub')],
  [T('导出…'), 'download', 'export daochu', press('#export')],
  [T('复制到公众号'), 'copy', 'wechat fuzhi gongzhonghao', press('#copy')],
  [T('版本历史…'), 'history', 'history lishi', press('#hist')],
  [T('移动到…'), 'folder', 'move yidong', () => moveTo(post(app.current.id))],
  [T('收藏 / 取消收藏'), 'star', 'favorite shoucang', () => favorite(post(app.current.id))],
];
const command = group => ([title, ic, keys, run]) => ({ group, title, icon: ic, keys, run });

const placeOf = p => app.treePath(p).map(app.dirTitle).join(' / ');
const postChoice = group => p => ({ group, title: titleOf(p), sub: placeOf(p), run: () => app.open(p.id) });

let searchTimer = 0;
export function palette(query = '') {
  choose(T('搜标题、正文或命令…'), (q, more) => {
    const commands = [
      ...(app.current ? HERE.map(command(T('当前文章'))) : []), ...COMMANDS.map(command(T('命令'))),
    ];
    clearTimeout(searchTimer);
    if (!q) {
      const list = [...new Set([...recent.map(post), ...app.allPosts])].filter(p => p && p.id !== app.current?.id);
      return [...list.slice(0, 7).map(postChoice(T('最近'))), ...commands];
    }
    const low = q.toLowerCase();
    const byTitle = app.allPosts.filter(p => titleOf(p).toLowerCase().includes(low) ||
      p.tags.some(t => t.toLowerCase().includes(low)) || nameOf(p.path).toLowerCase().includes(low));
    searchTimer = setTimeout(async () => {
      const hits = await api('GET', `/search?q=${encodeURIComponent(q)}`).catch(() => []);
      const seen = new Set(byTitle.map(p => p.id));
      more(hits.filter(h => !seen.has(h.postId)).slice(0, 20).map(h => ({
        group: T('正文里有'), title: h.title || T('无标题'), sub: h.snippet, run: () => app.open(h.postId),
      })));
    }, 150);
    return [
      ...byTitle.slice(0, 20).map(postChoice(T('文章'))),
      ...commands.filter(c => c.title.toLowerCase().includes(low) || c.keys.split(' ').some(k => k.startsWith(low))),
    ];
  }, query);
}
hooks.addEventListener('palette', () => palette());
$('#openPalette').onclick = () => palette();
if (!/Mac/.test(navigator.platform)) $('#openPalette').textContent = 'Ctrl K';

addEventListener('keydown', e => {
  if (!isMod(e) || e.shiftKey || e.defaultPrevented) return;
  if (e.key === '\\') {
    e.preventDefault();
    $('#sideToggle').click();
  } else if (e.key.toLowerCase() === 'k' && !document.querySelector('dialog[open]')) {
    e.preventDefault();
    palette();
  }
});

// ---- 整理目录 -----------------------------------------------------------

const isIn = (path, dir) => path === dir || path.startsWith(dir + '/');
const inPosts = path => isIn(path, POSTS_ROOT);
// The opened folder a path is shown in, the innermost if there are several.
const openedAt = path => app.openedFolders.filter(f => isIn(path, f.path))
  .sort((a, b) => b.path.length - a.path.length)[0];
const canHold = path => inPosts(path) || Boolean(openedAt(path));

// Every place something can be put: folders, and pages, which take it as a
// subpage. Those in the posts tree, or those in opened folders.
export function places(outside) {
  const all = new Set([...(outside ? app.openedFolders.map(f => f.path) : [POSTS_ROOT]),
    ...app.emptyFolders.filter(f => inPosts(f) !== outside)]);
  for (const p of app.allPosts) {
    if (Boolean(p.outside) !== outside || !canHold(app.subDir(p))) continue;
    all.add(app.subDir(p));
    for (const d of app.treePath(p)) all.add(d.path);
  }
  return [...all].map(path => ({ path, label: folderLabel(path) }))
    .sort((a, b) => a.label.localeCompare(b.label, 'zh-CN', { numeric: true }));
}
function folderLabel(path) {
  if (path === POSTS_ROOT) return T('最上层');
  const root = inPosts(path) ? null : openedAt(path);
  let at = root ? root.path : POSTS_ROOT;
  const names = path.slice(at.length + 1).split('/').filter(Boolean).map(name => {
    at += '/' + name;
    return app.dirTitle({ path: at, name });
  });
  return [...(root ? [root.name] : []), ...names].join(' / ');
}
const lastLabel = path => folderLabel(path).split(' / ').pop();

function choosePlace(placeholder, outside, leaveOut, run) {
  const all = places(outside).filter(p => !leaveOut(p.path));
  choose(placeholder, q => all.filter(p => p.label.toLowerCase().includes(q.toLowerCase()))
    .map(p => ({ title: p.label, icon: app.pageAt(p.path) ? 'file' : 'folder', run: () => run(p.path) })));
}

// What to say about the links that led to something moved.
const linkNote = r => (r.relinked ? T`，更新了 ${r.relinked} 篇里的链接` : '') +
  (r.linksLeft ? T('，有些链接没能更新') : '');

// Puts a page or a folder into dir, and beside another item there if spot
// says so: { name, after }.
export async function put(what, dir, spot) {
  const from = what.post ? slashed(parentOf(what.post.path)) : parentOf(what.folder);
  let name = nameOf(what.post ? what.post.path : what.folder);
  let moved;
  const was = app.namesIn(dir), names = from === dir ? was.filter(n => n !== name) : [...was];
  if (from !== dir) {
    if (!await attempt(async () => {
      moved = await app.moveFiles(() => what.post ? api('POST', `/posts/${what.post.id}/move`, { dir })
        : api('POST', '/folders/move', { path: what.folder, parent: dir, name }));
    }) || !moved) return;
    name = nameOf(moved.path);
    app.moveExpanded(what.post ? app.subDir(what.post) : what.folder, `${dir}/${what.post ? stem(name) : name}`);
  } else if (!spot) return;
  if (spot) {
    const at = names.indexOf(spot.name);
    names.splice(at < 0 ? names.length : at + (spot.after ? 1 : 0), 0, name);
    if (from === dir && names.join('/') === was.join('/')) return;
    await attempt(() => api('PUT', '/order', { dir, names }));
  }
  app.setExpanded(dir, true);
  await app.refreshList();
  if (from !== dir) toast(T`已移动到「${folderLabel(dir)}」${linkNote(moved)}`);
  return moved?.path;
}
async function resetOrder(dir) {
  if (await attempt(() => api('PUT', '/order', { dir, names: [] }))) await app.refreshList();
}
const resetItem = dir => app.order[dir]
  ? [{ label: T('恢复默认排序'), icon: 'ul', run: () => resetOrder(dir) }] : [];

function moveTo(p) {
  if (!p) return;
  if (p.outside && !app.openedFolders.length) { toast(T('先打开一个文件夹，才有地方可以移动')); return; }
  choosePlace(T`把「${titleOf(p)}」移动到…`, Boolean(p.outside),
    f => f === slashed(parentOf(p.path)) || isIn(f, app.subDir(p)), f => put({ post: p }, f));
}
export function newSubpage(p) {
  if (!p) return;
  if (p.outside) { toast(T('从别处打开的文件不能新建子页面')); return; }
  app.newPost(app.subDir(p));
}

async function renameFile(p) {
  const old = stem(nameOf(p.path));
  const name = await askInput(T('重命名文件（标题在正文里改）'), old);
  if (!name || name === old) return;
  if (!await attempt(async () => {
    const moved = await app.moveFiles(() => api('POST', `/posts/${p.id}/move`, { name }));
    if (!moved) return;
    app.moveExpanded(app.subDir(p), `${slashed(parentOf(p.path))}/${stem(nameOf(moved.path))}`);
    if (linkNote(moved)) toast(T('已重命名') + linkNote(moved));
  })) return;
  await app.refreshList();
}

// The row of a page or a folder. An article is also among the favorites.
const rowOf = key => listEl.querySelector(`[data-key="${CSS.escape(key)}"]`);

// Asks for a name right where it is shown. Clicking elsewhere takes it as
// well; only Escape does not.
const nameBox = el('div', { id: 'nameBox', className: 'menu', popover: 'auto' });
const nameInput = el('input', { type: 'text' });
nameBox.append(nameInput);
document.body.append(nameBox);
let naming = null;
function askName(row, value, run) {
  row.scrollIntoView({ block: 'nearest' });
  const r = row.getBoundingClientRect();
  naming = { value, run };
  nameInput.value = value;
  nameBox.style.width = Math.max(200, r.width - 24) + 'px';
  nameBox.showPopover();
  place(nameBox, { left: r.left + 20, top: r.bottom, bottom: r.top }, { gap: -3 });
  nameInput.focus();
  nameInput.select();
}
nameInput.onkeydown = e => {
  if (e.isComposing || (e.key !== 'Enter' && e.key !== 'Escape')) return;
  e.preventDefault();
  e.stopPropagation();
  if (e.key === 'Escape') naming = null;
  nameBox.hidePopover();
};
nameBox.addEventListener('beforetoggle', e => {
  if (e.newState === 'open' || !naming) return;
  const { value, run } = naming, name = nameInput.value.trim();
  naming = null;
  if (name && name !== value) run(name);
});

// Creates a folder at once, to be named where it appears.
async function makeFolder(parent, section = false) {
  let made;
  if (!await attempt(async () => {
    made = await api('POST', '/folders', { parent, name: section ? T('新目录') : T('新文件夹'), number: true, section });
  })) return;
  // Show it, whatever the list was showing.
  if (document.body.classList.contains('noside')) $('#sideToggle').click();
  if (section) app.setExpanded(made.path, true);
  else for (const d of app.treePath({ path: made.path, outside: !inPosts(made.path) })) app.setExpanded(d.path, true);
  app.applyListView('tree');
  app.searchEl.value = '';
  await app.refreshList();
  const row = rowOf(made.path);
  if (row) askName(row, nameOf(made.path), name => renameFolder(made.path, name));
}
$('#newFolder').onclick = () => makeFolder(POSTS_ROOT);

// Which folders are shown beside the articles, and in what order.
async function setSections(names) {
  await attempt(() => api('PUT', '/sections', { names }));
  await app.refreshList();
}
// Shows a folder at the top level, wherever it is now.
export async function toSection(path) {
  let at = path;
  if (parentOf(path) !== POSTS_ROOT && !await attempt(async () => {
    at = (await app.moveFiles(() => api('POST', '/folders/move', { path, parent: POSTS_ROOT, name: nameOf(path) })))?.path;
  }) || !at) return;
  app.moveExpanded(path, at);
  app.setExpanded(at, true);
  await setSections([...app.sections, nameOf(at)]);
  return at;
}

// Resolves to where the folder is now, if that worked.
export async function renameFolder(path, name) {
  let moved;
  if (!await attempt(async () => {
    moved = await app.moveFiles(() => api('POST', '/folders/move', { path, parent: parentOf(path), name }));
    if (!moved) return;
    app.moveExpanded(path, moved.path);
    if (linkNote(moved)) toast(T('已重命名') + linkNote(moved));
  })) return;
  await app.refreshList();
  return moved?.path;
}

// The tree shows titles, so that is what a page's name is.
export async function renamePost(p, title) {
  const request = () => api('PUT', `/posts/${p.id}/title`, { title });
  if (app.current?.id === p.id) {
    await app.changeFile(async () => {
      const changed = await request();
      // Typed on meanwhile, the next save finds out and asks.
      if (app.current?.id === p.id && !app.dirty) await app.showChanged(changed);
    });
  } else await attempt(request);
  await app.refreshList();
}

export async function favorite(p) {
  if (!p) return;
  await attempt(() => api('PUT', `/posts/${p.id}/mark`, { favorite: !p.favorite }));
  await app.refreshList();
}

export async function revealPost(p) {
  if (!p) return;
  await attempt(() => api('POST', `/posts/${p.id}/reveal`));
}

// ---- 文档标签栏与分栏对照 -----------------------------------------------

const tabsEl = $('#tabs'), refPane = $('#refPane'), refTitle = $('#refTitle'),
      refFrame = $('#refFrame');
let openTabs = [];
let refPostId = null;
try { openTabs = JSON.parse(localStorage.getItem('cw.tabs')) || []; } catch { openTabs = []; }

function saveTabs() {
  localStorage.setItem('cw.tabs', JSON.stringify(openTabs));
}

function drawTabs() {
  const existing = openTabs.filter(id => post(id));
  if (existing.length !== openTabs.length) { openTabs = existing; saveTabs(); }
  const curId = app.current?.id;
  if (curId && post(curId) && !openTabs.includes(curId)) {
    openTabs.push(curId);
    if (openTabs.length > 10) openTabs = openTabs.slice(-10);
    saveTabs();
  }
  tabsEl.hidden = openTabs.length < 2 && !refPostId;
  if (tabsEl.hidden) { tabsEl.replaceChildren(); return; }

  const nodes = openTabs.map(id => {
    const p = post(id);
    const active = id === curId;
    const pinned = id === refPostId;
    const tab = el('div', {
      className: 'doc-tab' + (active ? ' on' : '') + (pinned ? ' pinned' : ''),
      role: 'tab',
      tabIndex: 0,
      title: p.path,
    });
    tab.setAttribute('aria-selected', String(active));
    const name = el('span', { className: 'tab-name', textContent: titleOf(p) });
    const close = el('button', { type: 'button', className: 'tab-x', textContent: '×', title: T('关闭标签') });
    close.onclick = e => { e.stopPropagation(); closeTab(id); };
    tab.append(name, close);
    tab.onclick = () => { if (!active) app.open(id); };
    tab.onauxclick = e => { if (e.button === 1) { e.preventDefault(); closeTab(id); } };
    tab.onkeydown = e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); if (!active) app.open(id); } };
    tab.oncontextmenu = e => {
      e.preventDefault();
      showMenu(pointRect(e), [
        { label: pinned ? T('关闭分栏对照') : T('右侧分栏对照'), icon: 'columns',
          run: () => pinned ? closeReference() : openReference(id) },
        { label: T('在文件管理器中显示'), icon: 'folder', run: () => revealPost(p) },
        null,
        { label: T('关闭标签'), icon: 'eraser', run: () => closeTab(id) },
        ...(openTabs.length > 1 ? [{ label: T('关闭其他标签'), icon: 'eraser', run: () => {
          openTabs = [id];
          saveTabs();
          if (app.current?.id !== id) app.open(id);
          drawTabs();
        } }] : []),
      ]);
    };
    return tab;
  });

  const refBtn = el('button', {
    type: 'button',
    className: 'tab-act' + (refPostId ? ' on' : ''),
    title: refPostId ? T('关闭右侧分栏对照') : T('选择另一篇文档在右侧分栏对照'),
  });
  refBtn.innerHTML = icon('columns');
  refBtn.append(refPostId ? T('关闭对照') : T('对照'));
  refBtn.onclick = () => {
    if (refPostId) closeReference();
    else {
      const other = openTabs.find(id => id !== curId);
      if (other) openReference(other);
      else chooseReference();
    }
  };
  tabsEl.replaceChildren(...nodes, el('span', { className: 'tab-spacer' }), refBtn);
}

function closeTab(id) {
  const idx = openTabs.indexOf(id);
  if (idx < 0) return;
  openTabs.splice(idx, 1);
  saveTabs();
  if (refPostId === id) closeReference();
  if (app.current?.id === id) {
    const next = openTabs[idx] || openTabs[idx - 1];
    if (next) app.open(next);
    else app.leaveArticle();
  }
  drawTabs();
}

export async function openReference(id) {
  const p = post(id);
  if (!p) return;
  await attempt(async () => {
    const detail = await api('GET', `/posts/${id}`);
    const rendered = await api('POST', '/render', {
      body: detail.body || '',
      profile: 'preview',
      theme: app.theme,
      linkFor: id,
    });
    refPostId = id;
    refTitle.textContent = detail.title || titleOf(p);
    refFrame.srcdoc = `<!doctype html><html><head><meta charset="utf-8"><style>
      body{margin:0;padding:22px 24px 48px;background:#fff;color:#1a1f24;}
      ${rendered.css || ''}
    </style></head><body>${rendered.html || ''}</body></html>`;
    refPane.hidden = false;
    document.body.classList.add('has-ref');
    drawTabs();
  });
}

export function closeReference() {
  refPostId = null;
  refPane.hidden = true;
  refFrame.srcdoc = '';
  document.body.classList.remove('has-ref');
  drawTabs();
}

function chooseReference() {
  const list = (app.allPosts || []).filter(p => p.id !== app.current?.id);
  if (!list.length) { toast(T('没有其他文章可供对照')); return; }
  choose(T('选择一篇文章在右侧分栏对照…'), q => {
    const low = q.trim().toLowerCase();
    return list.filter(p => !low || titleOf(p).toLowerCase().includes(low) || p.path.toLowerCase().includes(low))
      .slice(0, 20)
      .map(p => ({ title: titleOf(p), sub: placeOf(p), icon: 'columns', run: () => openReference(p.id) }));
  });
}

$('#refClose').onclick = closeReference;
$('#refSwitch').onclick = () => {
  const id = refPostId;
  if (!id) return;
  const prev = app.current?.id;
  app.open(id);
  if (prev && prev !== id) openReference(prev);
  else closeReference();
};

hooks.addEventListener('opened', drawTabs);
hooks.addEventListener('left', drawTabs);
hooks.addEventListener('list', () => {
  if (refPostId && !post(refPostId)) closeReference();
  drawTabs();
});
hooks.addEventListener('moved', ({ ids }) => {
  openTabs = openTabs.map(id => ids[id] || id);
  if (refPostId && ids[refPostId]) refPostId = ids[refPostId];
  saveTabs();
  drawTabs();
});

function postMenu(p, rect, row) {
  const loose = p.outside && !openedAt(slashed(p.path));
  showMenu(rect, [
    { label: T('打开'), icon: 'file', run: () => app.open(p.id) },
    ...(p.id !== app.current?.id ? [{ label: T('右侧分栏对照'), icon: 'columns', run: () => openReference(p.id) }] : []),
    { label: p.favorite ? T('取消收藏') : T('收藏'), icon: 'star', run: () => favorite(p) },
    null,
    ...(p.outside ? [] : [{ label: T('新建子页面'), icon: 'plus', run: () => newSubpage(p) }]),
    ...resetItem(app.subDir(p)),
    { label: T('重命名'), icon: 'pen', run: () => askName(row, titleOf(p), title => renamePost(p, title)) },
    { label: T('重命名文件…'), icon: 'pen', run: () => renameFile(p) },
    { label: T('移动到…'), icon: 'folder', run: () => moveTo(p) },
    { label: T('在文件管理器中显示'), icon: 'folder', run: () => revealPost(p) },
    null,
    { label: T('从列表移除…'), icon: 'eraser', run: () => app.hidePost(p) },
    ...(loose ? [] : [{ label: T('删除'), icon: 'trash', danger: true, run: () => app.deletePost(p) }]),
  ]);
}

const addItems = path => [
  { label: T('新建文章'), icon: 'plus', run: () => app.newPost(path) },
  { label: T('新建文件夹'), icon: 'folder-plus', run: () => makeFolder(path) },
  { label: T('从模板新建…'), icon: 'file', run: () => chooseTemplate(path) },
];

// blank is for a click beside the rows, which is on no folder in particular.
function dirMenu(path, rect, blank = false) {
  const opened = app.openedFolders.find(f => f.path === path);
  const top = path === POSTS_ROOT || Boolean(opened), section = app.isSection(path);
  showMenu(rect, [
    ...addItems(path),
    ...(!top ? [
      null,
      { label: T('重命名'), icon: 'pen', run: () => askName(rowOf(path), nameOf(path), name => renameFolder(path, name)) },
      { label: T('移动到…'), icon: 'folder', run: () => choosePlace(T`把「${nameOf(path)}」移动到…`, !inPosts(path),
        f => isIn(f, path) || f === parentOf(path), f => put({ folder: path }, f)) },
      ...(section ? [{ label: T('放进「我的文章」'), icon: 'folder', run: () => setSections(app.sections.filter(n => n !== nameOf(path))) }]
        : inPosts(path) ? [{ label: T('设为一级目录'), icon: 'folder', run: () => toSection(path) }] : []),
    ] : []),
    ...resetItem(path),
    ...(opened || blank ? [] : [null, { label: T('删除'), icon: 'trash', danger: true,
      run: () => app.deleteFolder(path, path === POSTS_ROOT ? T('我的文章') : nameOf(path)) }]),
    ...(opened ? [null, { label: T('关闭文件夹（文件不会删除）'), icon: 'folder', run: () => app.closeFolder(opened) }] : []),
  ]);
}

listEl.addEventListener('click', e => {
  const act = e.target.closest('[data-act]');
  if (!act) return;
  const rect = act.getBoundingClientRect(), what = act.dataset.act;
  if (what === 'add') { makeFolder(POSTS_ROOT, true); return; }
  const item = act.closest('.item');
  if (item) {
    const p = post(item.dataset.id);
    if (what === 'new') newSubpage(p);
    else if (p) postMenu(p, rect, item);
    return;
  }
  const { path } = act.closest('.dir').dataset;
  if (what === 'new') app.newPost(path);
  else if (what === 'folder') makeFolder(path);
  else dirMenu(path, rect);
});
// With the arrow keys, as in other trees.
listEl.addEventListener('keydown', e => {
  const row = e.target.closest('[data-key]');
  const main = r => r.querySelector('.dir-name') || r;
  if (!row || e.target !== main(row) || e.altKey || e.ctrlKey || e.shiftKey || e.metaKey) return;
  const rows = [...listEl.querySelectorAll('[data-key]')], at = rows.indexOf(row);
  const fold = row.matches('.item') ? row.querySelector('button.fold') : main(row);
  const open = fold?.getAttribute('aria-expanded') === 'true';
  const p = row.dataset.id && post(row.dataset.id);
  if (e.key === 'ArrowDown' || (e.key === 'ArrowRight' && open)) rows[at + 1] && main(rows[at + 1]).focus();
  else if (e.key === 'ArrowUp') rows[at - 1] && main(rows[at - 1]).focus();
  else if (e.key === 'ArrowRight') fold?.click();
  else if (e.key === 'ArrowLeft') {
    const up = row.dataset.dir !== undefined && rowOf(row.dataset.dir);
    if (open) fold.click();
    else if (up) main(up).focus();
  }
  else if (e.key === 'Delete' && p) app.deletePost(p);
  else if (e.key === 'Delete' && row.dataset.dir !== undefined) app.deleteFolder(row.dataset.path, row.dataset.name);
  else return;
  e.preventDefault();
});
listEl.addEventListener('contextmenu', e => {
  const item = e.target.closest('.item[data-id]'), dir = e.target.closest('.dir');
  if (item && post(item.dataset.id)) postMenu(post(item.dataset.id), pointRect(e), item);
  else if (dir?.dataset.path) dirMenu(dir.dataset.path, pointRect(e));
  else if (e.target === listEl && app.listView === 'tree') dirMenu(POSTS_ROOT, pointRect(e), true);
  else return;
  e.preventDefault();
});

// Dragging: onto a row puts it in there, a page taking it as a subpage;
// onto the edge between two rows puts it at that place.
let dragged = null;
const sideTrashDrop = $('#sideTrashDrop');
listEl.addEventListener('dragstart', e => {
  const row = e.target.closest?.('.item[data-key], .dir');
  if (!row) { dragged = null; return; }
  const { key, dir = POSTS_ROOT, name = nameOf(key) } = row.dataset;
  dragged = { key, dir, name, section: app.isSection(key), outside: !inPosts(dir), ...(row.dataset.id ? { post: post(row.dataset.id) } : { folder: row.dataset.path }) };
  if (sideTrashDrop) sideTrashDrop.hidden = false;
  e.dataTransfer.effectAllowed = 'move';
  e.dataTransfer.setData('text/plain', '');
});
function dropAt(e) {
  if (!dragged) return null;
  const row = e.target.closest('.dir, .item[data-key]');
  if (!row) {
    return e.target === listEl && !dragged.section && !dragged.outside && dragged.dir !== POSTS_ROOT ? { dir: POSTS_ROOT } : null;
  }
  const { key, dir, name } = row.dataset, r = row.getBoundingClientRect();
  const y = (e.clientY - r.top) / r.height;
  if (dragged.section) {   // these only change places
    const after = y > .5 || key === POSTS_ROOT;
    return key !== dragged.key && (key === POSTS_ROOT || app.isSection(key))
      ? { row, edge: after ? 'after' : 'before', beside: key, after } : null;
  }
  let to = { row, edge: 'into', dir: key };
  if (dir !== undefined && (y < .28 || y > .72)) {
    const after = y > .72, first = app.namesIn(key)[0];
    // Below an open folder or page is above the first thing in it.
    const open = row.querySelector('[aria-expanded]')?.getAttribute('aria-expanded') === 'true';
    to = after && open && first
      ? { row, edge: 'after', deeper: 1, dir: key, spot: { name: first, after: false } }
      : { row, edge: after ? 'after' : 'before', dir, spot: { name, after } };
  }
  if (!to.dir || !canHold(to.dir) || isIn(to.dir, dragged.key)) return null;
  if (inPosts(to.dir) === dragged.outside) return { apart: true };
  if (to.dir === dragged.dir && (!to.spot || to.spot.name === dragged.name)) return null;
  return to;
}
let marked = null;
function markDrop(to) {
  marked?.classList.remove('drop-into', 'drop-before', 'drop-after');
  marked = to?.row || null;
  marked?.classList.add('drop-' + to.edge);
  marked?.style.setProperty('--deeper', to.deeper || 0);
  listEl.classList.toggle('drop', Boolean(to && !to.row));
}
listEl.addEventListener('dragover', e => {
  const to = dropAt(e);
  markDrop(to?.apart ? null : to);
  if (to) e.preventDefault();
});
listEl.addEventListener('dragleave', e => { if (!listEl.contains(e.relatedTarget)) markDrop(null); });
listEl.addEventListener('drop', e => {
  const to = dropAt(e), what = dragged;
  markDrop(null);
  if (!to) return;
  e.preventDefault();
  if (to.beside) {
    const names = app.sections.filter(n => n !== what.name);
    names.splice(to.beside === POSTS_ROOT ? 0 : names.indexOf(nameOf(to.beside)) + (to.after ? 1 : 0), 0, what.name);
    setSections(names);
  } else if (to.apart) toast(T('「我的文章」和打开的文件夹之间不能直接移动'));
  else put(what, to.dir, to.spot);
});
listEl.addEventListener('dragend', () => {
  dragged = null;
  markDrop(null);
  if (sideTrashDrop) sideTrashDrop.hidden = true;
});
for (const bin of [$('#trashBtn'), sideTrashDrop].filter(Boolean)) {
  bin.addEventListener('dragover', e => {
    if (!dragged) return;
    e.preventDefault();
    bin.classList.add('drop-into');
  });
  for (const ev of ['dragleave', 'drop']) bin.addEventListener(ev, () => bin.classList.remove('drop-into'));
  bin.addEventListener('drop', e => {
    if (!dragged) return;
    e.preventDefault();
    const what = dragged;
    if (sideTrashDrop) sideTrashDrop.hidden = true;
    if (what.post) app.deletePost(what.post);
    else app.deleteFolder(what.folder, what.name);
  });
}

// ---- 模板 ---------------------------------------------------------------

const tplDlg = $('#tplDialog'), tplSearch = $('#tplSearch'), tplListEl = $('#tplList'),
      tplPreviewName = $('#tplPreviewName'), tplPreviewBody = $('#tplPreviewBody'),
      tplUseBtn = $('#tplUse'), tplDeleteBtn = $('#tplDelete');
const tplCache = new Map();
let tplAll = [], tplDir = '', tplPicked = null;

async function previewTemplate(t) {
  tplPicked = t;
  tplPreviewName.textContent = t ? t.label : '';
  tplUseBtn.disabled = !t;
  tplDeleteBtn.hidden = !t || t.builtin;
  for (const row of tplListEl.querySelectorAll('button.tpl-item')) {
    row.classList.toggle('on', row.dataset.name === t?.name);
  }
  if (!t) { tplPreviewBody.textContent = ''; return; }
  if (tplCache.has(t.name)) {
    tplPreviewBody.textContent = tplCache.get(t.name);
    return;
  }
  tplPreviewBody.textContent = T('加载中…');
  try {
    const r = await api('GET', `/templates/preview?name=${encodeURIComponent(t.name)}`);
    tplCache.set(t.name, r.body || '');
    if (tplPicked?.name === t.name) tplPreviewBody.textContent = r.body || '';
  } catch (err) {
    if (tplPicked?.name === t.name) tplPreviewBody.textContent = err.message;
  }
}

function drawTemplates() {
  const q = tplSearch.value.trim().toLowerCase();
  const filtered = tplAll.filter(t => !q || `${t.group} ${t.label} ${t.name}`.toLowerCase().includes(q));
  const groups = new Map();
  for (const t of filtered) {
    if (!groups.has(t.group)) groups.set(t.group, []);
    groups.get(t.group).push(t);
  }
  const nodes = [];
  for (const [group, items] of groups) {
    nodes.push(el('div', { className: 'tpl-group', textContent: group }));
    for (const t of items) {
      const b = el('button', {
        type: 'button',
        className: 'tpl-item' + (tplPicked?.name === t.name ? ' on' : ''),
        textContent: t.label,
      });
      b.dataset.name = t.name;
      b.onclick = () => previewTemplate(t);
      b.ondblclick = () => { tplDlg.close(); app.newPost(tplDir, t.name); };
      nodes.push(b);
    }
  }
  if (!nodes.length) {
    nodes.push(el('div', { className: 'dlg-note', textContent: T('没有匹配的模板') }));
  }
  tplListEl.replaceChildren(...nodes);
  if (!filtered.some(t => t.name === tplPicked?.name)) {
    previewTemplate(filtered[0] || null);
  }
}

export async function chooseTemplate(dir = '') {
  let list;
  if (!await attempt(async () => { list = await api('GET', '/templates'); })) return;
  tplDir = dir;
  tplCache.clear();
  for (const t of list) {
    t.group = fromServer(t.group) || T('我的模板');
    t.label = t.builtin ? fromServer(t.name) : t.name;
  }
  tplAll = list;
  tplPicked = null;
  tplSearch.value = '';
  drawTemplates();
  if (!tplDlg.open) tplDlg.showModal();
  tplSearch.focus();
}

tplSearch.oninput = drawTemplates;
tplUseBtn.onclick = () => {
  if (!tplPicked) return;
  const name = tplPicked.name;
  tplDlg.close();
  app.newPost(tplDir, name);
};
tplDeleteBtn.onclick = async () => {
  if (!tplPicked || tplPicked.builtin) return;
  const name = tplPicked.name;
  if (await attempt(() => api('DELETE', '/templates', { name }))) {
    toast(T('已移到回收站'));
    tplAll = tplAll.filter(t => t.name !== name);
    tplPicked = null;
    drawTemplates();
  }
};
$('#tplClose').onclick = () => tplDlg.close();
tplDlg.addEventListener('click', e => { if (e.target === tplDlg) tplDlg.close(); });
$('#tplBtn').onclick = () => chooseTemplate();
$('#saveTemplate').onclick = async () => {
  const p = app.current && post(app.current.id);
  if (!p) { toast(T('先打开一篇文章')); return; }
  if (!await app.flush()) return;
  const name = await askInput(T('存为模板，起个名字'), titleOf(p));
  if (!name) return;
  if (await attempt(() => api('POST', '/templates', { name, body: app.editor.value, tags: p.tags }))) toast(T('已存为模板'));
};

// ---- 回收站 -------------------------------------------------------------

const trashDlg = $('#trashDialog'), trashSearch = $('#trashSearch');
trashSearch.oninput = () => attempt(drawTrash);
export async function showTrash() {
  trashSearch.value = '';
  if (await attempt(drawTrash) && !trashDlg.open) trashDlg.showModal();
}
async function drawTrash() {
  const all = await api('GET', '/trash'), q = trashSearch.value.trim().toLowerCase();
  const list = all.filter(t => `${t.title}\n${t.path}`.toLowerCase().includes(q));
  $('#trashEmpty').disabled = !all.length;
  $('#trashList').replaceChildren(...list.map(t => {
    const row = el('div', { className: 'trash-row' });
    row.innerHTML = `${icon(t.folder ? 'folder' : 'file')}<div class="txt"><div class="n"></div><div class="d"></div></div>`;
    row.querySelector('.n').textContent = t.path === POSTS_ROOT ? T('我的文章') : t.title.replace(/^模板：/, () => T('模板：')) || T('无标题');
    row.querySelector('.d').textContent = T`${t.path} · ${day(t.deletedAt)}删除` + (t.pages ? T` · 含 ${t.pages} 篇` : '');
    const look = el('button', { type: 'button', textContent: T('查看') });
    look.onclick = () => attempt(async () => {
      const old = row.querySelector('pre');
      if (old) { old.remove(); return; }
      const { body } = await api('GET', `/trash/${t.id}`);
      row.append(el('pre', { className: 'tool-args', textContent: body || T('里面没有文章') }));
    });
    const back = el('button', { type: 'button', textContent: T('恢复') });
    back.onclick = () => attempt(async () => {
      const { postId } = await api('POST', `/trash/${t.id}/restore`);
      await app.refreshList();
      await drawTrash();
      toast(T('已恢复'));
      if (postId && !app.current) { trashDlg.close(); app.open(postId); }
    });
    const gone = el('button', { type: 'button', textContent: T('彻底删除'), className: 'danger' });
    gone.onclick = async () => {
      if (await ask(T`彻底删除「${t.title || T('无标题')}」？`, 
        t.folder || t.pages ? T('连同里面的所有文件从磁盘上删掉，不能恢复。') : T('文件会从磁盘上删掉，不能恢复。'),
        [['no', T('取消')], ['yes', T('彻底删除'), 'primary']]) !== 'yes') return;
      await attempt(() => api('DELETE', `/trash/${t.id}`));
      await attempt(drawTrash);
    };
    row.append(look, back, gone);
    return row;
  }));
  if (!list.length) $('#trashList').append(el('div', { className: 'dlg-note', textContent: all.length ? T('没有匹配的结果') : T('回收站是空的。') }));
}
$('#trashBtn').onclick = showTrash;
$('#trashClose').onclick = () => trashDlg.close();
$('#trashEmpty').onclick = () => attempt(async () => {
  const list = await api('GET', '/trash');
  if (await ask(T('清空回收站？'), T`${list.length} 项会从磁盘上删掉，不能恢复。`,
    [['no', T('取消')], ['yes', T('清空'), 'primary']]) !== 'yes') return;
  for (const t of list) await api('DELETE', `/trash/${t.id}`);
  await drawTrash();
});

// ---- 文章属性 -----------------------------------------------------------

const props = $('#props');
let meta = null, metaFor = null;

async function loadProps() {
  const cur = app.current;
  if (!cur) { meta = null; props.replaceChildren(); return; }
  try {
    const m = await api('GET', `/posts/${cur.id}/meta`);
    if (app.current !== cur) return;
    // Leave a field alone while it is being typed in.
    if (metaFor === cur && props.contains(document.activeElement)) return;
    meta = m;
    metaFor = cur;
    drawProps();
  } catch { /* the article itself reports what is wrong */ }
}

// What is noted about the article that is open: tags, cover and summary.
export async function readProps() {
  if (!meta || metaFor !== app.current) await loadProps();
  return metaFor === app.current ? meta : null;
}

// Resolves to whether it was saved. Files opened from outside stay as they
// are; the server keeps their cover and summary elsewhere.
export async function saveProps(change) {
  const cur = app.current;
  if (!meta || metaFor !== cur) await loadProps();
  if (!meta || metaFor !== cur) { toast(T('读取文章属性失败，请重试')); return false; }
  const next = { ...meta, ...change };
  const saved = await app.changeFile(async p => {
    if (p !== cur) return null;
    const { hash } = await api('PUT', `/posts/${p.id}/meta`, { ...next, baseHash: p.hash });
    p.hash = hash;
    return true;
  });
  if (app.current !== cur) return Boolean(saved);
  if (saved) meta = next;
  drawProps();
  if (saved) {
    app.refreshList();
    hooks.dispatchEvent(new Event('props'));
  }
  return Boolean(saved);
}

const coverInput = el('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp' });
coverInput.onchange = async () => {
  const file = coverInput.files[0], cur = app.current;
  coverInput.value = '';
  if (!file || !cur) return;
  await attempt(async () => {
    const cover = await app.uploadImage(cur.id, file, 'cover');
    if (app.current === cur) await saveProps({ cover });
  });
};

export const uploadCover = () => coverInput.click();
export const coverURL = (id, cover) => cover.includes('..')
  ? `/api/posts/${id}/files/?p=${encodeURIComponent(cover)}`
  : `/api/posts/${id}/files/` + cover.split('/').map(encodeURIComponent).join('/');

// ---- 图片与封面素材库（含裁切预览与文字封面生成） ------------------------

const matDlg = $('#materialDialog'), matTitle = $('#matTitle'), matTabs = $('#matTabs'),
      matGrid = $('#matGrid'), matHint = $('#matHint'), matStudio = $('#matStudio'),
      matCanvas = $('#matCanvas'), matOverlayTitle = $('#matOverlayTitle'),
      matRatios = $('#matRatios'), matStyles = $('#matStyles'),
      matUseRaw = $('#matUseRaw'), matApplyCover = $('#matApplyCover');
const matLibInput = el('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp' });
const matBodyLocalInput = el('input', { type: 'file', accept: 'image/*', multiple: true });

const COVER_RATIOS = {
  '16:9':   { w: 1200, h: 675 },
  '2.35:1': { w: 1200, h: 511 },
  '1:1':    { w: 1080, h: 1080 },
  '3:4':    { w: 1080, h: 1440 },
};

let materials = [], matGroup = 'all', matMode = 'cover';
let matPicked = null, matImg = null, matRatio = '16:9', matStyle = 'none';

function wrapCanvasLines(ctx, text, maxW, maxLines = 3) {
  const chars = [...text.trim()];
  if (!chars.length) return [];
  const lines = [];
  let line = '';
  for (const [i, ch] of chars.entries()) {
    if (ch === '\n') {
      lines.push(line);
      line = '';
      if (lines.length >= maxLines) break;
      continue;
    }
    const next = line + ch;
    if (ctx.measureText(next).width > maxW && line) {
      lines.push(line);
      line = ch;
      if (lines.length >= maxLines - 1) {
        // Fill last line with remaining text truncated by ellipsis.
        const rest = chars.slice(i).join('');
        let tail = '';
        for (const c of [...rest]) {
          if (ctx.measureText(tail + c + '…').width > maxW) break;
          tail += c;
        }
        lines.push(tail + (tail.length < rest.length ? '…' : ''));
        return lines;
      }
    } else {
      line = next;
    }
  }
  if (line && lines.length < maxLines) lines.push(line);
  return lines;
}

function drawCoverCanvas() {
  if (!matImg) return;
  const { w, h } = COVER_RATIOS[matRatio] || COVER_RATIOS['16:9'];
  matCanvas.width = w;
  matCanvas.height = h;
  const ctx = matCanvas.getContext('2d');
  // Center-crop source image to target aspect ratio.
  const srcRatio = matImg.naturalWidth / Math.max(1, matImg.naturalHeight);
  const dstRatio = w / h;
  let sx = 0, sy = 0, sw = matImg.naturalWidth, sh = matImg.naturalHeight;
  if (srcRatio > dstRatio) {
    sw = matImg.naturalHeight * dstRatio;
    sx = (matImg.naturalWidth - sw) / 2;
  } else {
    sh = matImg.naturalWidth / dstRatio;
    sy = (matImg.naturalHeight - sh) / 2;
  }
  ctx.drawImage(matImg, sx, sy, sw, sh, 0, 0, w, h);

  const text = matOverlayTitle.value.trim();
  if (!text || matStyle === 'none') return;

  const fontSize = Math.round(Math.min(w, h) * (matRatio === '2.35:1' ? 0.115 : 0.088));
  const lineH = Math.round(fontSize * 1.32);
  ctx.font = `700 ${fontSize}px -apple-system, "PingFang SC", "Microsoft YaHei", sans-serif`;
  ctx.textBaseline = 'middle';

  const padX = Math.round(w * 0.08);
  const maxW = w - padX * 2;
  const lines = wrapCanvasLines(ctx, text, maxW, 3);
  if (!lines.length) return;

  if (matStyle === 'band') {
    const grad = ctx.createLinearGradient(0, h * 0.35, 0, h);
    grad.addColorStop(0, 'rgba(15, 23, 42, 0)');
    grad.addColorStop(1, 'rgba(15, 23, 42, 0.82)');
    ctx.fillStyle = grad;
    ctx.fillRect(0, 0, w, h);
    ctx.fillStyle = '#ffffff';
    ctx.textAlign = 'left';
    ctx.shadowColor = 'rgba(0,0,0,0.35)';
    ctx.shadowBlur = 12;
    const baseY = h - Math.round(h * 0.11) - (lines.length - 1) * lineH;
    lines.forEach((l, i) => ctx.fillText(l, padX, baseY + i * lineH));
    ctx.shadowBlur = 0;
  } else if (matStyle === 'card') {
    const boxW = Math.min(w - padX * 1.4, Math.max(...lines.map(l => ctx.measureText(l).width)) + padX * 1.1);
    const boxH = lines.length * lineH + fontSize * 1.05;
    const bx = (w - boxW) / 2, by = (h - boxH) / 2;
    ctx.fillStyle = 'rgba(255, 255, 255, 0.86)';
    ctx.beginPath();
    ctx.roundRect(bx, by, boxW, boxH, 18);
    ctx.fill();
    ctx.fillStyle = '#0f172a';
    ctx.textAlign = 'center';
    const startY = by + (boxH - (lines.length - 1) * lineH) / 2;
    lines.forEach((l, i) => ctx.fillText(l, w / 2, startY + i * lineH));
  } else if (matStyle === 'dim') {
    ctx.fillStyle = 'rgba(15, 23, 42, 0.48)';
    ctx.fillRect(0, 0, w, h);
    ctx.fillStyle = '#ffffff';
    ctx.textAlign = 'center';
    ctx.shadowColor = 'rgba(0,0,0,0.4)';
    ctx.shadowBlur = 16;
    const startY = (h - (lines.length - 1) * lineH) / 2;
    lines.forEach((l, i) => ctx.fillText(l, w / 2, startY + i * lineH));
    ctx.shadowBlur = 0;
  }
}

function selectCoverMaterial(m) {
  matPicked = m;
  for (const c of matGrid.querySelectorAll('.mat-card')) {
    c.classList.toggle('on', c.dataset.id === m.id);
  }
  const img = new Image();
  img.onload = () => {
    if (matPicked?.id !== m.id) return;
    matImg = img;
    matStudio.hidden = false;
    drawCoverCanvas();
  };
  img.src = m.url;
}

async function applyRawCover(m) {
  const cur = app.current;
  if (!cur || !m) return;
  await attempt(async () => {
    const { path } = await api('POST', `/posts/${cur.id}/cover/material`, { id: m.id });
    if (app.current === cur && await saveProps({ cover: path })) {
      matDlg.close();
      toast(T('已设为封面'));
    }
  });
}

async function loadMaterials() {
  materials = await api('GET', '/materials');
  drawMaterials();
}

function drawMaterials() {
  const groups = ['all', '我的素材', ...new Set(materials.filter(m => m.builtin).map(m => m.group))];
  if (!groups.includes(matGroup)) matGroup = 'all';
  matTabs.replaceChildren(...groups.map(g => {
    const b = el('button', {
      type: 'button',
      className: g === matGroup ? 'on' : '',
      textContent: g === 'all' ? T('全部') : fromServer(g),
    });
    b.onclick = () => { matGroup = g; drawMaterials(); };
    return b;
  }));

  const shown = matGroup === 'all' ? materials : materials.filter(m => m.group === matGroup);
  if (!shown.length) {
    matGrid.replaceChildren(el('div', {
      className: 'mat-empty',
      textContent: T('还没有上传素材，点右上角「上传到素材库」添加。'),
    }));
    return;
  }

  matGrid.replaceChildren(...shown.map(m => {
    const card = el('div', { className: 'mat-card' + (matPicked?.id === m.id ? ' on' : '') });
    card.dataset.id = m.id;
    const pick = el('button', { type: 'button', className: 'mat-pick', title: fromServer(m.name) },
      el('img', { src: m.url, alt: fromServer(m.name), loading: 'lazy' }),
      el('span', { className: 'mat-name', textContent: fromServer(m.name) }));
    pick.onclick = async () => {
      const cur = app.current;
      if (!cur) return;
      if (matMode === 'body') {
        pick.disabled = true;
        await attempt(async () => {
          const { path } = await api('POST', `/posts/${cur.id}/images/material`, { id: m.id });
          if (app.current === cur) {
            matDlg.close();
            app.insertImagePath(path);
            toast(T('已插入图片'));
          }
        });
        pick.disabled = false;
        return;
      }
      selectCoverMaterial(m);
    };
    pick.ondblclick = () => { if (matMode === 'cover') applyRawCover(m); };
    card.append(pick);
    if (!m.builtin) {
      const del = el('button', { type: 'button', className: 'mat-del', textContent: '×', title: T('删除素材') });
      del.onclick = async e => {
        e.stopPropagation();
        await attempt(async () => {
          await api('DELETE', m.url.replace(/^\/api/, ''));
          if (matPicked?.id === m.id) { matPicked = null; matImg = null; matStudio.hidden = true; }
          await loadMaterials();
        });
      };
      card.append(del);
    }
    return card;
  }));
}

matRatios.addEventListener('click', e => {
  const b = e.target.closest('button[data-ratio]');
  if (!b) return;
  matRatio = b.dataset.ratio;
  for (const x of matRatios.querySelectorAll('button')) x.setAttribute('aria-pressed', String(x === b));
  drawCoverCanvas();
});

matStyles.addEventListener('click', e => {
  const b = e.target.closest('button[data-style]');
  if (!b) return;
  matStyle = b.dataset.style;
  for (const x of matStyles.querySelectorAll('button')) x.setAttribute('aria-pressed', String(x === b));
  if (matStyle !== 'none' && !matOverlayTitle.value.trim()) {
    const p = app.current && post(app.current.id);
    if (p?.title) matOverlayTitle.value = p.title;
  }
  drawCoverCanvas();
});

matOverlayTitle.addEventListener('input', () => {
  if (matOverlayTitle.value.trim() && matStyle === 'none') {
    matStyle = 'band';
    for (const x of matStyles.querySelectorAll('button')) {
      x.setAttribute('aria-pressed', String(x.dataset.style === matStyle));
    }
  }
  drawCoverCanvas();
});

matUseRaw.onclick = () => applyRawCover(matPicked);

matApplyCover.onclick = async () => {
  const cur = app.current;
  if (!cur || !matPicked || !matImg) return;
  if (matRatio === '16:9' && (matStyle === 'none' || !matOverlayTitle.value.trim())) {
    await applyRawCover(matPicked);
    return;
  }
  matApplyCover.disabled = true;
  await attempt(async () => {
    const blob = await new Promise(res => matCanvas.toBlob(res, 'image/jpeg', 0.92));
    if (!blob) throw new Error(T('生成封面失败'));
    const file = new File([blob], 'cover.jpg', { type: 'image/jpeg' });
    const cover = await app.uploadImage(cur.id, file, 'cover');
    if (app.current === cur && await saveProps({ cover })) {
      matDlg.close();
      toast(T('已生成并设为封面'));
    }
  });
  matApplyCover.disabled = false;
};

matLibInput.onchange = async () => {
  const file = matLibInput.files[0];
  matLibInput.value = '';
  if (!file) return;
  await attempt(async () => {
    const fd = new FormData();
    fd.append('image', file);
    const res = await fetch('/api/materials', { method: 'POST', body: fd });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(fromServer(data.error) || res.statusText);
    matGroup = '我的素材';
    await loadMaterials();
    toast(T('已加入素材库'));
  });
};

matBodyLocalInput.onchange = () => {
  const files = [...matBodyLocalInput.files];
  matBodyLocalInput.value = '';
  if (files.length) app.insertImages(files);
};

$('#matUploadLocal').onclick = () => {
  matDlg.close();
  if (matMode === 'body') matBodyLocalInput.click();
  else uploadCover();
};
$('#matUploadLib').onclick = () => matLibInput.click();
$('#matClose').onclick = () => matDlg.close();
matDlg.addEventListener('click', e => { if (e.target === matDlg) matDlg.close(); });

async function openMaterials(mode) {
  if (!app.current) { toast(T('先打开一篇文章')); return; }
  matMode = mode;
  matPicked = null;
  matImg = null;
  matStudio.hidden = true;
  matRatio = '16:9';
  matStyle = 'none';
  for (const x of matRatios.querySelectorAll('button')) x.setAttribute('aria-pressed', String(x.dataset.ratio === '16:9'));
  for (const x of matStyles.querySelectorAll('button')) x.setAttribute('aria-pressed', String(x.dataset.style === 'none'));
  const p = post(app.current.id);
  matOverlayTitle.value = p?.title || '';
  matTitle.textContent = mode === 'body' ? T('图片素材库') : T('封面素材库');
  matHint.textContent = mode === 'body'
    ? T('点击任意图片即可插入到当前光标位置；也可上传常用配图（如二维码、尾图）反复使用。')
    : T('点选素材可预览各平台裁切效果或叠字生成封面，双击可直接使用原图；也可上传常用图片到素材库反复使用。');
  if (!await attempt(loadMaterials)) return;
  if (!matDlg.open) matDlg.showModal();
}

export const pickCover = () => openMaterials('cover');
export const pickBodyImage = () => openMaterials('body');

hooks.addEventListener('pick-body-image', pickBodyImage);
$('#fmtMaterial').onclick = pickBodyImage;

function drawProps() {
  const tags = el('div', { className: 'prop tags' });
  tags.innerHTML = icon('tag');
  for (const t of meta.tags) {
    const x = el('button', { type: 'button', textContent: '×', title: T`去掉「${t}」` });
    x.onclick = () => saveProps({ tags: meta.tags.filter(o => o !== t) });
    tags.append(el('span', { className: 'chip' }, t, x));
  }
  const add = el('input', { placeholder: T('添加标签'), size: 8 });
  add.setAttribute('list', 'allTags');
  add.setAttribute('aria-label', T('添加标签'));
  const take = () => {
    const added = add.value.split(/[,，\s]+/).map(t => t.replace(/^#/, '')).filter(t => t && !meta.tags.includes(t));
    add.value = '';
    if (added.length) saveProps({ tags: [...meta.tags, ...added] });
  };
  add.onkeydown = e => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); take(); } };
  add.onblur = take;
  const known = [...new Set(app.allPosts.flatMap(p => p.tags))].filter(t => !meta.tags.includes(t));
  tags.append(add, el('datalist', { id: 'allTags' }, ...known.map(value => el('option', { value }))));

  const cover = el('div', { className: 'prop' });
  const pick = el('button', { type: 'button' });
  pick.onclick = pickCover;
  if (meta.cover) {
    const img = el('img', { src: coverURL(app.current.id, meta.cover), alt: '' });
    img.onerror = () => { img.remove(); pick.append(T('封面图找不到了')); };
    pick.append(img);
    pick.title = T('更换封面');
    const x = el('button', { type: 'button', textContent: '×', title: T('去掉封面') });
    x.onclick = () => saveProps({ cover: '' });
    cover.append(pick, x);
  } else {
    pick.innerHTML = icon('image') + T('添加封面');
    cover.append(pick);
  }

  const sum = el('button', { type: 'button', className: 'prop summary' });
  sum.innerHTML = icon('quote');
  sum.append(el('span', { textContent: meta.summary || T('添加摘要') }));
  sum.onclick = editSummary;
  // Tags would have to go into the file.
  props.replaceChildren(...app.current.outside ? [] : [tags], cover, sum);
}

async function editSummary() {
  const cur = app.current;
  const text = el('textarea', { value: meta.summary, rows: 4, maxLength: 500 });
  const picked = await ask(T('摘要（公众号最多用 120 字）'), text, [
    ['cancel', T('取消')], ...(app.aiCfg?.model ? [['ai', T('用 AI 写')]] : []), ['ok', T('保存'), 'primary'],
  ]);
  if (app.current !== cur) return;
  if (picked === 'ok') saveProps({ summary: text.value.trim() });
  if (picked === 'ai') app.runCommand('summary');
}
app.setSummaryAccept({ label: T('存为摘要'), run: summary => saveProps({ summary }) });

hooks.addEventListener('opened', loadProps);
hooks.addEventListener('left', loadProps);
toggleSetting($('#propsToggle'), 'cw.props', 'props', false);

// ---- 发布看板 -----------------------------------------------------------

const boardDlg = $('#boardDialog');
export const STAGES = [['draft', T('草稿')], ['ready', T('待发布')], ['sent', T('待确认')], ['published', T('已发布')]];

export async function showBoard() {
  await app.refreshList();
  drawBoard();
  if (!boardDlg.open) boardDlg.showModal();
}

export async function setStage(p, stage) {
  if (!p || p.stage === stage) return;
  await attempt(() => api('PUT', `/posts/${p.id}/mark`, { stage }));
  await app.refreshList();
  drawBoard();
}

function drawBoard() {
  $('#boardCols').replaceChildren(...STAGES.map(([stage, label]) => {
    const list = app.allPosts.filter(p => p.stage === stage);
    const col = el('section', { className: 'board-col' },
      el('h3', {}, label, el('span', { textContent: list.length })));
    const cards = el('div', { className: 'board-cards' }, ...list.map(card));
    col.append(cards);
    col.ondragover = e => { e.preventDefault(); col.classList.add('drop'); };
    col.ondragleave = e => { if (!col.contains(e.relatedTarget)) col.classList.remove('drop'); };
    col.ondrop = e => {
      e.preventDefault();
      col.classList.remove('drop');
      setStage(post(e.dataTransfer.getData('text/plain')), stage);
    };
    return col;
  }));
}

function card(p) {
  const c = el('div', { className: 'board-card', draggable: true, tabIndex: 0 });
  c.append(el('div', { className: 't', textContent: titleOf(p) }),
    el('div', { className: 'm', textContent: [T`${p.wordCount} 字`, day(p.updatedAt), ...p.tags.map(t => '#' + t)].join(' · ') }));
  if (p.published?.length) {
    c.append(el('div', { className: 'on' }, ...p.published.map(r => {
      const name = PLATFORMS[r.platform] || r.platform;
      const sent = new Date(r.at * 1000).toLocaleString(locale) + T(' 送到平台');
      const can = r.pending || r.url;
      return el(can ? 'button' : 'span', {
        className: 'chip' + (r.changed ? ' changed' : '') + (r.pending ? ' pending' : ''),
        textContent: name + (r.pending ? T(' · 待确认') : '') + (r.changed ? T(' · 之后有改动') : ''),
        title: sent + (r.pending ? '\n' + T('点一下，确认已经发布') : r.url ? '\n' + r.url : ''),
        onclick: can && (async e => {
          e.stopPropagation();
          if (r.pending) { if (await confirmPublish(p.id, r)) drawBoard(); }
          else window.open(r.url, '_blank', 'noopener');
        }),
        onkeydown: can && (e => e.stopPropagation()),
      });
    })));
  }
  const openIt = () => { boardDlg.close(); app.open(p.id); };
  c.onclick = openIt;
  c.onkeydown = e => { if (e.key === 'Enter') openIt(); };
  c.ondragstart = e => { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', p.id); };
  c.oncontextmenu = e => {
    e.preventDefault();
    showMenu(pointRect(e), [
      { label: T('打开'), icon: 'file', run: openIt }, null,
      ...STAGES.filter(([s]) => s !== p.stage).map(([s, label]) => (
        { label: T`移到「${label}」`, icon: 'board', run: () => setStage(p, s) })),
    ]);
  };
  return c;
}
$('#boardBtn').onclick = showBoard;
$('#boardClose').onclick = () => boardDlg.close();
