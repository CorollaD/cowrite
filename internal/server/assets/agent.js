// Operating the app by what is said. The model is told the state of things
// and given the tools below; it calls them one after another, and each is
// carried out here and answers in words. The server only passes the calls
// along (internal/server/agent.go).
//
// Everything done for one instruction is taken back as one, and the article
// is snapshotted before the first change to it.

import * as app from './app.js';
import { T, fromServer } from './i18n.js';
import { BLOCK, INLINE, blocksOf, changed, insertAfter, listBlocks, removeBlocks, setBlock, styleLines, styleWords } from './doc.js';
import { Fail, Stopped, closeTop, consent, fill, opened, pick, plain, press, readScreen, refused, settle, topDialog } from './screen.js';
import {
  STAGES, chooseTemplate, closeReference, favorite, newSubpage, openReference, places, put, readProps,
  renameFolder, renamePost, revealPost, saveProps, setStage, showBoard, showTrash, toSection,
} from './library.js';

const { $, api, hooks, editor, richEl, POSTS_ROOT } = app;
const isRich = () => app.mode === 'rich';
const clip = (s, n) => s.length > n ? s.slice(0, n) + '…' : s;
const titleOf = p => p.title || T('无标题');
const post = id => app.allPosts.find(p => p.id === id);
const here = () => {
  if (!app.current) throw new Fail('没有打开文章，先用 open_article 或 new_article');
  return post(app.current.id) || app.current;
};

// ---- short names ----------------------------------------------------------

// Articles go by a1, a2… to the model: their own IDs are long, and a small
// model copies them wrong.
const names = new Map();
let named = 0;
export function nameOf(id) {
  for (const [name, known] of names) if (known === id) return name;
  names.set('a' + ++named, id);
  return 'a' + named;
}
hooks.addEventListener('moved', ({ ids }) => {
  for (const [name, id] of names) if (ids[id]) names.set(name, ids[id]);
});
function article(name) {
  if (!name) return here();
  const p = post(names.get(name));
  if (!p) throw new Fail(`没有 ${name} 这篇文章，用 find_articles 找`);
  return p;
}

