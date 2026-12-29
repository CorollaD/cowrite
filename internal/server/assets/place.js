// Where the writer was: kept for each article, and carried over between rich
// text and markdown. Also keeps the line being written mid-screen, if asked.

import * as app from './app.js';
import { toggleSetting } from './ui.js';

const { $, api, hooks, editor, richEl, stripInline } = app;
const view = editor.view;
const kind = () => app.mode === 'rich' ? 'rich' : 'md';

// ---- 记住位置 -----------------------------------------------------------

// A place is { kind, top: [n, fraction], caret: [n, text before it] }, where n
// is a block of rich text or a line of markdown.
const LIMIT = 200, KEY = 'cw.places';
let places = {};
try { places = JSON.parse(localStorage.getItem(KEY)) || {}; } catch { /* start over */ }

const tail = text => text.replace(/\u200b/g, '').slice(-12);

function readRich() {
  const pane = richEl.getBoundingClientRect().top, blocks = [...richEl.children];
  let top = [0, 0];
  if (richEl.scrollTop > 0) {
    const n = blocks.findIndex(b => b.getBoundingClientRect().bottom > pane);
    if (n >= 0) {
      const r = blocks[n].getBoundingClientRect();
      top = [n, Math.max(-1, (pane - r.top) / (r.height || 1))];
    }
  }
  const sel = getSelection(), n = blocks.findIndex(b => b.contains(sel.anchorNode));
  if (n < 0) return { top, caret: null };
  const before = document.createRange();
  before.setStart(blocks[n], 0);
  before.setEnd(sel.anchorNode, sel.anchorOffset);
  return { top, caret: [n, tail(before.toString()), before.toString().length] };
}

function readMd() {
  const { doc, selection: { main } } = view.state;
  const y = view.scrollDOM.getBoundingClientRect().top - view.documentTop;
  let top = [1, 0];
  if (view.scrollDOM.scrollTop > 0) {
    const block = view.lineBlockAtHeight(Math.max(0, y));
    top = [doc.lineAt(block.from).number, Math.max(0, (y - block.top) / (block.height || 1))];
  }
  const line = doc.lineAt(main.head);
  return { top, caret: [line.number, tail(line.text.slice(0, main.head - line.from)), main.head - line.from] };
}

function showRich({ top: [n, part], caret }) {
  const blocks = richEl.children;
  const block = blocks[Math.min(n, blocks.length - 1)];
  if (!block) return;
  if (n > 0 || part) {
    const r = block.getBoundingClientRect();
    richEl.scrollTop += r.top - richEl.getBoundingClientRect().top + part * r.height;
  }
  const home = caret && blocks[caret[0]];
  if (!home) return;
  // The offset if the text before it is still the same, else wherever that
  // text is now, else the end.
  const text = home.textContent, [, words, offset] = caret;
  let left = offset !== undefined && text.slice(0, offset).endsWith(words) ? offset
    : words && text.includes(words) ? text.indexOf(words) + words.length : text.length;
  const range = document.createRange();
  range.selectNodeContents(home);
  range.collapse(false);
  const walker = document.createTreeWalker(home, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    if (left <= walker.currentNode.length) { range.setStart(walker.currentNode, left); break; }
    left -= walker.currentNode.length;
  }
  range.collapse(true);
  app.setRichRange(range);   // where typing and commands go on
}

function showMd({ top: [n, part], caret }) {
  const { doc } = view.state;
  const line = i => doc.line(Math.min(Math.max(1, i), doc.lines));
  let anchor = 0;
  if (caret) {
    const at = line(caret[0]), [, words, offset, last] = caret;
    if (offset !== undefined && at.text.slice(0, offset).endsWith(words)) anchor = at.from + Math.min(offset, at.length);
    else {
      // From rich text only the block is known, which may be several lines.
      const text = doc.sliceString(at.from, line(last ?? caret[0]).to), i = words ? text.indexOf(words) : -1;
      anchor = i < 0 ? at.to : at.from + i + words.length;
    }
  }
  const from = line(n).from;
  view.dispatch({
    selection: { anchor },
    effects: n > 1 || part ? view.constructor.scrollIntoView(from, { y: 'start', yMargin: 0 }) : [],
  });
  if (part > 0) {
    view.requestMeasure({
      read: () => view.lineBlockAt(from).height * part,
      write: by => { view.scrollDOM.scrollTop += by; },
    });
  }
}

// The line each block of rich text starts on, found by rendering for the
// preview, which notes them; the last entry is the end.
async function blockLines() {
  const { html } = await api('POST', '/render', { body: editor.value, profile: 'preview' });
  const root = new DOMParser().parseFromString(html, 'text/html').querySelector('.cw-root');
  const { doc } = view.state, lines = [];
  for (const block of root.children) {
    if (block.classList.contains('cw-caption')) continue;
    let n = +(block.dataset.line || block.querySelector('[data-line]')?.dataset.line || 0);
    if (!n) {   // code and drawings do not say: the text after the block above
      n = lines.length ? lines.at(-1) : 0;
      if (n) while (n < doc.lines && doc.line(n).text.trim()) n++;
      n = Math.max(1, n);
      while (n < doc.lines && !doc.line(n).text.trim()) n++;
    }
    lines.push(n);
  }
  lines.push(doc.lines + 1);
  return lines;
}

