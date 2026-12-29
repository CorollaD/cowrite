// What typing and pasting do beyond putting in characters: markdown typed in
// rich text takes effect, Enter, Tab and Backspace know lists, quotes and
// code, and what is pasted fits where it goes.

import * as app from './app.js';
import { T } from './i18n.js';
import { caretIn, changeRich } from './rich.js';
import { el, inFence, isMod } from './ui.js';

const { $, api, editor, richEl, toast, exec, escapeHTML, richCommands, AFTER_CODE } = app;
const view = editor.view;
const isRich = () => app.mode === 'rich';

const BLOCKS = 'p, div, li, h1, h2, h3, h4, h5, h6, blockquote, pre, td, th';
const elementOf = node => node?.nodeType === Node.TEXT_NODE ? node.parentElement : node;
// The nearest matching element around a node, inside the article.
const around = (node, selector) => {
  const found = elementOf(node)?.closest?.(selector);
  return found && found !== richEl && richEl.contains(found) ? found : null;
};

function caret() {
  const sel = getSelection();
  return sel.rangeCount && richEl.contains(sel.anchorNode) ? sel.getRangeAt(0) : null;
}

// The text of a block on either side of the caret, with line breaks.
function textOf(range) {
  const box = el('div');
  box.append(range.cloneContents());
  for (const br of box.querySelectorAll('br')) br.replaceWith('\n');
  return box.textContent;
}
function sides(block, at) {
  const before = document.createRange(), after = document.createRange();
  before.setStart(block, 0);
  before.setEnd(at.startContainer, at.startOffset);
  after.setStart(at.endContainer, at.endOffset);
  after.setEnd(block, block.childNodes.length);
  return [textOf(before), textOf(after)];
}

const newParagraph = () => el('p', {}, el('br'));

// ---- 列表与待办 ---------------------------------------------------------

const boxOf = li => li.querySelector(':scope > input[type="checkbox"], :scope > p:first-child > input[type="checkbox"]');
const isList = node => /^(UL|OL)$/.test(node?.tagName || '');
const isBlank = node => !node.textContent.replace(/[\s\u200b]/g, '') && !node.querySelector('img, [data-md]');

// The items of one list that the selection touches.
function selectedItems() {
  const range = caret();
  const first = range && around(range.startContainer, 'li');
  if (!first) return [];
  let last = around(range.endContainer, 'li');
  while (last && last.parentElement !== first.parentElement) last = around(last.parentElement, 'li');
  const items = [first];
  while (last && items.at(-1) !== last && items.at(-1).nextElementSibling) items.push(items.at(-1).nextElementSibling);
  return items;
}

const newBox = () => el('input', { type: 'checkbox' });

richCommands.todo = () => {
  if (!selectedItems().length) richCommands.ul();
  const items = selectedItems(), on = items.length > 0 && items.every(boxOf);
  changeRich(() => {
    for (const li of items) {
      if (on) boxOf(li).remove();
      else if (!boxOf(li)) (li.firstElementChild?.tagName === 'P' ? li.firstElementChild : li).prepend(newBox());
    }
  });
  if (items.length && getSelection().isCollapsed && isBlank(items[0])) caretIn(items[0], true);
};

richEl.addEventListener('click', e => {
  if (e.target.type === 'checkbox') tick(e.target, e.target.checked);
});
function tick(box, on) {
  changeRich(() => { box.checked = on; box.toggleAttribute('checked', on); });
}

// Puts items under the one before them.
function indentItems(items) {
  const list = items[0].parentElement, into = items[0].previousElementSibling;
  if (into?.tagName !== 'LI') return;
  let sub = isList(into.lastElementChild) ? into.lastElementChild : null;
  keepCaret(() => changeRich(() => {
    if (!sub) into.append(sub = el(list.tagName));
    sub.append(...items);
  }));
}

