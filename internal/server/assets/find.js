// Find and replace in rich text. The markdown editor has its own. Matches
// are painted over the page with the highlight API, so the text being
// edited, which is what gets saved, is not touched.

import * as app from './app.js';
import { T } from './i18n.js';
import { changeRich } from './rich.js';
import { el, icon, isMod } from './ui.js';

const { $, hooks, richEl, toast } = app;
const bar = $('#findBar');
bar.innerHTML = `
  <input type="text" name="find" placeholder="${T('查找')}" aria-label="${T('查找')}" autocomplete="off">
  <output aria-live="polite"></output>
  <button type="button" data-go="-1" title="${T('上一个（⇧回车）')}">${T('上一个')}</button>
  <button type="submit" title="${T('下一个（回车）')}">${T('下一个')}</button>
  <label><input type="checkbox" name="exact">${T('区分大小写')}</label>
  <input type="text" name="to" placeholder="${T('替换为')}" aria-label="${T('替换为')}" autocomplete="off">
  <button type="button" data-replace="one">${T('替换')}</button>
  <button type="button" data-replace="all">${T('全部替换')}</button>
  <button type="button" class="close icon" title="${T('关闭（Esc）')}">×</button>`;
const { find, to, exact } = bar.elements, count = bar.querySelector('output');

const BLOCKS = 'p, div, li, h1, h2, h3, h4, h5, h6, blockquote, pre, td, th, dt, dd';
let matches = [], at = -1;   // [[{ node, from, to }, …], …]: a match may span styles

// The text of the article in runs that a match may lie within: a block, up
// to a line break or a block inside it.
function runs() {
  const out = [];
  let run = null, home = null;
  const walker = document.createTreeWalker(richEl, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, node =>
    node.nodeType === Node.ELEMENT_NODE && node.matches('[data-md], svg') ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT);
  while (walker.nextNode()) {
    const node = walker.currentNode;
    if (node.nodeType === Node.ELEMENT_NODE) { if (/^(BR|IMG|HR)$/.test(node.tagName)) run = null; continue; }
    const block = node.parentElement.closest(BLOCKS);
    if (!run || block !== home) { out.push(run = { text: '', nodes: [] }); home = block; }
    run.nodes.push({ node, start: run.text.length });
    run.text += node.data;
  }
  return out;
}

function search() {
  matches = [];
  const what = exact.checked ? find.value : find.value.toLowerCase();
  if (!what) return;
  for (const { text, nodes } of runs()) {
    const inText = exact.checked ? text : text.toLowerCase();
    for (let i = inText.indexOf(what); i >= 0; i = inText.indexOf(what, i + what.length)) {
      const end = i + what.length;
      matches.push(nodes.filter(n => n.start < end && n.start + n.node.length > i).map(n => ({
        node: n.node, from: Math.max(0, i - n.start), to: Math.min(n.node.length, end - n.start),
      })));
    }
  }
}

function rangeOf(match) {
  const range = document.createRange();
  range.setStart(match[0].node, match[0].from);
  range.setEnd(match.at(-1).node, match.at(-1).to);
  return range;
}

function paint(scroll = true) {
  count.textContent = !find.value ? '' : matches.length ? `${at + 1} / ${matches.length}` : T('没有找到');
  if (window.Highlight) {
    CSS.highlights.set('cw-find', new Highlight(...matches.filter((_, i) => i !== at).map(rangeOf)));
    CSS.highlights.set('cw-find-now', new Highlight(...(matches[at] ? [rangeOf(matches[at])] : [])));
  }
  if (!matches[at] || !scroll) return;
  const r = rangeOf(matches[at]).getBoundingClientRect(), pane = richEl.getBoundingClientRect();
  if (r.top < pane.top + 20 || r.bottom > bar.getBoundingClientRect().top - 20) {
    richEl.scrollTop += r.top - pane.top - pane.height / 3;
  }
}

