// Around the articles: the sidebar, quick switcher, organizing the tree,
// trash, templates, properties and the publishing board.

import * as app from './app.js';
import { choose, el, icon, isMod, pointRect, showMenu, toggleSetting, widthHandle } from './ui.js';

const { $, api, ask, askInput, hooks, listEl, toast, POSTS_ROOT } = app;
const nameOf = path => path.split(/[\\/]/).pop();
const stem = name => name.replace(/\.[^.]+$/, '');
const parentOf = path => path.replace(/[\\/][^\\/]*$/, '');
const slashed = path => path.replaceAll('\\', '/');
const post = id => app.allPosts.find(p => p.id === id);
const titleOf = p => p.title || '无标题';
const day = t => new Date(t * 1000).toLocaleDateString('zh-CN');

// Runs something that may fail, and says why if it does.
async function attempt(fn) {
  try { await fn(); return true; } catch (err) { toast(err.message); return false; }
}

// ---- 侧栏 ---------------------------------------------------------------

widthHandle($('#sideResize'), { key: 'cw.side', name: '--side', min: 200, max: () => 520 });
toggleSetting($('#sideToggle'), 'cw.noside', 'noside', false);

// ---- 面包屑 -------------------------------------------------------------

function drawCrumbs() {
  const p = app.current && post(app.current.id);
  const box = $('#crumbs');
  if (!p) { box.replaceChildren(); return; }
  const dirs = app.treePath(p).filter(d => d.path !== POSTS_ROOT);
  box.replaceChildren(...dirs.flatMap(d => {
    const page = app.pageAt(d.path);
    const b = el('button', { type: 'button', textContent: app.dirTitle(d), title: page ? '打开' : '在目录中显示' });
    b.onclick = () => page ? app.open(page.id) : showInTree(p);
    return [b, el('span', { textContent: '/' })];
  }), el('strong', { textContent: titleOf(p), title: p.path }));
}
for (const name of ['opened', 'left', 'list']) hooks.addEventListener(name, drawCrumbs);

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
  ['新建文章', 'plus', 'new xinjian', () => app.newPost()],
  ['从模板新建…', 'file', 'template moban', () => chooseTemplate()],
  ['新建文件夹…', 'folder', 'folder wenjianjia', () => makeFolder(POSTS_ROOT)],
  ['打开或导入…', 'folder', 'open import daoru', press('#add')],
  ['发布看板', 'board', 'board kanban', () => showBoard()],
  ['回收站', 'trash', 'trash huishouzhan', () => showTrash()],
  ['收起 / 展开侧栏', 'side', 'sidebar celan', press('#sideToggle')],
  ['收起 / 展开本页目录', 'toc', 'outline toc mulu dagang', press('#outlineToggle')],
  ['格式工具栏', 'brush', 'format geshi', press('#fmtToggle')],
  ['分栏预览', 'columns', 'preview yulan', press('#toggle')],
  ['设置…', 'sliders', 'settings shezhi ai skill mcp 语音 yuyin', press('#aiSettings')],
];
const HERE = [
  ['新建子页面', 'plus', 'subpage ziyemian', () => newSubpage(post(app.current.id))],
  ['发布…', 'send', 'publish fabu', press('#pub')],
  ['导出…', 'download', 'export daochu', press('#export')],
  ['复制到公众号', 'copy', 'wechat fuzhi gongzhonghao', press('#copy')],
  ['版本历史…', 'history', 'history lishi', press('#hist')],
  ['移动到…', 'folder', 'move yidong', () => moveTo(post(app.current.id))],
  ['收藏 / 取消收藏', 'star', 'favorite shoucang', () => favorite(post(app.current.id))],
];
const command = group => ([title, ic, keys, run]) => ({ group, title, icon: ic, keys, run });

const placeOf = p => app.treePath(p).map(app.dirTitle).join(' / ');
const postChoice = group => p => ({ group, title: titleOf(p), sub: placeOf(p), run: () => app.open(p.id) });