// Takes items out one level. What came after them stays below them, and out
// of the outermost list an item becomes a paragraph.
function outdentItems(items, leave = false) {
  const list = items[0].parentElement, outer = list.parentElement, last = items.at(-1);
  if (outer.tagName !== 'LI' && !leave) return;
  const rest = [];
  for (let n = last.nextElementSibling; n; n = n.nextElementSibling) rest.push(n);
  const made = [];
  keepCaret(() => changeRich(() => {
    if (outer.tagName === 'LI') {
      if (rest.length) {
        let sub = isList(last.lastElementChild) ? last.lastElementChild : null;
        if (!sub) last.append(sub = el(list.tagName));
        sub.append(...rest);
      }
      outer.after(...items);
    } else {
      const out = [];
      for (const li of items) {
        boxOf(li)?.remove();
        const p = el('p');
        for (const n of [...li.childNodes]) {
          if (isList(n) || n.nodeName === 'P') out.push(n);
          else p.append(n);
        }
        if (!p.hasChildNodes()) p.append(el('br'));
        if (!isBlank(p) || !out.some(n => n.nodeName === 'P')) { out.unshift(p); made.push(p); }
      }
      if (rest.length) {
        const tail = el(list.tagName);
        tail.append(...rest);
        out.push(tail);
      }
      list.after(...out);
      for (const li of items) li.remove();
    }
    if (!list.children.length) list.remove();
  }));
  if (leave && made[0]?.tagName === 'P' && isBlank(made[0])) caretIn(made[0]);
}

// Moving an element drops the caret inside it.
function keepCaret(fn) {
  const s = getSelection(), at = [s.anchorNode, s.anchorOffset, s.focusNode, s.focusOffset];
  const size = n => n.nodeType === Node.TEXT_NODE ? n.length : n.childNodes.length;
  fn();
  if (!at[0]?.isConnected || !at[2]?.isConnected) return;
  s.setBaseAndExtent(at[0], Math.min(at[1], size(at[0])), at[2], Math.min(at[3], size(at[2])));
}

// ---- 引用 ---------------------------------------------------------------

// Quoting moves whole blocks. The browser's own commands for it pin the look
// a paragraph had, such as the quote's typeface, onto its text.
const childUnder = (parent, node) => {
  while (node && node.parentNode !== parent) node = node.parentNode;
  return node;
};

function unquote(quote, first, last) {
  const kids = [...quote.childNodes], a = kids.indexOf(first), z = kids.indexOf(last);
  keepCaret(() => changeRich(() => {
    // Text straight in the quote needs a paragraph to be in.
    const bare = kids.some(n => (n.nodeType === Node.TEXT_NODE && n.data.trim()) || /^(BR|SPAN|A|B|I|EM|STRONG|CODE)$/.test(n.nodeName));
    if (bare) {
      const p = el('p');
      p.append(...kids);
      quote.replaceWith(p);
      return;
    }
    const rest = el('blockquote');
    rest.append(...kids.slice(z + 1));
    quote.after(...kids.slice(a, z + 1), ...(rest.textContent.trim() ? [rest] : []));
    if (!quote.children.length) quote.remove();
  }));
}

richCommands.quote = () => {
  const at = caret();
  if (!at || around(at.startContainer, 'li')) { exec('formatBlock', '<blockquote>'); return; }
  const quote = around(at.startContainer, 'blockquote');
  if (quote) {
    const first = childUnder(quote, at.startContainer) || quote.firstChild;
    unquote(quote, first, quote.contains(at.endContainer) ? childUnder(quote, at.endContainer) || first : quote.lastChild);
    return;
  }
  // The first line of an empty article is not in any element yet.
  if (!childUnder(richEl, at.startContainer)?.tagName) exec('formatBlock', '<p>');
  const now = caret(), first = childUnder(richEl, now.startContainer), last = childUnder(richEl, now.endContainer) || first;
  const box = el('blockquote'), blocks = [first];
  while (blocks.at(-1) !== last && blocks.at(-1).nextElementSibling) blocks.push(blocks.at(-1).nextElementSibling);
  keepCaret(() => changeRich(() => { first.before(box); box.append(...blocks); }));
};

// ---- 输入 Markdown 直接生效 ------------------------------------------------

