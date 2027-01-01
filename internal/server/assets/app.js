import {
  EditorView, basicSetup, markdown,
  syntaxHighlighting, tagHighlighter, tags,
  Decoration, ViewPlugin, MatchDecorator, WidgetType, keymap, Prec,
} from './vendor/codemirror.js';
import { T, fromServer, language, languageChoice, locale, setLanguage } from './i18n.js';
import { renderDiff } from './diff.js';

// A pasted image arrives as a base64 data URI, thousands of characters on
// one line, which buries the text around it. Show it as a small label
// instead. The document is unchanged: this only affects display, and the
// range is atomic so the cursor steps over it rather than into it.
class DataUriWidget extends WidgetType {
  constructor(mime, bytes) { super(); this.mime = mime; this.bytes = bytes; }
  eq(other) { return other.mime === this.mime && other.bytes === this.bytes; }
  toDOM() {
    const el = document.createElement('span');
    el.className = 'cm-datauri';
    const kb = this.bytes >= 1024 * 1024
      ? (this.bytes / 1024 / 1024).toFixed(1) + ' MB'
      : Math.max(1, Math.round(this.bytes / 1024)) + ' KB';
    const kind = this.mime.startsWith('image/') ? T('图片') : T('内嵌数据');
    el.textContent = `${kind} · ${this.mime.split('/')[1] || this.mime} · ${kb}`;
    el.title = T('内嵌的 base64 数据，已折叠显示，文件内容没有改动');
    return el;
  }
  ignoreEvent() { return false; }
}

const dataUriMatcher = new MatchDecorator({
  regexp: /data:([\w/+.-]+);base64,[A-Za-z0-9+/=]{120,}/g,
  decoration: m => Decoration.replace({
    widget: new DataUriWidget(m[1], Math.round((m[0].length - m[1].length) * 0.75)),
  }),
});

const collapseDataUris = ViewPlugin.fromClass(class {
  constructor(view) { this.decorations = dataUriMatcher.createDeco(view); }
  update(u) { this.decorations = dataUriMatcher.updateDeco(u, this.decorations); }
}, {
  decorations: v => v.decorations,
  provide: plugin => EditorView.atomicRanges.of(
    view => view.plugin(plugin)?.decorations || Decoration.none),
});

// Markdown tokens get plain class names rather than inline colours, so the
// stylesheet decides how they look and every writing background can style
// them through its own variables. Markup characters (#, **, >) are faded
// so the text reads as prose rather than syntax.
const markdownClasses = tagHighlighter([
  { tag: tags.heading1, class: 'tok-h1' },
  { tag: tags.heading2, class: 'tok-h2' },
  { tag: tags.heading3, class: 'tok-h3' },
  { tag: tags.heading,  class: 'tok-h4' },
  { tag: tags.strong, class: 'tok-strong' },
  { tag: tags.emphasis, class: 'tok-em' },
  { tag: tags.strikethrough, class: 'tok-strike' },
  { tag: tags.link, class: 'tok-link' },
  { tag: tags.url, class: 'tok-url' },
  { tag: tags.monospace, class: 'tok-code' },
  { tag: tags.quote, class: 'tok-quote' },
  { tag: tags.contentSeparator, class: 'tok-hr' },
  { tag: tags.processingInstruction, class: 'tok-mark' },
  { tag: tags.labelName, class: 'tok-label' },
  { tag: tags.comment, class: 'tok-comment' },
]);

const $ = s => document.querySelector(s);

// What other modules follow: 'opened' and 'left' for the current article,
// 'leaving' while the article or mode about to change is still on screen,
// 'content' and 'selection' while writing, 'history' when there is something
// else to undo in rich text, 'replaced' when an edit drew all of it anew,
// 'mode', 'list', 'palette'. 'moved' has in ids the new IDs, by the old ones,
// of articles that go by another now.
const hooks = new EventTarget();
const emit = (name, more) => hooks.dispatchEvent(Object.assign(new Event(name), more));

// CodeMirror replaces the textarea, but the rest of the app was written
// against `value`, `selectionStart` and `selectionEnd`. Exposing those on
// the view keeps thirty call sites unchanged and keeps the editor
// swappable later.
//
// onChange sees every change, with its CodeMirror ChangeSet; onInput only
// those the person made, not text the app loaded.
const EditorState = new EditorView().state.constructor;

// CodeMirror's search panel speaks English unless told otherwise.
const PHRASES = language === 'en' ? {} : {
  Find: '查找', Replace: '替换为', next: '下一个', previous: '上一个', all: '全部选中',
  'match case': '区分大小写', 'by word': '全词匹配', regexp: '正则', replace: '替换', 'replace all': '全部替换',
  close: '关闭', 'current match': '当前匹配', 'on line': '行', 'replaced $ matches': '已替换 $ 处',
  'replaced match on line $': '已替换第 $ 行的匹配', 'Go to line': '跳到行', go: '跳转',
  'Folded lines': '已折叠的行', 'Unfolded lines': '已展开的行', 'folded code': '已折叠', unfold: '展开',
  'Fold line': '折叠', 'Unfold line': '展开',
};
// Chinese brackets and quotes close themselves too, before a space, the end
// of the line or other punctuation, as the English ones do.
const PAIRS = [{ closeBrackets: {
  brackets: ['(', '[', '{', "'", '"', '（', '【', '《', '「', '『', '“', '‘'],
  before: ')]}:;>，。、；：！？）】》」』”’',
} }];

// Marks the text a spoken instruction just changed, until something else is
// done. markText(null) takes the mark away.
let markNext;
const changedText = ViewPlugin.fromClass(class {
  constructor() { this.decorations = Decoration.none; }
  update(u) {
    if (markNext === undefined) {
      if (u.docChanged) this.decorations = this.decorations.map(u.changes);
      return;
    }
    const to = Math.min(markNext?.to ?? 0, u.state.doc.length), from = markNext?.from ?? 0;
    markNext = undefined;
    this.decorations = from < to
      ? Decoration.set([Decoration.mark({ class: 'cm-voiced' }).range(from, to)]) : Decoration.none;
  }
}, { decorations: v => v.decorations });
function markText(range) {
  markNext = range;
  editor.view.dispatch(range
    ? { effects: EditorView.scrollIntoView(Math.min(range.from, editor.value.length), { y: 'center' }) } : {});
}

function createEditor(mount, { onInput, onChange, onBlur, onSelection, onPaste }) {
  let loading = false;
  const extensions = [
    basicSetup,
    markdown(),
    syntaxHighlighting(markdownClasses),
    EditorState.phrases.of(PHRASES),
    EditorState.languageData.of(() => PAIRS),
    collapseDataUris,
    changedText,
    EditorView.lineWrapping,
    EditorView.updateListener.of(u => {
      if (u.docChanged) onChange?.(u.changes);
      if (u.docChanged && !loading) onInput?.();
      if (u.docChanged || u.selectionSet) onSelection?.();
    }),
    // High precedence: the default keymap binds Mod-i to selecting the
    // parent syntax node, which would swallow italic.
    Prec.high(keymap.of([
      { key: 'Mod-b', run: () => formatCommand('bold') },
      { key: 'Mod-i', run: () => formatCommand('italic') },
      { key: 'Mod-u', run: () => formatCommand('underline') },
      { key: 'Mod-Shift-x', run: () => formatCommand('strike') },
      { key: 'Mod-e', run: () => formatCommand('code') },
      { key: 'Mod-k', run: () => linkOrPalette() },
    ])),
    EditorView.domEventHandlers({
      blur: () => { onBlur?.(); },
      paste: e => onPaste?.(e) || false,
    }),
  ];
  const view = new EditorView({ parent: mount, doc: '', extensions });

  return {
    view,
    get value() { return view.state.doc.toString(); },
    // Replaces only the part that differs, so the cursor, the scroll
    // position and undo survive a small change to a long article.
    set value(text) {
      const old = this.value;
      if (text === old) return;
      let from = 0, tail = 0;
      const max = Math.min(old.length, text.length);
      while (from < max && old[from] === text[from]) from++;
      while (tail < max - from && old[old.length - 1 - tail] === text[text.length - 1 - tail]) tail++;
      loading = true;
      try {
        view.dispatch({ changes: {
          from, to: old.length - tail, insert: text.slice(from, text.length - tail),
        } });
      } finally { loading = false; }
    },
    // Starts over with another document. A fresh state rather than a
    // change: otherwise undo would bring the previous article's text back
    // into this one.
    reset(text) {
      view.setState(view.state.constructor.create({ doc: text, extensions }));
      view.scrollDOM.scrollTop = 0;
      onSelection?.();
    },
    get selectionStart() { return view.state.selection.main.from; },
    get selectionEnd() { return view.state.selection.main.to; },
    setSelectionRange(from, to) {
      const max = view.state.doc.length;
      view.dispatch({
        selection: { anchor: Math.min(from, max), head: Math.min(to, max) },
      });
    },
    focus() { view.focus(); },
    // Kept so existing display toggles still work on the container.
    style: mount.style,
    addEventListener() {},   // input and blur are wired above
  };
}

const listEl = $('#list'), statusEl = $('#status'),
      wordsEl = $('#words'), emptyEl = $('#empty'), panesEl = $('#panes'),
      previewEl = $('#preview'), themeSel = $('#theme'), toastEl = $('#toast');

let theme = localStorage.getItem('cw.theme') || 'default';
let renderTimer = null;

const editor = createEditor($('#editor'), {
  onInput: () => handleEditorInput(),
  // Keeps a pending AI result aimed at the same words while text around
  // them is edited.
  onChange: changes => {
    for (const p of pendingPastes) {
      p.from = changes.mapPos(p.from, 1);
      p.to = Math.max(p.from, changes.mapPos(p.to, -1));
    }
    if (lastScope?.start === undefined) return;
    lastScope.start = changes.mapPos(lastScope.start, 1);
    lastScope.end = Math.max(lastScope.start, changes.mapPos(lastScope.end, -1));
  },
  onBlur: () => save(),
  onSelection: () => { syncFormatState(); emit('selection'); },
  onPaste: e => pasteImages(e),
});

// Scroll sync between the markdown source and the preview.
//
// The server tags each preview block with the source line it starts on
// (data-line). Positions between two tagged blocks are interpolated, so
// untagged content such as code blocks and diagrams still tracks smoothly.
// Whichever side the user scrolls leads; the other side's scroll events are
// ignored until the leader has been still for a moment, or the two would
// chase each other.
const scrollSync = (() => {
  const view = editor.view, scroller = view.scrollDOM;
  let anchors = [];        // [{ line, top }], ascending in both
  let lead = null, leadTimer = 0, frame = 0;

  const claim = side => {
    lead = side;
    clearTimeout(leadTimer);
    leadTimer = setTimeout(() => { lead = null; }, 150);
  };
  const later = fn => {
    cancelAnimationFrame(frame);
    frame = requestAnimationFrame(fn);
  };

  // Maps a value of one key to the other by interpolating between the
  // anchors on either side of it.
  function interpolate(key, val, out) {
    if (!anchors.length) return 0;
    let lo = 0, hi = anchors.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (anchors[mid][key] <= val) lo = mid; else hi = mid - 1;
    }
    const a = anchors[lo], b = anchors[lo + 1];
    if (!b || b[key] === a[key]) return a[out];
    const t = Math.min(1, Math.max(0, (val - a[key]) / (b[key] - a[key])));
    return a[out] + t * (b[out] - a[out]);
  }

  function measure() {
    const doc = previewDoc();
    anchors = [];
    if (!doc) return;
    const y = doc.defaultView.scrollY;
    const list = [{ line: 1, top: 0 }];
    for (const el of doc.querySelectorAll('[data-line]')) {
      const line = +el.dataset.line;
      const top = el.getBoundingClientRect().top + y;
      const prev = list[list.length - 1];
      // A nested block shares its parent's line; floated or positioned
      // content can sit above what precedes it. Either would break the
      // ordering the interpolation relies on.
      if (line <= prev.line || top < prev.top) continue;
      list.push({ line, top });
    }
    const root = doc.querySelector('.cw-root');
    const end = root ? root.getBoundingClientRect().bottom + y : doc.body.scrollHeight;
    list.push({
      line: view.state.doc.lines + 1,
      top: Math.max(end, list[list.length - 1].top),
    });
    anchors = list;
  }

  // The source line at the top of the editor, with the fraction of it
  // already scrolled past.
  function editorLine() {
    const y = scroller.getBoundingClientRect().top - view.documentTop;
    if (y <= 0) return 1;
    const block = view.lineBlockAtHeight(y);
    const first = view.state.doc.lineAt(block.from).number;
    const last = view.state.doc.lineAt(block.to).number;
    const t = Math.min(1, Math.max(0, (y - block.top) / (block.height || 1)));
    return first + t * (last - first + 1);
  }

  function scrollEditorTo(line) {
    const doc = view.state.doc;
    const n = Math.min(doc.lines, Math.max(1, Math.floor(line)));
    const block = view.lineBlockAt(doc.line(n).from);
    const target = block.top + Math.min(1, line - n) * block.height;
    const current = scroller.getBoundingClientRect().top - view.documentTop;
    scroller.scrollTop += target - current;
  }

  function toPreview() {
    const doc = previewDoc();
    if (!doc) return;
    const top = scroller.scrollTop <= 0 ? 0 : interpolate('line', editorLine(), 'top');
    doc.defaultView.scrollTo(0, top);
  }

  function toEditor() {
    const doc = previewDoc();
    if (!doc) return;
    const y = doc.defaultView.scrollY;
    if (y <= 0) scroller.scrollTop = 0;
    else scrollEditorTo(interpolate('top', y, 'line'));
  }

  scroller.addEventListener('scroll', () => {
    if (lead === 'preview') return;
    claim('editor');
    later(toPreview);
  }, { passive: true });

  return {
    // Called with each new preview document, whose window is new too.
    attach(win) {
      win.addEventListener('scroll', () => {
        if (lead === 'editor') return;
        claim('preview');
        later(toEditor);
      }, { passive: true });
      // Images change the layout as they arrive.
      win.document.addEventListener('load', e => {
        if (e.target.tagName === 'IMG') this.refresh();
      }, true);
    },
    // After the preview's content or size changes, the editor leads: it is
    // where the writing happens.
    refresh() {
      measure();
      if (lead === 'preview') return;
      later(toPreview);
    },
  };
})();

// Where images still being stored will go in the markdown, moved along
// with edits made in the meantime.
const pendingPastes = new Set();

let allPosts = [];     // every article in the list, latest edit first
let emptyFolders = []; // folders with no articles, by path
let current = null;   // { id, hash, path, outside, title, formerIds }
let folder = null;    // path of the opened folder the list is narrowed to
let saveTimer = null;
let dirty = false;    // there are edits the server does not have
let edits = 0;        // counts edits, to tell whether more came in meanwhile

const api = async (method, path, body) => {
  const res = await fetch('/api' + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  if (res.status === 204) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw Object.assign(new Error(fromServer(data.error) || res.statusText), { status: res.status, data });
  return data;
};

// Counting lives on the server so the editor, the post list and the
// stats panel can never disagree. A local estimate keeps the toolbar
// responsive between round trips.
const estimateWords = t => (t
  .replace(/data:[\w/+.-]+;base64,[A-Za-z0-9+/=]+/g, '')
  .replace(/\]\([^)\s]*\)/g, ']')
  .match(/[\u4e00-\u9fff\u3040-\u30ff\uac00-\ud7af]|[A-Za-z0-9]+/g) || []).length;

async function refreshList() {
  // Saving refreshes the list, which must not replace search results.
  const q = searchEl.value;
  if (q.trim()) return runSearch(q);
  const [posts, folders, arranged, atTop] = await Promise.all([
    api('GET', '/posts'), api('GET', '/folders').catch(() => []), api('GET', '/order').catch(() => ({})),
    api('GET', '/sections').catch(() => []),
  ]);
  allPosts = posts;
  sections = atTop;
  // Moved, it is somewhere else now, which links in it go by.
  const here = posts.find(p => p.id === current?.id);
  if (here) current.path = here.path;
  emptyFolders = folders;
  order = arranged;
  pageOfDir = new Map(posts.map(p => [subDir(p), p]));
  emit('list');
  if (searchEl.value !== q) return;
  if (listView === 'tree') {
    renderTree(posts);
    return;
  }
  const shown = folder ? posts.filter(p => inFolder(p, folder)) : posts;
  listEl.replaceChildren(...shown.map(postItem));
}

function postItem(p) {
  const el = document.createElement('div');
  el.dataset.id = p.id;
  el.className = 'item' + (current?.id === p.id ? ' active' : '');
  el.innerHTML = `<div class="t"></div><div class="m"></div>`;
  el.querySelector('.t').textContent = p.title || T('无标题');
  el.querySelector('.m').textContent =
    T`${p.wordCount} 字 · ${new Date(p.updatedAt * 1000).toLocaleDateString(locale)}` +
    (p.outside ? ` · ${p.path.split(/[\\/]/).pop()}` : '');
  if (p.outside) el.title = p.path;
  el.onclick = () => open(p.id);

  const del = document.createElement('button');
  del.className = 'item-del';
  del.textContent = '×';
  del.title = T('删除');
  del.onclick = e => {
    e.stopPropagation();   // do not open the post we are removing
    deletePost(p);
  };
  el.append(del);
  return el;
}

// ---- 目录树 -------------------------------------------------------------

let listView = localStorage.getItem('cw.list') === 'recent' ? 'recent' : 'tree';
let openedFolders = [];   // [{ path, name }], opened from outside the workspace
let sections = [];        // names of the folders shown beside the articles
let treePosts = [];       // what the tree was last drawn from
let scrollToActive = false;

// What is expanded, by path. What is not listed is collapsed, except the
// sections.
let treeOpen = null;
try { treeOpen = JSON.parse(localStorage.getItem('cw.tree')); } catch { /* start afresh */ }
let treeUntouched = !treeOpen || typeof treeOpen !== 'object';
if (treeUntouched) treeOpen = {};

const POSTS_ROOT = 'posts';
const LOOSE_ROOT = '';    // files opened one by one, which have no folder here
const FAVORITES = '*';    // the section of favorites, which is no folder
const byName = new Intl.Collator('zh-CN', { numeric: true }).compare;

// The directories a post is shown under, outermost first.
function treePath(p) {
  let root = { path: POSTS_ROOT, name: T('我的文章') };
  const section = sections.find(name => inFolder(p, `${POSTS_ROOT}/${name}`));
  if (section !== undefined) root = { path: `${POSTS_ROOT}/${section}`, name: section };
  if (p.outside) {
    // Of opened folders that contain each other, the innermost.
    root = openedFolders.filter(f => inFolder(p, f.path))
      .sort((a, b) => b.path.length - a.path.length)[0];
    if (!root) return [{ path: LOOSE_ROOT, name: T('单独打开的文件') }];
  }
  const dirs = [root];
  let path = root.path;
  for (const name of p.path.slice(root.path.length).split(/[\\/]/).filter(Boolean).slice(0, -1)) {
    path += '/' + name;
    dirs.push({ path, name });
  }
  return dirs;
}

// The folder holding the pages under a page: the one beside it, of the
// same name.
const fileName = p => p.path.split(/[\\/]/).pop();
const subDir = p => `${treePath(p).at(-1).path}/${fileName(p).replace(/\.[^.]+$/, '')}`;

let order = {};              // names in the order they were dragged into, by folder
let pageOfDir = new Map();   // page, by the folder of the pages under it
let drawnNames = new Map();  // names as the tree shows them, by folder

const pageAt = path => pageOfDir.get(path);
const namesIn = path => drawnNames.get(path) || [];

// What to call a directory: one with a page's subpages goes by its title.
const dirTitle = d => { const p = pageAt(d.path); return p ? p.title || T('无标题') : d.name; };

function buildTree(posts) {
  const roots = new Map();
  const nodeIn = (siblings, { path, name }) => {
    if (!siblings.has(path)) siblings.set(path, { path, name, dirs: new Map(), posts: [] });
    return siblings.get(path);
  };
  nodeIn(roots, { path: POSTS_ROOT, name: T('我的文章') });
  for (const name of sections) nodeIn(roots, { path: `${POSTS_ROOT}/${name}`, name });
  for (const path of emptyFolders) {
    let siblings = roots;
    const outside = path !== POSTS_ROOT && !path.startsWith(POSTS_ROOT + '/');
    for (const dir of treePath({ path: path + '/x', outside })) siblings = nodeIn(siblings, dir).dirs;
  }
  for (const f of openedFolders) nodeIn(roots, f).opened = f;
  for (const p of posts) {
    let siblings = roots, node;
    for (const dir of treePath(p)) {
      node = nodeIn(siblings, dir);
      siblings = node.dirs;
    }
    node.posts.push(p);
  }
  // Deleted, or never used, it is not there until something is put in it.
  const main = roots.get(POSTS_ROOT);
  if (!main.posts.length && !main.dirs.size) roots.delete(POSTS_ROOT);
  return [...roots.values()];
}

// The rows in a directory, in order: folders, and pages with what is
// under them.
function contentsOf(node) {
  const dirs = [...node.dirs.values()].sort((a, b) => byName(a.name, b.name));
  const plain = new Map(dirs.map(d => [d.path, d]));
  // By file name: titles change while they are being typed.
  const pages = node.posts.sort((a, b) => byName(a.path, b.path)).map(p => {
    const path = subDir(p), under = plain.get(path);
    plain.delete(path);
    return { name: fileName(p), path, post: p, node: under };
  });
  const rows = [...[...plain.values()].map(d => ({ name: d.name, path: d.path, node: d })), ...pages];
  // Then as dragged by hand; what was never dragged comes last.
  const at = new Map((order[node.path] || []).map((name, i) => [name, i]));
  const rank = r => at.get(r.name) ?? at.size;
  if (at.size) rows.sort((a, b) => rank(a) - rank(b));
  drawnNames.set(node.path, rows.map(r => r.name));
  return rows;
}

const isSection = path => sections.some(name => path === `${POSTS_ROOT}/${name}`);

function setExpanded(path, on) {
  treeUntouched = false;
  treeOpen[path] = on;
  localStorage.setItem('cw.tree', JSON.stringify(treeOpen));
}

// What was expanded stays so when it is moved or renamed.
function moveExpanded(from, to) {
  if (from === to) return;
  for (const path of Object.keys(treeOpen)) {
    if (path !== from && !path.startsWith(from + '/')) continue;
    treeOpen[to + path.slice(from.length)] = treeOpen[path];
    delete treeOpen[path];
  }
  localStorage.setItem('cw.tree', JSON.stringify(treeOpen));
}

// Expands what a post is in, so that it can be seen.
function revealInTree(p) {
  for (const dir of treePath(p)) setExpanded(dir.path, true);
  scrollToActive = true;
}