let searchTimer = 0;
function palette() {
  choose('搜标题、正文或命令…', (q, more) => {
    const commands = [
      ...(app.current ? HERE.map(command('当前文章')) : []), ...COMMANDS.map(command('命令')),
    ];
    clearTimeout(searchTimer);
    if (!q) {
      const list = [...new Set([...recent.map(post), ...app.allPosts])].filter(p => p && p.id !== app.current?.id);
      return [...list.slice(0, 7).map(postChoice('最近')), ...commands];
    }
    const low = q.toLowerCase();
    const byTitle = app.allPosts.filter(p => titleOf(p).toLowerCase().includes(low) ||
      p.tags.some(t => t.toLowerCase().includes(low)) || nameOf(p.path).toLowerCase().includes(low));
    searchTimer = setTimeout(async () => {
      const hits = await api('GET', `/search?q=${encodeURIComponent(q)}`).catch(() => []);
      const seen = new Set(byTitle.map(p => p.id));
      more(hits.filter(h => !seen.has(h.postId)).slice(0, 20).map(h => ({
        group: '正文里有', title: h.title || '无标题', sub: h.snippet, run: () => app.open(h.postId),
      })));
    }, 150);
    return [
      ...byTitle.slice(0, 20).map(postChoice('文章')),
      ...commands.filter(c => c.title.toLowerCase().includes(low) || c.keys.split(' ').some(k => k.startsWith(low))),
    ];
  });
}
hooks.addEventListener('palette', palette);
$('#openPalette').onclick = palette;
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
function places(outside) {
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
  if (path === POSTS_ROOT) return '最上层';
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
const linkNote = r => (r.relinked ? `，更新了 ${r.relinked} 篇里的链接` : '') +
  (r.linksLeft ? '，有些链接没能更新' : '');

// Puts a page or a folder into dir, and beside another item there if spot
// says so: { name, after }.
async function put(what, dir, spot) {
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
  if (from !== dir) toast(`已移动到「${folderLabel(dir)}」${linkNote(moved)}`);
}
async function resetOrder(dir) {
  if (await attempt(() => api('PUT', '/order', { dir, names: [] }))) await app.refreshList();
}
const resetItem = dir => app.order[dir]
  ? [{ label: '恢复默认排序', icon: 'ul', run: () => resetOrder(dir) }] : [];

function moveTo(p) {
  if (!p) return;
  if (p.outside && !app.openedFolders.length) { toast('先打开一个文件夹，才有地方可以移动'); return; }
  choosePlace(`把「${titleOf(p)}」移动到…`, Boolean(p.outside),
    f => f === slashed(parentOf(p.path)) || isIn(f, app.subDir(p)), f => put({ post: p }, f));
}
function newSubpage(p) {
  if (!p) return;
  if (p.outside) { toast('从别处打开的文件不能新建子页面'); return; }
  app.newPost(app.subDir(p));
}

async function renamePost(p) {
  const old = stem(nameOf(p.path));
  const name = await askInput('重命名文件（标题在正文里改）', old);
  if (!name || name === old) return;
  if (!await attempt(async () => {
    const moved = await app.moveFiles(() => api('POST', `/posts/${p.id}/move`, { name }));
    if (!moved) return;
    app.moveExpanded(app.subDir(p), `${slashed(parentOf(p.path))}/${stem(nameOf(moved.path))}`);
    if (linkNote(moved)) toast('已重命名' + linkNote(moved));
  })) return;
  await app.refreshList();
}

async function makeFolder(parent) {
  const name = await askInput(parent === POSTS_ROOT ? '新建文件夹' : `在「${lastLabel(parent)}」里新建文件夹`, '新文件夹');
  if (!name) return;
  let made;
  if (!await attempt(async () => { made = await api('POST', '/folders', { parent, name }); })) return;
  // Show it, whatever the list was showing.
  app.setExpanded(parent, true);
  app.applyListView('tree');
  app.searchEl.value = '';
  await app.refreshList();
  const row = listEl.querySelector(`.dir[data-path="${CSS.escape(made.path)}"]`);
  row?.scrollIntoView({ block: 'nearest' });
  row?.querySelector('.dir-name').focus({ preventScroll: true });
}
$('#newFolder').onclick = () => makeFolder(POSTS_ROOT);

async function renameFolder(path) {
  const name = await askInput('重命名文件夹', nameOf(path));
  if (!name || name === nameOf(path)) return;
  if (!await attempt(async () => {
    const moved = await app.moveFiles(() => api('POST', '/folders/move', { path, parent: parentOf(path), name }));
    if (!moved) return;
    app.moveExpanded(path, moved.path);
    if (linkNote(moved)) toast('已重命名' + linkNote(moved));
  })) return;
  await app.refreshList();
}

async function removeFolder(path) {
  if (await attempt(() => api('DELETE', '/folders', { path }))) await app.refreshList();
}

async function favorite(p) {
  if (!p) return;
  await attempt(() => api('PUT', `/posts/${p.id}/mark`, { favorite: !p.favorite }));
  await app.refreshList();
}

function postMenu(p, rect) {
  showMenu(rect, [
    { label: '打开', icon: 'file', run: () => app.open(p.id) },
    { label: p.favorite ? '取消收藏' : '收藏', icon: 'star', run: () => favorite(p) },
    null,
    ...(p.outside ? [] : [{ label: '新建子页面', icon: 'plus', run: () => newSubpage(p) }]),
    ...resetItem(app.subDir(p)),
    { label: '重命名文件…', icon: 'pen', run: () => renamePost(p) },
    { label: '移动到…', icon: 'folder', run: () => moveTo(p) },
    null,
    { label: p.outside ? '从列表移除…' : '删除…', icon: 'trash', danger: true, run: () => app.deletePost(p) },
  ]);
}

function dirMenu(path, rect) {
  const opened = app.openedFolders.find(f => f.path === path);
  const top = path === POSTS_ROOT || Boolean(opened);
  showMenu(rect, [
    { label: '新建文章', icon: 'plus', run: () => app.newPost(path) },
    { label: '从模板新建…', icon: 'file', run: () => chooseTemplate(path) },
    { label: '新建文件夹…', icon: 'folder', run: () => makeFolder(path) },
    ...(!top ? [
      null,
      { label: '重命名…', icon: 'pen', run: () => renameFolder(path) },
      { label: '移动到…', icon: 'folder', run: () => choosePlace(`把「${nameOf(path)}」移动到…`, !inPosts(path),
        f => isIn(f, path) || f === parentOf(path), f => put({ folder: path }, f)) },
    ] : []),
    ...resetItem(path),
    ...(app.emptyFolders.includes(path)
      ? [null, { label: '删除空文件夹', icon: 'trash', danger: true, run: () => removeFolder(path) }] : []),
    ...(opened ? [null, { label: '关闭文件夹', icon: 'folder', run: () => app.closeFolder(opened) }] : []),
  ]);
}

listEl.addEventListener('click', e => {
  const act = e.target.closest('[data-act]');
  if (!act) return;
  const item = act.closest('.item');
  if (item) {
    const p = post(item.dataset.id);
    if (act.dataset.act === 'new') newSubpage(p);
    else if (p) postMenu(p, act.getBoundingClientRect());
    return;
  }
  const { path } = act.closest('.dir').dataset;
  if (act.dataset.act === 'new') app.newPost(path);
  else dirMenu(path, act.getBoundingClientRect());
});
listEl.addEventListener('contextmenu', e => {
  const item = e.target.closest('.item[data-id]'), dir = e.target.closest('.dir');
  if (item && post(item.dataset.id)) postMenu(post(item.dataset.id), pointRect(e));
  else if (dir?.dataset.path) dirMenu(dir.dataset.path, pointRect(e));
  else if (e.target === listEl && app.listView === 'tree') dirMenu(POSTS_ROOT, pointRect(e));
  else return;
  e.preventDefault();
});

// Dragging: onto a row puts it in there, a page taking it as a subpage;
// onto the edge between two rows puts it at that place.
let dragged = null;
listEl.addEventListener('dragstart', e => {
  const row = e.target.closest?.('.item[data-key], .dir');
  if (!row) { dragged = null; return; }
  const { key, dir, name } = row.dataset;
  dragged = { key, dir, name, outside: !inPosts(dir), ...(row.dataset.id ? { post: post(row.dataset.id) } : { folder: row.dataset.path }) };
  e.dataTransfer.effectAllowed = 'move';
  e.dataTransfer.setData('text/plain', '');
});
function dropAt(e) {
  if (!dragged) return null;
  const row = e.target.closest('.dir, .item[data-key]');
  if (!row) {
    return e.target === listEl && !dragged.outside && dragged.dir !== POSTS_ROOT ? { dir: POSTS_ROOT } : null;
  }
  const { key, dir, name } = row.dataset, r = row.getBoundingClientRect();
  const y = (e.clientY - r.top) / r.height;
  let to = { row, edge: 'into', dir: key };
  if (dir !== undefined && (y < .28 || y > .72)) {
    const after = y > .72, first = app.namesIn(key)[0];
    // Below an open folder or page is above the first thing in it.
    const open = row.querySelector('[aria-expanded]')?.getAttribute('aria-expanded') === 'true';
    to = after && open && first
      ? { row, edge: 'after', deeper: 1, dir: key, spot: { name: first, after: false } }
      : { row, edge: after ? 'after' : 'before', dir, spot: { name, after } };
  }
  if (!canHold(to.dir) || isIn(to.dir, dragged.key)) return null;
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
  if (to.apart) toast('「我的文章」和打开的文件夹之间不能直接移动');
  else put(what, to.dir, to.spot);
});
listEl.addEventListener('dragend', () => { dragged = null; markDrop(null); });