// What a paragraph starting like this turns into, once a space is typed. The
// full-width forms are what a Chinese keyboard gives for the same keys.
const STARTS = [
  [/^(#{1,6})\s$/, m => richCommands.block('h' + m[1].length)],
  [/^[-*+]\s$/, () => richCommands.ul()],
  [/^1[.)]\s$/, () => richCommands.ol()],
  [/^[>》]\s$/, () => richCommands.quote()],
];
const TODO_START = /^(\[[\sx]?\]|【[\sx]?】)\s$/i;

// Marks around a few words, once the closing one is typed.
const inside = c => `([^${c}\\s](?:[^${c}]*[^${c}\\s])?)`;
const MARKS = [
  ['*', new RegExp(`(?:^|[^*])(\\*\\*${inside('*')}\\*\\*)$`), 'strong', 'bold'],
  ['*', new RegExp(`(?:^|[^*\\w])(\\*${inside('*')}\\*)$`), 'em', 'italic'],
  ['~', new RegExp(`(?:^|[^~])(~~${inside('~')}~~)$`), 's', 'strikeThrough'],
  ['`', /(?:^|[^`])(`([^`]+)`)$/, 'code'],
];
const LINK = /(?:^|[^!])(\[([^[\]]+)\]\(((?:https?:\/\/|mailto:|\.{0,2}\/|#)[^\s()]+)\))$/;

function select(node, from, to) {
  getSelection().setBaseAndExtent(node, from, node, to);
}

function startRule(at) {
  const block = around(at.startContainer, BLOCKS);
  if (block && /^(PRE|TD|TH)$/.test(block.tagName)) return;
  // The first line of an empty article is not in any element yet.
  const from = block || at.startContainer;
  if (!block && from.parentNode !== richEl) return;
  const before = document.createRange();
  before.setStart(from, 0);
  before.setEnd(at.startContainer, at.startOffset);
  const text = before.toString().replace(/\u00a0/g, ' ');
  const inItem = around(at.startContainer, 'li');
  const todo = text.match(TODO_START), rule = !inItem && STARTS.find(([re]) => re.test(text));
  if (!todo && !rule) return;
  if (inItem && boxOf(inItem)) return;
  const sel = getSelection();
  sel.removeAllRanges();
  sel.addRange(before);
  exec('delete');
  if (rule) { rule[1](text.match(rule[0])); return; }
  richCommands.todo();
  const li = /x/i.test(todo[1]) && selectedItems()[0];
  if (li) tick(boxOf(li), true);
}

function markRule(at, typed) {
  const node = at.startContainer;
  if (node.nodeType !== Node.TEXT_NODE || around(node, 'code, pre, a')) return;
  const text = node.data.slice(0, at.startOffset);
  const link = typed === ')' && text.match(LINK);
  if (link) {
    select(node, at.startOffset - link[1].length, at.startOffset);
    exec('insertHTML', `<a href="${escapeHTML(link[3])}">${escapeHTML(link[2])}</a>`);
    return;
  }
  for (const [key, re, tag, state] of MARKS) {
    const m = key === typed && text.match(re);
    if (!m) continue;
    select(node, at.startOffset - m[1].length, at.startOffset);
    exec('insertHTML', `<${tag}>${escapeHTML(m[2])}</${tag}>${tag === 'code' ? AFTER_CODE : ''}`);
    // What is typed next is not part of it.
    if (state && !around(getSelection().anchorNode, 'h1, h2, h3, h4, h5, h6') &&
        document.queryCommandState(state)) exec(state);
    return;
  }
}

function ruleLine(at) {
  const block = around(at.startContainer, 'p, div');
  if (!block || block.parentElement !== richEl || block.textContent !== '---') return;
  const next = newParagraph();
  changeRich(() => block.replaceWith(el('hr'), next));
  caretIn(next);
}

let applying = false;
richEl.addEventListener('input', e => {
  if (applying || e.isComposing || e.inputType !== 'insertText' || !e.data) return;
  const at = caret();
  if (!at?.collapsed) return;
  applying = true;
  try {
    if (/^[ \u00a0]$/.test(e.data)) startRule(at);
    else if (e.data === '-') ruleLine(at);
    else if (/^[*~`)]$/.test(e.data)) markRule(at, e.data);
  } finally { applying = false; }
});

// ---- 回车、Tab、退格 ------------------------------------------------------

// Goes on in a new paragraph after a block.
function continueAfter(block) {
  const p = newParagraph();
  changeRich(() => block.after(p));
  caretIn(p);
}

function liftFrom(quote, block) {
  const part = block === quote ? quote.firstChild : childUnder(quote, block);
  unquote(quote, part, part);
  const now = caret();
  if (isBlank(block) && block.isConnected && !block.contains(now?.startContainer)) caretIn(block);
}

function onEnter(at) {
  const pre = around(at.startContainer, 'pre');
  if (pre) {
    const [before, after] = sides(pre, at);
    // The third Enter in a row at the end leaves the block.
    if (after.trim() || after.length > 1 || !/\n\n$/.test(before)) return false;
    exec('delete');
    exec('delete');
    continueAfter(pre);
    return true;
  }
  const li = around(at.startContainer, 'li');
  if (li && boxOf(li)) {
    if (isBlank(li)) { outdentItems([li], true); return true; }
    exec('insertParagraph');
    const next = around(getSelection().anchorNode, 'li');
    if (next && next !== li && !boxOf(next)) exec('insertHTML', '<input type="checkbox">');
    return true;
  }
  if (li) return false;
  const block = around(at.startContainer, BLOCKS);
  const fence = block && /^(P|DIV)$/.test(block.tagName) && block.textContent.match(/^(?:```|···)([\w+#-]*)$/);
  if (fence) {
    const code = el('code', fence[1] ? { className: 'language-' + fence[1] } : {}, el('br'));
    const box = el('pre', {}, code);
    changeRich(() => block.replaceWith(box));
    caretIn(code);
    return true;
  }
  const quote = block && around(block, 'blockquote');
  if (quote && isBlank(block)) { liftFrom(quote, block); return true; }
  return false;
}

function onBackspace(at) {
  const block = around(at.startContainer, BLOCKS);
  if (!block || sides(block, at)[0].replace(/\u200b/g, '')) return false;
  const li = around(block, 'li');
  if (li && boxOf(li) && (block === li || block === li.firstElementChild)) {
    const box = boxOf(li);
    keepCaret(() => changeRich(() => box.remove()));
    if (isBlank(li)) caretIn(li, true);
    return true;
  }
  if (li) return false;
  if (/^H[1-6]$/.test(block.tagName)) { exec('formatBlock', '<p>'); return true; }
  if (block.tagName === 'PRE' && isBlank(block)) {
    const p = newParagraph();
    changeRich(() => block.replaceWith(p));
    caretIn(p);
    return true;
  }
  const quote = around(block, 'blockquote');
  if (quote && (block === quote || block === quote.firstElementChild)) { liftFrom(quote, block); return true; }
  return false;
}

// A code block or quote that ends the article has nothing below to go to.
function onDown(at) {
  const box = around(at.startContainer, 'pre, blockquote');
  if (!box || box.nextElementSibling || !at.collapsed) return false;
  if (sides(box, at)[1].replace(/\n$/, '').includes('\n')) return false;
  const rect = at.getClientRects()[0];
  const lines = document.createRange();
  lines.selectNodeContents(box);
  // Still wrapped lines to go through.
  if (rect && lines.getBoundingClientRect().bottom - rect.bottom > rect.height) return false;
  continueAfter(box);
  return true;
}

function leaveCode(at) {
  const code = at.collapsed && around(at.startContainer, 'code');
  if (!code || around(code, 'pre') || code.nextSibling || sides(code, at)[1]) return false;
  code.after(AFTER_CODE);
  getSelection().collapse(code.nextSibling, 1);
  return true;
}

function richTab(at, back) {
  const items = selectedItems();
  if (items.length) { (back ? outdentItems : indentItems)(items); return; }
  if (!back && around(at.startContainer, 'pre')) exec('insertText', '  ');
}

// ---- Markdown 源码里的 Tab ------------------------------------------------

const ITEM = /^(\s*)([-*+]|(\d+)([.)]))(\s+)/;

// Moves the items of the selected lines, with all that is under them, one
// level in or out, and numbers the lists again: one that does not start at 1
// would not be a list under another item.
function mdIndent(back) {
  const { state } = view, { doc, selection: { main } } = state;
  const first = doc.lineAt(main.from).number, lastSelected = doc.lineAt(main.to).number;
  const parse = n => {
    const text = doc.line(n).text, m = text.match(ITEM);
    return m ? { indent: m[1].length, body: m[0].length, mark: m[2], number: m[3] && +m[3], dot: m[4], gap: m[5], text }
      : { indent: text.match(/^\s*/)[0].length, text, blank: !text.trim() };
  };
  const item = parse(first);
  if (!item.mark) return false;

  let top = first, end = lastSelected;
  const inList = n => { const l = parse(n); return l.mark || l.blank || l.indent > 0; };
  while (top > 1 && inList(top - 1)) top--;
  while (end < doc.lines && inList(end + 1)) end++;
  const lines = [];
  for (let n = top; n <= end; n++) lines.push(parse(n));
  const at = first - top;

  let above = null;
  for (let i = at - 1; i >= 0 && !above; i--) {
    const l = lines[i];
    if (l.mark && (back ? l.indent < item.indent : l.indent <= item.indent)) above = l;
  }
  if (!above || (!back && above.indent < item.indent)) return true;   // no level to go to
  const by = back ? above.indent - item.indent : above.body - item.indent;

  let stop = lastSelected - top;
  while (stop + 1 < lines.length && !lines[stop + 1].blank && lines[stop + 1].indent > item.indent) stop++;
  for (let i = at; i <= stop; i++) {
    const l = lines[i];
    if (l.blank) continue;
    l.moved = true;
    l.shift = Math.max(-l.indent, by);
  }
  const levels = [], changes = [];
  lines.forEach((l, i) => {
    const line = doc.line(top + i), indent = l.indent + (l.shift || 0);
    if (l.shift > 0) changes.push({ from: line.from, insert: ' '.repeat(l.shift) });
    if (l.shift < 0) changes.push({ from: line.from, to: line.from - l.shift });
    if (!l.mark) return;
    while (levels.length && levels.at(-1).indent > indent) levels.pop();
    let level = levels.at(-1);
    if (level?.indent !== indent) levels.push(level = { indent, next: l.moved ? 1 : l.number ?? 1 });
    if (l.number === undefined) return;
    if (l.number !== level.next) {
      const from = line.from + l.indent;
      changes.push({ from, to: from + String(l.number).length, insert: String(level.next) });
    }
    level.next++;
  });
  view.dispatch({ changes, userEvent: back ? 'delete.dedent' : 'input.indent' });
  return true;
}

function mdTab(back) {
  if (mdIndent(back)) return;
  const { state } = view, { doc, selection: { main } } = state;
  const a = doc.lineAt(main.from).number, z = doc.lineAt(main.to).number;
  if (!inFence(doc, a)) return;
  if (main.empty && !back) { view.dispatch(state.replaceSelection('  '), { userEvent: 'input' }); return; }
  const changes = [];
  for (let n = a; n <= z; n++) {
    const line = doc.line(n), lead = line.text.match(/^ {0,2}/)[0].length;
    if (!back) changes.push({ from: line.from, insert: '  ' });
    else if (lead) changes.push({ from: line.from, to: line.from + lead });
  }
  view.dispatch({ changes, userEvent: 'input.indent' });
}

// Tab stays in the text, where leaving would send the next words nowhere.
// After Escape it moves on to the next control, for those without a mouse.
let escaped = false;
document.addEventListener('keydown', e => {
  if (e.key === 'Escape') escaped = true;
  else if (!/^(Tab|Shift)$/.test(e.key)) escaped = false;
}, true);
document.addEventListener('mousedown', () => { escaped = false; }, true);

// Registered after the tables' own, which stop the keys they take.
view.dom.addEventListener('keydown', e => {
  if (e.key !== 'Tab' || e.isComposing || e.altKey || e.metaKey || e.ctrlKey || escaped) return;
  if (!view.contentDOM.contains(e.target)) return;   // the search panel
  e.preventDefault();
  e.stopPropagation();
  mdTab(e.shiftKey);
}, true);

richEl.addEventListener('keydown', e => {
  if (e.isComposing || e.keyCode === 229 || e.altKey) return;
  const at = caret(), plain = !e.metaKey && !e.ctrlKey && !e.shiftKey;
  if (!at || app.inRichCell()) return;
  let took = false;
  if (e.key === 'Tab') {
    if (escaped || e.metaKey || e.ctrlKey) return;
    richTab(at, e.shiftKey);
    took = true;
  } else if (e.key === 'Enter' && isMod(e)) {
    const pre = around(at.startContainer, 'pre'), li = around(at.startContainer, 'li');
    if (pre) continueAfter(pre);
    else if (li && boxOf(li)) tick(boxOf(li), !boxOf(li).checked);
    took = Boolean(pre || (li && boxOf(li)));
  } else if (!plain) return;
  else if (e.key === 'Enter') took = at.collapsed && onEnter(at);
  else if (e.key === 'Backspace') took = at.collapsed && onBackspace(at);
  else if (e.key === 'ArrowDown') took = onDown(at);
  else if (e.key === 'ArrowRight') took = leaveCode(at);
  if (!took) return;
  e.preventDefault();
  e.stopPropagation();
}, true);

// ---- 三击选段 -------------------------------------------------------------

// A third click selects up to the start of the next block, and what is then
// done to the selection would be done to that block too.
richEl.addEventListener('click', e => {
  if (e.detail < 3) return;
  const sel = getSelection(), range = caret();
  if (!range || range.collapsed) return;
  const { startContainer, endContainer, endOffset } = range;
  let next = around(endContainer, BLOCKS);
  if (!next || next.contains(startContainer)) {
    // Before a table or a rule the end is between blocks, not in the next.
    next = endContainer.nodeType === Node.ELEMENT_NODE && endContainer.childNodes[endOffset];
    if (!next) return;
  } else {
    const before = document.createRange();
    before.setStart(next, 0);
    before.setEnd(endContainer, endOffset);
    if (before.toString().trim() || before.cloneContents().querySelector('img')) return;
  }
  // Back to the last thing before it that shows.
  const leaves = document.createTreeWalker(richEl, NodeFilter.SHOW_ALL);
  leaves.currentNode = next;
  let last = leaves.previousNode();
  while (last && !(last.data?.trim() || /^(IMG|BR|INPUT)$/.test(last.nodeName))) last = leaves.previousNode();
  if (!last || !range.intersectsNode(last)) return;
  const end = document.createRange();
  if (last.nodeType === Node.TEXT_NODE) end.setStart(last, last.length);
  else end.setStartAfter(last);
  sel.setBaseAndExtent(startContainer, range.startOffset, end.startContainer, end.startOffset);
});

// ---- 粘贴 ----------------------------------------------------------------

const ADDRESS = /^https?:\/\/[^\s<>]+$/;

richEl.addEventListener('paste', e => {
  const at = caret(), text = e.clipboardData?.getData('text/plain').replace(/\r\n?/g, '\n') || '';
  if (!at || !text.trim()) return;
  if (around(at.commonAncestorContainer, 'pre')) {
    exec('insertHTML', escapeHTML(text).replace(/\n/g, '<br>'));
  } else if (ADDRESS.test(text.trim()) && !at.collapsed && !ADDRESS.test(at.toString().trim()) &&
             around(at.startContainer, BLOCKS) === around(at.endContainer, BLOCKS) &&
             !around(at.commonAncestorContainer, 'code')) {
    exec('createLink', text.trim());
  } else return;
  e.preventDefault();
  e.stopImmediatePropagation();
}, true);

// The structure of a copied piece of web page, without its looks. Null when
// there is none, and the plain text is as good.
function cleanCopy(html) {
  const { body } = new DOMParser().parseFromString(html, 'text/html');
  for (const n of body.querySelectorAll('style, script, svg, button, noscript, template, input, iframe')) n.remove();
  for (const n of body.querySelectorAll('span, b, strong, i, em')) {
    const { fontWeight, fontStyle } = n.style, weight = fontWeight === 'bold' ? 700 : fontWeight === 'normal' ? 400 : +fontWeight;
    // Google Docs puts everything in a <b> that is not bold, and says so.
    if (/^(B|STRONG)$/.test(n.tagName) && weight && weight < 600) { n.replaceWith(...n.childNodes); continue; }
    if (n.tagName !== 'SPAN' || !n.textContent.trim()) continue;
    for (const [on, tag] of [[weight >= 600, 'strong'], [fontStyle === 'italic', 'em']]) {
      if (!on || n.closest(tag === 'strong' ? 'b, strong, h1, h2, h3, h4, h5, h6' : 'i, em')) continue;
      const wrap = el(tag);
      wrap.append(...n.childNodes);
      n.append(wrap);
    }
  }
  for (const a of body.querySelectorAll('a')) {
    if (!/^(https?:|mailto:)/i.test(a.getAttribute('href') || '') || (!a.textContent.trim() && !a.querySelector('img'))) {
      a.replaceWith(...a.childNodes);
    }
  }
  for (const img of body.querySelectorAll('img')) {
    if (!/^https?:/i.test(img.getAttribute('src') || '')) img.remove();
  }
  const KEEP = /^(href|src|alt|title|colspan|rowspan|align)$/;
  for (const n of body.querySelectorAll('*')) {
    for (const { name, value } of [...n.attributes]) {
      if (!KEEP.test(name) && !(name === 'class' && n.tagName === 'CODE' && /^language-[\w-]+$/.test(value))) n.removeAttribute(name);
    }
  }
  return body.querySelector('h1, h2, h3, h4, h5, h6, ul, ol, table, a, strong, b, em, i, blockquote, pre, code, img')
    ? body.innerHTML : null;
}

async function pasteConverted(html, text) {
  const post = app.current, { main } = view.state.selection, at = { from: main.from, to: main.to };
  // Follows its place while the text around is edited.
  app.pendingPastes.add(at);
  let md = text;
  try { md = (await api('POST', '/to-markdown', { html })).markdown.trim() || text; }
  catch { /* the plain text will do */ }
  finally { app.pendingPastes.delete(at); }
  if (app.current !== post || isRich()) { toast(T('文章或模式已切换，内容没有粘贴，请重新粘贴')); return; }
  const { doc } = view.state;
  // Blocks need a line of their own.
  if (/\n\n|^(#{1,6} |[-*+] |\d+\. |> |```|\|)/.test(md)) {
    if (doc.sliceString(doc.lineAt(at.from).from, at.from).trim()) md = '\n\n' + md;
    if (doc.sliceString(at.to, doc.lineAt(at.to).to).trim()) md += '\n\n';
  }
  view.dispatch({
    changes: { from: at.from, to: at.to, insert: md }, selection: { anchor: at.from + md.length },
    scrollIntoView: true, userEvent: 'input.paste',
  });
}

view.dom.addEventListener('paste', e => {
  const data = e.clipboardData, text = data?.getData('text/plain') || '';
  if (!text.trim() || !app.current || !view.contentDOM.contains(e.target)) return;
  const { state } = view, { main } = state.selection, picked = state.sliceDoc(main.from, main.to);
  const line = state.doc.lineAt(main.from);
  if (inFence(state.doc, line.number)) return;
  if (ADDRESS.test(text.trim()) && picked.trim()) {
    // Not over an address, such as the one in a link being changed.
    if (picked.includes('\n') || /[[\]]/.test(picked) || /^\w+:\/\//.test(picked) ||
        state.sliceDoc(main.from - Math.min(2, main.from), main.from) === '](') return;
    const insert = `[${picked}](${text.trim()})`;
    view.dispatch({
      changes: { from: main.from, to: main.to, insert },
      selection: { anchor: main.from + insert.length }, userEvent: 'input.paste',
    });
  } else {
    // Code editors describe the colours of the code, which are not wanted.
    if (data.types.includes('vscode-editor-data') || /^\s*\|/.test(line.text)) return;
    const html = cleanCopy(data.getData('text/html'));
    if (!html) return;
    pasteConverted(html, text);
  }
  e.preventDefault();
  e.stopImmediatePropagation();
}, true);