async function translate(place) {
  const lines = await blockLines(), last = lines.length - 2;
  if (place.kind === 'rich') {
    const line = n => lines[Math.min(n, last)] ?? 1, next = n => lines[Math.min(n, last) + 1] ?? 1;
    const [n, part] = place.top, at = line(n) + Math.max(0, part) * (next(n) - line(n));
    return {
      top: n || part ? [Math.floor(at), at % 1] : [1, 0],
      caret: place.caret && [line(place.caret[0]), place.caret[1], undefined, next(place.caret[0]) - 1],
    };
  }
  const block = line => Math.max(0, lines.slice(0, -1).findLastIndex(l => l <= line));
  const [n, part] = place.top, b = block(n);
  const [line, words] = place.caret;
  const plain = stripInline(words.replace(/^\s*(#{1,6}|[-*+]|\d+[.)]|>)\s+(\[[ x]\]\s+)?/, ''));
  return {
    top: n > 1 || part ? [b, (n + part - lines[b]) / Math.max(1, lines[b + 1] - lines[b])] : [0, 0],
    caret: [block(line), plain],
  };
}

let shown = null;   // { id, kind } of what is on screen
function remember() {
  if (!app.current || shown?.id !== app.current.id || shown.kind !== kind()) return;
  const { id } = app.current;
  delete places[id];   // so that it goes last
  places[id] = { kind: kind(), ...(isRichNow() ? readRich() : readMd()) };
  const ids = Object.keys(places);
  for (const old of ids.slice(0, Math.max(0, ids.length - LIMIT))) delete places[old];
  try { localStorage.setItem(KEY, JSON.stringify(places)); } catch { /* full: kept while open */ }
}
const isRichNow = () => kind() === 'rich';

async function restore() {
  const post = app.current;
  if (!post || (shown?.id === post.id && shown.kind === kind())) return;
  shown = { id: post.id, kind: kind() };
  const now = shown;
  let place = places[post.id];
  if (!place) {
    // A new document may be given to the same pane, scrolled as it was.
    if (isRichNow()) richEl.scrollTop = 0;
    return;
  }
  if (place.kind !== kind()) {
    const edits = app.edits;
    try { place = await translate(place); } catch { return; }
    if (shown !== now || app.edits !== edits) return;
  }
  (isRichNow() ? showRich : showMd)(place);
}

hooks.addEventListener('leaving', remember);
addEventListener('pagehide', remember);
document.addEventListener('visibilitychange', () => { if (document.hidden) remember(); });
hooks.addEventListener('opened', restore);
hooks.addEventListener('mode', restore);
hooks.addEventListener('left', () => { shown = null; });
hooks.addEventListener('moved', ({ ids }) => {
  for (const [from, to] of Object.entries(ids)) {
    if (places[from]) { places[to] = places[from]; delete places[from]; }
    if (shown?.id === from) shown.id = to;
  }
});

// ---- 打字机模式 ----------------------------------------------------------

let typewriter = false, byKey = false, frame = 0;
toggleSetting($('#typewriterToggle'), 'cw.typewriter', 'typewriter', false, on => { typewriter = on; });
document.addEventListener('keydown', () => { byKey = true; }, true);
// Moving the page under the pointer would make a click select text.
document.addEventListener('mousedown', () => { byKey = false; }, true);

function centre() {
  if (!typewriter || !byKey || !app.current) return;
  if (!isRichNow()) {
    if (!view.hasFocus) return;
    const head = view.state.selection.main.head, r = view.coordsAtPos(head);
    const pane = view.scrollDOM.getBoundingClientRect();
    if (r) view.scrollDOM.scrollTop += (r.top + r.bottom) / 2 - (pane.top + pane.height / 2);
    return;
  }
  const sel = getSelection();
  if (!sel.isCollapsed || !richEl.contains(sel.anchorNode) || document.activeElement !== richEl) return;
  const node = sel.anchorNode;
  const r = sel.getRangeAt(0).getClientRects()[0] ||
    (node.nodeType === Node.TEXT_NODE ? node.parentElement : node.childNodes[sel.anchorOffset]?.getBoundingClientRect ? node.childNodes[sel.anchorOffset] : node)
      .getBoundingClientRect();
  if (!r.height) return;
  const pane = richEl.getBoundingClientRect();
  richEl.scrollTop += (r.top + r.bottom) / 2 - (pane.top + pane.height / 2);
}
hooks.addEventListener('selection', () => {
  cancelAnimationFrame(frame);
  frame = requestAnimationFrame(centre);
});