// ---- 模板 ---------------------------------------------------------------

async function chooseTemplate(dir = '') {
  let list;
  if (!await attempt(async () => { list = await api('GET', '/templates'); })) return;
  for (const t of list) t.group ||= '我的模板';
  choose('选一个模板新建，可搜名称或分类…', q => [
    ...list.filter(t => `${t.group} ${t.name}`.toLowerCase().includes(q.toLowerCase())).map(t => ({
      group: t.group, title: t.name, run: () => app.newPost(dir, t.name),
    })),
    ...(q ? [] : list.filter(t => !t.builtin).map(t => ({
      group: '管理', title: `删除模板「${t.name}」`, icon: 'trash', run: async () => {
        if (await attempt(() => api('DELETE', '/templates', { name: t.name }))) toast('已移到回收站');
      },
    }))),
  ]);
}
$('#tplBtn').onclick = () => chooseTemplate();
$('#saveTemplate').onclick = async () => {
  const p = app.current && post(app.current.id);
  if (!p) { toast('先打开一篇文章'); return; }
  if (!await app.flush()) return;
  const name = await askInput('存为模板，起个名字', titleOf(p));
  if (!name) return;
  if (await attempt(() => api('POST', '/templates', { name, body: app.editor.value, tags: p.tags }))) toast('已存为模板');
};