const when = t => {
  const d = new Date(t * 1000), two = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`;
};
const placeOf = p => app.treePath(p).map(app.dirTitle).join(' / ');
const row = p => `${nameOf(p.id)}「${titleOf(p)}」 在「${placeOf(p)}」，${when(p.updatedAt)} 修改，${p.wordCount} 字` +
  (p.favorite ? '，已收藏' : '') + (p.tags?.length ? '，标签 ' + p.tags.join('、') : '');

const folders = () => places(false).filter(f => f.path !== POSTS_ROOT);
function folderAt(label) {
  const want = plain(label);
  if (!want || want === plain(T('我的文章')) || want === plain(T('最上层'))) return POSTS_ROOT;
  const all = folders(), last = f => plain(f.label.split(' / ').pop());
  for (const test of [f => plain(f.label) === want, f => last(f) === want, f => last(f).includes(want)]) {
    const found = all.filter(test);
    if (found.length === 1) return found[0].path;
    if (found.length) throw new Fail(`有几个目录都像「${label}」：${found.map(f => f.label).join('；')}，用完整的名字`);
  }
  throw new Fail(`没有「${label}」这个目录。现有：${all.map(f => f.label).join('；') || '（没有）'}`);
}

// ---- jobs -----------------------------------------------------------------

// Follows a job of the model's to its end and resolves to what it wrote.
// call carries out a tool; text is told what has been written so far.
function follow(jobId, signal, { call, text } = {}) {
  return new Promise((resolve, reject) => {
    const es = new EventSource(`/api/ai/stream/${jobId}`);
    let out = '';
    const finish = (settle, value) => {
      es.close();
      signal.removeEventListener('abort', stop);
      settle(value);
    };
    const stop = () => {
      finish(reject, new Stopped());
      api('DELETE', `/ai/stream/${jobId}`).catch(() => {});
    };
    if (signal.aborted) return stop();
    signal.addEventListener('abort', stop);
    es.addEventListener('delta', e => { out += JSON.parse(e.data); text?.(out); });
    es.addEventListener('reset', () => { out = ''; text?.(''); });
    es.addEventListener('notice', e => app.toast(fromServer(JSON.parse(e.data))));
    es.addEventListener('approve', e => app.approveTool(JSON.parse(e.data)));
    es.addEventListener('call', e => call?.(JSON.parse(e.data)));
    es.addEventListener('done', () => finish(resolve, out.trim()));
    es.addEventListener('error', e => finish(reject, new Error(e.data ? fromServer(e.data) : T('连接断开'))));
  });
}

// Has the writing commands write something, with the person's skills.
async function compose(turn, command, text, instruction) {
  const { jobId } = await api('POST', '/ai/run', { command, text, instruction });
  const out = await follow(jobId, turn.signal, { text: sofar => turn.text(sofar) });
  turn.text('');
  if (!out) throw new Fail('模型没有写出内容');
  return out;
}

// ---- the article ----------------------------------------------------------

async function read() {
  here();
  await app.syncRichToEditor();
  const text = editor.value;
  return { text, blocks: blocksOf(text) };
}

// Rich text shows changes with the browser's own highlights, which are not
// part of the page and so cannot end up in the file.
const mark = ranges => {
  if (!window.Highlight || !CSS.highlights) return;
  if (ranges.length) CSS.highlights.set('voiced', new Highlight(...ranges));
  else CSS.highlights.delete('voiced');
};
export function unmark() {
  mark([]);
  app.markText(null);
}
const richBlocks = () => [...richEl.children].map(n => n.outerHTML);
function markRich(before) {
  const now = [...richEl.children];
  let from = 0, tail = 0;
  while (from < now.length && now[from].outerHTML === before[from]) from++;
  while (tail < now.length - from && now[now.length - 1 - tail].outerHTML === before[before.length - 1 - tail]) tail++;
  const fresh = now.slice(from, now.length - tail);
  mark(fresh.map(n => { const r = document.createRange(); r.selectNodeContents(n); return r; }));
  (fresh[0] || now[Math.min(from, now.length - 1)])?.scrollIntoView({ block: 'center' });
}

const same = (a, b) => a.trimEnd() === b.trimEnd();

async function write(text) {
  const old = editor.value, before = isRich() ? richBlocks() : null;
  if (!await app.editMarkdown(text)) app.toast(T('还有内容没保存，先处理一下'));
  if (before) markRich(before);
  else app.markText(changed(old, text));
}

// Makes a change to the article's text, to be taken back with the rest of
// the instruction. was is the text the change was worked out from.
async function edit(turn, was, text) {
  const cur = app.current;
  await app.syncRichToEditor();
  if (!cur || editor.value !== was) throw new Fail('正文在这期间被改动了，没有写入。用 read_article 重新看一遍');
  if (turn.signal.aborted) throw new Stopped();
  if (same(text, was)) return '内容没有变化。';
  if (!text.trim() && !await consent(turn, T('清空这篇文章的正文？'), T('之前的内容会留在版本历史里。'), T('清空'))) return refused;
  if (!turn.kept.has(cur.id)) {
    if (!await app.flush()) throw new Fail('文章还没保存成功，没有改动');
    await api('POST', `/posts/${cur.id}/versions`);
    turn.kept.add(cur.id);
    if (app.current !== cur || editor.value !== was) throw new Fail('正文在这期间被改动了，没有写入');
  }
  await write(text);
  turn.undo.push(async () => {
    if (app.current?.id !== cur.id) await app.open(cur.id);
    await app.syncRichToEditor();
    if (app.current?.id !== cur.id || !same(editor.value, text)) return false;
    await write(was);
    return true;
  });
  return '已写入。现在的正文：\n' + listBlocks(blocksOf(text), 2500);
}

function span(blocks, from, to = from) {
  from = Number(from);
  to = Number(to ?? from);
  if (!(from >= 1 && to >= from && to <= blocks.length)) throw new Fail(`块号不对，现在是 1 到 ${blocks.length}`);
  return { from: blocks[from - 1].from, to: blocks[to - 1].to, first: from, last: to };
}

// Where the selected words are in the markdown, or the block the caret is
// in. Rich text is matched by its words, since its nodes know no offsets.
async function pointed(text, blocks) {
  const around = (from, to) => {
    const hit = blocks.filter(b => b.to >= from && b.from <= Math.max(from, to - 1));
    return { first: hit[0]?.n, last: hit.at(-1)?.n };
  };
  if (!isRich()) {
    const from = editor.selectionStart, to = editor.selectionEnd;
    const picked = text.slice(from, to).trim();
    return { picked, from, to, ...around(from, to) };
  }
  const range = app.richRange;
  if (!range || !richEl.contains(range.startContainer)) return {};
  const scope = app.selectionScope();
  if (scope) {
    const md = (await app.richSelectionMarkdown(scope.range)).trim();
    const from = text.indexOf(md);
    if (md && from >= 0 && text.indexOf(md, from + 1) < 0) return { picked: md, from, to: from + md.length, ...around(from, from + md.length) };
  }
  let node = range.startContainer;
  while (node && node.parentNode !== richEl) node = node.parentNode;
  const words = plain(node?.textContent || '');
  const hit = words && blocks.filter(b => plain(b.text).includes(words.slice(0, 60)));
  return hit?.length === 1 ? { picked: scope ? scope.text : '', first: hit[0].n, last: hit[0].n } : {};
}

// The words of a target: blocks, the selection, or all of it.
async function target({ from, to, whole }, turn) {
  const { text, blocks } = await read();
  if (!blocks.length) throw new Fail('这篇文章还没有内容');
  if (whole) return { text, blocks, from: 0, to: text.trimEnd().length };
  if (from) return { text, blocks, ...span(blocks, from, to) };
  const sel = turn.selected;
  if (sel?.picked && sel.from !== undefined && text.slice(sel.from, sel.to).includes(sel.picked)) {
    const at = text.indexOf(sel.picked, sel.from);
    return { text, blocks, from: at, to: at + sel.picked.length };
  }
  const now = await pointed(text, blocks);
  if (now.first) return { text, blocks, ...span(blocks, now.first, now.last) };
  throw new Fail('没有说改哪里，也没有选中文字。给出 from 块号，或 whole: true');
}

const splice = (text, from, to, put) => text.slice(0, from) + put + text.slice(to);

function selectRich(words) {
  const walk = document.createTreeWalker(richEl, NodeFilter.SHOW_TEXT);
  let all = '';
  const parts = [];
  for (let n = walk.nextNode(); n; n = walk.nextNode()) { parts.push([all.length, n]); all += n.data; }
  const at = all.indexOf(words);
  if (at < 0) return false;
  const place = i => { const [start, n] = parts.findLast(([s]) => s <= i); return [n, i - start]; };
  const range = document.createRange();
  range.setStart(...place(at));
  const [n, i] = place(at + words.length - 1);
  range.setEnd(n, i + 1);
  richEl.focus({ preventScroll: true });
  getSelection().removeAllRanges();
  getSelection().addRange(range);
  app.setRichRange(range.cloneRange());
  range.startContainer.parentElement.scrollIntoView({ block: 'center' });
  return true;
}

// ---- tools ----------------------------------------------------------------

const str = description => ({ type: 'string', description });
const int = description => ({ type: 'integer', description });
const yes = description => ({ type: 'boolean', description });
const one = (description, values) => ({ type: 'string', description, enum: values });
const BLOCKS = { from: int('起始块号'), to: int('结束块号，只有一块时不填') };

const WINDOWS = {
  publish: () => $('#pub').click(), export: () => $('#export').click(), history: () => $('#hist').click(),
  board: () => showBoard(), trash: () => showTrash(), templates: () => chooseTemplate(),
  materials: () => hooks.dispatchEvent(new Event('pick-body-image')),
  stats: () => $('#count').click(), sound: () => $('#sound').click(), open_or_import: () => $('#add').click(),
  skill_hub: async () => { await app.openSettings('skills'); $('#skillHub').click(); },
  settings_model: () => app.openSettings('chat'), settings_voice: () => app.openSettings('voice'),
  settings_skills: () => app.openSettings('skills'), settings_mcp: () => app.openSettings('tools'),
  settings_publish: () => app.openSettings('publish'), settings_look: () => app.openSettings('look'),
};
const NEEDS_ARTICLE = ['publish', 'export', 'history', 'materials', 'stats'];

const on = (name, btn) => () => [document.body.classList.contains(name), () => $(btn).click()];
const off = (name, btn) => () => [!document.body.classList.contains(name), () => $(btn).click()];
const SWITCHES = {
  sidebar: off('noside', '#sideToggle'), partner: off('nopartner', '#partnerToggle'), split_preview: off('solo', '#toggle'),
  outline: on('wants-toc', '#outlineToggle'), toolbar: on('fmtbar', '#fmtToggle'),
  typewriter: on('typewriter', '#typewriterToggle'), properties: on('props', '#propsToggle'),
};
const CHOICES = {
  mode: '#mode', background: '#skin', preview_theme: '#theme', font: '#fmtWriteFont', font_size: '#fmtScale',
  line_width: '#fmtWidth', line_spacing: '#lookLeading',
};

const TOOLS = [
  {
    name: 'find_articles', description: '按标题、标签或正文找文章，返回编号、所在目录和修改时间。query 留空时列出最近修改的文章。',
    args: { query: str('关键词，可留空') }, label: () => T('查找文章'),
    async run({ query = '' }) {
      await app.refreshList();
      const want = plain(query);
      const recent = [...app.allPosts].sort((a, b) => b.updatedAt - a.updatedAt);
      if (!want) return recent.slice(0, 25).map(row).join('\n') || '还没有文章';
      const hit = recent.filter(p => plain(titleOf(p)).includes(want) || p.tags.some(t => plain(t).includes(want)));
      const found = await api('GET', `/search?q=${encodeURIComponent(query)}`).catch(() => []);
      const more = found.filter(h => post(h.postId) && !hit.some(p => p.id === h.postId));
      const lines = [...hit.slice(0, 15).map(row), ...more.slice(0, 10).map(h => row(post(h.postId)) + `，正文里有：${clip(h.snippet || '', 60)}`)];
      return lines.join('\n') || `没有找到「${query}」。最近的文章：\n` + recent.slice(0, 15).map(row).join('\n');
    },
  }, {
    name: 'open_article', description: '打开一篇文章来编辑。', args: { id: str('文章编号，例如 a3') }, need: ['id'],
    label: ({ id }) => T`打开「${titleOf(article(id))}」`,
    async run({ id }, turn) {
      const p = article(id), was = app.current?.id;
      if (was === p.id) return '已经打开着。\n' + listBlocks((await read()).blocks, 4000);
      while (topDialog() && topDialog() !== $('#askDialog')) closeTop();
      await app.open(p.id);
      if (app.current?.id !== p.id) throw new Fail('没有打开');
      if (was) turn.undo.push(async () => { await app.open(was); return app.current?.id === was; });
      return '已打开。\n' + listBlocks((await read()).blocks, 4000);
    },
  }, {
    name: 'new_article', description: '新建一篇文章并打开。只要标题和确切的正文；要 AI 写正文就建好后再用 write。',
    args: { title: str('标题'), text: str('正文 Markdown，不含标题'), folder: str('放在哪个目录，留空是最上层'), template: str('模板名，不用模板就留空') },
    label: () => T('新建文章'),
    async run({ title = '', text = '', folder = '', template = '' }, turn) {
      let use = '';
      if (template) {
        const all = await api('GET', '/templates'), want = plain(template);
        const last = t => plain(t.name.split('/').pop());
        const t = all.find(x => plain(x.name) === want || last(x) === want) || all.find(x => plain(x.name).includes(want));
        if (!t) throw new Fail(`没有「${template}」模板。现有：${all.map(x => x.name).join('；')}`);
        use = t.name;
      }
      const dir = folderAt(folder), was = app.current?.id;
      await app.newPost(dir === POSTS_ROOT ? '' : dir, use);
      const made = app.current?.id;
      if (!made || made === was) throw new Fail('没有新建成功');
      let left;   // the article as this leaves it
      turn.undo.push(async () => {
        if (app.current?.id === made) await app.flush();
        // Written in since, it is no longer only what was asked for.
        if (left !== undefined && !same((await api('GET', `/posts/${made}`)).body, left)) return false;
        await api('DELETE', `/posts/${made}?purge=1`);
        if (app.current?.id === made) app.leaveArticle();
        await app.refreshList();
        if (was && post(was)) await app.open(was);
        return true;
      });
      if (use) { if (title) await renamePost(here(), title); }
      else if (title || text) await write(`# ${title || T('新文章')}\n\n${text.trim()}${text ? '\n' : ''}`);
      turn.kept.add(made);
      await app.flush();
      left = (await read()).text;
      return `已新建并打开 ${nameOf(made)}。\n` + listBlocks((await read()).blocks, 2000);
    },
  }, {
    name: 'manage_article', description: '对一篇文章做整理操作。rename 改标题；move 移到目录；delete 移到回收站；hide 只从列表移除；subpage 在它下面新建子页面；compare 放到右侧对照；end_compare 关闭对照；reveal 在系统文件管理器里显示。',
    args: { id: str('文章编号，留空是当前文章'), action: one('操作', ['rename', 'move', 'favorite', 'unfavorite', 'delete', 'hide', 'subpage', 'compare', 'end_compare', 'reveal']), value: str('rename 的新标题，或 move 的目标目录') },
    need: ['action'], label: () => T('整理文章'),
    async run({ id, action, value = '' }, turn) {
      if (action === 'end_compare') { closeReference(); return '已关闭对照'; }
      const p = article(id), name = nameOf(p.id), old = titleOf(p);
      if (action === 'rename') {
        if (!value.trim()) throw new Fail('没有给新标题');
        await renamePost(p, value.trim());
        if (article(name).title !== value.trim()) throw new Fail('标题没有改成');
        turn.undo.push(async () => { await renamePost(article(name), old); return titleOf(article(name)) === old; });
        return `标题已改为「${value.trim()}」`;
      }
      if (action === 'move') {
        const parent = q => q.path.replaceAll('\\', '/').replace(/\/[^/]*$/, '');
        const dir = folderAt(value), was = parent(p);
        if (dir === was) return '已经在那个目录里';
        await put({ post: p }, dir);
        if (parent(article(name)) !== dir) throw new Fail('没有移动成功');
        turn.undo.push(async () => { await put({ post: article(name) }, was); return parent(article(name)) === was; });
        return `已移到「${placeOf(article(name))}」`;
      }
      if (action === 'favorite' || action === 'unfavorite') {
        const want = action === 'favorite';
        if (Boolean(p.favorite) === want) return want ? '本来就收藏了' : '本来就没有收藏';
        await favorite(p);
        if (Boolean(article(name).favorite) !== want) throw new Fail('没有改成');
        turn.undo.push(async () => { await favorite(article(name)); return true; });
        return want ? '已收藏' : '已取消收藏';
      }
      if (action === 'delete') {
        // The app asks by itself about files that are somewhere else.
        if (!p.outside && !await consent(turn, T`删除「${old}」？`, T('会移到回收站，可以恢复。'), T('删除'))) return refused;
        const before = new Set((await api('GET', '/trash')).map(t => t.id)), open = app.current?.id === p.id;
        await app.deletePost(p);
        if (post(p.id)) throw new Fail('没有删除');
        const gone = (await api('GET', '/trash')).find(t => !before.has(t.id));
        if (gone) {
          turn.undo.push(async () => {
            const { postId } = await api('POST', `/trash/${gone.id}/restore`);
            await app.refreshList();
            if (open && postId) await app.open(postId);
            return true;
          });
        }
        return `已把「${old}」移到回收站`;
      }
      if (action === 'hide') { await app.hidePost(p); turn.fixed = true; return post(p.id) ? '没有移除' : '已从列表移除，文件还在'; }
      if (action === 'subpage') { await newSubpage(p); turn.fixed = true; await settle(); return `已在「${old}」下新建子页面`; }
      if (action === 'compare') { await openReference(p.id); return `右侧正在对照「${old}」`; }
      await revealPost(p);
      return '已在文件管理器里显示';
    },
  }, {
    name: 'folders', description: '目录操作：list 列出；create 新建（value 是名字，folder 是上级）；rename 改名；move 移到 value 目录下；top_level 设为一级目录；delete 移到回收站。',
    args: { action: one('操作', ['list', 'create', 'rename', 'move', 'top_level', 'delete']), folder: str('目录名，例如「工作 / 周报」'), value: str('新名字或目标目录') },
    need: ['action'], label: () => T('整理目录'),
    async run({ action, folder = '', value = '' }, turn) {
      const list = () => folders().map(f => f.label).join('\n') || '还没有目录';
      if (action === 'list') return list();
      if (action === 'create') {
        const parent = folderAt(folder);
        if (!value.trim()) throw new Fail('没有给目录名');
        const made = await api('POST', '/folders', { parent, name: value.trim(), number: false });
        app.setExpanded(parent, true);
        await app.refreshList();
        turn.undo.push(async () => {
          await app.refreshList();
          if (app.allPosts.some(p => p.path.replaceAll('\\', '/').startsWith(made.path + '/'))) return false;   // in use by now
          await api('DELETE', '/folders', { path: made.path });
          await app.refreshList();
          return true;
        });
        return '已新建。现在的目录：\n' + list();
      }
      const path = folderAt(folder);
      if (path === POSTS_ROOT) throw new Fail('不能对最上层做这个操作，要指明目录');
      const label = path.split('/').pop();
      if (action === 'rename') {
        if (!value.trim()) throw new Fail('没有给新名字');
        const now = await renameFolder(path, value.trim());
        if (!now) throw new Fail('没有改成');
        turn.undo.push(async () => Boolean(await renameFolder(now, label)));
      } else if (action === 'move') {
        const dir = folderAt(value), was = path.replace(/\/[^/]*$/, '');
        if (dir === was) return '已经在那个目录里';
        const now = await put({ folder: path }, dir);
        if (!now) throw new Fail('没有移动成功');
        turn.undo.push(async () => Boolean(await put({ folder: now }, was)));
      } else if (action === 'top_level') {
        if (!await toSection(path)) throw new Fail('没有设成一级目录');
        turn.fixed = true;
      } else {
        if (!await consent(turn, T`删除「${label}」？`, T('连同里面的文章一起移到回收站，可以恢复。'), T('删除'))) return refused;
        const before = new Set((await api('GET', '/trash')).map(t => t.id));
        await app.deleteFolder(path, label);
        const gone = (await api('GET', '/trash')).find(t => !before.has(t.id));
        if (!gone) throw new Fail('没有删除');
        turn.undo.push(async () => { await api('POST', `/trash/${gone.id}/restore`); await app.refreshList(); return true; });
      }
      return '完成。现在的目录：\n' + list();
    },
  }, {
    name: 'trash', description: '回收站：list 列出，restore 恢复一项。', args: { action: one('操作', ['list', 'restore']), id: str('list 返回的编号') },
    need: ['action'], label: () => T('回收站'),
    async run({ action, id }) {
      const all = await api('GET', '/trash');
      if (action === 'list') return all.slice(0, 40).map((t, i) => `t${i + 1}「${t.title || '无标题'}」 原在 ${t.path}，${when(t.deletedAt)} 删除`).join('\n') || '回收站是空的';
      const t = all[Number(String(id).replace(/\D/g, '')) - 1];
      if (!t) throw new Fail('没有这一项，先 list');
      const { postId } = await api('POST', `/trash/${t.id}/restore`);
      turn.fixed = true;
      await app.refreshList();
      return `已恢复「${t.title}」` + (postId ? `，编号 ${nameOf(postId)}` : '');
    },
  }, {
    name: 'read_article', description: '读当前文章的正文，按块编号。', args: BLOCKS, label: () => T('读正文'),
    async run({ from, to }) {
      const { blocks } = await read();
      if (!from) return listBlocks(blocks, 20000);
      const s = span(blocks, from, to ?? from);
      return listBlocks(blocks.slice(s.first - 1, s.last), 20000);
    },
  }, {
    name: 'rewrite', description: '按要求改写已有文字并直接写入，例如改短、润色、翻译、换语气。不给块号时改选中的文字，没有选中就改光标所在的块；改全文用 whole。',
    args: { ...BLOCKS, whole: yes('改全文'), instruction: str('改写要求，写完整') }, need: ['instruction'], label: () => T('改写…'),
    async run(args, turn) {
      const t = await target(args, turn);
      const out = await compose(turn, 'edit', t.text.slice(t.from, t.to), args.instruction);
      return edit(turn, t.text, splice(t.text, t.from, t.to, out));
    },
  }, {
    name: 'write', description: '让 AI 按要求写一段新内容，直接插入文章。', args: { after: int('插在哪一块后面；0 是最前面，不填是文末'), instruction: str('要写什么，写完整') },
    need: ['instruction'], label: () => T('写作…'),
    async run({ after, instruction }, turn) {
      const { text, blocks } = await read();
      const n = after === undefined || after === null ? blocks.length : Number(after);
      if (!(n >= 0 && n <= blocks.length)) throw new Fail(`块号不对，现在是 0 到 ${blocks.length}`);
      const near = n > 0 ? `\n（这段内容会接在这一块后面：「${clip(blocks[n - 1].text, 200)}」。只输出新写的部分，不要重复已有内容。）` : '';
      const out = await compose(turn, 'ask', text, instruction + near);
      return edit(turn, text, insertAfter(text, blocks, n, out));
    },
  }, {
    name: 'insert_text', description: '把给定的 Markdown 原样插入为新的一块。表格、代码块、公式、图片、分割线也用它。', args: { after: int('插在哪一块后面；0 是最前面，不填是文末'), text: str('Markdown 内容') },
    need: ['text'], label: () => T('插入文字'),
    async run({ after, text: md }, turn) {
      const { text, blocks } = await read();
      const n = after === undefined || after === null ? blocks.length : Number(after);
      if (!(n >= 0 && n <= blocks.length)) throw new Fail(`块号不对，现在是 0 到 ${blocks.length}`);
      if (!md.trim()) throw new Fail('没有内容');
      return edit(turn, text, insertAfter(text, blocks, n, md));
    },
  }, {
    name: 'replace_text', description: '把正文里的一处或全部 find 换成 replace；replace 留空就是删掉。find 要和原文一字不差。',
    args: { find: str('原文'), replace: str('换成什么'), all: yes('全部替换'), block: int('只在这一块里找') }, need: ['find', 'replace'], label: () => T('替换文字'),
    async run({ find, replace, all, block }, turn) {
      if (!find) throw new Fail('没有给要找的文字');
      const { text, blocks } = await read();
      const s = block ? span(blocks, block) : { from: 0, to: text.length };
      const part = text.slice(s.from, s.to), times = part.split(find).length - 1;
      if (!times) throw new Fail(`没有找到「${clip(find, 40)}」`);
      if (times > 1 && !all) {
        const at = blocks.filter(b => b.text.includes(find)).map(b => b.n);
        throw new Fail(`「${clip(find, 40)}」有 ${times} 处，在第 ${at.join('、')} 块。给出 block，或 all: true`);
      }
      return `替换了 ${times} 处。` + await edit(turn, text, splice(text, s.from, s.to, part.split(find).join(replace)));
    },
  }, {
    name: 'delete_blocks', description: '删掉正文里的块。', args: BLOCKS, need: ['from'], label: () => T('删除段落'),
    async run({ from, to }, turn) {
      const { text, blocks } = await read(), s = span(blocks, from, to ?? from);
      return edit(turn, text, removeBlocks(text, blocks, s.first, s.last));
    },
  }, {
    name: 'move_blocks', description: '把几块移到另一块后面。', args: { ...BLOCKS, after: int('移到哪一块后面，0 是最前面') }, need: ['from', 'after'], label: () => T('移动段落'),
    async run({ from, to, after }, turn) {
      const { text, blocks } = await read(), s = span(blocks, from, to ?? from);
      after = Number(after);
      if (!(after >= 0 && after <= blocks.length) || (after >= s.first && after <= s.last)) throw new Fail('目标位置不对');
      const rest = removeBlocks(text, blocks, s.first, s.last);
      const at = after > s.last ? after - (s.last - s.first + 1) : after;
      return edit(turn, text, insertAfter(rest, blocksOf(rest), at, text.slice(s.from, s.to)));
    },
  }, {
    name: 'format', description: '设置格式。文字样式：bold italic underline strike code link color highlight size font clear；段落样式：h1 到 h6、paragraph、quote、ul、ol、todo。不给块号时用选中的文字或光标所在的块；words 只对块里的这几个字生效。',
    args: { ...BLOCKS, whole: yes('全文'), words: str('只对这些字生效'), style: one('样式', [...INLINE, 'clear', ...BLOCK]), value: str('颜色如 #c0392b，字号如 20px，字体名，或链接地址'), remove: yes('去掉这个样式') },
    need: ['style'], label: () => T('设置格式'),
    async run({ words, style, value = '', remove, ...where }, turn) {
      const t = await target(where, turn);
      let s = t;
      if (BLOCK.includes(style)) {
        const hit = t.blocks.filter(b => b.to > t.from && b.from < t.to);
        s = { from: hit[0].from, to: hit.at(-1).to };
        if (hit.some(b => /^(code|math|table|image|html)$/.test(b.kind))) throw new Fail('代码、公式、表格和图片不能改成这种样式');
        return edit(turn, t.text, splice(t.text, s.from, s.to, setBlock(t.text.slice(s.from, s.to), remove ? 'paragraph' : style)));
      }
      if (!remove) {
        if (style === 'size' && /^\d+$/.test(value)) value += 'px';
        const css = { color: 'color', highlight: 'background-color', size: 'font-size', font: 'font-family' }[style];
        if (css && (!CSS.supports(css, value) || /["<>;]/.test(value))) throw new Fail(`「${value}」不能用作 ${style} 的值`);
        if (style === 'link' && !/^(https?:\/\/|mailto:|#|\.{0,2}\/|[\w-]+\.(md|html)\b)[^\s()<>]*$/i.test(value)) throw new Fail('链接地址不对');
      }
      let part = t.text.slice(t.from, t.to), lead = '';
      if (words) {
        const at = part.indexOf(words);
        if (at < 0) throw new Fail(`这里没有「${clip(words, 40)}」`);
        lead = part.slice(0, at);
        s = { from: t.from + at, to: t.from + at + words.length };
        part = words;
      } else if (/^(```|~~~|\$\$|\|)/m.test(part)) throw new Fail('范围里有代码、公式或表格，请避开它们，或用 words 指定文字');
      const out = style === 'clear' ? part.split('\n').map(app.stripInline).join('\n')
        : words || !/(^|\n)$/.test(t.text.slice(0, s.from)) ? part.split('\n').map(l => l.trim() ? styleWords(l, style, value, remove) : l).join('\n')
          : styleLines(part, style, value, remove);
      return edit(turn, t.text, splice(t.text, s.from, s.to, out));
    },
  }, {
    name: 'select_text', description: '选中正文并滚动到那里，只是让用户看到，不改内容。', args: { ...BLOCKS, words: str('只选这些字') }, label: () => T('选中文字'),
    async run({ from, to, words }, turn) {
      const { text, blocks } = await read();
      const s = from ? span(blocks, from, to ?? from) : { from: 0, to: text.length };
      const at = words ? text.indexOf(words, s.from) : s.from, end = words ? at + words.length : s.to;
      if (at < 0 || end > s.to) throw new Fail(`没有找到「${clip(words, 40)}」`);
      if (isRich()) {
        const first = words || app.stripInline(text.slice(at, end).split('\n')[0].replace(/^(#{1,6}|>|[-*+]|\d+\.)\s+/, ''));
        if (!selectRich(first)) throw new Fail('在富文本里没有定位到');
      } else {
        editor.setSelectionRange(at, end);
        app.markText({ from: at, to: end });
        if (!topDialog()) editor.focus();
      }
      turn.selected = { picked: text.slice(at, end), from: at, to: end };
      return '已选中';
    },
  }, {
    name: 'set_properties', description: '设置当前文章的属性，只填要改的。', args: {
      summary: str('摘要，120 字以内'), add_tags: { type: 'array', items: { type: 'string' }, description: '加上的标签' },
      remove_tags: { type: 'array', items: { type: 'string' }, description: '去掉的标签' }, remove_cover: yes('去掉封面'),
      stage: one('发布阶段：draft 草稿、ready 待发布、sent 待确认、published 已发布', STAGES.map(s => s[0])),
    }, label: () => T('设置文章属性'),
    async run({ summary, add_tags: add = [], remove_tags: gone = [], remove_cover: bare, stage }, turn) {
      const p = here(), name = nameOf(p.id), old = { ...await readProps() };
      if (stage) stage = STAGES.find(s => s.includes(stage))?.[0];
      if (!old.tags) throw new Fail('读不到文章属性');
      const change = {};
      if (summary !== undefined) change.summary = summary.trim();
      if (add.length || gone.length) change.tags = [...new Set([...old.tags.filter(t => !gone.includes(t)), ...add.map(t => t.replace(/^#/, '').trim()).filter(Boolean)])];
      if (bare) change.cover = '';
      if (Object.keys(change).length) {
        if (!await saveProps(change)) throw new Fail('没有保存成功');
        turn.undo.push(async () => {
          if (app.current?.id !== p.id) await app.open(p.id);
          return saveProps(Object.fromEntries(Object.keys(change).map(k => [k, old[k]])));
        });
      }
      if (stage && stage !== p.stage) {
        const was = p.stage;
        await setStage(p, stage);
        if (article(name).stage !== stage) throw new Fail('发布阶段没有改成');
        turn.undo.push(async () => { await setStage(article(name), was); return true; });
      }
      const now = await readProps();
      return `摘要：${now.summary || '（无）'}；标签：${now.tags.join('、') || '（无）'}；封面：${now.cover ? '有' : '无'}；阶段：${STAGES.find(s => s[0] === article(name).stage)?.[1]}`;
    },
  }, {
    name: 'versions', description: '版本历史：list 列出；save 存一个快照；restore 恢复到某个版本。', args: { action: one('操作', ['list', 'save', 'restore']), id: int('list 返回的版本号') },
    need: ['action'], label: () => T('版本历史'),
    async run({ action, id }, turn) {
      const p = here();
      if (action === 'save') {
        if (!await app.flush()) throw new Fail('文章还没保存成功');
        await api('POST', `/posts/${p.id}/versions`);
        return '已存快照';
      }
      const all = await api('GET', `/posts/${p.id}/versions`);
      if (action === 'list') return all.slice(0, 30).map(v => `${v.id}：${when(v.createdAt)}，${v.wordCount} 字`).join('\n') || '还没有快照';
      const v = all.find(x => x.id === Number(id));
      if (!v) throw new Fail('没有这个版本，先 list');
      const { text } = await read(), { body } = await api('GET', `/posts/${p.id}/versions/${v.id}`);
      if (!await consent(turn, T`恢复到 ${when(v.createdAt)} 的版本？`, T('现在的内容会先存进版本历史。'), T('恢复'))) return refused;
      return edit(turn, text, body);
    },
  }, {
    name: 'export_article', description: '把当前文章导出成文件。', args: { format: one('格式', ['md', 'html', 'docx', 'pdf']) }, need: ['format'],
    label: ({ format }) => T`导出 ${({ md: 'Markdown', html: 'HTML', docx: 'Word', pdf: 'PDF' })[format] || ''}`,
    async run({ format }) {
      here();
      const before = topDialog(), at = ['md', 'html', 'docx', 'pdf'].indexOf(format);
      if (at < 0) throw new Fail('格式只能是 md、html、docx、pdf');
      $('#export').click();
      if (!await opened(before)) throw new Fail('导出窗口没有打开');
      $('#exportCards').children[at].click();
      return format === 'pdf' ? '已打开 PDF 的打印页；没看到的话，是浏览器拦下了新窗口' : '已导出，文件在下载目录，或按系统提示选择位置';
    },
  }, {
    name: 'set_view', description: '改变界面显示。开关类 value 用 on 或 off：sidebar 侧栏、partner 写作搭档、split_preview 分栏预览、outline 本页目录、toolbar 格式工具栏、typewriter 打字机模式、properties 文章属性。选项类 value 用中文名：mode（Markdown、富文本、专注）、background（纸白、米黄、薄荷、淡绿、天青、深褐、极夜、墨蓝）、font（黑体、宋体、楷体、仿宋、圆体、等宽）、font_size（14 到 24）、line_width（窄、标准、宽、全宽）、line_spacing（紧凑、标准、宽松、很宽）、preview_theme。',
    args: { name: one('哪一项', [...Object.keys(SWITCHES), ...Object.keys(CHOICES)]), value: str('on、off 或选项名') }, need: ['name', 'value'], label: () => T('调整界面'),
    async run({ name, value }, turn) {
      const want = String(value);
      if (SWITCHES[name]) {
        const [is, flip] = SWITCHES[name](), to = want === 'toggle' ? !is : /^(on|true|1|开|打开|显示|展开)$/i.test(want);
        if (is === to) return '本来就是这样';
        flip();
        turn.undo.push(async () => { flip(); return true; });
        return to ? '已打开' : '已关闭';
      }
      if (!CHOICES[name]) throw new Fail('没有这一项');
      const select = $(CHOICES[name]), old = select.value;
      const got = pick(select, want);
      await settle();
      turn.undo.push(async () => { select.value = old; select.dispatchEvent(new Event('change')); await settle(); return true; });
      return `已改为「${got}」`;
    },
  }, {
    name: 'open_window', description: '打开一个窗口，返回里面能操作的东西，再用 press 和 fill 操作。publish 发布当前文章；board 发布看板；materials 从素材库插图；stats 字数统计和写作目标；sound 环境音；open_or_import 打开或导入文件；settings_ 开头的是设置里的各页。',
    args: { name: one('窗口', Object.keys(WINDOWS)) }, need: ['name'], label: () => T('打开窗口'),
    async run({ name }) {
      if (!WINDOWS[name]) throw new Fail('没有这个窗口');
      if (NEEDS_ARTICLE.includes(name)) here();
      for (let n = 0; topDialog() && topDialog() !== $('#askDialog') && n < 5; n++) closeTop();
      await settle();
      const before = topDialog();
      await WINDOWS[name]();
      if (!await opened(before)) throw new Fail('窗口没有打开');
      return readScreen();
    },
  }, {
    name: 'close_window', description: '关掉最前面的窗口或菜单。', args: {}, label: () => T('关闭窗口'),
    async run() {
      if (topDialog() === $('#askDialog')) throw new Fail('这个问题要用户自己回答');
      return closeTop() ? '已关闭' : '没有打开的窗口';
    },
  }, {
    name: 'read_screen', description: '看现在界面上能操作的按钮、输入框和选项，返回编号。', args: {}, label: () => T('看界面'),
    run: async () => readScreen(),
  }, {
    name: 'press', description: '点击 read_screen 里的一个按钮。', args: { id: str('编号，例如 e12') }, need: ['id'],
    run: ({ id }, turn) => { turn.fixed = true; return press(id, turn); },
  }, {
    name: 'fill', description: '填写输入框、选择选项或勾选。选项填选项名，勾选框填 on 或 off。', args: { id: str('编号'), value: str('内容'), enter: yes('填完按回车') }, need: ['id', 'value'],
    run: ({ id, value, enter }, turn) => { turn.fixed = true; return fill(id, String(value), enter, turn); },
  }, {
    name: 'copy_for_wechat', description: '把当前文章带排版复制到剪贴板，用来粘贴到公众号后台。', args: {}, label: () => T('复制到公众号'),
    async run() {
      here();
      const btn = $('#copy');
      btn.click();
      for (let n = 0; n < 100 && btn.disabled; n++) await settle();
      return '完成，结果看界面提示';
    },
  }, {
    name: 'undo', description: '撤销之前的语音指令所做的事。', args: {}, label: () => T('撤销'),
    run: async () => await undoLast() || '没有可以撤销的语音指令',
  },
];
const described = TOOLS.map(t => ({
  name: t.name, description: t.description,
  parameters: { type: 'object', properties: t.args, required: t.need || [] },
}));

// ---- what is going on, for the model ---------------------------------------

async function stateFor(turn) {
  const out = [], p = app.current && (post(app.current.id) || app.current);
  if (p) {
    const { text, blocks } = await read();
    turn.selected = await pointed(text, blocks);
    const { picked, first, last } = turn.selected;
    const at = first ? `[${first}]${last > first ? ` 到 [${last}]` : ''}` : '';
    out.push(`打开的文章：${nameOf(p.id)}「${titleOf(p)}」，在「${placeOf(p)}」，${{ markdown: 'Markdown', rich: '富文本', focus: '专注' }[app.mode]}模式`,
      '正文（[块号·第几段]）：', listBlocks(blocks),
      picked ? `选中了 ${at} 里的文字：「${clip(picked, 300)}」` : at ? `没有选中文字，光标在 ${at}` : '没有选中文字');
  } else out.push('没有打开文章');
  if (topDialog()) out.push('', readScreen());
  const recent = [...app.allPosts].sort((a, b) => b.updatedAt - a.updatedAt).slice(0, 8);
  out.push('', '最近的文章：', ...recent.map(row));
  return out.join('\n');
}

// ---- instructions ----------------------------------------------------------

const done = [];      // instructions that can be taken back, latest last
const talk = [];      // what was said and done, for "again" and "it"
export const forget = () => { talk.length = 0; };

function begin(signal, show) {
  return { signal, step: show.step, text: show.text, undo: [], fixed: false, kept: new Set(), selected: null, did: [] };
}
// fixed: some of it cannot be taken back from here. That is remembered too,
// or "undo" would take back something older instead.
function finish(turn, said) {
  if (turn.undo.length || turn.fixed) done.push({ said, undo: turn.undo, fixed: turn.fixed });
  if (done.length > 30) done.shift();
}

// Takes back everything the last instruction did. Resolves to what to say
// about it, or '' if there is nothing to take back.
export async function undoLast() {
  const last = done.pop();
  if (!last) return '';
  if (!last.undo.length) return T`「${clip(last.said, 20)}」做的事不能用语音撤销，要手动改回来`;
  let missed = last.fixed;
  for (const back of last.undo.reverse()) {
    try { if (!await back()) missed = true; } catch { missed = true; }
  }
  return missed ? T`「${clip(last.said, 20)}」没能全部撤销：有的地方后来又改过，或者要手动改回来` : T`已撤销「${clip(last.said, 20)}」`;
}

// What goes wrong is told to the model, or thrown if there is none to tell.
async function carryOut(name, args, turn, alone = false) {
  const tool = TOOLS.find(t => t.name === name);
  if (!tool) return `错误：没有 ${name} 这个工具`;
  const said = [];
  const hear = e => said.push(e.text);
  hooks.addEventListener('toast', hear);
  let result;
  try {
    for (const k of tool.need || []) if (args?.[k] === undefined || args[k] === null) throw new Fail(`缺少参数 ${k}`);
    if (tool.label) turn.step(tool.label(args || {}));
    result = await tool.run(args || {}, turn);
    turn.did.push(name);
  } catch (err) {
    if (alone || err instanceof Stopped) throw err;
    result = '错误：' + err.message;
  } finally {
    hooks.removeEventListener('toast', hear);
  }
  return said.length ? `${result}\n界面提示：${said.join('；')}` : result;
}

// Runs one instruction to its end. show has step(text, waiting) and
// text(sofar). Resolves to what the model says about it, null if it was not
// meant for the app, and whether there is anything to take back.
export async function instruct(said, signal, show) {
  const turn = begin(signal, show);
  let doing;   // the call under way, which a stop does not end at once
  unmark();
  try {
    show.step(T('想一想…'));
    const { jobId } = await api('POST', '/voice/agent', { text: said, state: await stateFor(turn), history: talk.slice(-6), tools: described });
    const reply = await follow(jobId, signal, {
      async call({ id, name, args }) {
        let result;
        doing = carryOut(name, args, turn);
        try { result = await doing; } catch { return; }   // stopped
        if (signal.aborted) return;
        show.step(T('想一想…'));
        await api('POST', `/voice/agent/result/${id}`, { result }).catch(() => {});
      },
    });
    if (/^忽略[。.]?$/.test(reply) && !turn.did.length) return { reply: null };
    talk.push({ said, did: clip(reply || turn.did.join('、') || '没有操作', 200) });
    return { reply, undoable: turn.undo.length > 0 };
  } catch (err) {
    talk.push({ said, did: err instanceof Stopped ? '用户中途叫停' : '没有完成' });
    throw err;
  } finally {
    await doing?.catch(() => {});
    finish(turn, said);
  }
}

// For what was pressed on the person's word alone.
export const pressed = said => finish({ undo: [], fixed: true }, said);

// Runs one tool without asking the model which, for the plainest requests.
// Resolves to what the tool says.
export async function direct(said, name, args, signal, show) {
  const turn = begin(signal, show);
  unmark();
  try {
    if (app.current) {
      const { text, blocks } = await read();
      turn.selected = await pointed(text, blocks);
    }
    const result = await carryOut(name, args, turn, true);
    talk.push({ said, did: name });
    return result;
  } finally {
    finish(turn, said);
  }
}
export { Fail, Stopped };