function renderTree(posts) {
  treePosts = posts;
  // The first time, show where the latest article is.
  if (treeUntouched && posts.length) revealInTree(posts[0]);

  const active0 = document.activeElement, focusedRow = active0?.closest?.('#list [data-key]');
  const focused = focusedRow?.dataset.key;
  const focusedPart = active0 === focusedRow ? null : active0?.matches?.('.fold') ? '.fold' : '.dir-name';
  drawnNames = new Map();
  const rows = [];
  const addContents = (node, depth) => {
    const items = contentsOf(node);
    for (const item of items) {
      const expanded = treeOpen[item.path] ?? false;
      const holds = item.node && (item.node.posts.length || item.node.dirs.size);
      if (item.post) rows.push(pageRow(item, depth, node.path, holds || !item.post.outside, expanded));
      else rows.push(dirRow(item, depth, node.path, expanded));
      if (!expanded) continue;
      if (holds) addContents(item.node, depth + 1);
      else if (!item.post?.outside) rows.push(hintRow(item.post ? T('没有子页面') : T('还没有内容'), depth + 1));
    }
    return items.length;
  };
  const addSection = (key, name, fill) => {
    const expanded = treeOpen[key] ?? true;
    rows.push(sectionRow(key, name, expanded));
    if (expanded) fill();
  };
  const favorites = posts.filter(p => p.favorite);
  if (favorites.length) {
    addSection(FAVORITES, T('收藏'), () => {
      for (const p of favorites) {
        const el = postItem(p);
        el.style.setProperty('--depth', 0);
        el.classList.add('fav');
        el.insertAdjacentHTML('afterbegin', foldSlot('span', 'file', false));
        rows.push(el);
      }
    });
  }
  const roots = buildTree(posts);
  const own = roots.filter(r => r.path === POSTS_ROOT || isSection(r.path)).length;
  if (!own) rows.push(newRow());
  roots.forEach((root, i) => {
    addSection(root.path, root.name, () => {
      if (!addContents(root, 0)) rows.push(hintRow(T('还没有内容'), 0));
    });
    if (i === own - 1) rows.push(newRow());
  });
  listEl.replaceChildren(...rows);

  if (focused !== undefined) {
    const row = rows.find(el => el.dataset.key === focused);
    (focusedPart ? row?.querySelector(focusedPart) : row)?.focus({ preventScroll: true });
  }
  const active = listEl.querySelector('.item.active:not(.fav)');
  if (scrollToActive && active) {
    active.scrollIntoView({ block: 'nearest' });
    scrollToActive = false;
  }
}

// The icon of a row, which turns into the arrow to expand it under the
// pointer.
const foldSlot = (tag, kind, can) => `<${tag} class="fold${can ? ' can' : ''}"${tag === 'button' ? ' type="button"' : ''}>
  <svg class="ico kind"><use href="#i-${kind}"/></svg>${can ? '<svg class="ico chev"><use href="#i-chevron"/></svg>' : ''}</${tag}>`;
const act = (name, title, html) => `<button type="button" data-act="${name}" title="${title}">${html}</button>`;

function toggleRow(path, expanded) {
  setExpanded(path, !expanded);
  renderTree(treePosts);
}

// The heading of a section: the favorites, the articles, a folder beside
// them, an opened folder.
function sectionRow(key, name, expanded) {
  const el = document.createElement('div');
  el.className = 'dir sect';
  el.dataset.key = key;
  el.innerHTML = '<button type="button" class="dir-name"><span class="n"></span><svg class="ico chev"><use href="#i-chevron"/></svg></button>';
  el.querySelector('.n').textContent = name;
  const btn = el.querySelector('.dir-name');
  btn.setAttribute('aria-expanded', expanded);
  btn.onclick = () => toggleRow(key, expanded);
  if (key === FAVORITES || key === LOOSE_ROOT) return el;
  el.dataset.path = btn.title = key;
  if (key === POSTS_ROOT || isSection(key)) el.classList.add('own');
  el.draggable = isSection(key);
  // Handled in library.js, as for the rows below.
  el.insertAdjacentHTML('beforeend', `<span class="dir-acts">${act('menu', T('更多操作'), '⋯')}${
    act('folder', T('新建文件夹'), '<svg class="ico"><use href="#i-folder-plus"/></svg>')}${act('new', T('新建文章'), '+')}</span>`);
  return el;
}

function hintRow(text, depth) {
  const el = document.createElement('div');
  el.className = 'tree-hint';
  el.style.setProperty('--depth', depth);
  el.textContent = text;
  return el;
}

function newRow() {
  const el = document.createElement('button');
  el.type = 'button';
  el.className = 'tree-new';
  el.dataset.act = 'add';
  el.innerHTML = '<svg class="ico"><use href="#i-plus"/></svg>';
  el.append(T('新建一级目录'));
  return el;
}

function pageRow({ name, path, post }, depth, dir, can, expanded) {
  const el = postItem(post);
  el.style.setProperty('--depth', depth);
  Object.assign(el.dataset, { dir, name, key: path });
  el.draggable = true;
  el.tabIndex = 0;
  el.title = `${post.path}\n${el.querySelector('.m').textContent}`;
  el.onclick = e => { if (!e.target.closest('button')) open(post.id); };
  el.onkeydown = e => { if (e.key === 'Enter' && e.target === el) open(post.id); };
  el.insertAdjacentHTML('afterbegin', foldSlot(can ? 'button' : 'span', 'file', can));
  if (can) {
    const b = el.querySelector('.fold');
    b.title = expanded ? T('收起子页面') : T('展开子页面');
    b.setAttribute('aria-expanded', expanded);
    b.onclick = () => toggleRow(path, expanded);
  }
  el.querySelector('.item-del').remove();
  el.insertAdjacentHTML('beforeend', `<span class="dir-acts">${act('menu', T('更多操作'), '⋯')}${
    post.outside ? '' : act('new', T('新建子页面'), '+')}</span>`);
  return el;
}

function dirRow({ name, path }, depth, dir, expanded) {
  const el = document.createElement('div');
  el.className = 'dir';
  Object.assign(el.dataset, { path, key: path, dir, name });
  el.style.setProperty('--depth', depth);
  el.draggable = true;
  el.innerHTML = `<button type="button" class="dir-name">${foldSlot('span', 'folder', true)}<span class="n"></span></button>
    <span class="dir-acts">${act('menu', T('更多操作'), '⋯')}${act('new', T('在这里新建文章'), '+')}</span>`;
  el.querySelector('.n').textContent = name;
  const btn = el.querySelector('.dir-name');
  btn.title = path;
  btn.setAttribute('aria-expanded', expanded);
  btn.onclick = () => toggleRow(path, expanded);
  return el;
}

function applyListView(view) {
  listView = view;
  localStorage.setItem('cw.list', view);
  document.body.classList.toggle('tree', view === 'tree');
  if (view === 'recent') $('#sidebar')?.classList.add('search-open');
  for (const b of document.querySelectorAll('#listView button')) {
    b.setAttribute('aria-pressed', b.dataset.view === view);
  }
}
for (const b of document.querySelectorAll('#listView button')) {
  b.onclick = () => {
    applyListView(b.dataset.view);
    searchEl.value = '';
    scrollToActive = true;
    refreshList();
  };
}
applyListView(listView);

// Back to the empty page, dropping whatever is in the editor.
function leaveArticle() {
  emit('leaving');
  closeResult();
  current = null;
  dirty = richDirty = false;
  clearTimeout(saveTimer);
  panesEl.style.display = 'none';
  document.body.classList.remove('editing');
  emptyEl.style.display = '';
  setStatus(T('选择或新建一篇文章'));
  updateAIButtons();
  emit('left');
}

// Takes an article off the list, leaving its file.
async function hidePost(p) {
  const under = allPosts.filter(o => treePath(o).some(d => d.path === subDir(p))).length;
  if (await ask(T`从列表移除「${p.title || T('无标题')}」`,
    (p.outside ? T`文件保留在 ${p.path}，不会删除。` : T`文件保留在 ${p.path}，以后编辑它会重新出现。`) +
    (under ? T`\n它下面的 ${under} 个子页面会留下，放在同名文件夹里。` : ''), [
      ['cancel', T('取消')], ['hide', T('从列表移除'), 'primary'],
    ]) !== 'hide') return;
  // The file is being kept, so what was just typed belongs in it.
  if (current?.id === p.id && !await flush()) return;
  await saveQueue;
  try {
    await api('DELETE', `/posts/${p.id}`);
  } catch (err) {
    toast(T('删除失败：') + err.message);
    return;
  }
  if (current?.id === p.id) leaveArticle();
  await refreshList();
  toast(T('已从列表移除，文件仍在'));
}

// Moves an article to the trash, with the pages under it.
async function deletePost(p) {
  if (treePath(p)[0].path === LOOSE_ROOT) return hidePost(p);
  const dir = subDir(p), name = p.title || T('无标题');
  const under = allPosts.filter(o => inFolder(o, dir)).length;
  if (p.outside && await ask(T`删除「${name}」`, T('磁盘上的原文件会移到 cowrite 的回收站，可以从那里恢复。') +
    (under ? T`\n它下面的 ${under} 个子页面，和同名文件夹里的其他文件一起移走。` : ''), [
      ['cancel', T('取消')], ['delete', T('删除'), 'primary'],
    ]) !== 'delete') return;
  await discard(c => c.id === p.id || inFolder(c, dir), name,
    async () => (await api('DELETE', `/posts/${p.id}?purge=1`)).trashed);
}

async function deleteFolder(path, name) {
  if (path !== POSTS_ROOT && !path.startsWith(POSTS_ROOT + '/') && await ask(T`删除「${name}」`,
    T('磁盘上的这个文件夹会移到 cowrite 的回收站，连同里面的所有文件，包括这里没有列出的。可以从回收站恢复。'), [
      ['cancel', T('取消')], ['delete', T('删除'), 'primary'],
    ]) !== 'delete') return;
  // The sections are in there on disk, but are not deleted with it.
  await discard(c => (path === POSTS_ROOT ? treePath(c)[0].path === POSTS_ROOT : inFolder(c, path)), name,
    () => api('DELETE', '/folders', { path }));
}

// Has something moved to the trash by a request to the server, and offers
// to put it back. holds tells whether an article is part of it.
async function discard(holds, name, request) {
  const was = current && holds(current) ? current : null;
  // What was just typed goes along, to be there if it is put back.
  if (was && !await flushOrDiscard()) return;
  await saveQueue;
  let gone;
  try {
    gone = await request();
  } catch (err) {
    toast(T('删除失败：') + err.message);
    return;
  }
  if (current && holds(current)) leaveArticle();
  await refreshList();
  if (!gone) return;
  toast(gone.pages ? T`已把「${name}」和里面的 ${gone.pages} 篇移到回收站` : T`已把「${name}」移到回收站`, [T('撤销'), async () => {
    try {
      await api('POST', `/trash/${gone.id}/restore`);
    } catch (err) {
      toast(err.message);
      return;
    }
    await refreshList();
    if (was && !current && allPosts.some(p => p.id === was.id)) await open(was.id);
    else toast(T('已恢复'));
  }]);
}

let openSeq = 0;
async function open(id) {
  const seq = ++openSeq;
  if (!await flushOrDiscard()) return;
  let p;
  try {
    p = await api('GET', `/posts/${id}`);
  } catch (err) {
    toast(T('打开失败：') + err.message);
    return;
  }
  if (seq !== openSeq) return;   // another post was clicked meanwhile
  if (dirty) {
    // Typed while this was loading. For the same post, that text is newer.
    if (current?.id === id || !await flushOrDiscard() || seq !== openSeq) return;
  }

  emit('leaving');
  // A result still on screen was made for the previous article.
  closeResult();
  current = { id: p.id, hash: p.hash, path: p.path, outside: Boolean(p.outside), title: p.title };
  panesEl.style.display = '';
  document.body.classList.add('editing');
  emptyEl.style.display = 'none';
  setStatus(T('已保存'));
  updateAIButtons();
  revealInTree(p);
  refreshList();
  editor.reset(p.body);
  await afterLoad();
}

// Brings everything in line with text the editor was just given from disk.
async function afterLoad() {
  dirty = richDirty = false;
  clearTimeout(saveTimer);
  updateWords();
  renderPreview();
  if (mode === 'rich') await showRich();
  emit('opened');
}

function markEdited(delay) {
  dirty = true;
  edits++;
  emit('content');
  setStatus(T('未保存'));
  clearTimeout(saveTimer);
  saveTimer = setTimeout(save, delay);
}

// Saves run one at a time: two at once would both be based on the same
// version, and the second would be refused as a conflict with the first.
// Resolves to whether everything typed so far is on disk.
let saveQueue = Promise.resolve(true);
function save() {
  clearTimeout(saveTimer);
  // One that fails must not keep the later ones from running.
  saveQueue = saveQueue.then(saveNow).catch(err => {
    setStatus(T('保存失败：') + err.message, true);
    return false;
  });
  return saveQueue;
}

async function saveNow() {
  const post = current;
  if (!post || !dirty) return true;
  // The person chose to decide later; ask again once they edit or leave.
  if (post.heldAt === edits) return false;
  const at = edits;
  setStatus(T('保存中…'));
  try {
    await syncRichToEditor();
    const p = await api('PUT', `/posts/${post.id}`, {
      body: editor.value,
      baseHash: post.hash,
    });
    post.hash = p.hash;
    post.title = p.title;
  } catch (err) {
    if (err.status === 409) return resolveConflict(post, err.data);
    setStatus(T('保存失败：') + err.message, true);
    // The server may only be restarting; do not wait for the next key.
    if (!err.status) saveTimer = setTimeout(save, 5000);
    return false;
  }
  if (edits === at) {
    dirty = false;
    setStatus(T('已保存'));
  } else {
    setStatus(T('未保存'));   // more was typed meanwhile; its own timer is set
  }
  refreshList();
  return !dirty;
}

// The file changed underneath us. Never silently overwrite either side.
async function resolveConflict(post, disk) {
  setStatus(T('文件已在外部修改'), true);
  const choice = await ask(T('这个文件在别处被改过了'),
    T('保留我的：用编辑器里的版本覆盖磁盘上的。\n') +
    T('载入磁盘版本：丢弃编辑器里没保存的内容。'), [
      ['later', T('稍后决定')], ['disk', T('载入磁盘版本')], ['mine', T('保留我的'), 'primary'],
    ]);
  if (choice === 'mine') {
    post.hash = disk.diskHash;
    return saveNow();
  }
  if (choice === 'disk') {
    const mine = editor.value, old = post.hash;
    post.hash = disk.diskHash;
    editor.value = disk.diskBody;
    try {
      await afterLoad();
    } catch (err) {
      // Rich text still shows the other version, which the next save would
      // write over the file: back to where the question was asked.
      if (current !== post) throw err;
      post.hash = old;
      editor.value = mine;
      dirty = true;
      throw err;
    }
    setStatus(T('已载入磁盘版本'));
    return true;
  }
  post.heldAt = edits;
  return false;
}

// Gets everything onto disk before something that depends on it, such as
// publishing. Resolves to false, having said so, if that did not work.
async function flush() {
  if (current) current.heldAt = null;
  while (dirty) {
    const at = edits;
    if (!await save() && edits === at) {
      toast(T('还有内容没保存，先处理一下'));
      return false;
    }
  }
  return true;
}

// Changes the current article's file by some other way than its text, once
// what was typed is saved and with no save running meanwhile. Resolves to
// what fn returned, or null, having said why, if it did not work.
async function changeFile(fn) {
  const post = current;
  if (!post || !await flush() || current !== post) return null;
  const work = saveQueue.then(() => fn(post));
  saveQueue = work.then(() => true, () => true);
  try {
    return await work;
  } catch (err) {
    toast(err.message);
    return null;
  }
}

// Moves files by a request to the server, once what was typed is saved and
// with no save running meanwhile: it would go to where the file was.
async function moveFiles(request) {
  if (!await flush()) return null;
  const work = saveQueue.then(async () => {
    const moved = await request();
    idsChanged(moved.ids);
    return moved;
  });
  saveQueue = work.then(() => true, () => true);
  return work;
}

// Files opened from elsewhere go by their path, so moving one changes its ID.
function idsChanged(ids) {
  if (!ids) return;
  const from = current?.id, to = ids[from];
  if (to) {
    current.id = to;
    (current.formerIds ||= []).push(from);
    const old = filesOf(from);
    for (const img of richEl.querySelectorAll('img[src]')) {
      const src = img.getAttribute('src');
      if (src.startsWith(old)) img.setAttribute('src', filesOf(to) + src.slice(old.length));
    }
    renderPreview();
  }
  emit('moved', { ids });
}

// Where the server shows the images beside an article.
const filesOf = id => `/api/posts/${id}/files/`;

// For leaving the article: a save that cannot succeed, say because the
// file is gone, must not trap the person here.
async function flushOrDiscard() {
  if (await flush()) return true;
  const choice = await ask(T('这篇还没保存成功'), statusEl.textContent, [
    ['drop', T('放弃改动并离开')], ['stay', T('留在这里'), 'primary'],
  ]);
  if (choice !== 'drop') return false;
  dirty = richDirty = false;
  clearTimeout(saveTimer);
  return true;
}

// Asks a question with named answers. window.confirm only offers OK and
// Cancel, which left no way to say "neither". Resolves to the chosen id,
// or null if dismissed.
const askDlg = $('#askDialog');
let asking = Promise.resolve();
function ask(...question) {
  // One question at a time.
  const answer = asking.then(() => askNow(...question));
  asking = answer;
  return answer;
}
function askNow(title, text, options) {
  $('#askTitle').textContent = title;
  $('#askText').replaceChildren(text);
  return new Promise(resolve => {
    let picked = null;
    $('#askActions').replaceChildren(...options.map(([id, label, cls]) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = label;
      if (cls) b.className = cls;
      b.onclick = () => { picked = id; askDlg.close(); };
      return b;
    }));
    askDlg.addEventListener('close', () => resolve(picked), { once: true });
    askDlg.showModal();
  });
}

// Asks for one line of text; null when cancelled. Stands in for prompt(),
// which the desktop app (Electron) does not have.
async function askInput(title, value) {
  const input = document.createElement('input');
  input.value = value;
  input.onfocus = () => input.select();
  input.onkeydown = e => {
    if (e.key !== 'Enter' || e.isComposing) return;
    e.preventDefault();
    $('#askActions .primary').click();
  };
  const picked = await ask(title, input, [['cancel', T('取消')], ['ok', T('确定'), 'primary']]);
  return picked === 'ok' ? input.value.trim() : null;
}

function setStatus(text, warn = false) {
  statusEl.textContent = text;
  const unsaved = !warn && (text === T('未保存') || text === T('保存中…'));
  statusEl.className = warn ? 'warn' : unsaved ? 'unsaved' : '';
}
let statsTimer = null, lastStats = null;

// Length is counted the way manuscript paper does it: 400 cells a page.
const PAGE = 400;
const pageOf = words => {
  const no = Math.max(1, Math.ceil(words / PAGE));
  return { no, filled: words - (no - 1) * PAGE };
};

function showWords(words) {
  const goal = Number(localStorage.getItem('cw.goal') || 0);
  const { no, filled } = pageOf(words);
  wordsEl.textContent = goal > 0 ? T`${words} / ${goal} 字` : T`${words} 字`;
  $('#sheetNo').textContent = T`第 ${no} 页`;
  $('#gauge i').style.width = (filled / PAGE) * 100 + '%';
}

function updateWords() {
  // Show the estimate at once, then reconcile with the server.
  showWords(estimateWords(editor.value));
  clearTimeout(statsTimer);
  statsTimer = setTimeout(refreshStats, 500);
}

async function refreshStats() {
  try {
    lastStats = await api('POST', '/stats', { body: editor.value });
  } catch {
    return; // keep the estimate rather than blanking the count
  }
  showWords(lastStats.words);
  if (statsDlg.open) renderStats();
}

// The preview document, once it has loaded one of our renders; null while
// a new one is loading or after a link in it navigated the frame away.
let previewLoading = false;
function previewDoc() {
  if (previewLoading) return null;
  const doc = previewEl.contentDocument;
  return doc && doc.getElementById('cw-style') ? doc : null;
}

previewEl.addEventListener('load', () => {
  previewLoading = false;
  const doc = previewDoc();
  if (!doc) return;
  // Followed inside the frame, an outside link is blocked by the page's
  // security policy and leaves the preview blank.
  doc.addEventListener('click', e => {
    const a = e.target.closest?.('a[href]');
    if (!a || !/^https?:/.test(a.getAttribute('href'))) return;
    e.preventDefault();
    window.open(a.href, '_blank', 'noopener');
  });
  scrollSync.attach(doc.defaultView);
  scrollSync.refresh();
});
new ResizeObserver(() => scrollSync.refresh()).observe(previewEl);

let renderSeq = 0;
async function renderPreview() {
  clearTimeout(renderTimer);
  if (panesEl.style.display === 'none' || mode !== 'markdown') return;
  const seq = ++renderSeq;
  try {
    const r = await api('POST', '/render',
      { body: editor.value, profile: 'preview', theme, linkFor: current?.id });
    if (seq !== renderSeq) return;   // a newer render is on its way
    // srcdoc + sandbox: post styles cannot leak into the app, and post
    // content cannot run script. allow-same-origin only lets the app reach
    // in to update and scroll it; without allow-scripts nothing in the
    // post can use that access.
    // The preview is its own document, so the skin's colours are passed
    // in: a white pane beside a sepia editor is jarring to write against.
    const css = getComputedStyle(document.documentElement);
    const bg = css.getPropertyValue('--panel').trim();
    const fg = css.getPropertyValue('--text').trim();
    const muted = css.getPropertyValue('--muted').trim();
    const border = css.getPropertyValue('--border').trim();
    const dark = ['dark', 'nord', 'ink'].includes(document.documentElement.dataset.skin);
    const style =
      `body{margin:0 auto;max-width:760px;padding:40px 44px 30vh;background:${bg};color:${fg};}` +
      `${r.css}` +
      // The theme's own colours are tuned for a light page, so on a dark
      // skin they are overridden after the theme rather than before it,
      // where they would lose on specificity and leave text unreadable.
      (dark
        ? `.cw-root,.cw-root h1,.cw-root h2,.cw-root h3,.cw-root h4,` +
          `.cw-root strong,.cw-root p,.cw-root li,.cw-root td,.cw-root th` +
          `{color:${fg};}` +
          `.cw-root blockquote{background:transparent;color:${muted};}` +
          `.cw-root th{background:${bg};}` +
          `.cw-root code,.cw-root pre{background:${bg};color:${fg};}` +
          `.cw-root th,.cw-root td,.cw-root hr{border-color:${border};}`
        : '');
    // Updating the loaded document in place keeps its scroll position;
    // assigning srcdoc would reload it, jumping to the top on every key.
    const doc = previewDoc();
    if (doc) {
      doc.getElementById('cw-style').textContent = style;
      doc.body.innerHTML = r.html;
      scrollSync.refresh();
    } else {
      previewLoading = true;
      previewEl.srcdoc = `<!doctype html><meta charset="utf-8">` +
        `<style id="cw-style">${style}</style>` + r.html;
    }
  } catch (err) {
    setStatus(T('预览失败：') + err.message, true);
  }
}

let toastTimer = null;
// action, if given, is [label, run] for a button.
function toast(msg, action) {
  emit('toast', { text: String(msg) });
  toastEl.textContent = msg;
  toastEl.classList.toggle('acts', Boolean(action));
  if (action) {
    const b = document.createElement('button');
    b.type = 'button';
    b.textContent = action[0];
    b.onclick = () => { toastEl.classList.remove('show', 'acts'); action[1](); };
    toastEl.append(b);
  }
  // Shown again each time, to be above a dialog that opened since.
  if (toastEl.matches(':popover-open')) toastEl.hidePopover();
  toastEl.showPopover();
  toastEl.classList.add('show');
  clearTimeout(toastTimer);
  // Long enough to read, for a message that explains something.
  toastTimer = setTimeout(() => toastEl.classList.remove('show', 'acts'), Math.max(action ? 10000 : 1800, String(msg).length * 90));
}