// ---- 回收站 -------------------------------------------------------------

const trashDlg = $('#trashDialog');
async function showTrash() {
  if (await attempt(drawTrash) && !trashDlg.open) trashDlg.showModal();
}
async function drawTrash() {
  const list = await api('GET', '/trash');
  $('#trashEmpty').disabled = !list.length;
  $('#trashList').replaceChildren(...list.map(t => {
    const row = el('div', { className: 'trash-row' });
    row.innerHTML = '<div class="txt"><div class="n"></div><div class="d"></div></div>';
    row.querySelector('.n').textContent = t.title || '无标题';
    row.querySelector('.d').textContent = `${t.path} · ${day(t.deletedAt)}删除`;
    const look = el('button', { type: 'button', textContent: '查看' });
    look.onclick = () => attempt(async () => {
      const old = row.querySelector('pre');
      if (old) { old.remove(); return; }
      const { body } = await api('GET', `/trash/${t.id}`);
      row.append(el('pre', { className: 'tool-args', textContent: body }));
    });
    const back = el('button', { type: 'button', textContent: '恢复' });
    back.onclick = () => attempt(async () => {
      const { postId } = await api('POST', `/trash/${t.id}/restore`);
      await app.refreshList();
      await drawTrash();
      toast('已恢复');
      if (postId && !app.current) { trashDlg.close(); app.open(postId); }
    });
    const gone = el('button', { type: 'button', textContent: '彻底删除', className: 'danger' });
    gone.onclick = async () => {
      if (await ask(`彻底删除「${t.title || '无标题'}」？`, '文件会从磁盘上删掉，不能恢复。',
        [['no', '取消'], ['yes', '彻底删除', 'primary']]) !== 'yes') return;
      await attempt(() => api('DELETE', `/trash/${t.id}`));
      await attempt(drawTrash);
    };
    row.append(look, back, gone);
    return row;
  }));
  if (!list.length) $('#trashList').append(el('div', { className: 'dlg-note', textContent: '回收站是空的。' }));
}
$('#trashBtn').onclick = showTrash;
$('#trashClose').onclick = () => trashDlg.close();
$('#trashEmpty').onclick = () => attempt(async () => {
  const list = await api('GET', '/trash');
  if (await ask('清空回收站？', `${list.length} 个文件会从磁盘上删掉，不能恢复。`,
    [['no', '取消'], ['yes', '清空', 'primary']]) !== 'yes') return;
  for (const t of list) await api('DELETE', `/trash/${t.id}`);
  await drawTrash();
});

// ---- 文章属性 -----------------------------------------------------------

const props = $('#props');
let meta = null, metaFor = null;

async function loadProps() {
  const cur = app.current;
  if (!cur || cur.outside) { meta = null; props.replaceChildren(); return; }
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

async function saveProps(change) {
  const cur = app.current;
  if (!meta || metaFor !== cur) return;
  const next = { ...meta, ...change };
  const saved = await app.changeFile(async p => {
    if (p !== cur) return null;
    const { hash } = await api('PUT', `/posts/${p.id}/meta`, { ...next, baseHash: p.hash });
    p.hash = hash;
    return true;
  });
  if (app.current !== cur) return;
  if (saved) meta = next;
  drawProps();
  if (saved) app.refreshList();
}

const coverInput = el('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp' });
coverInput.onchange = async () => {
  const file = coverInput.files[0], cur = app.current;
  coverInput.value = '';
  if (!file || !cur) return;
  await attempt(async () => {
    const cover = await app.uploadImage(cur.id, file);
    if (app.current === cur) await saveProps({ cover });
  });
};