// The first match at or after a place in the text.
function from(range) {
  if (!matches.length) return -1;
  const i = range ? matches.findIndex(m => rangeOf(m).compareBoundaryPoints(Range.START_TO_START, range) >= 0) : 0;
  return Math.max(0, i);
}

function start() {
  const sel = getSelection();
  const range = sel.rangeCount && richEl.contains(sel.anchorNode) ? sel.getRangeAt(0).cloneRange() : null;
  const text = range?.toString() || '';
  if (text.trim() && !text.includes('\n')) find.value = text;
  bar.hidden = false;
  find.focus();
  find.select();
  search();
  at = from(range);
  paint();
}

function close() {
  if (bar.hidden) return;
  const had = bar.contains(document.activeElement);
  bar.hidden = true;
  CSS.highlights?.delete('cw-find');
  CSS.highlights?.delete('cw-find-now');
  // Leaves off at what was found.
  if (had && matches[at]) {
    richEl.focus({ preventScroll: true });
    const sel = getSelection();
    sel.removeAllRanges();
    sel.addRange(rangeOf(matches[at]));
  }
  matches = [];
}

function go(by) {
  if (!matches.length) return;
  at = (at + by + matches.length) % matches.length;
  paint();
}

function replace(which) {
  if (!which.length) return;
  changeRich(() => {
    // From the end, so that places earlier in the same text still hold.
    for (const match of [...which].reverse()) {
      [...match].reverse().forEach(({ node, from, to: end }, i) => {
        node.data = node.data.slice(0, from) + (i === match.length - 1 ? to.value : '') + node.data.slice(end);
      });
    }
  });
}

bar.addEventListener('submit', e => { e.preventDefault(); go(1); });
bar.addEventListener('click', e => {
  const b = e.target.closest('button');
  if (!b) return;
  if (b.dataset.go) go(+b.dataset.go);
  else if (b.classList.contains('close')) close();
  else if (b.dataset.replace === 'one' && matches[at]) {
    // What was just put in may hold the searched text again: go on after it.
    const fold = s => exact.checked ? s : s.toLowerCase();
    const next = at + fold(to.value).split(fold(find.value)).length - 1;
    replace([matches[at]]);
    search();
    at = matches.length ? next % matches.length : -1;
    paint();
  } else if (b.dataset.replace === 'all' && matches.length) {
    const n = matches.length;
    replace(matches);
    search();
    at = matches.length ? 0 : -1;
    paint();
    toast(T`已替换 ${n} 处，在正文里按 ⌘Z 可以撤销`);
  }
});
bar.addEventListener('keydown', e => {
  if (e.isComposing) return;
  if (e.key === 'Escape') { e.stopPropagation(); close(); }
  else if (e.key === 'Enter' && e.target === to) { e.preventDefault(); bar.querySelector('[data-replace="one"]').click(); }
  else if (e.key === 'Enter' && e.shiftKey) { e.preventDefault(); go(-1); }
});
for (const box of [find, exact]) box.addEventListener('input', () => { search(); at = matches.length ? 0 : -1; paint(); });

addEventListener('keydown', e => {
  if (app.mode !== 'rich' || !app.current || !isMod(e) || document.querySelector('dialog[open]')) return;
  const key = e.key.toLowerCase();
  if (key === 'f' && !e.shiftKey) start();
  else if (key === 'g' && !bar.hidden) go(e.shiftKey ? -1 : 1);
  else return;
  e.preventDefault();
});

// The text may change while the bar is open.
let timer = 0;
hooks.addEventListener('content', () => {
  if (bar.hidden) return;
  clearTimeout(timer);
  timer = setTimeout(() => {
    if (bar.hidden) return;
    search();
    at = Math.min(Math.max(at, 0), matches.length - 1);
    paint(false);
  }, 200);
});
for (const name of ['opened', 'left', 'mode']) hooks.addEventListener(name, close);