function handleEditorInput() {
  markEdited(800);
  updateWords();
  clearTimeout(renderTimer);
  renderTimer = setTimeout(renderPreview, 250);
}
document.addEventListener('visibilitychange', () => { if (document.hidden) save(); });
// Everything is saved as it is typed, but the hand presses this anyway, and
// a browser would offer to save the page.
addEventListener('keydown', async e => {
  if (e.key.toLowerCase() !== 's' || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
  e.preventDefault();
  if (current && await flush()) toast(T('已保存'));
});
addEventListener('beforeunload', e => { if (dirty) { save(); e.preventDefault(); } });

// dir is the folder to create it in, by default the top of the posts tree.
async function newPost(dir = '', template = '') {
  let p;
  try {
    p = await api('POST', '/posts', { title: '', body: T('# 新文章\n\n'), dir, template });
  } catch (err) {
    toast(T('新建失败：') + err.message);
    return;
  }
  if (folder) {   // the new article is not in it
    folder = null;
    await loadFolders();
  }
  await open(p.id);
  (mode === 'rich' ? richEl : editor).focus();
}

$('#new').onclick = $('#newInBar').onclick = $('#emptyNew').onclick = () => newPost();

document.body.classList.toggle('solo', (localStorage.getItem('cw.solo') ?? '1') !== '0');
$('#toggle').onclick = () => {
  const solo = document.body.classList.toggle('solo');
  localStorage.setItem('cw.solo', solo ? '1' : '0');
  renderPreview();
};

themeSel.onchange = () => {
  theme = themeSel.value;
  localStorage.setItem('cw.theme', theme);
  renderPreview();
};

// Copies the article so it can be pasted straight into the WeChat editor.
//
// The clipboard is written at once, with promises for the content: some
// browsers refuse a write that comes after waiting on the network, since it
// no longer looks like the click caused it.
$('#copy').onclick = async () => {
  if (!current) { toast(T('先打开一篇文章')); return; }
  const btn = $('#copy');
  btn.disabled = true;
  let missing = [];
  const article = (async () => {
    await syncRichToEditor();
    const r = await api('POST', '/render',
      { body: editor.value, profile: 'wechat', theme, embedFor: current.id });
    missing = r.missingImages || [];
    const root = sanitizeHTML(r.html);
    await Promise.all([...root.querySelectorAll('img')].map(imageForWeChat));
    const box = document.createElement('div');
    box.append(root);
    return box;
  })();
  const blob = (type, read) => article.then(box => new Blob([read(box)], { type }));
  try {
    await navigator.clipboard.write([new ClipboardItem({
      'text/html': blob('text/html', box => box.innerHTML),
      'text/plain': blob('text/plain', () => editor.value),
    })]);
    toast(missing.length
      ? T`已复制，但找不到这些图片：${missing.join(T('、'))}`
      : T('已复制，到公众号后台编辑器里直接粘贴'));
  } catch (err) {
    // The article's own failure says more than the clipboard's.
    const cause = await article.then(() => err, e => e);
    toast(T('复制失败：') + cause.message);
  } finally {
    btn.disabled = false;
  }
};

// WeChat takes PNG, JPEG and GIF. Formulas and diagrams are SVG, so they
// are drawn at several times their size, to stay sharp on a phone, and
// shown at the original one.
async function imageForWeChat(img) {
  const src = img.getAttribute('src') || '';
  if (!/^data:image\//i.test(src) || /^data:image\/(png|jpe?g|gif);/i.test(src)) return;
  const pic = new Image();
  pic.src = src;
  try {
    await pic.decode();
  } catch {
    return;   // leave it as it is rather than losing the whole copy
  }
  const w = pic.naturalWidth, h = pic.naturalHeight;
  if (!w || !h) return;
  const svg = /^data:image\/svg/i.test(src);
  // Past a few thousand pixels browsers return a blank canvas.
  const scale = Math.min(svg ? 3 : 1, 4096 / w, 4096 / h);
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(w * scale));
  canvas.height = Math.max(1, Math.round(h * scale));
  canvas.getContext('2d').drawImage(pic, 0, 0, canvas.width, canvas.height);
  img.setAttribute('src', canvas.toDataURL('image/png'));
  if (svg) img.style.width = w + 'px';
}

async function loadThemes() {
  const list = await api('GET', '/themes');
  themeSel.innerHTML = '';
  for (const t of list) {
    const o = document.createElement('option');
    o.value = t.id;
    o.textContent = fromServer(t.name);
    themeSel.append(o);
  }
  if (!list.some(t => t.id === theme)) theme = 'default';
  themeSel.value = theme;
}

// ---- AI ----------------------------------------------------------------

const resultEl = $('#result'), resultText = $('#resultText'),
      resultTitle = $('#resultTitle'), dlg = $('#aiDialog'),
      modelInput = $('#model'),
      apiKeyInput = $('#apiKey'), aiState = $('#aiState');

let providers = [], commands = [], aiCfg = null, voiceCfg = null;
let pickedProvider = '', pickedVoiceProvider = '';
let running = {};           // local providers found running, with their models
let activeStream = null, activeJob = null, lastScope = null;
let unfinished = false;     // the result shown is still being written, or broke off
let summaryAccept = null;   // set by library.js
const settingsSavers = [];   // what else the settings' save button saves

for (const b of document.querySelectorAll('.dlg-tabs button')) {
  b.onclick = () => {
    for (const x of document.querySelectorAll('.dlg-tabs button')) x.classList.toggle('on', x === b);
    for (const pane of document.querySelectorAll('.tabpane')) {
      pane.hidden = pane.dataset.pane !== b.dataset.tab;
    }
  };
}

// Cards make the choice legible: which are free, and what each is for.
function renderCards(box, picked, onPick, filter) {
  box.innerHTML = '';
  for (const p of providers) {
    if (filter && !filter(p)) continue;
    const el = document.createElement('button');
    el.type = 'button';
    el.className = 'pcard' + (p.id === picked ? ' sel' : '');
    el.setAttribute('aria-pressed', p.id === picked);
    el.innerHTML = '<div class="n"></div><div class="d"></div>';
    const n = el.querySelector('.n');
    n.textContent = p.name;
    const tag = running[p.id] ? T('运行中') : p.auth === 'none' ? T('本地') : p.free ? T('免费额度') : '';
    if (tag) {
      const t = document.createElement('span');
      t.className = 'tag-free';
      t.textContent = tag;
      n.append(t);
    }
    el.querySelector('.d').textContent = p.notes || '';
    el.onclick = () => onPick(p);
    box.append(el);
  }
}

const canChat  = p => p.chat;
const canVoice = p => p.voice;

function setState(text, kind) {
  aiState.textContent = text;
  aiState.className = 'pill' + (kind ? ' ' + kind : '');
}

function describeState() {
  if (!aiCfg || !aiCfg.baseURL || !aiCfg.model) { setState(T('未配置')); return; }
  setState(aiCfg.model, 'ok');
}

async function loadAI() {
  const r = await api('GET', '/ai/config');
  providers = r.providers.map(p => ({ ...p, name: fromServer(p.name), notes: fromServer(p.notes) }));
  commands = r.commands.map(c => ({ ...c, label: fromServer(c.label) }));
  aiCfg = r.config;
  describeState();
  updateAIButtons();
  showProvider(aiCfg.providerId || '', aiCfg.model, aiCfg.hasKey, aiCfg.baseURL);
  await loadVoice();
}

// A model on a server of one's own: the address is filled in by hand, and a
// stored key is only used with the server it was saved for.
const isOwn = id => providers.find(x => x.id === id)?.custom === 'selfhosted';
const originOf = url => { try { return new URL(url.trim()).origin; } catch { return ''; } };
function ownServerFields(urlInput, keyInput) {
  let saved = '';   // where the stored key belongs, if there is one
  const hint = () => {
    keyInput.placeholder = !saved ? T('服务器没有设 Key 就留空')
      : originOf(urlInput.value) === originOf(saved) ? T('已保存，留空则不修改') : T('换了服务器，要重新填 Key；没有设就留空');
  };
  urlInput.addEventListener('input', hint);
  return (url, hasKey) => { urlInput.value = url || ''; saved = hasKey ? url : ''; hint(); };
}
const showOwnChat = ownServerFields($('#serverURL'), apiKeyInput);
const showOwnVoice = ownServerFields($('#vServerURL'), $('#vKey'));
// A wrong address gives the same error as a wrong model.
const ownError = (err, own) => err.message + (own && err.message.includes('404') ? T('。也检查一下服务器地址，通常以 /v1 结尾') : '');

// Shows a provider in the form, with a model filled in.
function showProvider(id, model = '', hasKey = false, baseURL = '') {
  if (id !== pickedProvider) apiKeyInput.value = '';   // it belongs to the other one
  pickedProvider = id;
  const p = providers.find(x => x.id === id);
  renderCards($('#providerCards'), id, pickProvider, canChat);
  aiMessage('');

  const note = $('#providerNote');
  note.textContent = p ? p.notes : T('选一个服务商。想免费试用，可以选智谱 GLM、Gemini，或本机的 Ollama。');
  if (p && p.auth === 'none' && !running[id]) note.append(T('现在没有检测到它在运行。'));
  if (p?.keyURL && !running[id]) {
    const a = document.createElement('a');
    a.href = p.keyURL;
    a.target = '_blank';
    a.rel = 'noopener';
    a.textContent = p.auth === 'none' ? T('去下载') : T('获取 API Key');
    note.append(' ', a);
  }
  const local = p?.auth === 'none';
  apiKeyInput.disabled = local;
  apiKeyInput.placeholder = local ? T('本地服务，不需要 key')
    : hasKey ? T('已保存，留空则不修改') : T('粘贴你的 API Key');
  const own = isOwn(id);
  $('#serverField').hidden = !own;
  if (own) showOwnChat(baseURL, hasKey);

  const models = running[id] || p?.models || [];
  modelInput.value = model || models[0] || '';
  modelPicker.show(models);
}

async function pickProvider(p) {
  if (p.id === pickedProvider) return;
  if (p.id === aiCfg?.providerId) { showProvider(p.id, aiCfg.model, aiCfg.hasKey, aiCfg.baseURL); return; }
  showProvider(p.id);
  const before = modelInput.value;
  try {
    const r = await api('GET', '/ai/saved?provider=' + encodeURIComponent(p.id));
    // Leave alone what was typed or picked in the meantime.
    if (pickedProvider !== p.id) return;
    if (isOwn(p.id)) { if (!$('#serverURL').value) showOwnChat(r.baseURL, r.hasKey); }
    else if (r.hasKey) apiKeyInput.placeholder = T('已保存，留空则不修改');
    if (r.model && modelInput.value === before) { modelInput.value = r.model; modelPicker.mark(); }
  } catch (err) { aiMessage(err.message, 'bad'); }
}

// The models to choose from, under the field for one. Typing narrows them.
function makePicker(box, input) {
  let models = [];
  const mark = () => {
    for (const b of box.children) b.classList.toggle('on', b.textContent === input.value.trim());
  };
  const render = typed => {
    const match = models.filter(m => m.toLowerCase().includes(typed));
    box.replaceChildren(...(match.length ? match : models).map(m => {
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = m;
      b.onclick = () => { input.value = m; mark(); };
      return b;
    }));
    mark();
  };
  input.addEventListener('input', () => render(input.value.trim().toLowerCase()));
  return { mark, show: list => { models = list; render(''); } };
}
const modelPicker = makePicker($('#modelPicks'), modelInput);
const voicePicker = makePicker($('#vModelPicks'), $('#vModel'));

function aiMessage(text, kind = '') {
  $('#aiMsg').replaceChildren(...(text ? [mcpRow(text, kind === 'bad')] : []));
}

// Looks for Ollama and LM Studio on this computer. With nothing set up yet,
// one that is running is picked, since it works without a key.
async function detectLocal() {
  const found = await api('GET', '/ai/detect').catch(() => null);
  if (!found) return;
  running = Object.fromEntries(found.map(f => [f.provider.id, f.models.filter(m => !OTHER_MODELS.test(m))]));
  const id = pickedProvider || found[0]?.provider.id;
  if (!pickedProvider && id) showProvider(id);
  else if (running[id]) {
    const model = modelInput.value.trim();
    showProvider(id, running[id].includes(model) || model === aiCfg.model ? model : '');
  } else renderCards($('#providerCards'), id, pickProvider, canChat);
}

// ---- Skill 与 MCP 工具 --------------------------------------------------------

const SKILL_TEMPLATE = T`---
name: my-style
description: 我的写作风格
---

- 句子短一点，少用形容词
- 不用「赋能」「抓手」这类词
- 英文和数字两边留空格
`;
const MCP_EXAMPLE = T`{
  "mcpServers": {
    "搜索": {
      "command": "npx",
      "args": ["-y", "某个 MCP 包"],
      "env": { "API_KEY": "你的 key" }
    }
  }
}`;

let editingSkill = null;   // the name being edited, '' for a new one

async function loadTools() {
  const [mcp] = await Promise.all([api('GET', '/mcp'), loadSkills()]);
  $('#mcpField').hidden = !mcp.allowed;
  $('#mcpRefused').hidden = mcp.allowed;
  $('#mcpText').placeholder = MCP_EXAMPLE;
  $('#mcpText').value = mcp.config === EMPTY_MCP ? '' : mcp.config;
  $('#mcpStatus').replaceChildren(...(mcp.error ? [mcpRow(fromServer(mcp.error), true)] : []));
  if (mcp.connect) {
    const { command, args } = mcp.connect;
    // Windows shells quote differently from the rest.
    const win = /^[a-z]:\\/i.test(command);
    const q = s => /^[\w@%+=:,./\\-]+$/.test(s) && (win || !s.includes('\\')) ? s
      : win ? `"${s}"` : `'${s.replaceAll("'", `'\\''`)}'`;
    $('#connectCmd').value =
      `claude mcp add --scope user cowrite -- ${[command, ...args].map(q).join(' ')}\n` +
      `${win && q(command) !== command ? '& ' : ''}${q(command)} install-skill`;
    $('#connectJSON').value = JSON.stringify({ mcpServers: { cowrite: { command, args } } }, null, 2);
  }
}
const EMPTY_MCP = JSON.stringify({ mcpServers: {} }, null, 2);

async function loadSkills() {
  const { skills } = await api('GET', '/skills');
  $('#skillList').replaceChildren(...skills.map(sk => {
    const row = document.createElement('div');
    row.className = 'skill-row';
    row.innerHTML = '<input type="checkbox"><div class="txt"><div class="n"></div><div class="d"></div></div>' +
      `<button type="button">${T('编辑')}</button><button type="button">${T('删除')}</button>`;
    const [box, edit, del] = row.querySelectorAll('input, button');
    row.querySelector('.n').textContent = sk.name;
    const d = row.querySelector('.d');
    d.textContent = d.title = fromServer(sk.error) || sk.description;
    d.classList.toggle('bad', Boolean(sk.error));
    box.checked = sk.enabled;
    box.disabled = Boolean(sk.error);
    box.title = T('启用');
    box.setAttribute('aria-label', T('启用 ') + sk.name);
    box.onchange = async () => {
      try {
        await api('PUT', '/skills/enabled', { name: sk.name, enabled: box.checked });
      } catch (err) { box.checked = !box.checked; toast(err.message); }
    };
    edit.onclick = () => editSkill(sk.name, sk.content);
    del.onclick = async () => {
      if (await ask(T('删除这个 Skill？'), sk.name, [['no', T('取消')], ['yes', T('删除'), 'primary']]) !== 'yes') return;
      try {
        await api('DELETE', '/skills?name=' + encodeURIComponent(sk.name));
        if (editingSkill === sk.name) editSkill(null);
        await loadSkills();
      } catch (err) { toast(err.message); }
    };
    return row;
  }));
}

function editSkill(name, content = '') {
  stopDraft();
  editingSkill = name;
  $('#skillAsk').hidden = name !== '';
  $('#skillEdit').hidden = name === null;
  $('#skillText').value = content;
  if (name !== null) $('#skillText').focus();
}
function newSkill() {
  document.querySelector('.dlg-tabs button[data-tab="skills"]').click();
  editSkill('', SKILL_TEMPLATE);
  $('#skillBrief').focus();
}
$('#skillNew').onclick = newSkill;

// The draft being written: stop() ends it and puts back what was there.
let draft = null;
function stopDraft() { draft?.stop(); }

$('#skillDraft').onclick = async () => {
  if (draft) { stopDraft(); return; }
  const text = $('#skillBrief').value.trim(), box = $('#skillText'), before = box.value;
  if (!text) { toast(T('先说说想要什么样的写法')); $('#skillBrief').focus(); return; }
  let es, jobId, got = '';
  const mine = draft = {
    end() {
      es?.close();
      if (draft === mine) draft = null;
      box.readOnly = false;
      $('#skillSave').disabled = false;
      $('#skillDraft').textContent = T('起草');
    },
    stop() {
      if (jobId) api('DELETE', `/ai/stream/${jobId}`).catch(() => {});
      mine.end();
      box.value = before;
    },
  };
  box.readOnly = true;
  box.value = '';
  $('#skillSave').disabled = true;
  $('#skillDraft').textContent = T('停止');
  const failed = msg => { mine.stop(); toast(T('没有写成：') + msg); };
  try {
    ({ jobId } = await api('POST', '/ai/run', { command: 'skill', text }));
  } catch (err) {
    if (draft === mine) failed(err.message);
    return;
  }
  if (draft !== mine) { api('DELETE', `/ai/stream/${jobId}`).catch(() => {}); return; }
  es = new EventSource(`/api/ai/stream/${jobId}`);
  es.addEventListener('delta', e => {
    got += JSON.parse(e.data);
    box.value = got;
    box.scrollTop = box.scrollHeight;
  });
  es.addEventListener('done', () => {
    // Models like to wrap a file in a code block, or to introduce it.
    const start = got.search(/^---[ \t]*$/m);
    const fenced = /^```/m.test(got.slice(0, Math.max(start, 0)));
    if (start > 0) got = got.slice(start);
    if (fenced) got = got.replace(/\n```\s*$/, '\n');
    if (!got.trim()) { failed(T('AI 没有返回内容')); return; }
    mine.end();
    box.value = got;
    box.scrollTop = 0;
    toast(T('起草好了，看一遍再保存'));
  });
  es.addEventListener('error', e => failed(fromServer(e.data) || T('连接断开')));
};
$('#skillCancel').onclick = () => editSkill(null);
$('#skillSave').onclick = async () => {
  try {
    await api('PUT', '/skills', { content: $('#skillText').value, replaces: editingSkill });
    editSkill(null);
    await loadSkills();
    toast(T('Skill 已保存'));
  } catch (err) { toast(err.message); }
};

// ---- Skill 广场 ----

const hubDlg = $('#hubDialog');
let hubPick = null;   // the skill shown in full

const stars = n => '★ ' + (n >= 1000 ? (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k' : n);
const repoOf = url => new URL(url).pathname.split('/').slice(1, 3).map(decodeURIComponent).join('/');
const isCreator = sk => sk?.name === 'skill-creator' && !sk.outside;

// from is the link it was found at, for one that is not part of the hub.
function hubShow(sk, from = '') {
  // What someone else's file says about its own origin proves nothing.
  if (sk && from) {
    sk = { name: sk.name, description: sk.description, content: sk.content, outside: true, source: from };
  }
  hubPick = sk;
  $('#hubBrowse').hidden = Boolean(sk);
  for (const id of ['#hubDetail', '#hubBack', '#hubInstall']) $(id).hidden = !sk;
  $('#hubTitle').textContent = sk ? sk.name : T('Skill 广场');
  if (!sk) return;
  $('#hubDesc').textContent = sk.description;
  $('#hubText').textContent = sk.content;
  $('#hubText').scrollTop = 0;
  $('#hubWarn').hidden = !sk.outside;
  $('#hubParts').hidden = !/\b(references?|scripts|assets|agents|templates)\/|\]\((?!https?:|#)[^)]+\.md/.test(sk.content);
  const origin = $('#hubOrigin');
  origin.replaceChildren();
  if (/^https:\/\//.test(sk.source || '')) {
    const a = document.createElement('a');
    a.href = sk.source;
    a.target = '_blank';
    a.rel = 'noopener';
    a.textContent = repoOf(sk.source);
    origin.append(sk.adapted ? T('根据开源 Skill 改编成适合这里使用的中文版：') : T('来自 '), a);
    if (sk.license) origin.append(T` · ${sk.license} 许可证`);
    if (sk.stars) origin.append(T` · 收录时 ${stars(sk.stars)}`);
  }
  $('#hubInstall').disabled = Boolean(sk.installed);
  $('#hubInstall').textContent = isCreator(sk) ? T('用它写一个 Skill') : sk.installed ? T('已安装') : T('安装并启用');
}

async function loadHub() {
  const groups = new Map();
  for (const sk of await api('GET', '/skills/hub')) {
    if (!groups.has(sk.category)) groups.set(sk.category, []);
    groups.get(sk.category).push(sk);
  }
  $('#hubCards').replaceChildren(...[...groups].flatMap(([name, list]) => {
    const cat = document.createElement('div');
    cat.className = 'cat';
    cat.textContent = fromServer(name);
    const cards = document.createElement('div');
    cards.className = 'pcards';
    cards.append(...list.map(sk => {
      const el = document.createElement('button');
      el.type = 'button';
      el.className = 'pcard' + (sk.installed ? ' sel' : '');
      hubCard(el, sk.name + (sk.installed ? T('（已安装）') : ''), sk.description,
        sk.source ? `${stars(sk.stars)} · ${repoOf(sk.source)}` : T('cowrite 自带'));
      el.dataset.find = [sk.name, sk.description, sk.category, sk.source].join(' ').toLowerCase();
      el.onclick = () => hubShow(sk);
      return el;
    }));
    return [cat, cards];
  }));
  hubFilter();
}

function hubCard(el, name, description, from) {
  el.innerHTML = '<div class="n"></div><div class="d"></div><div class="from"></div>';
  el.querySelector('.n').textContent = name;
  el.querySelector('.d').textContent = description;
  el.querySelector('.from').textContent = el.title = from;
}

// A link, or owner/repo, rather than words to search for.
const isRepoLink = s => /^(https?:\/\/|(www\.)?github\.com\/|raw\.githubusercontent\.com\/)\S+$|^[\w-]+\/[\w.-]+$/i.test(s);

function hubFilter() {
  const typed = $('#hubURL').value.trim(), link = isRepoLink(typed);
  const words = typed.toLowerCase().split(/\s+/);
  $('#hubCards').hidden = link;
  if (!typed) { hubSearch++; showFound(); }
  for (const cards of document.querySelectorAll('#hubCards .pcards')) {
    let any = false;
    for (const el of cards.children) {
      el.hidden = !words.every(w => el.dataset.find.includes(w));
      any ||= !el.hidden;
    }
    cards.hidden = cards.previousElementSibling.hidden = !any;
  }
  $('#hubFind').textContent = link ? T('查看') : T('搜 GitHub');
}

$('#skillHub').onclick = async () => {
  try { await loadHub(); } catch (err) { toast(err.message); return; }
  hubShow(null);
  $('#hubURL').value = '';
  hubFilter();
  hubDlg.showModal();
};
$('#hubBack').onclick = () => hubShow(null);
$('#hubClose').onclick = () => hubDlg.close();

$('#hubInstall').onclick = async () => {
  if (isCreator(hubPick)) {
    hubDlg.close();
    newSkill();
    return;
  }
  const btn = $('#hubInstall');
  btn.disabled = true;
  try {
    await api('PUT', '/skills', { content: hubPick.content, replaces: '' });
    toast(T`已安装「${hubPick.name}」`);
    await Promise.all([loadHub(), loadSkills()]);
    hubShow(null);
  } catch (err) {
    btn.disabled = false;
    ask(T('没有装上'), err.message, [['ok', T('知道了'), 'primary']]);
  }
};

let hubSearch = 0;
let hubFound = [];   // what the last search or link led to

function showFound(...nodes) {
  hubFound = nodes;
  $('#hubFound').replaceChildren(...nodes);
}

function hubGo() {
  const typed = $('#hubURL').value.trim();
  if (isRepoLink(typed)) {
    hubFound = [];
    hubFind(/^https?:/i.test(typed) ? typed : 'https://github.com/' + typed.replace(/^(www\.)?github\.com\//i, ''));
  } else if (typed) searchGitHub(typed);
}

async function searchGitHub(words) {
  const seq = ++hubSearch, box = $('#hubFound');
  box.replaceChildren(mcpRow(T('在 GitHub 上搜索…')));
  box.scrollIntoView({ block: 'nearest' });
  try {
    const repos = await api('GET', '/skills/search?q=' + encodeURIComponent(words));
    if (seq !== hubSearch) return;
    if (!repos.length) {
      showFound(mcpRow(T`GitHub 上没有找到「${words}」，换个词或用英文试试`));
      return;
    }
    const cat = document.createElement('div');
    cat.className = 'cat';
    cat.textContent = T`GitHub 上的「${words}」，按星标排序，未经审核`;
    const cards = document.createElement('div');
    cards.className = 'pcards';
    cards.append(...repos.map(r => {
      const el = document.createElement('button');
      el.type = 'button';
      el.className = 'pcard';
      hubCard(el, r.name, r.description, `${stars(r.stars)} · ${r.license || T('未标明许可证')}`);
      el.onclick = () => hubFind(r.url);
      return el;
    }));
    showFound(cat, cards);
  } catch (err) {
    if (seq === hubSearch) showFound(mcpRow(err.message, true));
  }
}

async function hubFind(url) {
  const seq = ++hubSearch, box = $('#hubFound'), before = hubFound;
  box.replaceChildren(mcpRow(T('查找中…')));
  box.scrollIntoView({ block: 'nearest' });
  try {
    const r = await api('POST', '/skills/find', { url });
    if (seq !== hubSearch || !hubDlg.open) return;
    if (r.skill) {
      box.replaceChildren(...before);
      hubShow(r.skill, url);
      return;
    }
    const back = document.createElement('button');
    back.type = 'button';
    back.textContent = T('← 回到搜索结果');
    back.style.alignSelf = 'flex-start';
    back.onclick = () => { hubSearch++; showFound(...before); };
    const list = document.createElement('div');
    list.append(...r.choices.map(c => {
      const b = document.createElement('button');
      b.type = 'button';
      b.style.margin = '0 6px 6px 0';
      b.textContent = c.name;
      b.title = c.url;
      b.onclick = () => hubFind(c.url);
      return b;
    }));
    showFound(...(before.length ? [back] : []),
      mcpRow(T`${repoOf(url)} 里有 ${r.choices.length} 个，选一个查看：`), list);
  } catch (err) {
    if (seq === hubSearch) box.replaceChildren(mcpRow(err.message, true), ...before);
  }
}
$('#hubFind').onclick = hubGo;
$('#hubURL').oninput = hubFilter;
$('#hubURL').onkeydown = e => {
  if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); hubGo(); }
};

function mcpRow(text, bad = false) {
  const el = document.createElement('div');
  el.className = 'mcp-row' + (bad ? ' bad' : '');
  el.textContent = text;
  return el;
}

$('#mcpSave').onclick = async () => {
  const btn = $('#mcpSave'), box = $('#mcpStatus');
  btn.disabled = true;
  try {
    const saved = await api('PUT', '/mcp', { config: $('#mcpText').value });
    $('#mcpText').value = saved.config === EMPTY_MCP ? '' : saved.config;
    box.replaceChildren(mcpRow(T('已保存，正在连接…首次运行可能要下载，请稍等')));
    const servers = await api('POST', '/mcp/check');
    box.replaceChildren(...servers.map(s => s.error
      ? mcpRow('✕ ' + T`${s.server}：${fromServer(s.error)}`, true)
      : mcpRow(T`✓ ${s.server}：${s.tools.length} 个工具　${s.tools.map(t => t.name).join(T('、'))}`)));
    if (!servers.length) box.replaceChildren(mcpRow(T('已保存，没有启用的服务器')));
  } catch (err) {
    box.replaceChildren(mcpRow(err.message, true));
  } finally {
    btn.disabled = false;
  }
};

// Asks about one tool call. What the model wants to send is shown in full:
// it may contain text from the article.
async function approveTool(call) {
  const box = document.createElement('div');
  box.append(T`${call.server} · ${call.tool}\n会收到下面的内容：`);
  const pre = document.createElement('pre');
  pre.className = 'tool-args';
  pre.textContent = JSON.stringify(call.args, null, 2);
  box.append(pre);
  const picked = await ask(T('AI 想使用一个工具'), box, [
    ['deny', T('不允许')], ['always', T('总是允许这个工具')], ['once', T('允许这一次'), 'primary'],
  ]);
  await api('POST', `/ai/approve/${call.id}`, { decision: picked || 'deny' }).catch(() => {});
}

function updateAIButtons() {
  const ready = aiCfg && aiCfg.baseURL && aiCfg.model;
  for (const b of document.querySelectorAll('#ai button[data-cmd], #aiAskBtn')) {
    b.disabled = !ready || !current;
  }
}

// Until a model is chosen the menu has nothing to offer but the way there.
$('#aiBtn').addEventListener('click', e => {
  if (aiCfg?.baseURL && aiCfg.model) return;
  e.preventDefault();
  openSettings('chat');
});

async function openSettings(tab) {
  if (tab) document.querySelector(`.dlg-tabs button[data-tab="${tab}"]`).click();
  if (dlg.open) return;
  pickedProvider = '';
  try {
    await Promise.all([loadAI(), loadTools()]);
    emit('settings');
  } catch (err) { toast(T('读取设置失败：') + err.message); return; }
  editSkill(null);
  if (!dlg.open) dlg.showModal();
  $('.dlg-tabs .on').focus();
  detectLocal();
}
$('#aiSettings').onclick = () => openSettings();
$('#aiCancel').onclick = () => dlg.close();
dlg.addEventListener('close', () => { apiKeyInput.value = $('#vKey').value = ''; stopDraft(); });

// The settings as filled in, saved or not.
const draftAI = () => ({
  providerId: pickedProvider, model: modelInput.value.trim(), apiKey: apiKeyInput.value.trim(),
  ...(isOwn(pickedProvider) && { baseURL: $('#serverURL').value.trim() }),
});
const draftVoice = () => ({
  providerId: pickedVoiceProvider,
  model: $('#vModel').value.trim(),
  language: $('#vLang').value.trim(),
  vocabulary: $('#vVocab').value.trim(),
  apiKey: $('#vKey').value,
  volcAppId: $('#vVolcAppId').value.trim(),
  volcCluster: $('#vVolcCluster').value.trim(),
  localModelDir: $('#vLocalDir').value.trim(),
  ...(isOwn(pickedVoiceProvider) && { baseURL: $('#vServerURL').value.trim() }),
});

// Not for writing text.
const OTHER_MODELS = /embed|whisper|tts|transcri|(^|[^a-z])asr|image|imagen|rerank|moderation|ocr|speech|audio|realtime|veo|sora|video|lyria|seedance|seedream|-live|robotics|dall-e/i;

$('#fetchModels').onclick = async () => {
  const btn = $('#fetchModels'), id = pickedProvider;
  btn.disabled = true;
  aiMessage(T('正在问服务商有哪些模型…'));
  try {
    const models = (await api('POST', '/ai/models', draftAI())).filter(m => !OTHER_MODELS.test(m)).sort();
    if (id !== pickedProvider) return;
    modelPicker.show(models);
    const now = modelInput.value.trim();
    if (!now && models.length) { modelInput.value = models[0]; modelPicker.mark(); }
    aiMessage(!models.length ? T('服务商没有返回可用的模型') : T`有 ${models.length} 个模型，点一个使用` +
      (now && !models.includes(now) ? T`。现在填的 ${now} 不在里面，可能已经下线` : ''));
  } catch (err) {
    if (id === pickedProvider) aiMessage(ownError(err, isOwn(id)), 'bad');
  } finally {
    btn.disabled = false;
  }
};

$('#aiTest').onclick = async () => {
  const btn = $('#aiTest'), draft = draftAI();
  btn.disabled = true;
  aiMessage(T('测试中…'));
  let text = T`✓ ${draft.model} 连接正常`, kind = '';
  try {
    await api('POST', '/ai/test', draft);
    const kept = aiCfg?.providerId === draft.providerId && aiCfg.model === draft.model && !draft.apiKey &&
      (draft.baseURL === undefined || aiCfg.baseURL === draft.baseURL);
    if (!kept) text += T('，记得保存');
  } catch (err) {
    text = ownError(err, isOwn(draft.providerId));
    kind = 'bad';
  }
  btn.disabled = false;
  if (draft.providerId === pickedProvider) aiMessage(text, kind);
};

const voiceMessage = (text, kind = '') => $('#vMsg').replaceChildren(...(text ? [mcpRow(text, kind === 'bad')] : []));
$('#vTest').onclick = async () => {
  const btn = $('#vTest'), draft = draftVoice();
  btn.disabled = true;
  voiceMessage(T('测试中…'));
  let text = T('✓ 转写服务连接正常'), kind = '';
  try {
    await api('POST', '/voice/test', draft);
    const kept = voiceCfg?.providerId === draft.providerId && voiceCfg.model === draft.model && !draft.apiKey && voiceCfg.baseURL === draft.baseURL;
    if (!kept) text += T('，记得保存');
  } catch (err) {
    text = ownError(err, true);
    kind = 'bad';
  }
  btn.disabled = false;
  if (draft.providerId === pickedVoiceProvider) voiceMessage(text, kind);
};

$('#aiSave').onclick = async e => {
  e.preventDefault();   // stay open until it is saved
  const btn = $('#aiSave');
  btn.disabled = true;
  try {
    aiCfg = await api('PUT', '/ai/config', draftAI());
    apiKeyInput.value = '';
    voiceCfg = await api('PUT', '/voice/config', draftVoice());
    $('#vKey').value = '';
    for (const save of settingsSavers) await save();
    describeState();
    updateAIButtons();
    dlg.close();
    const p = providers.find(x => x.id === aiCfg.providerId);
    toast(p?.auth === 'api_key' && !aiCfg.hasKey ? T`已保存，但还没有填 ${p.name} 的 API Key` : T('已保存'));
  } catch (err) {
    toast(T('保存失败：') + err.message);
  } finally {
    btn.disabled = false;
  }
};

// The selected text, from whichever surface is being written in. In rich
// text the selection lives in the page, not in the hidden markdown editor,
// so reading the editor there gave a stale range or none at all, and a
// command meant for one sentence ran on the whole article.
function selectionScope() {
  if (mode === 'rich') {
    const r = richRange && richEl.contains(richRange.commonAncestorContainer) ? richRange.cloneRange() : null;
    return r && r.toString().trim() ? { text: r.toString(), range: r } : null;
  }
  const start = editor.selectionStart, end = editor.selectionEnd;
  const text = editor.value.slice(start, end);
  return text.trim() ? { text, start, end } : null;
}

// Everything before the cursor, with the cursor as the insertion point.
function cursorScope() {
  if (mode === 'rich') {
    const at = document.createRange();
    if (richRange && richEl.contains(richRange.endContainer)) at.setStart(richRange.endContainer, richRange.endOffset);
    else { at.selectNodeContents(richEl); at.collapse(false); }
    at.collapse(true);
    const before = document.createRange();
    before.setStart(richEl, 0);
    before.setEnd(at.startContainer, at.startOffset);
    return { text: before.toString(), range: at, append: true };
  }
  const end = editor.selectionEnd;
  return { text: editor.value.slice(0, end), start: end, end, append: true };
}

// Pick the text a command runs on: its selection, the text before the
// cursor, or the whole document.
function textFor(scope) {
  const whole = { text: editor.value, start: 0, end: editor.value.length };
  if (scope === 'selection') return selectionScope() || whole;
  if (scope === 'cursor') return cursorScope();
  return { ...whole, readonly: true };
}

// Puts a result where its rich-text range was. The result is markdown, so
// it is rendered first; a one-line result goes in without its paragraph,
// or replacing a few words would split the paragraph around them.
async function insertIntoRich(range, md) {
  const { html } = await api('POST', '/render', { body: md, profile: 'rich', theme, linkFor: current?.id });
  const box = document.createElement('div');
  box.append(prepareRich(html));
  const clean = box.innerHTML;
  const out = md.trim().includes('\n') ? clean : clean.trim().replace(/^<p>([\s\S]*)<\/p>$/, '$1');
  richEl.focus({ preventScroll: true });
  const sel = getSelection();
  sel.removeAllRanges();
  sel.addRange(range);
  exec('insertHTML', out);
}

// Applies generated markdown at a captured cursor/selection anchor.
async function applyTextAt(anchor, md) {
  if (!md) return;
  if (mode === 'rich') {
    let range = anchor?.range;
    if (!range || !richEl.contains(range.startContainer)) {
      range = document.createRange();
      range.selectNodeContents(richEl);
      range.collapse(false);
    }
    await insertIntoRich(range, md);
    save();
    return;
  }
  const v = editor.value;
  const from = Math.min(anchor?.start ?? editor.selectionStart, v.length);
  const to = Math.min(Math.max(from, anchor?.end ?? editor.selectionEnd), v.length);
  editor.value = v.slice(0, from) + md + v.slice(to);
  editor.setSelectionRange(from + md.length, from + md.length);
  editor.focus();
  markEdited(800);
  updateWords();
  renderPreview();
  save();
}

// Replaces the entire article body with generated markdown.
async function replaceDocument(md) {
  if (!md) return;
  editor.value = md;
  markEdited(800);
  updateWords();
  renderPreview();
  if (mode === 'rich') { await showRich(); emit('replaced'); }
  save();
}

// Changes the article as markdown, whichever way it is being written in,
// and saves it. Resolves to whether it was saved.
async function editMarkdown(text) {
  const post = current;
  await syncRichToEditor();
  if (!post || current !== post) return false;
  editor.value = text;
  markEdited(800);
  updateWords();
  renderPreview();
  if (mode === 'rich') { await showRich(); emit('replaced'); }
  return save();
}

// Converts a rich-text selection Range back to Markdown so inline formatting
// (bold, links, inline code) survives AI rewrites instead of turning into plain text.
async function richSelectionMarkdown(range) {
  if (!range) return '';
  const doc = document.implementation.createHTMLDocument('');
  const box = doc.createElement('div');
  box.append(doc.importNode(range.cloneContents(), true));
  const bases = [current?.id, ...(current?.formerIds || [])].map(filesOf);
  for (const img of box.querySelectorAll('img[src]')) {
    let src = img.getAttribute('src');
    if (src.startsWith(location.origin + '/')) src = src.slice(location.origin.length);
    const base = bases.find(b => src.startsWith(b));
    if (base) {
      let rel = src.slice(base.length);
      if (rel.startsWith('?p=')) {
        try { rel = decodeURIComponent(rel.slice(3)); } catch { /* keep raw */ }
      }
      img.setAttribute('src', rel);
    }
  }
  for (const code of box.querySelectorAll('code')) {
    const next = code.nextSibling;
    if (next?.nodeType === Node.TEXT_NODE && next.data.startsWith(AFTER_CODE)) next.data = next.data.slice(1);
  }
  try {
    const { markdown } = await api('POST', '/to-markdown', { html: box.innerHTML });
    return (markdown || '').trim();
  } catch {
    return range.toString();
  }
}

// Whether taking the result puts it in place of text in the article.
const replaces = scope => Boolean(scope) && !scope.append && !scope.readonly && !scope.accept;

const resultViewEl = $('#resultView'), resultDiffEl = $('#resultDiff'), resultFollowBtn = $('#resultFollow');
let resultViewMode = 'diff';

function renderResultBody() {
  const canDiff = replaces(lastScope) && !unfinished && Boolean(resultText.textContent);
  resultViewEl.hidden = !canDiff;
  const showDiff = canDiff && resultViewMode === 'diff';
  resultText.hidden = showDiff;
  resultDiffEl.hidden = !showDiff;
  if (showDiff) {
    resultDiffEl.replaceChildren(renderDiff(lastScope.text, resultText.textContent));
  }
  for (const b of resultViewEl.querySelectorAll('button')) {
    b.setAttribute('aria-pressed', String(b.dataset.view === (showDiff ? 'diff' : 'plain')));
  }
}

resultViewEl.addEventListener('click', e => {
  const b = e.target.closest('button[data-view]');
  if (!b) return;
  resultViewMode = b.dataset.view;
  renderResultBody();
});

resultFollowBtn.onclick = () => {
  const text = resultText.textContent;
  const scope = lastScope;
  if (!text || !scope) return;
  closeResult();
  emit('ai-followup', { text, base: scope.text, scope });
};

// state is 'running', 'done', or 'partial' for a result that broke off. One
// that is not whole may be added to the article but never replaces part of
// it, or what the model did not get to would be deleted.
function setResult(state, note = '') {
  const insert = $('#resultInsert'), swap = replaces(lastScope);
  unfinished = state !== 'done';
  insert.disabled = state === 'running' && swap;
  const copies = lastScope?.readonly || (state === 'partial' && swap);
  insert.textContent = lastScope?.accept?.label || (copies ? T('复制') : T('采用'));
  resultFollowBtn.hidden = state !== 'done' || !resultText.textContent || Boolean(lastScope?.accept);
  if (state === 'partial' && swap && resultText.textContent) {
    note = [note, T('结果不完整，不会替换原文，只能复制。')].filter(Boolean).join('\n');
  }
  $('#resultNote').textContent = note;
  renderResultBody();
}

// opts: instruction for the edit command, a skill to apply, and accept,
// { label, run }, for what taking the result does instead of the usual;
// whole, to rewrite the entire article despite a selection.
async function runCommand(id, opts = {}) {
  const cmd = commands.find(c => c.id === id);
  if (!cmd) return;

  // The whole-article scopes read the markdown, which must include the
  // latest rich-text edits.
  await syncRichToEditor();
  const scope = opts.whole && cmd.scope === 'selection'
    ? { text: editor.value, start: 0, end: editor.value.length } : textFor(cmd.scope);
  if (!scope.text.trim()) { toast(T('没有可处理的文字')); return; }
  if (scope.range && !scope.append) {
    const md = await richSelectionMarkdown(scope.range);
    if (md) scope.text = md;
  }
  closeResult();
  lastScope = scope;
  scope.said = opts.instruction || '';
  resultViewMode = 'diff';
  scope.accept = opts.accept || (id === 'summary' && current ? summaryAccept : null);

  resultTitle.textContent = cmd.label + T(' 生成中…');
  resultText.textContent = '';
  resultDiffEl.replaceChildren();
  setResult('running');
  resultEl.classList.add('show');

  try {
    const { jobId } = await api('POST', '/ai/run', {
      command: id, text: scope.text, instruction: opts.instruction, skill: opts.skill,
    });
    activeJob = jobId;
    const es = new EventSource(`/api/ai/stream/${jobId}`);
    activeStream = es;

    es.addEventListener('delta', e => { resultText.textContent += JSON.parse(e.data); });
    // What was written before a tool call was not the answer yet.
    es.addEventListener('reset', () => { resultText.textContent = ''; });
    es.addEventListener('status', e => {
      resultTitle.textContent = fromServer(JSON.parse(e.data)) || cmd.label + T(' 生成中…');
    });
    es.addEventListener('notice', e => toast(fromServer(JSON.parse(e.data))));
    es.addEventListener('approve', e => approveTool(JSON.parse(e.data)));
    es.addEventListener('done', () => {
      resultTitle.textContent = cmd.label;
      const same = replaces(lastScope) && resultText.textContent.trim() === lastScope.text.trim();
      setResult('done', same ? T('结果和原文没有变化，可以再试一次，或选中文字说明具体改法。') : '');
      es.close(); activeStream = null; activeJob = null;
    });
    es.addEventListener('error', e => {
      resultTitle.textContent = cmd.label + (resultText.textContent ? T(' 没写完') : T(' 失败'));
      setResult('partial', e.data ? fromServer(e.data) : T('连接断开'));
      es.close(); activeStream = null; activeJob = null;
    });
  } catch (err) {
    resultTitle.textContent = cmd.label + T(' 失败');
    setResult('partial', err.message);
  }
}

for (const b of document.querySelectorAll('#ai button[data-cmd]')) {
  b.onclick = () => runCommand(b.dataset.cmd);
}

function stopStream() {
  if (activeStream) { activeStream.close(); activeStream = null; }
  if (activeJob) { api('DELETE', `/ai/stream/${activeJob}`).catch(() => {}); activeJob = null; }
}

$('#resultStop').onclick = () => {
  if (!activeStream) return;
  stopStream();
  resultTitle.textContent = T('已停止');
  resultText.style.opacity = '';
  setResult('partial');
};
$('#resultDismiss').onclick = closeResult;

function closeResult() {
  stopStream();
  lastScope = null;
  resultEl.classList.remove('show');
}

// Insert replaces the range the command read, so the result lands exactly
// where it came from rather than at the cursor.
$('#resultInsert').onclick = async () => {
  stopStream();
  const out = resultText.textContent;
  if (!out || !lastScope) return;
  const partial = unfinished && replaces(lastScope);
  if (lastScope.accept) {
    const { accept } = lastScope;
    closeResult();
    accept.run(out.trim());
    return;
  }

  // Titles and summaries describe the article; replacing the body with
  // them would destroy the post. A rich-text range is only good while the
  // text it points into is still on the page. A long article takes minutes,
  // and what was written in it meanwhile must not be replaced either.
  let lost = lastScope.range && (mode !== 'rich' || lastScope.stale);
  if (!lastScope.range && replaces(lastScope)) {
    const scope = lastScope;
    await syncRichToEditor();
    if (lastScope !== scope) return;
    lost = editor.value.slice(scope.start, scope.end) !== scope.text;
  }
  if (lastScope.readonly || partial || lost) {
    try {
      await navigator.clipboard.writeText(out);
      toast(partial ? T('已复制到剪贴板') : lost ? T('原来的位置已经变了，结果已复制到剪贴板') : T('已复制到剪贴板'));
    } catch {
      toast(T('请手动复制上面的内容'));
      return;
    }
    closeResult();
    return;
  }

  const { range, start, end, text, said } = lastScope, swap = replaces(lastScope);
  closeResult();
  // What was dictated adds words of the person's own and takes none away.
  await applyAI(out, async md => {
    if (range) {
      await insertIntoRich(range, md);   // fires input, which marks the edit
      save();
      return;
    }
    // For an insertion the two are the same place.
    const v = editor.value;
    await editMarkdown(v.slice(0, start) + md + v.slice(end));
  }, { base: swap ? text : '', said, snap: swap || said !== undefined });
};

// ---- 语音输入 -----------------------------------------------------------

const micBtn = $('#mic'),
      rawToggle = $('#rawToggle'), rawText = $('#rawText');

let recording = false;
let localStatusTimer = null;

async function loadVoice() {
  const r = await api('GET', '/voice/config');
  voiceCfg = r.config;
  pickedVoiceProvider = voiceCfg.providerId || '';
  $('#vModel').value = voiceCfg.model || '';
  $('#vLang').value = voiceCfg.language || '';
  $('#vVocab').value = voiceCfg.vocabulary || '';
  $('#vVolcAppId').value = voiceCfg.volcAppId || '';
  $('#vVolcCluster').value = voiceCfg.volcCluster || '';
  $('#vLocalDir').value = voiceCfg.localModelDir || '';
  if (voiceCfg.localStatus?.modelDir) {
    $('#vLocalDir').placeholder = voiceCfg.localStatus.modelDir;
  }
  renderLocalVoiceStatus(voiceCfg.localStatus, null);
  showVoiceProvider(voiceCfg.hasKey, voiceCfg.baseURL);
}

async function pickVoiceProvider(p) {
  if (p.id === pickedVoiceProvider) return;
  pickedVoiceProvider = p.id;
  $('#vKey').value = '';
  $('#vModel').value = p.id === voiceCfg?.providerId ? voiceCfg.model : p.voiceModels?.[0] || '';
  const saved = p.id === voiceCfg?.providerId;
  showVoiceProvider(saved && voiceCfg.hasKey, saved ? voiceCfg.baseURL : '');
  if (p.custom === 'local') {
    refreshLocalVoiceStatus();
    return;
  }
  if (isOwn(p.id)) {
    if (saved) return;
    const r = await api('GET', '/ai/saved?use=voice&provider=' + encodeURIComponent(p.id)).catch(() => null);
    if (!r || pickedVoiceProvider !== p.id) return;
    if (!$('#vServerURL').value) showOwnVoice(r.baseURL, r.hasKey);
    if (!$('#vModel').value) $('#vModel').value = r.model;
    return;
  }
  // The key is shared with the writing model, so it may be there already.
  const r = await api('GET', '/ai/saved?provider=' + encodeURIComponent(p.id)).catch(() => null);
  if (r && pickedVoiceProvider === p.id) syncVoiceKeyHint(r.hasKey);
}

function showVoiceProvider(hasKey, baseURL = '') {
  const p = providers.find(x => x.id === pickedVoiceProvider);
  renderCards($('#vProviderCards'), pickedVoiceProvider, pickVoiceProvider, canVoice);
  voicePicker.show(p?.voiceModels || []);
  // Volcengine takes an appid/token/cluster triple; local runs SenseVoice offline.
  const volc = p?.custom === 'volcengine';
  const local = p?.custom === 'local';
  $('#vVolcFields').hidden = !volc;
  $('#vLocalFields').hidden = !local;
  $('#vModelField').hidden = volc || local;
  $('#vKeyField').hidden = local;
  if (local) refreshLocalVoiceStatus();
  else stopLocalStatusPoll();
  syncVoiceKeyHint(hasKey);
  const own = isOwn(pickedVoiceProvider);
  $('#vServerField').hidden = $('#vTestField').hidden = !own;
  voiceMessage('');
  if (own) showOwnVoice(baseURL, hasKey);
}

function syncVoiceKeyHint(hasKey) {
  const volc = providers.find(x => x.id === pickedVoiceProvider)?.custom === 'volcengine';
  $('#vKey').placeholder = hasKey ? T('已保存，留空则不修改') : volc ? T('粘贴 Access Token') : T('粘贴你的 API Key');
}

function stopLocalStatusPoll() {
  if (localStatusTimer) {
    clearTimeout(localStatusTimer);
    localStatusTimer = null;
  }
}

function renderLocalVoiceStatus(st, dl) {
  const box = $('#vLocalStatus');
  const btn = $('#vLocalDownload');
  if (!box || !btn) return;
  if (st?.modelDir) $('#vLocalDir').placeholder = st.modelDir;

  if (dl?.downloading) {
    btn.disabled = true;
    btn.textContent = T('下载中…');
    if (dl.stage === 'vad') {
      box.textContent = T('正在下载静音切分模型（Silero VAD）…');
    } else if (dl.stage === 'extract') {
      box.textContent = T('正在解压模型文件…');
    } else {
      box.textContent = T`正在下载 SenseVoice-Small (int8) 模型（${dl.percent || 0}%）…`;
    }
    return;
  }

  btn.disabled = !st?.supported;
  if (!st?.supported) {
    btn.textContent = T('下载模型');
    box.textContent = T('当前构建未开启 CGO，请使用 CGO_ENABLED=1 编译后使用本地离线识别。');
    return;
  }
  if (dl?.stage === 'error' && dl.error) {
    btn.textContent = T('重新下载');
    box.textContent = T`下载失败：${fromServer(dl.error)}`;
    return;
  }
  if (st.ready) {
    btn.textContent = T('已下载');
    btn.disabled = true;
    box.textContent = T`模型已就绪（约 ${st.modelSizeMB} MB，目录：${st.modelDir}）`;
    return;
  }
  btn.textContent = T('下载模型');
  box.textContent = T('尚未下载模型（SenseVoice-Small int8 + Silero VAD，约 160 MB），点击右侧按钮一键下载。');
}

async function refreshLocalVoiceStatus() {
  stopLocalStatusPoll();
  const dir = $('#vLocalDir').value.trim();
  const q = dir ? '?dir=' + encodeURIComponent(dir) : '';
  try {
    const r = await api('GET', '/voice/local/status' + q);
    renderLocalVoiceStatus(r.status, r.download);
    if (r.download?.downloading && pickedVoiceProvider === 'local') {
      localStatusTimer = setTimeout(refreshLocalVoiceStatus, 1000);
    }
  } catch (err) {
    $('#vLocalStatus').textContent = err.message;
  }
}

$('#vLocalDir').addEventListener('change', () => {
  if (pickedVoiceProvider === 'local') refreshLocalVoiceStatus();
});

$('#vLocalDownload').onclick = async () => {
  const dir = $('#vLocalDir').value.trim();
  $('#vLocalDownload').disabled = true;
  try {
    const r = await api('POST', '/voice/local/download', { modelDir: dir });
    renderLocalVoiceStatus(r.status, r.download);
    if (r.download?.downloading) {
      localStatusTimer = setTimeout(refreshLocalVoiceStatus, 1000);
    }
  } catch (err) {
    $('#vLocalDownload').disabled = false;
    $('#vLocalStatus').textContent = T`下载失败：${err.message}`;
  }
};

// Chunks are transcribed while the recording is still running, so text
// appears as someone speaks rather than only after they stop. Groq has no
// streaming transcription endpoint, so the stream is built from short
// segments instead.
const CHUNK_MS = 4000;
const LOCAL_WAV_RATE = 16000;

let partials = [];      // transcribed text per finished chunk
let pendingChunks = 0;  // chunk requests still in flight
let missed = [];        // [wav, index] of the chunks that failed
let finishing = false;  // the last dictation still needs the three above
let recorderStream = null;
let pcmCapture = null;  // the recorder, while recording

// Whether the person still wants to record. Opening the microphone takes a
// moment, and the key may be up again before it is ready.
let micWanted = false;
let micTurn = 0;   // which start that is, as an earlier one may still be opening

// Encodes Float32 PCM chunks into a 16kHz mono 16-bit PCM WAV Blob so local
// offline ASR can decode directly in Go without needing ffmpeg.
function encodeWav16k(buffers, srcRate) {
  let total = 0;
  for (const b of buffers) total += b.length;
  if (!total) return new Blob([], { type: 'audio/wav' });

  const merged = new Float32Array(total);
  let offset = 0;
  for (const b of buffers) {
    merged.set(b, offset);
    offset += b.length;
  }

  let mono = merged;
  if (srcRate && srcRate !== LOCAL_WAV_RATE) {
    const ratio = srcRate / LOCAL_WAV_RATE;
    const outLen = Math.max(1, Math.round(merged.length / ratio));
    mono = new Float32Array(outLen);
    const last = merged.length - 1;
    for (let i = 0; i < outLen; i++) {
      const pos = i * ratio;
      const idx = Math.floor(pos);
      if (idx >= last) { mono[i] = merged[last]; continue; }
      const frac = pos - idx;
      mono[i] = merged[idx] * (1 - frac) + merged[idx + 1] * frac;
    }
  }

  const dataBytes = mono.length * 2;
  const buf = new ArrayBuffer(44 + dataBytes);
  const view = new DataView(buf);
  const writeStr = (at, s) => { for (let i = 0; i < s.length; i++) view.setUint8(at + i, s.charCodeAt(i)); };
  writeStr(0, 'RIFF');
  view.setUint32(4, 36 + dataBytes, true);
  writeStr(8, 'WAVE');
  writeStr(12, 'fmt ');
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);               // PCM
  view.setUint16(22, 1, true);               // mono
  view.setUint32(24, LOCAL_WAV_RATE, true);  // 16kHz
  view.setUint32(28, LOCAL_WAV_RATE * 2, true);
  view.setUint16(32, 2, true);               // block align
  view.setUint16(34, 16, true);              // 16-bit
  writeStr(36, 'data');
  view.setUint32(40, dataBytes, true);
  let pos = 44;
  for (let i = 0; i < mono.length; i++, pos += 2) {
    const s = Math.max(-1, Math.min(1, mono[i]));
    view.setInt16(pos, s < 0 ? s * 0x8000 : s * 0x7fff, true);
  }
  return new Blob([buf], { type: 'audio/wav' });
}

// onStop gets the whole recording. live also transcribes it in slices while
// it is still running. The slices are WAV because each has to make sense on
// its own: those of a MediaRecorder after the first do not, and with the
// first put before them its words are heard again in every one.
function startPCMRecorder(stream, { live, onStop }) {
  const AudioCtx = window.AudioContext || window.webkitAudioContext;
  const ctx = new AudioCtx();
  const source = ctx.createMediaStreamSource(stream);
  const processor = ctx.createScriptProcessor(4096, 1, 1);
  // Keep ScriptProcessor alive without echoing mic audio to speakers.
  const mute = ctx.createGain();
  mute.gain.value = 0;

  const allBuffers = [];
  let cursor = 0;
  let flushedAny = false;

  processor.onaudioprocess = e => {
    const ch = e.inputBuffer.getChannelData(0);
    allBuffers.push(new Float32Array(ch));
  };

  source.connect(processor);
  processor.connect(mute);
  mute.connect(ctx.destination);

  const flushSlice = () => {
    if (cursor >= allBuffers.length) return;
    const slice = allBuffers.slice(cursor);
    cursor = allBuffers.length;
    const wav = encodeWav16k(slice, ctx.sampleRate);
    if (wav.size > 44) {
      flushedAny = true;
      transcribeWavChunk(wav, partials.length);
    }
  };

  const timer = live ? setInterval(flushSlice, CHUNK_MS) : 0;

  pcmCapture = {
    async stop({ discard = false } = {}) {
      clearInterval(timer);
      // Only flush as a partial if we already streamed earlier slices; a short
      // recording (< CHUNK_MS) is sent once as a single clip in finishRecording.
      if (flushedAny && !discard) flushSlice();
      try {
        processor.disconnect();
        source.disconnect();
        mute.disconnect();
      } catch {}
      stream.getTracks().forEach(t => t.stop());
      if (recorderStream === stream) recorderStream = null;
      await ctx.close().catch(() => {});
      if (discard) return;
      const fallbackWav = encodeWav16k(allBuffers, ctx.sampleRate);
      await onStop(fallbackWav, 'clip.wav');
    },
  };
}

// What is being recorded: a 'dictation' to write down, or a 'command' to
// carry out.
let recordingFor = 'dictation';

async function startRecording(purpose = 'dictation') {
  if (recording || micWanted) return;
  if (finishing) { toast(T('上一段还在整理，稍等一下再说')); return; }
  micWanted = true;
  recordingFor = purpose;
  const command = purpose === 'command';
  const turn = ++micTurn;
  try {
    const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    if (!micWanted || turn !== micTurn) {
      stream.getTracks().forEach(t => t.stop());
      return;
    }
    recorderStream = stream;
    partials = [];
    missed = [];
    pendingChunks = 0;
    startPCMRecorder(recorderStream, { live: !command, onStop: command ? sendCommand : finishRecording });
    recording = true;
    if (command) {
      // Whatever result is showing stays: the command may be about it.
      emit('voice-state', { state: 'listening' });
      return;
    }
    micBtn.classList.add('rec');
    setStatus(T('录音中…'));

    closeResult();
    resultTitle.textContent = T('听写中…');
    resultText.textContent = '';
    setResult('running');
    resultText.style.opacity = '.55';
    rawToggle.style.display = 'none';
    rawText.classList.remove('show');
    resultEl.classList.add('show');
  } catch (err) {
    if (turn !== micTurn) return;
    micWanted = false;
    toast(T('无法录音：') + err.message);
  }
}

async function transcribeWavChunk(wavBlob, index) {
  const mine = partials;   // replaced when this recording is thrown away
  mine[index] = '';
  pendingChunks++;
  try {
    const fd = new FormData();
    fd.append('audio', wavBlob, 'chunk.wav');
    const res = await fetch('/api/voice/partial', { method: 'POST', body: fd });
    if (!res.ok) throw new Error(res.statusText);
    const data = await res.json();
    if (data.text && mine === partials) {
      mine[index] = data.text;
      showPartials();
    }
  } catch {
    // Not fatal: it is tried again when the recording ends.
    if (mine === partials) missed.push([wavBlob, index]);
  } finally {
    if (mine === partials) pendingChunks--;
  }
}

function showPartials() {
  const text = partials.filter(Boolean).join('');
  if (text) resultText.textContent = text;
}

function stopRecording() {
  micWanted = false;
  if (!recording) return;
  recording = false;
  if (recordingFor === 'command') {
    emit('voice-state', { state: 'working' });
  } else {
    micBtn.classList.remove('rec');
    setStatus(T('整理中…'));
  }
  const capture = pcmCapture;
  pcmCapture = null;
  if (recordingFor === 'dictation') finishing = true;
  capture?.stop().finally(() => { finishing = false; });
}

// Throws away what is being recorded and lets go of the microphone.
function cancelRecording() {
  micWanted = false;
  if (!recording) return;
  recording = false;
  partials = [];
  pendingChunks = 0;
  const capture = pcmCapture;
  pcmCapture = null;
  capture?.stop({ discard: true });
  if (recordingFor === 'command') {
    emit('voice-state', { state: 'idle' });
  } else {
    micBtn.classList.remove('rec');
    resultText.style.opacity = '';
    closeResult();
    setStatus(dirty ? T('未保存') : T('已保存'));
  }
}

// Has a spoken command understood; voice.js carries it out.
async function sendCommand(blob, filename) {
  try {
    if (!blob.size) { toast(T('没有录到声音')); return; }
    const fd = new FormData();
    fd.append('audio', blob, filename);
    const res = await fetch('/api/voice/command', { method: 'POST', body: fd });
    const r = await res.json();
    if (!res.ok) throw new Error(fromServer(r.error) || res.statusText);
    if (r.text) emit('voice-command', { heard: r });
    else toast(T('没有识别到内容'));
  } catch (err) {
    toast(T('语音指令失败：') + err.message);
  } finally {
    emit('voice-state', { state: 'idle' });
  }
}

// Starts a spoken command. Without a transcription service there is nothing
// to hear it with, so that leads to the settings instead.
function startCommand() {
  if (!voiceCfg?.providerId) {
    toast(T('语音尚未配置，请先在设置里选择转写服务'));
    openSettings('voice');
  } else {
    startRecording('command');
  }
}

// finishRecording waits for the chunks still in flight, then cleans up the
// assembled transcript in one pass rather than per chunk.
async function finishRecording(whole, name) {
  resultTitle.textContent = T('整理中…');

  for (let i = 0; i < 60 && pendingChunks > 0; i++) {
    await new Promise(r => setTimeout(r, 200));
  }

  if (!partials.some(Boolean)) {
    // Nothing came back from the chunks; fall back to sending the whole
    // recording, which also covers a clip shorter than one slice.
    await sendAudio(whole, name);
    return;
  }
  for (const [wav, index] of missed.splice(0)) await transcribeWavChunk(wav, index);
  if (missed.length || pendingChunks > 0) toast(T('有一段录音没能转写，请对照检查，补上漏掉的话'));
  const transcript = partials.filter(Boolean).join('').trim();

  setStatus(dirty ? T('未保存') : T('已保存'));
  rawText.textContent = transcript;
  rawToggle.style.display = '';
  rawToggle.textContent = T('查看原始转写');
  rawToggle.dataset.of = 'speech';

  const picked = selectionScope();
  const sel = picked?.text || '';
  lastScope = picked || cursorScope();
  setResult('running');

  const fd = new FormData();
  fd.append('transcript', transcript);
  if (sel.trim()) fd.append('selection', sel);

  let r;
  try {
    const res = await fetch('/api/voice/transcribe', { method: 'POST', body: fd });
    r = await res.json();
    if (!res.ok) throw new Error(fromServer(r.error) || res.statusText);
  } catch (err) {
    resultTitle.textContent = T('整理失败，已保留原始转写');
    resultText.textContent = transcript;
    resultText.style.opacity = '';
    setResult('partial', err.message);
    return;
  }

  if (!r.jobId) {
    resultTitle.textContent = T('转写结果（未整理）');
    resultText.textContent = r.raw || transcript;
    resultText.style.opacity = '';
    setResult('done');
    return;
  }

  streamCleanup(r, transcript);
}

// streamCleanup renders the cleaned text as it arrives.
function streamCleanup(r, transcript) {
  resultTitle.textContent = r.instruction ? T('按语音指令修改中…') : T('整理中…');
  // The spoken words were the command, so showing them as "raw transcript"
  // would be confusing.
  if (r.instruction) {
    rawToggle.textContent = T('查看你说的指令');
    rawToggle.dataset.of = 'command';
  }

  let first = true;
  const es = new EventSource(`/api/ai/stream/${r.jobId}`);
  activeStream = es;
  activeJob = r.jobId;

  es.addEventListener('delta', e => {
    if (first) {
      resultText.textContent = '';
      resultText.style.opacity = '';
      first = false;
    }
    resultText.textContent += JSON.parse(e.data);
  });
  es.addEventListener('done', () => {
    resultText.style.opacity = '';
    resultTitle.textContent = r.instruction ? T('语音指令结果') : T('语音整理');
    const same = r.instruction && replaces(lastScope) && resultText.textContent.trim() === lastScope.text.trim();
    setResult('done', same ? T('结果和原文没有变化，可以再试一次，或选中文字说明具体改法。') : '');
    es.close(); activeStream = null; activeJob = null;
  });
  es.addEventListener('error', e => {
    const why = e.data ? fromServer(e.data) : T('连接断开');
    if (r.instruction) {
      resultTitle.textContent = T('语音指令结果') + (first ? T(' 失败') : T(' 没写完'));
      if (first) resultText.textContent = '';
      setResult('partial', why);
    } else {
      // Cleanup failed, but the transcript is good: show it rather than
      // losing what was just said.
      resultTitle.textContent = T('整理失败，已保留原始转写');
      resultText.textContent = transcript;
      setResult('done', why);
    }
    resultText.style.opacity = '';
    es.close(); activeStream = null; activeJob = null;
  });
}

async function sendAudio(blob, filename) {
  if (!blob.size) { setStatus(T('没有录到声音'), true); return; }

  const fd = new FormData();
  fd.append('audio', blob, filename);
  // With text selected, a short recording is treated as an instruction
  // about it rather than prose to insert.
  const picked = selectionScope();
  const sel = picked?.text || '';
  if (sel) fd.append('selection', sel);

  resultTitle.textContent = T('转写中…');
  resultText.textContent = '';
  rawText.textContent = '';
  rawText.classList.remove('show');
  rawToggle.style.display = 'none';
  resultEl.classList.add('show');
  lastScope = picked || cursorScope();
  setResult('running');

  let r;
  try {
    const res = await fetch('/api/voice/transcribe', { method: 'POST', body: fd });
    r = await res.json();
    if (!res.ok) throw new Error(fromServer(r.error) || res.statusText);
  } catch (err) {
    resultTitle.textContent = T('转写失败');
    setResult('partial', err.message);
    setStatus(T('转写失败'), true);
    return;
  }

  setStatus(dirty ? T('未保存') : T('已保存'));
  if (!r.raw) {
    resultTitle.textContent = T('没有识别到内容');
    resultEl.classList.remove('show');
    toast(T('没有识别到内容'));
    return;
  }

  // Keep the raw transcript reachable: the cleanup pass is an edit, and the
  // user should always be able to see and take what was actually said.
  rawText.textContent = r.raw;
  rawToggle.style.display = '';

  if (!r.jobId) {
    resultTitle.textContent = T('转写结果（未整理）');
    resultText.textContent = r.raw;
    setResult('done');
    return;
  }

  if (!r.instruction) {
    // The transcript already exists, so show it straight away and let the
    // cleaned version replace it as it streams. Staring at an empty panel
    // is what makes dictation feel slow, not the seconds themselves.
    resultText.textContent = r.raw;
    resultText.style.opacity = '.55';
  }
  streamCleanup(r, r.raw);
}

rawToggle.onclick = () => {
  const open = !rawText.classList.contains('show');
  rawText.classList.toggle('show', open);
  const isCmd = rawToggle.dataset.of === 'command';
  rawToggle.textContent = open
    ? (isCmd ? T('收起指令') : T('收起原始转写'))
    : (isCmd ? T('查看你说的指令') : T('查看原始转写'));
};

micBtn.onclick = () => micWanted ? stopRecording() : startRecording();

// Push-to-talk: hold the key, speak, release. Matches how dictation
// actually feels better than a toggle does.
addEventListener('keydown', e => {
  if (e.code === 'F2' && !e.repeat && current) { e.preventDefault(); startRecording(); }
});
addEventListener('keyup', e => {
  if (e.code === 'F2') { e.preventDefault(); if (recordingFor === 'dictation') stopRecording(); }
});

// Right-click the mic to jump straight to transcription settings.
micBtn.oncontextmenu = e => {
  e.preventDefault();
  openSettings('voice');
};

// ---- 版本历史 -----------------------------------------------------------

const histDlg = $('#histDialog'), vlist = $('#vlist'),
      verPreview = $('#verPreview'), histNote = $('#histNote'),
      histRestore = $('#histRestore'), histViewEl = $('#histView');

let selectedVersion = null;
let selectedVersionBody = '';
let histViewMode = 'diff';

const KIND_LABEL = {
  auto: T('自动'), manual: T('手动'),
  'pre-publish': T('发布前'), 'pre-merge': T('冲突前'), 'pre-ai': T('AI 修改前'),
};

function renderVersionPreview() {
  if (!selectedVersion) {
    histViewEl.hidden = true;
    verPreview.classList.remove('show', 'diff-box');
    return;
  }
  histViewEl.hidden = false;
  for (const b of histViewEl.querySelectorAll('button')) {
    b.setAttribute('aria-pressed', String(b.dataset.view === histViewMode));
  }
  verPreview.classList.add('show');
  if (histViewMode === 'diff') {
    verPreview.classList.add('diff-box');
    verPreview.replaceChildren(renderDiff(selectedVersionBody, editor.value));
  } else {
    verPreview.classList.remove('diff-box');
    verPreview.textContent = selectedVersionBody;
  }
}

histViewEl.addEventListener('click', e => {
  const b = e.target.closest('button[data-view]');
  if (!b) return;
  histViewMode = b.dataset.view;
  renderVersionPreview();
});

async function loadVersions() {
  if (!current) return;
  await syncRichToEditor();
  selectedVersion = null;
  selectedVersionBody = '';
  histRestore.disabled = true;
  renderVersionPreview();

  const list = await api('GET', `/posts/${current.id}/versions`);
  vlist.innerHTML = '';
  if (!list.length) {
    histNote.textContent = T('还没有快照。编辑一段时间后会自动存，也可以手动存一个。');
    return;
  }
  histNote.textContent = T('点一个版本可以与当前内容对比或查看全文，再决定要不要恢复。');

  for (const v of list) {
    const el = document.createElement('div');
    el.className = 'ver';
    el.innerHTML = '<span class="when"></span><span class="meta"></span>';
    el.querySelector('.when').textContent =
      new Date(v.createdAt * 1000).toLocaleString(locale);
    el.querySelector('.meta').innerHTML =
      `${v.wordCount} ${T('字')} <span class="tag">${KIND_LABEL[v.kind] || v.kind}</span>`;
    el.onclick = async () => {
      const r = await api('GET', `/posts/${current.id}/versions/${v.id}`);
      selectedVersion = v.id;
      selectedVersionBody = r.body;
      for (const row of vlist.children) row.classList.toggle('on', row === el);
      histRestore.disabled = false;
      renderVersionPreview();
    };
    vlist.append(el);
  }
}

$('#hist').onclick = async () => {
  if (!current) { toast(T('先打开一篇文章')); return; }
  await loadVersions();
  histDlg.showModal();
};

$('#histClose').onclick = () => histDlg.close();

$('#histSnapshot').onclick = async () => {
  if (!await flush()) return;
  try {
    await api('POST', `/posts/${current.id}/versions`);
    await loadVersions();
    toast(T('已存快照'));
  } catch (err) {
    toast(T('失败：') + err.message);
  }
};

$('#histRestore').onclick = async () => {
  if (!selectedVersion || !await flush()) return;
  try {
    // The server snapshots the current text first, so this is undoable.
    const r = await api('POST',
      `/posts/${current.id}/versions/${selectedVersion}/restore`,
      { baseHash: current.hash });
    current.hash = r.hash;
    histDlg.close();
    editor.value = r.body;
    await afterLoad();
    setStatus(T('已保存'));
    refreshList();
    toast(T('已恢复（当前内容也存了快照）'));
  } catch (err) {
    toast(T('恢复失败：') + err.message);
  }
};

// ---- 发布 ---------------------------------------------------------------

// What was sent to a platform no longer offered keeps its name.
const PLATFORMS = { wechat: T('公众号'), zhihu: T('知乎'), juejin: T('掘金'), xiaohongshu: T('小红书'), douyin: T('抖音'), csdn: 'CSDN', segmentfault: T('思否') };

// Notes that an article is out on a platform. cowrite only gets it as far as
// the platform's drafts or editor, so the person has to say so.
async function confirmPublish(postId, record) {
  const name = PLATFORMS[record.platform] || record.platform;
  const url = await askInput(T`已经在${name}上发布了？可以粘贴文章链接，也可以留空`, '');
  if (url === null) return false;
  try {
    await api('POST', `/posts/${postId}/publishes/${record.id}/confirm`, { url });
    await refreshList();
    return true;
  } catch (err) {
    toast(err.message);
    return false;
  }
}

// ---- 打开与导入 ----------------------------------------------------------

const addDlg = $('#addDialog');
$('#add').onclick = $('#emptyAdd').onclick = () => {
  $('#openInPlace').hidden = !IN_DESKTOP_APP;
  addDlg.showModal();
};
$('#addClose').onclick = () => addDlg.close();
// The desktop app catches these addresses and shows its own file dialog.
const languageSel = $('#language');
languageSel.value = languageChoice;
languageSel.onchange = async () => {
  if (!await flush()) { languageSel.value = languageChoice; return; }
  setLanguage(languageSel.value);
  // The desktop app's menus follow.
  if (IN_DESKTOP_APP) window.open('/desktop/language?set=' + languageSel.value);
  location.reload();
};

$('#openFile').onclick = () => { addDlg.close(); window.open('/desktop/open-file'); };
$('#openFolder').onclick = () => { addDlg.close(); window.open('/desktop/open-folder'); };

// The app has opened something the user picked there.
addEventListener('cowrite-opened', async e => {
  const { dir, path, postId } = e.detail;
  if (dir) {
    folder = path;
    setExpanded(path, true);
  }
  else if (folder && !inFolder({ path }, folder)) folder = null;
  await loadFolders();
  await refreshList();
  if (postId) await open(postId);
  else {
    const posts = await api('GET', '/posts');
    toast(posts.some(p => inFolder(p, path)) ? T('已打开文件夹') : T('这个文件夹里没有 Markdown 文件'));
    [...listEl.querySelectorAll('.dir')].find(el => el.dataset.path === path)?.scrollIntoView({ block: 'nearest' });
  }
});

function inFolder(p, dir) {
  return p.path.replaceAll('\\', '/').startsWith(dir + '/');
}

async function loadFolders() {
  const list = openedFolders = await api('GET', '/opened');
  if (!list.some(f => f.path === folder)) folder = null;
  const box = $('#folders');
  box.hidden = !list.length;
  box.replaceChildren(...list.map(f => {
    const el = document.createElement('div');
    el.className = 'folder' + (f.path === folder ? ' sel' : '');
    const name = document.createElement('button');
    name.type = 'button';
    name.textContent = f.name;
    name.title = f.path + T('\n点击只看这个文件夹，再点一次看全部');
    name.onclick = async () => {
      folder = folder === f.path ? null : f.path;
      searchEl.value = '';
      await loadFolders();
      await refreshList();
    };
    const close = document.createElement('button');
    close.type = 'button';
    close.textContent = '×';
    close.title = T('关闭文件夹（文件不会删除）');
    close.onclick = () => closeFolder(f);
    el.append(name, close);
    return el;
  }));
}

async function closeFolder(f) {
  // The open article may be in it, and would no longer be there to save to.
  if (!await flushOrDiscard()) return;
  try {
    await api('DELETE', '/opened', { path: f.path });
    if (current) {
      const { id } = current;
      const posts = await api('GET', '/posts');
      if (current?.id === id && !posts.some(p => p.id === id)) leaveArticle();
    }
    await loadFolders();
    await refreshList();
  } catch (err) {
    toast(err.message);
  }
}

$('#importFiles').onclick = () => $('#importFilesInput').click();
$('#importFolder').onclick = () => $('#importFolderInput').click();
for (const input of [$('#importFilesInput'), $('#importFolderInput')]) {
  input.onchange = () => {
    const files = [...input.files].map(file => ({ file, path: file.webkitRelativePath || file.name }));
    input.value = '';
    addDlg.close();
    importFiles(files);
  };
}

const TEXT_NAME = /\.(md|markdown|txt)$/i;
const IMAGE_NAME = /\.(png|jpe?g|gif|webp|svg|bmp|avif)$/i;
const ignoredPath = p => p.split('/').some(s => s.startsWith('.') || s === 'node_modules');

async function readText(file) {
  const data = await file.arrayBuffer();
  try { return new TextDecoder('utf-8', { fatal: true }).decode(data); } catch {
    return new TextDecoder('gb18030').decode(data);
  }
}

let importing = false;
async function importFiles(files) {
  if (importing) { toast(T('上一次导入还没结束')); return; }
  files = files.filter(f => !ignoredPath(f.path));
  // In a folder, .txt files are kept too: the person chose to copy it all.
  const texts = files.filter(f => TEXT_NAME.test(f.path));
  if (!texts.length) {
    ask(T('没有可导入的文章'), T('支持 .md、.markdown 和 .txt 文件。'), [['ok', T('知道了'), 'primary']]);
    return;
  }
  importing = true;
  setStatus(T('导入中…'));
  try {
    // Of the images, only those some article mentions.
    let mentioned = '';
    const images = files.filter(f => IMAGE_NAME.test(f.path));
    if (images.length) {
      for (const f of texts) mentioned += await readText(f.file) + '\n';
      // Links may encode all of a name, or only its spaces.
      mentioned += mentioned.replace(/(%[0-9a-f]{2})+/gi, m => {
        try { return decodeURIComponent(m); } catch { return m; }
      });
    }
    const used = images.filter(f => {
      const name = f.path.split('/').pop();
      return mentioned.includes(name);
    });

    // Each folder is one import. Loose files are filed like new articles,
    // unless images came along, which need to stay beside them.
    const groups = new Map();
    for (const f of [...texts, ...used]) {
      const cut = f.path.indexOf('/');
      const name = cut < 0 ? '' : f.path.slice(0, cut);
      if (!groups.has(name)) groups.set(name, []);
      groups.get(name).push({ file: f.file, path: f.path.slice(cut + 1) });
    }
    const total = { posts: [], images: 0, skipped: [], missingImages: 0 };
    let failure = '';
    for (const [name, list] of groups) {
      const first = list.find(f => TEXT_NAME.test(f.path));
      if (!first) continue;
      const together = !name && list.some(f => IMAGE_NAME.test(f.path));
      const fd = new FormData();
      fd.append('plan', JSON.stringify({
        name: together ? first.path.replace(TEXT_NAME, '') : name,
        files: list.map(f => ({ path: f.path, modified: f.file.lastModified })),
      }));
      for (const f of list) fd.append('file', f.file, 'file');
      const res = await fetch('/api/import', { method: 'POST', body: fd }).catch(err => err);
      const data = res instanceof Response ? await res.json().catch(() => ({})) : {};
      if (!res.ok) { failure = fromServer(data.error) || res.message || res.statusText; break; }
      total.posts.push(...data.posts);
      total.skipped.push(...data.skipped);
      total.images += data.images;
      total.missingImages += data.missingImages;
    }

    folder = null;
    searchEl.value = '';
    await loadFolders();
    await refreshList();
    const lines = [T`导入了 ${total.posts.length} 篇文章` + (total.images ? T`、${total.images} 张图片。` : T('。'))];
    if (failure) lines.push(T('后面的没有导入：') + failure);
    if (total.missingImages) {
      lines.push(T`有 ${total.missingImages} 处图片没找到。导入整个文件夹可以带上图片；文章所在目录以外的图片（../ 开头）暂不支持。`);
    }
    if (total.skipped.length) {
      lines.push(T`跳过 ${total.skipped.length} 个文件：`,
        ...total.skipped.slice(0, 8).map(s => T`${s.path}：${fromServer(s.reason)}`));
      if (total.skipped.length > 8) lines.push('……');
    }
    if (total.posts.length === 1) await open(total.posts[0].id);
    if (lines.length > 1) await ask(failure ? T('导入没有全部完成') : T('导入完成'), lines.join('\n'), [['ok', T('知道了'), 'primary']]);
    else toast(lines[0]);
  } catch (err) {
    ask(T('导入失败'), err.message, [['ok', T('知道了'), 'primary']]);
  } finally {
    importing = false;
    if (statusEl.textContent === T('导入中…')) setStatus(current ? (dirty ? T('未保存') : T('已保存')) : T('选择或新建一篇文章'));
  }
}

// Files dropped anywhere on the window. While a dialog is open, drops
// belong to it.
let ownDrag = false;   // an image dragged within the page counts as a file too
addEventListener('dragstart', () => { ownDrag = true; }, true);
addEventListener('dragend', () => { ownDrag = false; }, true);
const dropsHere = e => !ownDrag && e.dataTransfer?.types.includes('Files') && !document.querySelector('dialog[open]');
let dragDepth = 0;
const endDrag = () => { dragDepth = 0; document.body.classList.remove('dropping'); };
addEventListener('dragenter', e => {
  if (!dropsHere(e)) return;
  dragDepth++;
  document.body.classList.add('dropping');
}, true);
addEventListener('dragleave', e => {
  if (dropsHere(e) && --dragDepth <= 0) endDrag();
}, true);
addEventListener('dragover', e => { if (dropsHere(e)) e.preventDefault(); }, true);
addEventListener('drop', async e => {
  const here = dropsHere(e);
  endDrag();
  if (!here) return;
  // Otherwise the editor would insert the file's text, or the browser
  // would leave this page to show it.
  e.preventDefault();
  e.stopPropagation();
  // The entries must be taken before anything is awaited.
  const entries = [...e.dataTransfer.items].map(i => i.webkitGetAsEntry?.()).filter(Boolean);
  const images = clipboardImages(e.dataTransfer);
  if (current && images.length && images.length === e.dataTransfer.files.length) {
    insertImages(images);
    return;
  }
  const files = [];
  try {
    for (const entry of entries) await collect(entry, files);
  } catch (err) {
    toast(T('读取失败：') + err.message);
    return;
  }
  importFiles(files);
}, true);

async function collect(entry, out) {
  const path = entry.fullPath.replace(/^\//, '');
  if (ignoredPath(path)) return;
  if (entry.isFile) {
    if (!TEXT_NAME.test(path) && !IMAGE_NAME.test(path)) return;
    out.push({ path, file: await new Promise((ok, no) => entry.file(ok, no)) });
    return;
  }
  const reader = entry.createReader();
  for (;;) {   // it hands out a hundred at a time
    const batch = await new Promise((ok, no) => reader.readEntries(ok, no));
    if (!batch.length) return;
    for (const child of batch) await collect(child, out);
  }
}

// ---- 磁盘变更提醒 --------------------------------------------------------

// The watcher reports edits made outside this browser. Reloading silently
// would throw away whatever the user is typing, so an unsaved buffer only
// gets a warning and the choice stays with them.
const events = new EventSource('/api/events');
events.addEventListener('change', async e => {
  let msg;
  try { msg = JSON.parse(e.data); } catch { return; }
  if (msg.kind !== 'file' || !msg.data) return;

  const c = msg.data;
  if (c.kind === 'moved') {
    idsChanged(c.ids);
    await loadFolders();   // one of them may be in what was moved
    refreshList();
    return;
  }
  refreshList();
  if (!current || !(c.postIds || [c.postId]).includes(current.id)) return;

  if (c.kind === 'removed') {
    setStatus(T('这篇文章的文件已被删除'), true);
    return;
  }
  const post = current;
  // Reloading would discard what they are typing, so the buffer is left
  // alone and the choice is deferred to the save, which detects the
  // conflict and asks.
  const warn = () => {
    setStatus(T('文件已在外部修改（你有未保存的改动）'), true);
    toast(T('文件在别处被改了，保存时会让你选择'));
  };
  if (dirty) return warn();
  const p = await api('GET', `/posts/${post.id}`);
  if (current !== post || p.hash === post.hash) return;
  if (dirty) return warn();   // typed while it was loading
  await showChanged(p);
  setStatus(T('已载入外部修改'));
});

// Shows the current article as it is on disk now.
async function showChanged({ hash, body }) {
  current.hash = hash;
  editor.value = body;
  await afterLoad();
}

// ---- 环境音 -------------------------------------------------------------

// Plays the field recordings in the workspace sounds directory. Web Audio
// rather than <audio> so a loop has no gap at the seam, and so volume is
// shared across clips.
const Ambience = (() => {
  let ctx = null, master = null, source = null, current = null;
  let turn = 0;   // which start or stop was the last, as a clip may still be loading
  const cache = new Map();

  function audio() {
    if (!ctx) {
      ctx = new (window.AudioContext || window.webkitAudioContext)();
      master = ctx.createGain();
      master.gain.value = Number(localStorage.getItem('cw.vol') || 0.4);
      master.connect(ctx.destination);
    }
    return ctx;
  }

  async function buffer(url) {
    if (cache.has(url)) return cache.get(url);
    const res = await fetch(url);
    if (!res.ok) throw new Error(T('读取音频失败'));
    const buf = await audio().decodeAudioData(await res.arrayBuffer());
    cache.set(url, buf);
    return buf;
  }

  return {
    playing: () => current,
    async play(id, url) {
      this.stop();
      const mine = turn;
      const c = audio();
      // Browsers keep the context suspended until a user gesture.
      if (c.state === 'suspended') await c.resume();

      const buf = await buffer(url);
      if (mine !== turn) return;
      source = c.createBufferSource();
      source.buffer = buf;
      source.loop = true;
      // Skip the fades baked into each clip so the loop joins cleanly.
      source.loopStart = 1.5;
      source.loopEnd = Math.max(buf.duration - 1.5, 2);
      source.connect(master);
      source.start();
      current = id;
    },
    stop() {
      turn++;
      if (source) { try { source.stop(); } catch {} source = null; }
      current = null;
    },
    volume(v) {
      audio();
      master.gain.value = v;
      localStorage.setItem('cw.vol', String(v));
    },
    getVolume: () => Number(localStorage.getItem('cw.vol') || 0.4),
  };
})();

// ---- 搜索 ---------------------------------------------------------------

const searchEl = $('#search');
let searchTimer = null;

async function runSearch(q) {
  if (!q.trim()) { refreshList(); return; }
  const hits = await api('GET', `/search?q=${encodeURIComponent(q)}`);
  if (searchEl.value !== q) return;   // typed on; newer results are coming
  listEl.innerHTML = '';
  if (!hits.length) {
    listEl.innerHTML = `<div class="item"><div class="m">${T('没有匹配的文章')}</div></div>`;
    return;
  }
  for (const h of hits) {
    const el = document.createElement('div');
    el.className = 'item' + (current?.id === h.postId ? ' active' : '');
    el.innerHTML = '<div class="t"></div><div class="snip"></div>';
    el.querySelector('.t').textContent = h.title || T('无标题');
    el.querySelector('.snip').textContent = h.snippet;
    el.onclick = () => open(h.postId);
    listEl.append(el);
  }
}

searchEl.addEventListener('input', () => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => runSearch(searchEl.value), 200);
});
searchEl.addEventListener('search', () => runSearch(searchEl.value));

// ---- 导出 ---------------------------------------------------------------

// ---- 字数统计 -----------------------------------------------------------

const statsDlg = $('#statsDialog');

const STAT_FIELDS = [
  ['words',      T('字数'),   T('中文按字、西文按词')],
  ['characters', T('字符数'), T('含空格')],
  ['noSpaces',   T('字符数'), T('不含空格')],
  ['paragraphs', T('段落')],
  ['sentences',  T('句子')],
  ['readMinutes',T('阅读时长'), T('分钟')],
];

// The page being written, as a 20 by 20 sheet with the used cells filled.
function drawSheet(words) {
  const { no, filled } = pageOf(words);
  const CELL = 11, ROW = 14, SIDE = 20;   // rows sit apart, as on real paper
  let used = '', lines = '';
  for (let y = 0; y < SIDE; y++) {
    const n = Math.max(0, Math.min(SIDE, filled - y * SIDE));
    if (n) used += `M0 ${y * ROW}h${n * CELL}v${CELL}h${-n * CELL}z`;
    lines += `M0 ${y * ROW}h${SIDE * CELL}v${CELL}h${-SIDE * CELL}z`;
    for (let x = 1; x < SIDE; x++) lines += `M${x * CELL} ${y * ROW}v${CELL}`;
  }
  $('#statSheet').innerHTML =
    `<svg viewBox="-.5 -.5 ${SIDE * CELL + 1} ${SIDE * ROW - ROW + CELL + 1}" aria-hidden="true">` +
    `<path class="used" d="${used}"/><path class="lines" d="${lines}"/></svg><figcaption></figcaption>`;
  $('#statSheet figcaption').textContent = T`第 ${no} 页，写了 ${filled} 格，共 ${PAGE} 格`;
}

function renderStats() {
  const grid = $('#statGrid');
  grid.innerHTML = '';
  if (!lastStats) return;

  for (const [key, label, hint] of STAT_FIELDS) {
    const row = document.createElement('div');
    row.innerHTML = '<dt></dt><dd></dd>';
    row.querySelector('dt').textContent = hint ? T`${label}（${hint}）` : label;
    row.querySelector('dd').textContent = lastStats[key];
    grid.append(row);
  }
  drawSheet(lastStats.words);

  $('#statNote').textContent =
    T`中文 ${lastStats.cjk} 字，西文 ${lastStats.latin} 词。` +
    T`阅读时长按每分钟 400 字估算。`;

  renderGoal();
}

function renderGoal() {
  const goal = Number($('#goalInput').value || 0);
  const words = lastStats?.words || 0;
  const pct = goal > 0 ? Math.min(100, Math.round((words / goal) * 100)) : 0;
  $('#goalBar').style.width = pct + '%';
  $('#goalPct').textContent = goal > 0 ? pct + '%' : '';
}

$('#goalInput').addEventListener('input', () => {
  const goal = Number($('#goalInput').value || 0);
  // Remembered per browser: a goal is a personal habit, not part of the
  // document, so it does not belong in the file.
  if (goal > 0) localStorage.setItem('cw.goal', String(goal));
  else localStorage.removeItem('cw.goal');
  renderGoal();
  refreshStats();
});

$('#count').onclick = async () => {
  if (!current) { toast(T('先打开一篇文章')); return; }
  $('#goalInput').value = localStorage.getItem('cw.goal') || '';
  await refreshStats();
  renderStats();
  statsDlg.showModal();
};

$('#statsClose').onclick = () => statsDlg.close();

// The desktop app saves PDFs itself instead of opening a print dialog.
const IN_DESKTOP_APP = navigator.userAgent.includes('Electron/');
if (IN_DESKTOP_APP) {
  document.documentElement.classList.add('desktop-app');
  if (/Mac/.test(navigator.platform)) document.documentElement.classList.add('mac-app');
}

const EXPORT_FORMATS = [
  ['md',   'Markdown', T('源文件，含 front matter，可无损再导入')],
  ['html', 'HTML',     T('独立网页，样式和公式都内嵌，双击即可打开')],
  ['docx', 'Word',     T('.docx 文档，标题、列表、引用都保留样式')],
  ['pdf',  'PDF',      IN_DESKTOP_APP ? T('版式固定，适合打印和发送')
    : T('在浏览器打印对话框里选「存储为 PDF」')],
];

const exportDlg = $('#exportDialog');

function renderExportCards() {
  const box = $('#exportCards');
  box.innerHTML = '';
  for (const [fmt, name, desc] of EXPORT_FORMATS) {
    const el = document.createElement('div');
    el.className = 'pcard';
    el.innerHTML = '<div class="n"></div><div class="d"></div>';
    el.querySelector('.n').textContent = name;
    el.querySelector('.d').textContent = desc;
    el.onclick = () => {
      const url = `/api/posts/${current.id}/export` +
        `?format=${fmt}&theme=${encodeURIComponent(theme)}&lang=${language}`;
      // PDF renders through the browser's print engine, so it opens;
      // the rest are downloads.
      if (fmt === 'pdf') window.open(url, '_blank');
      else window.location.href = url;
      exportDlg.close();
    };
    box.append(el);
  }
}

$('#export').onclick = async () => {
  if (!current) { toast(T('先打开一篇文章')); return; }
  if (!await flush()) return;
  renderExportCards();
  exportDlg.showModal();
};

$('#exportClose').onclick = () => exportDlg.close();

// ---- 写作模式 ------------------------------------------------------------

const richEl = $('#rich'), modeSel = $('#mode'), footModeSel = $('#footMode');
let mode = localStorage.getItem('cw.mode') || 'markdown';

// Rich text edits are converted back to markdown before saving, so the
// file on disk is markdown no matter which mode wrote it.
// When paragraphs are merged or text is pasted, the browser wraps the text
// in spans carrying the stylesheet's own values (the theme's text colour, a
// heading's 1.6em) to keep it looking the same. Saved, they would pin that
// look onto the text for good, so any declaration that changes nothing on
// screen is dropped, as is any relative size: the toolbar only sets pixels.
function dropStyles(el, from) {
  const s = from.style, parent = getComputedStyle(el.parentElement);
  let bgEl = el.parentElement;
  while (bgEl !== richEl && /^(transparent|rgba\(0, 0, 0, 0\))$/.test(getComputedStyle(bgEl).backgroundColor)) {
    bgEl = bgEl.parentElement;
  }
  if (s.color === parent.color) s.removeProperty('color');
  if (s.fontFamily === parent.fontFamily) s.removeProperty('font-family');
  if (/(r?em|%)$/.test(s.fontSize) || s.fontSize === parent.fontSize) s.removeProperty('font-size');
  if (s.backgroundColor === getComputedStyle(bgEl).backgroundColor) s.removeProperty('background-color');
  if (!s.length) from.removeAttribute('style');
}

// The same in the article on screen, for when the stylesheet's values are
// about to change and could not be told from chosen ones any more.
function dropInherited() {
  for (const el of richEl.querySelectorAll('[style]')) dropStyles(el, el);
}

function richHTMLForSave() {
  // Copied into a document that loads nothing: giving an image back its
  // relative path would otherwise make the page try to fetch it.
  const copy = document.implementation.createHTMLDocument('').importNode(richEl, true);
  const live = richEl.querySelectorAll('[style]');
  const copies = copy.querySelectorAll('[style]');
  live.forEach((el, i) => dropStyles(el, copies[i]));
  // Images beside the post are shown through the server; the file keeps
  // their relative path. Copying within the page makes addresses absolute.
  const bases = [current?.id, ...(current?.formerIds || [])].map(filesOf);
  for (const img of copy.querySelectorAll('img[src]')) {
    let src = img.getAttribute('src');
    if (src.startsWith(location.origin + '/')) src = src.slice(location.origin.length);
    const base = bases.find(b => src.startsWith(b));
    if (base) {
      let rel = src.slice(base.length);
      if (rel.startsWith('?p=')) {
        try { rel = decodeURIComponent(rel.slice(3)); } catch { /* leave as is */ }
      }
      img.setAttribute('src', rel);
    }
  }
  // See AFTER_CODE.
  for (const code of copy.querySelectorAll('code')) {
    const next = code.nextSibling;
    if (next?.nodeType === Node.TEXT_NODE && next.data.startsWith(AFTER_CODE)) next.data = next.data.slice(1);
  }
  return copy.innerHTML;
}

// Text typed at the end of inline code joins it. This character, which does
// not show, gives the caret a place after the code; it is not saved.
const AFTER_CODE = '\u200b';

// Rendered markdown, made ready for editing.
function prepareRich(html) {
  const content = sanitizeHTML(html);
  for (const box of content.querySelectorAll('input[type="checkbox"]')) {
    box.disabled = false;
    // The gap after the box is a margin, so that it is there in an empty item.
    const next = box.nextSibling;
    if (next?.nodeType === Node.TEXT_NODE) next.data = next.data.replace(/^ /, '');
  }
  content.querySelectorAll('p > img[title]').forEach(showCaption);
  return content;
}

// An image's title is its caption when it has the paragraph to itself. An
// image cannot hold text, so the paragraph shows it.
function showCaption(img) {
  const p = img.parentElement;
  if (p?.tagName !== 'P') return;
  if (img.title && p.children.length === 1 && !p.textContent.trim()) p.dataset.caption = img.title;
  else delete p.dataset.caption;
}

// Converting is not free of side effects (it normalises the markdown), so
// it only happens after an actual edit, never for a mere look around.
let richDirty = false, richSync = null;
async function syncRichToEditor() {
  while (richDirty || richSync) {
    richSync ??= convertRich().finally(() => { richSync = null; });
    await richSync;
  }
}

async function convertRich() {
  const post = current;
  richDirty = false;
  try {
    const r = await api('POST', '/to-markdown', { html: richHTMLForSave() });
    // The answer may arrive after another article was opened.
    if (current !== post) return;
    editor.value = r.markdown;
    updateWords();
  } catch (err) {
    if (current === post) richDirty = true;
    throw err;
  }
}

// Rendered posts keep their raw HTML, and rich mode puts that HTML into
// the app's own page, where a stray <img onerror> would run with full
// access to the API. The CSP already refuses inline script; this strips it
// at the source too. Parsing happens in an inert <template>, so nothing in
// the post loads or runs while it is being cleaned.
const DROP_TAGS = new Set([
  'SCRIPT', 'IFRAME', 'FRAME', 'FRAMESET', 'OBJECT', 'EMBED', 'APPLET',
  'BASE', 'META', 'LINK', 'FORM', 'NOSCRIPT', 'TEMPLATE',
  // SVG animation can rewrite href to javascript: after insertion.
  'SET', 'ANIMATE', 'ANIMATETRANSFORM', 'ANIMATEMOTION',
]);
const URL_ATTRS = new Set(['href', 'src', 'xlink:href', 'action', 'formaction', 'poster', 'background']);
const SAFE_DATA_URL = /^data:image\/(png|jpe?g|gif|webp|avif|bmp|svg\+xml);/i;

function sanitizeHTML(html) {
  const tpl = document.createElement('template');
  tpl.innerHTML = html;
  const walker = document.createTreeWalker(tpl.content, NodeFilter.SHOW_ELEMENT);
  const drop = [];
  for (let el = walker.nextNode(); el; el = walker.nextNode()) {
    if (DROP_TAGS.has(el.tagName.toUpperCase())) { drop.push(el); continue; }
    for (const { name, value } of [...el.attributes]) {
      const n = name.toLowerCase();
      if (n.startsWith('on') || n === 'srcdoc') { el.removeAttribute(name); continue; }
      if (URL_ATTRS.has(n)) {
        // Strip whitespace and control characters browsers ignore, so
        // "java\tscript:" is caught too.
        const v = value.replace(/[\u0000-\u0020]/g, '').toLowerCase();
        if (v.startsWith('javascript:') || v.startsWith('vbscript:') ||
            (v.startsWith('data:') && !(n === 'src' && SAFE_DATA_URL.test(v)))) {
          el.removeAttribute(name);
        }
      }
    }
  }
  drop.forEach(el => el.remove());
  return tpl.content;
}

async function showRich() {
  const post = current;
  const r = await api('POST', '/render',
    { body: editor.value, profile: 'rich', theme, linkFor: post?.id });
  if (current !== post) return;
  richEl.replaceChildren(prepareRich(r.html));
  richDirty = false;
  // Ranges into the old content no longer point anywhere.
  richRange = null;
  if (lastScope?.range) lastScope.stale = true;
}

async function applyMode(next) {
  disarmPainter();
  emit('leaving');
  // Carry pending edits across the switch in whichever direction.
  if (mode === 'rich' && next !== 'rich') {
    try {
      await syncRichToEditor();
    } catch (err) {
      modeSel.value = mode;
      if (footModeSel) footModeSel.value = mode;
      toast(T('切换失败，内容还在：') + err.message);
      return;
    }
  }

  mode = next;
  localStorage.setItem('cw.mode', mode);
  modeSel.value = mode;
  if (footModeSel) footModeSel.value = mode;
  document.body.classList.toggle('focus', mode === 'focus');
  // Rich text already shows the rendered article, so a preview beside it
  // would only repeat it.
  document.body.classList.toggle('rich', mode === 'rich');

  const rich = mode === 'rich';
  richEl.style.display = rich ? '' : 'none';
  editor.style.display = rich ? 'none' : '';
  if (rich) await showRich();
  if (mode === 'markdown') renderPreview();
  emit('mode');
}

modeSel.onchange = () => applyMode(modeSel.value);
if (footModeSel) footModeSel.onchange = () => applyMode(footModeSel.value);

richEl.addEventListener('input', () => {
  dropStylesAddedByEdit();
  richDirty = true;
  markEdited(900);
});
richEl.addEventListener('blur', () => save());
richEl.addEventListener('paste', e => pasteImages(e));

// ---- 粘贴图片 ------------------------------------------------------------

// The images in a paste, if images are what was meant. Word and Excel put a
// picture of the text beside the text itself, and there the text is wanted.
// A file copied in Finder also carries text, its name, but no HTML.
function clipboardImages(data) {
  const files = [...(data?.files || [])].filter(f => f.type.startsWith('image/'));
  if (files.length && data.getData('text/html') && data.getData('text/plain').trim()) return [];
  return files;
}

async function uploadImage(postId, file, use = '') {
  const fd = new FormData();
  if (use) fd.append('use', use);
  fd.append('image', file, file.name || 'image');
  const res = await fetch(`/api/posts/${postId}/images`, { method: 'POST', body: fd });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(fromServer(data.error) || res.statusText);
  return data.path;
}

// Stores pasted images beside the post and links them where the cursor was.
// Returns whether the paste was taken over.
function pasteImages(e) {
  const files = clipboardImages(e.clipboardData);
  if (!files.length || !current) return false;
  e.preventDefault();
  insertImages(files);
  return true;
}

async function insertImages(files) {
  const post = current, wasRich = mode === 'rich';
  const sel = getSelection();
  const range = wasRich && sel.rangeCount ? sel.getRangeAt(0).cloneRange() : null;
  const at = { from: editor.selectionStart, to: editor.selectionEnd };
  if (!wasRich) pendingPastes.add(at);
  const paths = [];
  let failed = null;
  try {
    for (const file of files) paths.push(await uploadImage(post.id, file));
  } catch (err) {
    failed = err;
  } finally {
    pendingPastes.delete(at);
  }
  if (failed) toast(T('粘贴图片失败：') + failed.message);
  if (!paths.length) return;
  // The place it was meant for is gone.
  if (current !== post || (mode === 'rich') !== wasRich ||
      (wasRich && !(range && richEl.contains(range.commonAncestorContainer)))) {
    toast(T('文章或模式已切换，图片没有插入，请重新粘贴'));
    return;
  }

  if (wasRich) {
    richEl.focus({ preventScroll: true });
    sel.removeAllRanges();
    sel.addRange(range);
    exec('insertHTML', paths
      .map(p => `<img src="${escapeHTML(`/api/posts/${post.id}/files/${p}`)}" alt="">`).join(''));
    return;
  }
  const insert = paths.map(p => `![](${p})`).join('\n\n');
  editor.view.dispatch({
    changes: { from: at.from, to: at.to, insert },
    selection: { anchor: at.from + insert.length },
    scrollIntoView: true,
    userEvent: 'input.paste',
  });
}

// Inserts a single already-saved image path (e.g. from the material library)
// at the current cursor position in either rich text or markdown mode.
function insertImagePath(ref) {
  if (!current || !ref) return;
  if (mode === 'rich') {
    restoreRich();
    const url = ref.includes('..')
      ? `/api/posts/${current.id}/files/?p=${encodeURIComponent(ref)}`
      : `/api/posts/${current.id}/files/${ref.split('/').map(encodeURIComponent).join('/')}`;
    exec('insertHTML', `<img src="${escapeHTML(url)}" alt="">`);
    return;
  }
  const at = { from: editor.selectionStart, to: editor.selectionEnd };
  const insert = `![](${ref})`;
  editor.view.dispatch({
    changes: { from: at.from, to: at.to, insert },
    selection: { anchor: at.from + insert.length },
    scrollIntoView: true,
    userEvent: 'input.paste',
  });
  editor.focus();
}

// ---- 环境音界面 ----------------------------------------------------------

const soundDlg = $('#soundDialog'), soundList = $('#soundList'), volEl = $('#vol');

const SOUND_NAMES = {
  waves: T('海浪'), rain: T('雨声'), stream: T('溪流'),
  wind: T('风声'), forest: T('森林'),
};

async function loadSounds() {
  soundList.innerHTML = '';
  let files = [];
  try { files = await api('GET', '/sounds'); } catch {}

  if (!files.length) {
    soundList.innerHTML = `<div class="dlg-note">${T('还没有音频，用下面的方式添加。')}</div>`;
    return;
  }

  for (const f of files) {
    const id = 'file:' + f.file;
    const row = document.createElement('div');
    row.className = 'sound-row';

    const b = document.createElement('button');
    b.type = 'button';
    b.textContent = SOUND_NAMES[f.name] || f.name;
    if (Ambience.playing() === id) {
      b.style.borderColor = 'var(--accent)';
      b.style.color = 'var(--accent)';
    }
    b.onclick = async () => {
      if (Ambience.playing() === id) Ambience.stop();
      else {
        try {
          await Ambience.play(id, '/api/sounds/' + encodeURIComponent(f.file));
        } catch (err) { toast(T('播放失败：') + err.message); }
      }
      updateSoundBadge();
      loadSounds();
    };

    const del = document.createElement('button');
    del.type = 'button';
    del.className = 'del';
    del.textContent = '×';
    del.title = T('移除');
    del.onclick = async () => {
      if (!confirm(T`移除「${SOUND_NAMES[f.name] || f.name}」？文件会从音频目录删除。`)) return;
      if (Ambience.playing() === id) Ambience.stop();
      try {
        await api('DELETE', '/sounds/' + encodeURIComponent(f.file));
        updateSoundBadge();
        loadSounds();
      } catch (err) { toast(T('删除失败：') + err.message); }
    };

    row.append(b, del);
    soundList.append(row);
  }
}

// Import: the file picker and drag-and-drop feed the same path.
async function uploadSounds(fileList) {
  const files = [...fileList];
  if (!files.length) return;
  let ok = 0;
  for (const file of files) {
    const fd = new FormData();
    fd.append('audio', file, file.name);
    try {
      const res = await fetch('/api/sounds', { method: 'POST', body: fd });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(fromServer(data.error) || res.statusText);
      ok++;
    } catch (err) {
      toast(T`${file.name}：${err.message}`);
    }
  }
  if (ok) toast(T`已导入 ${ok} 个音频`);
  await loadSounds();
}

function updateSoundBadge() {
  $('#sound').classList.toggle('on', Boolean(Ambience.playing()));
}

$('#sound').onclick = async () => { await loadSounds(); soundDlg.showModal(); };
$('#soundClose').onclick = () => soundDlg.close();
$('#soundStop').onclick = () => { Ambience.stop(); updateSoundBadge(); loadSounds(); };

$('#soundPick').onclick = () => $('#soundFile').click();
$('#soundFile').onchange = e => {
  uploadSounds(e.target.files);
  e.target.value = '';
};

const dropZone = $('#soundDrop');
for (const ev of ['dragenter', 'dragover']) {
  dropZone.addEventListener(ev, e => { e.preventDefault(); dropZone.classList.add('over'); });
}
for (const ev of ['dragleave', 'drop']) {
  dropZone.addEventListener(ev, e => { e.preventDefault(); dropZone.classList.remove('over'); });
}
dropZone.addEventListener('drop', e => {
  if (e.dataTransfer?.files?.length) uploadSounds(e.dataTransfer.files);
});

volEl.value = String(Ambience.getVolume());
volEl.oninput = () => Ambience.volume(Number(volEl.value));

// ---- 格式栏 -------------------------------------------------------------

// One command set, two implementations. Rich text uses the browser's own
// editing commands; markdown inserts syntax through CodeMirror, so each
// action is a single undoable step and the cursor lands where expected.
//
// Colour, size and font have no markdown syntax. In both modes they are
// written as an inline <span style>, which the renderer passes through and
// the WeChat export keeps; see FilterStyle in render/tomarkdown.go for the
// properties that survive.

const TEXT_COLORS = [
  '#d0312d', '#e8710a', '#c49000', '#2e7d32', '#00838f',
  '#1565c0', '#5e35b1', '#ad1457', '#616161', '#212121',
];
const HILITE_COLORS = [
  '#fff3a3', '#ffe0b2', '#d4f4dd', '#d6eefc', '#e8deff',
  '#fde2e4', '#e0f2f1', '#f5f5f5', '#ffd6d6', '#e3f2c1',
];
const FONTS = [
  ['', T('字体')],
  ['__clear', T('默认字体')],
  ['"PingFang SC", "Microsoft YaHei", sans-serif', T('黑体')],
  ['"Songti SC", STSong, "SimSun", serif', T('宋体')],
  ['"Kaiti SC", STKaiti, "KaiTi", serif', T('楷体')],
  ['STFangsong, FangSong, "FangSong_GB2312", serif', T('仿宋')],
  ['"Yuanti SC", YouYuan, ui-rounded, "PingFang SC", "Microsoft YaHei", sans-serif', T('圆体')],
  ['ui-monospace, Menlo, Consolas, monospace', T('等宽')],
  ['Georgia, "Songti SC", serif', 'Georgia'],
];
const SIZES = [
  ['', T('字号')], ['__clear', T('默认字号')],
  ['13px', '13'], ['14px', '14'], ['16px', '16'],
  ['18px', '18'], ['20px', '20'], ['24px', '24'], ['28px', '28'],
];

// The fonts and sizes again, as palettes for the bar over selected text.
for (const [v, label] of FONTS.slice(1)) {
  const b = document.createElement('button');
  b.type = 'button';
  b.textContent = label;
  if (v === '__clear') b.className = 'clear';
  else b.style.fontFamily = v;
  b.onclick = () => { closePalettes(); formatCommand('font', v === '__clear' ? '' : v); };
  $('#palFont').append(b);
}
$('#palFont').addEventListener('mousedown', e => e.preventDefault());

for (const [v, label] of SIZES.slice(1)) {
  const b = document.createElement('button');
  b.type = 'button';
  b.textContent = label;
  if (v === '__clear') b.className = 'clear';
  b.onclick = () => { closePalettes(); formatCommand('size', v === '__clear' ? '' : v); };
  $('#palSize').append(b);
}
$('#palSize').addEventListener('mousedown', e => e.preventDefault());

const fmtBar = $('#fmt'), fmtBlock = $('#fmtBlock'),
      fmtFont = $('#fmtFont'), fmtSize = $('#fmtSize');

for (const [v, label] of FONTS) {
  const o = new Option(label, v);
  if (v && v !== '__clear') o.style.fontFamily = v;
  fmtFont.add(o);
}
for (const [v, label] of SIZES) fmtSize.add(new Option(label, v));

const escapeHTML = t => t.replace(/[&<>"]/g, c =>
  ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));

// ---- rich text ----

// Clicking a toolbar control moves focus out of the editor and the browser
// forgets the selection, so the last selection inside it is kept here and
// put back before each command.
let richRange = null;
document.addEventListener('selectionchange', () => {
  const sel = getSelection();
  if (sel.rangeCount && richEl.contains(sel.anchorNode)) {
    richRange = sel.getRangeAt(0).cloneRange();
    if (mode === 'rich') syncFormatState();
  }
  if (mode === 'rich') emit('selection');
});

function restoreRich() {
  // With the caret elsewhere, focus alone would scroll back to the top.
  richEl.focus({ preventScroll: true });
  if (!richRange) return;
  const sel = getSelection();
  sel.removeAllRanges();
  sel.addRange(richRange);
}

function exec(cmd, value = null, css = false) {
  // CSS mode only for the commands that need a span with a style;
  // otherwise bold would come out as <span style="font-weight">, which
  // markdown cannot represent.
  stylesBeforeEdit = null;
  document.execCommand('styleWithCSS', false, css);
  document.execCommand(cmd, false, value);
  document.execCommand('styleWithCSS', false, false);
  if (css) moveStylesToSpans();
}

// On text that is already bold, the browser puts the colour on the <b>
// itself. Markdown keeps styles only on spans, so they are moved onto one
// inside the tag.
function moveStylesToSpans() {
  const styled = richEl.querySelectorAll(
    'b[style], strong[style], i[style], em[style], u[style], s[style], strike[style], code[style]');
  if (!styled.length) return;
  keepingSelection(() => {
    for (const el of styled) {
      const span = document.createElement('span');
      span.setAttribute('style', el.getAttribute('style'));
      el.removeAttribute('style');
      span.append(...el.childNodes);
      el.append(span);
    }
  });
}

// Moving nodes collapses the selection, and whatever runs next (the
// format painter's next command, or the person typing) needs it, so it is
// put back after.
function keepingSelection(fn) {
  const sel = getSelection();
  const ends = sel.rangeCount
    ? [sel.anchorNode, sel.anchorOffset, sel.focusNode, sel.focusOffset] : null;
  fn();
  if (ends && ends[0].isConnected && ends[2].isConnected) sel.setBaseAndExtent(...ends);
}

// When paragraphs are merged or text is pasted, the browser wraps text in
// spans that pin the look it had before (a heading's size, the theme's
// colour). Saved, those would stay on the text for good. Typing, deleting
// and pasting fire beforeinput while toolbar commands do not, so styles are
// noted before each such edit, and any style that did not exist anywhere
// before it is removed after. A copy of an existing style, as when Enter
// splits red text in two, is left alone.
let stylesBeforeEdit = null;
richEl.addEventListener('beforeinput', e => {
  // Redo brings back a colour on purpose.
  if (/^(history|format)/.test(e.inputType)) { stylesBeforeEdit = null; return; }
  stylesBeforeEdit = new Set([...richEl.querySelectorAll('[style]')].map(el => el.getAttribute('style')));
});
function dropStylesAddedByEdit() {
  const before = stylesBeforeEdit;
  stylesBeforeEdit = null;
  if (!before) return;
  const added = [...richEl.querySelectorAll('[style]')].filter(el => !before.has(el.getAttribute('style')));
  if (!added.length) return;
  keepingSelection(() => {
    for (const el of added) {
      if (el.tagName === 'SPAN') el.replaceWith(...el.childNodes);
      else el.removeAttribute('style');
    }
  });
}

// The browser has no command for "font size 18px" or "no colour". Each is
// applied with a marker value the browser does support, and the resulting
// spans are then rewritten to the real value.
function applyMarkedStyle(cmd, marker, matches, apply) {
  exec(cmd, marker, true);
  for (const el of richEl.querySelectorAll('[style], font')) {
    if (matches(el)) apply(el);
  }
}

// formatBlock reports nothing for text sitting directly in a blockquote,
// so the selection's ancestors are checked instead.
function inRichQuote() {
  const anchor = getSelection().anchorNode;
  const el = anchor?.nodeType === Node.TEXT_NODE ? anchor.parentElement : anchor;
  return Boolean(el?.closest?.('#rich blockquote'));
}

function richList(cmd) {
  if (/^h[1-6]$/i.test(document.queryCommandValue('formatBlock'))) exec('formatBlock', '<p>');
  exec(cmd);
}

const SENTINEL = '#010203', SENTINEL_RGB = 'rgb(1, 2, 3)';

const rich = {
  bold: () => exec('bold'),
  italic: () => exec('italic'),
  underline: () => exec('underline'),
  strike: () => exec('strikeThrough'),
  // In a list the browser would put the block inside the item, and a list
  // made of a heading would keep the heading, so one is undone first.
  block: tag => {
    for (const list of ['insertUnorderedList', 'insertOrderedList']) {
      if (document.queryCommandState(list)) exec(list);
    }
    exec('formatBlock', `<${tag}>`);
  },
  // quote and todo, which move whole blocks, are added by typing.js.
  ul: () => richList('insertUnorderedList'),
  ol: () => richList('insertOrderedList'),
  hr: () => exec('insertHorizontalRule'),
  link: url => {
    const sel = getSelection();
    if (sel.isCollapsed) exec('insertHTML', `<a href="${escapeHTML(url)}">${escapeHTML(url)}</a>`);
    else exec('createLink', url);
  },
  image: url => exec('insertImage', url),
  code: () => {
    const text = getSelection().toString() || T('代码');
    exec('insertHTML', `<code>${escapeHTML(text)}</code>${AFTER_CODE}`);
  },
  codeblock: () => exec('formatBlock', '<pre>'),
  table: ({ rows = 3, cols = 3 } = {}) => {
    const had = new Set(richEl.querySelectorAll('table'));
    const row = tag => `<tr>${`<${tag}><br></${tag}>`.repeat(cols)}</tr>`;
    exec('insertHTML', `<table><thead>${row('th')}</thead>` +
      `<tbody>${row('td').repeat(rows - 1)}</tbody></table><p><br></p>`);
    const made = [...richEl.querySelectorAll('table')].find(t => !had.has(t));
    if (made) getSelection().collapse(made.rows[0].cells[0], 0);
  },
  clear: () => {
    exec('removeFormat');
    exec('unlink');
  },
  color: c => c
    ? exec('foreColor', c, true)
    : applyMarkedStyle('foreColor', SENTINEL,
        el => el.style.color === SENTINEL_RGB || el.getAttribute('color') === SENTINEL,
        el => { el.style.color = ''; el.removeAttribute('color'); }),
  hilite: c => c
    ? exec('hiliteColor', c, true)
    : applyMarkedStyle('hiliteColor', SENTINEL,
        el => el.style.backgroundColor === SENTINEL_RGB,
        el => { el.style.backgroundColor = ''; }),
  size: px => applyMarkedStyle('fontSize', 7,
    el => el.style.fontSize === 'xxx-large' || el.getAttribute('size') === '7',
    el => { el.style.fontSize = px || ''; el.removeAttribute('size'); }),
  font: family => applyMarkedStyle('fontName', 'cw-font-marker',
    el => (el.style.fontFamily || el.getAttribute('face') || '').includes('cw-font-marker'),
    el => { el.style.fontFamily = family || ''; el.removeAttribute('face'); }),
};

// Commands that need an address first.
const RICH_ASKS = { link: T('链接地址'), image: T('图片地址') };

// A table cell in markdown is one line of text, so nothing that makes a
// block of its own can go in one.
const BLOCK_COMMANDS = new Set(['block', 'quote', 'ul', 'ol', 'todo', 'hr', 'codeblock', 'table']);
function inRichCell() {
  const at = richRange?.startContainer;
  return Boolean((at?.nodeType === Node.TEXT_NODE ? at.parentElement : at)?.closest?.('#rich :is(td, th)'));
}

// Tells the app that rich text was changed by moving nodes, not by typing.
function richChanged() {
  stylesBeforeEdit = null;
  richEl.dispatchEvent(new Event('input'));
}

async function runRich(name, arg) {
  if (BLOCK_COMMANDS.has(name) && inRichCell()) {
    toast(T('单元格里只能放文字、链接和图片'));
    syncFormatState();
    return;
  }
  if (RICH_ASKS[name]) {
    // Closing the dialog can move the caret, so the selection is kept here.
    const post = current, range = richRange;
    arg = await askInput(RICH_ASKS[name], 'https://');
    if (!arg || current !== post) return;
    richRange = range;
  }
  restoreRich();
  rich[name](arg);
  // Not every command fires input, and saving depends on it.
  richEl.dispatchEvent(new Event('input'));
  syncFormatState();
}

// ---- markdown ----

function mdView() { return editor.view; }

// Wraps the selection in markers, or unwraps it when it already is, so the
// same button turns bold on and off.
function mdWrap(before, after = before, placeholder = T('文字')) {
  const v = mdView(), st = v.state, { from, to } = st.selection.main;
  const text = st.sliceDoc(from, to);
  const outerBefore = st.sliceDoc(Math.max(0, from - before.length), from);
  const outerAfter = st.sliceDoc(to, to + after.length);

  // A lone * next to another * belongs to bold, not italic: unwrapping it
  // would turn **bold** into *italic*.
  const partOfLonger = before.length === 1 &&
    st.sliceDoc(Math.max(0, from - 2), from - 1) === before;

  if (before && !partOfLonger && outerBefore === before && outerAfter === after) {
    v.dispatch({
      changes: [{ from: from - before.length, to: from }, { from: to, to: to + after.length }],
      selection: { anchor: from - before.length, head: to - before.length },
    });
  } else if (text.length > before.length + after.length &&
             text.startsWith(before) && text.endsWith(after)) {
    const inner = text.slice(before.length, text.length - after.length);
    v.dispatch({
      changes: { from, to, insert: inner },
      selection: { anchor: from, head: from + inner.length },
    });
  } else {
    const inner = text || placeholder;
    v.dispatch({
      changes: { from, to, insert: before + inner + after },
      selection: { anchor: from + before.length, head: from + before.length + inner.length },
    });
  }
  v.focus();
}

// Changes what lines begin with. On an empty line the cursor goes after the
// new prefix, where the text belongs, rather than staying before it.
function dispatchPrefix(v, changes) {
  const set = v.state.changes(changes), { main } = v.state.selection;
  v.dispatch({
    changes: set,
    selection: { anchor: set.mapPos(main.anchor, 1), head: set.mapPos(main.head, 1) },
  });
}

// Applies a prefix to every line the selection touches. If every line
// already has it, it is removed instead. Lists leave out the empty
// lines between selected paragraphs and keep the indent of nested items.
function mdLines(prefixFor, strip, list = false) {
  const v = mdView(), st = v.state, { from, to } = st.selection.main;
  const first = st.doc.lineAt(from).number, last = st.doc.lineAt(to).number;
  const lines = [];
  for (let n = first; n <= last; n++) {
    const line = st.doc.line(n);
    if (!list || first === last || line.text.trim()) lines.push(line);
  }

  const indent = l => list ? l.text.search(/\S|$/) : 0;
  const allHave = lines.every((l, i) => l.text.startsWith(prefixFor(i), indent(l)));
  const changes = lines.map((l, i) => {
    const at = indent(l), existing = (l.text.slice(at).match(strip) || [''])[0];
    const insert = allHave ? '' : prefixFor(i);
    return { from: l.from + at, to: l.from + at + existing.length, insert };
  });
  dispatchPrefix(v, changes);
  v.focus();
}

// Inserts a block on its own lines, with a blank line either side. By
// default it goes after the line the cursor is on, leaving any selected
// text alone; `replace` is for blocks built from the selection itself.
function mdBlock(text, selectFrom = 0, selectLen = 0, replace = false) {
  const v = mdView(), st = v.state;
  let { from, to } = st.selection.main;
  if (!replace) {
    const end = st.doc.lineAt(to).to;
    from = to = end;
  }
  const before = st.sliceDoc(Math.max(0, from - 2), from);
  const lead = from === 0 ? '' : before.endsWith('\n\n') ? '' : before.endsWith('\n') ? '\n' : '\n\n';
  const insert = lead + text + '\n\n';
  const start = from + lead.length + selectFrom;
  v.dispatch({
    changes: { from, to, insert },
    selection: { anchor: start, head: start + selectLen },
  });
  v.focus();
}

const stripInline = text => text
  .replace(/<\/?(span|u|font)\b[^>]*>/g, '')
  .replace(/(\*\*|~~|\*|`)(?=\S)(.+?)(?<=\S)\1/g, '$2')
  // Within a word, as in user_id, an underscore is only a character.
  .replace(/(?<![\p{L}\p{N}_])(__|_)(?=\S)(.+?)(?<=\S)\1(?![\p{L}\p{N}_])/gu, '$2')
  .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1');

// Removes inline markup and style spans from the selection.
function mdClear() {
  const v = mdView(), st = v.state, { from, to } = st.selection.main;
  if (from === to) return v.focus();
  const plain = stripInline(st.sliceDoc(from, to));
  v.dispatch({ changes: { from, to, insert: plain }, selection: { anchor: from, head: from + plain.length } });
  v.focus();
}

// The selection stays inside the span after a style is applied, so picking
// another value, or none, has to change that span rather than add to it.
function mdStyle(prop, value) {
  // Font names come in double quotes, which would end the attribute.
  value = value?.replaceAll('"', "'");
  const v = mdView(), st = v.state, { from, to } = st.selection.main;
  const tag = value ? `<span style="${prop}: ${value}">` : '', close = '</span>';
  const open = st.sliceDoc(Math.max(0, from - 200), from).match(/<span style="([\w-]+): [^"]*">$/);
  if (open?.[1] === prop && open[0] !== tag && st.sliceDoc(to, to + close.length) === close) {
    const start = from - open[0].length;
    v.dispatch({
      changes: [{ from: start, to: from, insert: tag },
                { from: to, to: to + close.length, insert: value ? close : '' }],
      selection: { anchor: start + tag.length, head: start + tag.length + to - from },
    });
    return v.focus();
  }
  if (!value) return mdClear();
  mdWrap(tag, close);
}

const heading = /^(#{1,6}\s+|>\s?|[-*+]\s+(\[[ x]\]\s+)?|\d+\.\s+)?/;

const md = {
  bold: () => mdWrap('**'),
  italic: () => mdWrap('*'),
  underline: () => mdWrap('<u>', '</u>'),
  strike: () => mdWrap('~~'),
  block: tag => {
    const marks = /^h[1-6]$/.test(tag) ? '#'.repeat(tag[1]) + ' ' : '';
    // Headings replace each other, and list markers, rather than stacking,
    // and "正文" simply removes them. Blank lines between paragraphs stay.
    const v = mdView(), st = v.state, { from, to } = st.selection.main;
    const first = st.doc.lineAt(from).number, last = st.doc.lineAt(to).number;
    const changes = [];
    for (let n = first; n <= last; n++) {
      const line = st.doc.line(n);
      if (first !== last && !line.text.trim()) continue;
      const existing = line.text.match(/^(#{1,6}\s+|\s*([-*+]|\d+\.)\s+(\[[ x]\]\s+)?)?/)[0];
      changes.push({ from: line.from, to: line.from + existing.length, insert: marks });
    }
    dispatchPrefix(v, changes);
    v.focus();
  },
  quote: () => mdLines(() => '> ', /^>\s?/),
  ul: () => mdLines(() => '- ', heading, true),
  ol: () => mdLines(i => `${i + 1}. `, heading, true),
  todo: () => mdLines(() => '- [ ] ', heading, true),
  hr: () => mdBlock('---'),
  link: () => {
    const v = mdView(), st = v.state, { from, to } = st.selection.main;
    const text = st.sliceDoc(from, to) || T('链接文字');
    const insert = `[${text}](https://)`;
    // Leave the address selected, since it is what has to be typed next.
    const urlAt = from + text.length + 3;
    v.dispatch({ changes: { from, to, insert }, selection: { anchor: urlAt, head: urlAt + 8 } });
    v.focus();
  },
  image: () => mdBlock(T('![图片描述](https://)'), 8, 8),
  code: () => mdWrap('`', '`', T('代码')),
  codeblock: () => {
    const v = mdView(), st = v.state, { from, to } = st.selection.main;
    const body = st.sliceDoc(from, to) || T('代码');
    mdBlock('```\n' + body + '\n```', 4, body.length, true);
  },
  table: ({ rows = 3, cols = 3 } = {}) => {
    const row = cell => `|${Array.from({ length: cols }, (_, i) => ` ${cell(i)} |`).join('')}`;
    mdBlock([row(i => T`列 ${i + 1}`), row(() => '---'),
      ...Array(rows - 1).fill(row(() => ''))].join('\n'), 2, 3);
  },
  clear: () => mdClear(),
  color: c => mdStyle('color', c),
  hilite: c => mdStyle('background-color', c),
  size: px => mdStyle('font-size', px),
  font: family => mdStyle('font-family', family),
};

// ---- shared ----

function formatCommand(name, arg) {
  if (!current) return false;
  if (mode === 'rich') runRich(name, arg);
  else md[name](arg);
  return true;
}

// ⌘K is a link when text is selected, and the quick switcher otherwise.
function linkOrPalette() {
  if (current && selectionScope()) return formatCommand('link');
  emit('palette');
  return true;
}

// Reflects where the cursor is: bold lit while inside bold text, and the
// paragraph menu showing the current block.
function syncFormatState() {
  if (!document.body.classList.contains('editing')) return;
  const on = {};
  let block = 'p';
  if (mode === 'rich') {
    for (const [name, cmd] of [['bold', 'bold'], ['italic', 'italic'],
                               ['underline', 'underline'], ['strike', 'strikeThrough'],
                               ['ul', 'insertUnorderedList'], ['ol', 'insertOrderedList']]) {
      try { on[name] = document.queryCommandState(cmd); } catch {}
    }
    const b = (document.queryCommandValue('formatBlock') || '').toLowerCase();
    if (/^h[1-6]$/.test(b)) block = b;
    on.quote = inRichQuote();
  } else {
    const st = editor.view.state;
    const line = st.doc.lineAt(st.selection.main.head).text;
    const m = line.match(/^(#{1,6})\s/);
    if (m) block = 'h' + m[1].length;
    on.quote = /^>\s?/.test(line);
    on.ul = /^\s*[-*+]\s/.test(line);
    on.ol = /^\s*\d+\.\s/.test(line);
  }
  for (const btn of fmtBar.querySelectorAll('button[data-fmt]')) {
    btn.classList.toggle('on', Boolean(on[btn.dataset.fmt]));
  }
  fmtBlock.value = block;
}

// Buttons must not take focus, or rich text loses its selection and
// CodeMirror its cursor before the command runs.
fmtBar.addEventListener('mousedown', e => {
  if (e.target.closest('button')) e.preventDefault();
});
for (const btn of fmtBar.querySelectorAll('button[data-fmt]')) {
  btn.onclick = () => formatCommand(btn.dataset.fmt);
}

fmtBlock.onchange = () => formatCommand('block', fmtBlock.value);

// Font and size are actions rather than state, so the menu returns to its
// label after each use.
for (const [sel, name] of [[fmtFont, 'font'], [fmtSize, 'size']]) {
  sel.onchange = () => {
    const v = sel.value;
    sel.value = '';
    if (v) formatCommand(name, v === '__clear' ? '' : v);
  };
}

function buildPalette(el, colors, onPick, clearLabel) {
  el.innerHTML = '';
  for (const c of colors) {
    const b = document.createElement('button');
    b.type = 'button';
    b.style.background = c;
    b.title = c;
    b.onclick = () => { closePalettes(); onPick(c); };
    el.append(b);
  }
  const clear = document.createElement('button');
  clear.type = 'button';
  clear.className = 'clear';
  clear.textContent = clearLabel;
  clear.onclick = () => { closePalettes(); onPick(''); };
  el.append(clear);
  el.addEventListener('mousedown', e => e.preventDefault());
}

function closePalettes() {
  for (const p of document.querySelectorAll('.palette.open')) p.classList.remove('open');
}

// The bar scrolls horizontally, which would clip an absolutely positioned
// menu, so palettes are fixed and placed under their button.
function togglePalette(btn, pal) {
  const wasOpen = pal.classList.contains('open');
  closePalettes();
  if (wasOpen) return;
  const r = btn.getBoundingClientRect();
  pal.classList.add('open');
  const below = r.bottom + 6, h = pal.offsetHeight;
  pal.style.left = Math.max(8, Math.min(r.left, innerWidth - pal.offsetWidth - 8)) + 'px';
  pal.style.top = (below + h <= innerHeight - 8 ? below : Math.max(8, r.top - 6 - h)) + 'px';
}

buildPalette($('#palColor'), TEXT_COLORS, c => {
  if (c) $('#fmtColorBar').style.background = c;
  formatCommand('color', c);
}, T('清除颜色'));
buildPalette($('#palHilite'), HILITE_COLORS, c => formatCommand('hilite', c), T('清除高亮'));

$('#fmtColor').onclick = e => { e.stopPropagation(); togglePalette($('#fmtColor'), $('#palColor')); };
$('#fmtHilite').onclick = e => { e.stopPropagation(); togglePalette($('#fmtHilite'), $('#palHilite')); };
document.addEventListener('mousedown', e => {
  if (!e.target.closest('.palette, [data-pal], #fmtColor, #fmtHilite')) closePalettes();
});
addEventListener('resize', closePalettes);

// ---- format painter ----

// The painter copies inline formatting only: what a span of text looks
// like, not which kind of paragraph it sits in.
let painter = null; // { fmt, sticky }

const STYLE_KEYS = [['color', 'color'], ['background-color', 'hilite'],
                    ['font-size', 'size'], ['font-family', 'font']];

function parseStyle(style, into) {
  for (const decl of style.split(';')) {
    const [name, ...rest] = decl.split(':');
    const key = STYLE_KEYS.find(([prop]) => prop === name.trim().toLowerCase());
    const value = rest.join(':').trim();
    if (key && value && !(key[1] in into)) into[key[1]] = value;
  }
}

function captureRich() {
  restoreRich();
  const fmt = {};
  for (const [name, cmd] of [['bold', 'bold'], ['italic', 'italic'],
                             ['underline', 'underline'], ['strike', 'strikeThrough']]) {
    try { fmt[name] = document.queryCommandState(cmd); } catch {}
  }
  const start = getSelection().getRangeAt(0).startContainer;
  // Nearest styled ancestor wins, as it does on screen.
  for (let el = start.nodeType === Node.TEXT_NODE ? start.parentElement : start;
       el && el !== richEl; el = el.parentElement) {
    if (el.tagName === 'CODE') fmt.code = true;
    if (el.getAttribute('style')) parseStyle(el.getAttribute('style'), fmt);
    if (el.tagName === 'FONT') {
      if (el.color && !fmt.color) fmt.color = el.color;
      if (el.face && !fmt.font) fmt.font = el.face;
    }
  }
  return fmt;
}

function paintRich(fmt) {
  const sel = getSelection();
  if (sel.isCollapsed) {
    sel.modify('move', 'backward', 'word');
    sel.modify('extend', 'forward', 'word');
  }
  if (sel.isCollapsed) return;
  exec('removeFormat');
  // Compare rather than toggle: text in a heading is already bold.
  for (const [name, cmd] of [['bold', 'bold'], ['italic', 'italic'],
                             ['underline', 'underline'], ['strike', 'strikeThrough']]) {
    if (document.queryCommandState(cmd) !== Boolean(fmt[name])) exec(cmd);
  }
  for (const [, key] of STYLE_KEYS) if (fmt[key]) rich[key](fmt[key]);
  if (fmt.code) rich.code();
  richEl.dispatchEvent(new Event('input'));
  syncFormatState();
}

// Finds the inline markup that encloses the selection on its line.
function captureMd() {
  const st = mdView().state, { from, to } = st.selection.main;
  const line = st.doc.lineAt(from);
  const a = from - line.from, b = Math.min(to, line.to) - line.from;
  const encloses = (start, end) => a === b ? start < a && a < end : start <= a && b <= end;
  const fmt = {};

  // Bold is masked out first so its stars are not read as italics.
  const masked = line.text.replace(/\*\*|__/g, '\u0001\u0001');
  for (const [name, re, text] of [
    ['bold', /\u0001\u0001(?!\s).+?\u0001\u0001/g, masked],
    ['italic', /\*(?![\s*]).*?\*/g, masked],
    ['strike', /~~.+?~~/g, line.text],
    ['code', /`[^`]+`/g, line.text],
  ]) {
    for (const m of text.matchAll(re)) {
      if (encloses(m.index, m.index + m[0].length)) fmt[name] = true;
    }
  }

  // HTML tags can nest, so they are paired with a stack.
  const stack = [], found = [];
  for (const m of line.text.matchAll(/<(\/?)(span|u)\b([^>]*)>/g)) {
    if (!m[1]) { stack.push({ tag: m[2], attrs: m[3], start: m.index }); continue; }
    const i = stack.findLastIndex(t => t.tag === m[2]);
    if (i < 0) continue;
    const [open] = stack.splice(i, 1);
    if (encloses(open.start, m.index + m[0].length)) found.push(open);
  }
  // Inner tags close first, so they come first and win.
  for (const t of found) {
    if (t.tag === 'u') fmt.underline = true;
    const style = t.attrs.match(/style="([^"]*)"/);
    if (style) parseStyle(style[1], fmt);
  }
  return fmt;
}

const MD_PAIRS = [['**', '**'], ['~~', '~~'], ['`', '`'], ['*', '*'], ['<u>', '</u>']];

function paintMd(fmt) {
  const v = mdView(), st = v.state;
  let { from, to } = st.selection.main;
  if (from === to) {
    const word = st.wordAt(from);
    if (!word) return;
    ({ from, to } = word);
  }
  // Take in markup hugging the selection, so painting plain text over
  // bold text replaces the bold instead of sitting inside it.
  for (let grew = true; grew;) {
    grew = false;
    const before = st.sliceDoc(Math.max(0, from - 200), from), after = st.sliceDoc(to, to + 10);
    const span = before.match(/<span style="[^"]*">$/);
    if (span && after.startsWith('</span>')) {
      from -= span[0].length; to += 7; grew = true; continue;
    }
    for (const [open, close] of MD_PAIRS) {
      if (before.endsWith(open) && after.startsWith(close)) {
        from -= open.length; to += close.length; grew = true; break;
      }
    }
  }

  let text = stripInline(st.sliceDoc(from, to));
  if (fmt.code) text = '`' + text + '`';
  if (fmt.italic) text = '*' + text + '*';
  if (fmt.bold) text = '**' + text + '**';
  if (fmt.strike) text = '~~' + text + '~~';
  if (fmt.underline) text = '<u>' + text + '</u>';
  const style = STYLE_KEYS
    .filter(([, key]) => fmt[key])
    .map(([prop, key]) => `${prop}: ${fmt[key].replaceAll('"', "'")}`)
    .join('; ');
  if (style) text = `<span style="${style}">${text}</span>`;
  v.dispatch({ changes: { from, to, insert: text }, selection: { anchor: from, head: from + text.length } });
  v.focus();
}

const paintBtn = $('#fmtPaint');

function armPainter(sticky) {
  if (!current) return;
  painter = { fmt: mode === 'rich' ? captureRich() : captureMd(), sticky };
  paintBtn.classList.add('on');
  document.body.classList.add('painting');
}

function disarmPainter() {
  painter = null;
  paintBtn.classList.remove('on');
  document.body.classList.remove('painting');
}

// A second click within a double-click keeps the painter loaded.
paintBtn.onclick = e => {
  if (e.detail >= 2) armPainter(true);
  else if (painter) disarmPainter();
  else armPainter(false);
};

for (const surface of [richEl, $('#editor')]) {
  surface.addEventListener('mouseup', () => {
    if (!painter) return;
    // Let the editor settle the selection the mouse just made.
    setTimeout(() => {
      if (!painter) return;
      if (mode === 'rich') paintRich(painter.fmt);
      else paintMd(painter.fmt);
      if (!painter.sticky) disarmPainter();
    });
  });
}
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && painter) disarmPainter();
});

// New lines are paragraphs, as the rest of the text is, not <div>s, which
// have no space between them.
document.execCommand('defaultParagraphSeparator', false, 'p');

// Shortcuts the browser does not provide for rich text on its own.
richEl.addEventListener('keydown', e => {
  // On a Mac, Ctrl+E and Ctrl+K move and delete within the line.
  if (!(/Mac/.test(navigator.platform) ? e.metaKey : e.ctrlKey)) return;
  const k = e.key.toLowerCase();
  const name = k === 'k' ? 'link' : k === 'e' ? 'code' : (k === 'x' && e.shiftKey) ? 'strike' : null;
  if (!name) return;
  e.preventDefault();
  if (name === 'link') linkOrPalette();
  else formatCommand(name);
});

async function checkVersion() {
  try {
    const v = await api('GET', '/version?check=1');
    const badge = $('#updateBadge');
    if (badge && v.updateAvailable && v.latest && v.url) {
      badge.textContent = T`新版本 ${v.latest}`;
      badge.href = v.url;
      badge.title = T`当前版本 ${v.version}，点击前往下载更新`;
      badge.hidden = false;
    }
  } catch { /* offline or blocked: stay quiet */ }
}

loadThemes();
loadAI();
applyMode(mode);
loadFolders().finally(async () => {
  await refreshList();
  // Open the starter welcome doc automatically on a brand-new workspace.
  if (!current && allPosts.length === 1 && !localStorage.getItem('cw.openedOnce')) {
    localStorage.setItem('cw.openedOnce', '1');
    open(allPosts[0].id);
  }
});   // the tree needs to know the folders
hooks.addEventListener('opened', () => localStorage.setItem('cw.openedOnce', '1'), { once: true });
setTimeout(checkVersion, 2500);

// How what the AI wrote is put into the article; set by aiedit.js.
let applyAI = (out, put) => put(out);
const setApplyAI = fn => { applyAI = fn; };
const setSummaryAccept = accept => { summaryAccept = accept; };
const setRichRange = range => { richRange = range; };
// Nodes are about to be replaced: a pending result aimed into them has lost
// its place.
const loseScopeIn = nodes => {
  const range = lastScope?.range;
  if (range && nodes.some(n => range.intersectsNode(n))) lastScope.stale = true;
};

export {
  $, api, ask, askInput, confirmPublish, PLATFORMS, toast, hooks, editor, richEl, listEl, previewEl, searchEl,
  open, openSettings, renderPreview, dropInherited, newPost, flush, changeFile, showChanged, moveFiles, refreshList, leaveArticle, deletePost, hidePost, deleteFolder, closeFolder,
  formatCommand, stripInline, escapeHTML, exec, restoreRich, inRichCell, richChanged, mdBlock,
  rich as richCommands, AFTER_CODE, showCaption, pendingPastes, setRichRange, loseScopeIn, selectionScope, cursorScope, richSelectionMarkdown, togglePalette, closePalettes,
  encodeWav16k, editMarkdown, markText, voiceCfg, richRange,
  startRecording, startCommand, stopRecording, cancelRecording, micWanted, recordingFor,
  insertImages, insertImagePath, uploadImage, runCommand, syncRichToEditor, approveTool, applyTextAt, replaceDocument, setApplyAI, setSummaryAccept, setExpanded, moveExpanded, applyListView, treePath, inFolder, subDir, pageAt, dirTitle, namesIn, order,
  current, mode, dirty, edits, painter, allPosts, sections, isSection, emptyFolders, openedFolders, commands, aiCfg, providers, listView, POSTS_ROOT, theme, settingsSavers,
};