function drawProps() {
  const tags = el('div', { className: 'prop tags' });
  tags.innerHTML = icon('tag');
  for (const t of meta.tags) {
    const x = el('button', { type: 'button', textContent: '×', title: `去掉「${t}」` });
    x.onclick = () => saveProps({ tags: meta.tags.filter(o => o !== t) });
    tags.append(el('span', { className: 'chip' }, t, x));
  }
  const add = el('input', { placeholder: '添加标签', size: 8 });
  add.setAttribute('list', 'allTags');
  add.setAttribute('aria-label', '添加标签');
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
  pick.onclick = () => coverInput.click();
  if (meta.cover) {
    const url = '/api/posts/' + app.current.id + '/files/' + meta.cover.split('/').map(encodeURIComponent).join('/');
    const img = el('img', { src: url, alt: '' });
    img.onerror = () => { img.remove(); pick.append('封面图找不到了'); };
    pick.append(img);
    pick.title = '更换封面';
    const x = el('button', { type: 'button', textContent: '×', title: '去掉封面' });
    x.onclick = () => saveProps({ cover: '' });
    cover.append(pick, x);
  } else {
    pick.innerHTML = icon('image') + '添加封面';
    cover.append(pick);
  }

  const sum = el('button', { type: 'button', className: 'prop summary' });
  sum.innerHTML = icon('quote');
  sum.append(el('span', { textContent: meta.summary || '添加摘要' }));
  sum.onclick = editSummary;
  props.replaceChildren(tags, cover, sum);
}

async function editSummary() {
  const cur = app.current;
  const text = el('textarea', { value: meta.summary, rows: 4, maxLength: 500 });
  const picked = await ask('摘要（公众号最多用 120 字）', text, [
    ['cancel', '取消'], ...(app.aiCfg?.model ? [['ai', '用 AI 写']] : []), ['ok', '保存', 'primary'],
  ]);
  if (app.current !== cur) return;
  if (picked === 'ok') saveProps({ summary: text.value.trim() });
  if (picked === 'ai') app.runCommand('summary');
}
app.setSummaryAccept({ label: '存为摘要', run: summary => saveProps({ summary }) });

hooks.addEventListener('opened', loadProps);
hooks.addEventListener('left', loadProps);
toggleSetting($('#propsToggle'), 'cw.props', 'props', true);

// ---- 发布看板 -----------------------------------------------------------

const boardDlg = $('#boardDialog');
const STAGES = [['draft', '草稿'], ['ready', '待发布'], ['published', '已发布']];
const PLATFORMS = { wechat: '公众号', zhihu: '知乎', juejin: '掘金', csdn: 'CSDN', segmentfault: '思否' };

async function showBoard() {
  await app.refreshList();
  drawBoard();
  if (!boardDlg.open) boardDlg.showModal();
}

async function setStage(p, stage) {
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
    el('div', { className: 'm', textContent: [`${p.wordCount} 字`, day(p.updatedAt), ...p.tags.map(t => '#' + t)].join(' · ') }));
  if (p.published?.length) {
    c.append(el('div', { className: 'on' }, ...p.published.map(r => el('span', {
      className: 'chip' + (r.changed ? ' changed' : ''),
      textContent: (PLATFORMS[r.platform] || r.platform) + (r.changed ? ' · 之后有改动' : ''),
      title: new Date(r.at * 1000).toLocaleString('zh-CN') + ' 送到平台',
    }))));
  }
  const openIt = () => { boardDlg.close(); app.open(p.id); };
  c.onclick = openIt;
  c.onkeydown = e => { if (e.key === 'Enter') openIt(); };
  c.ondragstart = e => { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', p.id); };
  c.oncontextmenu = e => {
    e.preventDefault();
    showMenu(pointRect(e), [
      { label: '打开', icon: 'file', run: openIt }, null,
      ...STAGES.filter(([s]) => s !== p.stage).map(([s, label]) => (
        { label: '移到「' + label + '」', icon: 'board', run: () => setStage(p, s) })),
    ]);
  };
  return c;
}
$('#boardBtn').onclick = showBoard;
$('#boardClose').onclick = () => boardDlg.close();
