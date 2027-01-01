// Editing tables, in rich text and in markdown. Both read the table at the
// cursor into rows of cells, change those with the same operations, and
// write it back; a cell is an element in one and a string in the other.

import * as app from './app.js';
import { T } from './i18n.js';
import { caretIn, changeRich } from './rich.js';
import { el, icon, inFence, isMod, pointRect, showMenu } from './ui.js';

const { $, hooks, editor, richEl, toast, formatCommand } = app;
const view = editor.view;
const isRich = () => app.mode === 'rich';

// ---- 行列操作 -----------------------------------------------------------

// t is { rows, aligns, blank(), copy(cell), text(string) }, with the header
// as row 0, since markdown always has one. s is the selected block of cells,
// { r0, r1, c0, c1 }. Each returns the [row, column] to go on writing in;
// a table left without rows or columns is removed.
const eachLine = (t, fn) => { fn(t.aligns, () => ''); for (const row of t.rows) fn(row, t.blank); };
const blankRow = t => t.aligns.map(t.blank);

const OPS = {
  rowAbove: (t, s) => { t.rows.splice(s.r0, 0, blankRow(t)); return [s.r0, s.c0]; },
  rowBelow: (t, s) => { t.rows.splice(s.r1 + 1, 0, blankRow(t)); return [s.r1 + 1, s.c0]; },
  colLeft: (t, s) => { eachLine(t, (l, blank) => l.splice(s.c0, 0, blank())); return [s.r0, s.c0]; },
  colRight: (t, s) => { eachLine(t, (l, blank) => l.splice(s.c1 + 1, 0, blank())); return [s.r0, s.c1 + 1]; },
  rowUp: (t, s) => {
    if (!s.r0) return [s.r0, s.c0];
    t.rows.splice(s.r1, 0, ...t.rows.splice(s.r0 - 1, 1));
    return [s.r0 - 1, s.c0];
  },
  rowDown: (t, s) => {
    if (s.r1 === t.rows.length - 1) return [s.r0, s.c0];
    t.rows.splice(s.r0, 0, ...t.rows.splice(s.r1 + 1, 1));
    return [s.r0 + 1, s.c0];
  },
  colBack: (t, s) => {
    if (!s.c0) return [s.r0, s.c0];
    eachLine(t, l => l.splice(s.c1, 0, ...l.splice(s.c0 - 1, 1)));
    return [s.r0, s.c0 - 1];
  },
  colForward: (t, s) => {
    if (s.c1 === t.aligns.length - 1) return [s.r0, s.c0];
    eachLine(t, l => l.splice(s.c0, 0, ...l.splice(s.c1 + 1, 1)));
    return [s.r0, s.c0 + 1];
  },
  rowCopy: (t, s) => {
    t.rows.splice(s.r1 + 1, 0, ...t.rows.slice(s.r0, s.r1 + 1).map(row => row.map(t.copy)));
    return [s.r1 + 1, s.c0];
  },
  rowDelete: (t, s) => {
    t.rows.splice(s.r0, s.r1 - s.r0 + 1);
    return [Math.min(s.r0, t.rows.length - 1), s.c0];
  },
  colDelete: (t, s) => {
    eachLine(t, l => l.splice(s.c0, s.c1 - s.c0 + 1));
    return [s.r0, Math.min(s.c0, t.aligns.length - 1)];
  },
  remove: t => { t.rows = []; },
  // Choosing the alignment a column already has takes it off again.
  align: (t, s, to) => {
    const on = t.aligns.slice(s.c0, s.c1 + 1).every(a => a === to);
    t.aligns.fill(on ? '' : to, s.c0, s.c1 + 1);
    return [s.r0, s.c0];
  },
  clear: (t, s) => {
    for (let r = s.r0; r <= s.r1; r++) t.rows[r].splice(s.c0, s.c1 - s.c0 + 1, ...Array.from({ length: s.c1 - s.c0 + 1 }, t.blank));
    return [s.r0, s.c0];
  },
  // Cells copied from a spreadsheet or another table, from the cursor on.
  // The table grows when they do not fit.
  paste: (t, s, grid) => {
    const width = Math.max(...grid.map(row => row.length));
    while (t.aligns.length < s.c0 + width) eachLine(t, (l, blank) => l.push(blank()));
    while (t.rows.length < s.r0 + grid.length) t.rows.push(blankRow(t));
    grid.forEach((row, r) => row.forEach((text, c) => { t.rows[s.r0 + r][s.c0 + c] = t.text(text); }));
    return [s.r0 + grid.length - 1, s.c0 + width - 1];
  },
  // Only fills up rows that are short of cells.
  goTo: (t, s, r, c) => [r, c],
};

// ---- 富文本 -------------------------------------------------------------

const cellOf = node => {
  const cell = (node?.nodeType === Node.TEXT_NODE ? node.parentElement : node)?.closest?.('td, th');
  // One in a box of HTML is kept as written, so changes would not last.
  return cell && richEl.contains(cell) && !cell.closest('.cw-html') ? cell : null;
};

// Rows of equal length. A merged cell keeps its content in the first of its
// places: markdown has no merged cells, and saving would do the same.
function readRich(table) {
  const rows = [...table.rows].map(() => []);
  const blank = () => el('td', {}, el('br'));
  [...table.rows].forEach((tr, r) => {
    let c = 0;
    for (const cell of [...tr.cells]) {
      while (rows[r][c]) c++;
      const { colSpan, rowSpan } = cell;
      for (let y = r; y < Math.min(rows.length, r + rowSpan); y++) {
        for (let x = c; x < c + colSpan; x++) rows[y][x] = y === r && x === c ? cell : blank();
      }
      cell.removeAttribute('colspan');
      cell.removeAttribute('rowspan');
    }
  });
  const width = Math.max(...rows.map(row => row.length));
  for (const row of rows) for (let c = 0; c < width; c++) row[c] ??= blank();
  return {
    rows, blank,
    aligns: rows[0].map(cell => cell.style.textAlign || cell.getAttribute('align') || ''),
    copy: cell => cell.cloneNode(true),
    text: string => {
      const cell = el('td');
      string.split('\n').forEach((line, i) => cell.append(...(i ? [el('br')] : []), line));
      if (!string) cell.replaceChildren(el('br'));
      return cell;
    },
  };
}

function writeRich(table, { rows, aligns }) {
  const old = [...table.rows];
  const made = rows.map((cells, r) => {
    const tr = old[r] || el('tr'), tag = r ? 'TD' : 'TH';
    tr.replaceChildren(...cells.map((cell, c) => {
      let node = cell;
      if (cell.tagName !== tag) {
        node = el(tag);
        for (const { name, value } of cell.attributes) node.setAttribute(name, value);
        node.append(...cell.childNodes);
      }
      node.removeAttribute('align');
      node.style.textAlign = aligns[c];
      if (!node.getAttribute('style')) node.removeAttribute('style');
      return node;
    }));
    return tr;
  });
  const head = table.tHead || el('thead'), body = table.tBodies[0] || el('tbody');
  head.replaceChildren(made[0]);
  body.replaceChildren(...made.slice(1));
  table.replaceChildren(...(table.caption ? [table.caption] : []), head, body);
}

function richAt() {
  const sel = getSelection();
  if (!sel.rangeCount) return null;
  const range = sel.getRangeAt(0);
  // Selecting whole cells may put the ends on the row instead of inside.
  const end = (node, offset) => cellOf(node.childNodes?.[offset]) || cellOf(node);
  const first = end(range.startContainer, range.startOffset);
  const table = first?.closest('table');
  if (!table) return null;
  let last = end(range.endContainer, range.endOffset);
  if (last?.closest('table') !== table) last = first;
  const cells = [...table.rows].flatMap(tr => [...tr.cells]);
  // A triple click selects up to the start of the next cell.
  if (cells.indexOf(last) === cells.indexOf(first) + 1 && last.textContent) {
    const inLast = document.createRange();
    inLast.setStart(last, 0);
    inLast.setEnd(range.endContainer, range.endOffset);
    if (!inLast.toString()) last = first;
  }
  return richPlace(table, first, last);
}

function richPlace(table, first, last = first) {
  const r = [first, last].map(cell => cell.parentElement.rowIndex);
  const c = [first, last].map(cell => cell.cellIndex);
  return {
    table, cell: first, rows: table.rows.length, cols: table.rows[0].cells.length,
    align: first.style.textAlign || first.getAttribute('align') || '',
    r0: Math.min(...r), r1: Math.max(...r), c0: Math.min(...c), c1: Math.max(...c),
  };
}

function applyRich(at, op, args) {
  const { table } = at;
  let next = null, gap = null;
  changeRich(() => {
    const t = readRich(table);
    next = op(t, at, ...args);
    if (t.rows.length && t.aligns.length) { writeRich(table, t); return; }
    gap = el('p', {}, el('br'));
    table.replaceWith(gap);
  });
  if (gap) { caretIn(gap); return; }
  const cell = table.rows[next[0]].cells[next[1]];
  caretIn(cell, true);
  cell.scrollIntoView({ block: 'nearest', inline: 'nearest' });
}

// ---- Markdown -----------------------------------------------------------

const DELIMITER = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;

// The cells of a line, with where each starts (after its bar) and where its
// text begins and ends.
function splitRow(line) {
  const out = [];
  let start = line.match(/^\s*\|?/)[0].length;
  const push = end => {
    const raw = line.slice(start, end), text = raw.trim();
    const from = start + (text ? raw.indexOf(text) : Math.min(1, raw.length));
    out.push({ start, text, from, to: from + text.length });
    start = end + 1;
  };
  for (let i = start; i < line.length; i++) {
    if (line[i] === '\\') i++;
    else if (line[i] === '|') push(i);
  }
  if (line.slice(start).trim()) push(line.length);
  return out;
}

function mdAt() {
  const { doc, selection: { main } } = view.state;
  const line = doc.lineAt(main.from), lastLine = doc.lineAt(main.to);
  const inTable = n => n >= 1 && n <= doc.lines && doc.line(n).text.includes('|');
  if (!inTable(line.number)) return null;
  let top = line.number, end = line.number;
  while (inTable(top - 1)) top--;
  while (inTable(end + 1)) end++;
  let mark = top + 1;
  while (mark <= end && !(DELIMITER.test(doc.line(mark).text) &&
    splitRow(doc.line(mark).text).length === splitRow(doc.line(mark - 1).text).length)) mark++;
  const first = mark - 1;
  if (mark > end || line.number < first || lastLine.number > end || inFence(doc, line.number)) return null;

  const marks = splitRow(doc.line(mark).text);
  const rowOf = n => n <= mark ? 0 : n - first - 1;
  const colOf = (l, pos) => Math.min(marks.length - 1,
    Math.max(0, splitRow(l.text).findLastIndex(cell => l.from + cell.start <= pos)));
  const r = [rowOf(line.number), rowOf(lastLine.number)];
  const c = [colOf(line, main.from), colOf(lastLine, main.to)];
  const aligns = marks.map(({ text }) =>
    text.endsWith(':') ? (text.startsWith(':') ? 'center' : 'right') : text.startsWith(':') ? 'left' : '');
  return {
    first, mark, end, aligns, rows: end - first, cols: marks.length, align: aligns[Math.min(...c)],
    r0: r[0], r1: r[1], c0: Math.min(...c), c1: Math.max(...c),
  };
}

const MARKS = { '': '---', left: ':--', center: ':-:', right: '--:' };
const mdCell = string => string.replace(/\\?\|/g, '\\|').replace(/\n/g, '<br>');
const mdLine = cells => `| ${cells.join(' | ')} |`;

// Where a cell's text ends, in a line that starts at `from`.
const mdCaret = (from, line, c) => from + splitRow(line)[c].to;

function applyMd(at, op, args) {
  const { doc } = view.state, from = doc.line(at.first).from, to = doc.line(at.end).to;
  const rows = [];
  for (let n = at.first; n <= at.end; n++) {
    if (n === at.mark) continue;
    const cells = splitRow(doc.line(n).text).map(cell => cell.text);
    rows.push(Array.from({ length: at.cols }, (_, c) => cells[c] ?? ''));
  }
  const t = { rows, aligns: [...at.aligns], blank: () => '', copy: cell => cell, text: mdCell };
  const next = op(t, at, ...args);
  if (!t.rows.length || !t.aligns.length) {
    view.dispatch({ changes: { from, to }, selection: { anchor: from }, userEvent: 'delete' });
    view.focus();
    return;
  }
  const indent = doc.line(at.first).text.match(/^\s*/)[0];
  const lines = [mdLine(t.rows[0]), mdLine(t.aligns.map(a => MARKS[a])), ...t.rows.slice(1).map(mdLine)]
    .map(line => indent + line);
  const n = next[0] ? next[0] + 1 : 0;
  const lineFrom = from + lines.slice(0, n).reduce((sum, line) => sum + line.length + 1, 0);
  view.dispatch({
    changes: { from, to, insert: lines.join('\n') },
    selection: { anchor: mdCaret(lineFrom, lines[n], next[1]) },
    scrollIntoView: true, userEvent: 'input',
  });
  view.focus();
}

// ---- 两种模式共用 --------------------------------------------------------

const here = () => !app.current ? null : isRich() ? richAt() : mdAt();

function apply(at, name, ...args) {
  if (!at) return;
  (isRich() ? applyRich : applyMd)(at, OPS[name], args);
  schedule();
}

function goTo(at, r, c) {
  if (isRich()) {
    const cell = at.table.rows[r].cells[c];
    if (!cell) { apply(at, 'goTo', r, c); return; }
    caretIn(cell, true);
    cell.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    return;
  }
  const line = view.state.doc.line(at.first + (r ? r + 1 : 0));
  if (!splitRow(line.text)[c]) { apply(at, 'goTo', r, c); return; }
  view.dispatch({ selection: { anchor: mdCaret(line.from, line.text, c) }, scrollIntoView: true });
}

// To the next cell, or the one before. Past the last there is a new row.
function step(at, by) {
  const i = (by > 0 ? at.r1 * at.cols + at.c1 : at.r0 * at.cols + at.c0) + by;
  if (i < 0) return;
  if (i >= at.rows * at.cols) apply({ ...at, r1: at.rows - 1, c0: 0 }, 'rowBelow');
  else goTo(at, Math.floor(i / at.cols), i % at.cols);
}

// ---- 键盘与粘贴 ----------------------------------------------------------

const several = at => at.r0 !== at.r1 || at.c0 !== at.c1;

// With no paragraph beside it there would be no way out of a table that
// starts or ends the page.
function leaveRich(at, down) {
  if (at.r0 !== (down ? at.rows - 1 : 0)) return false;
  let outer = at.table;
  while (outer.parentElement !== richEl) outer = outer.parentElement;
  if (down ? outer.nextElementSibling : outer.previousElementSibling) return false;
  const rest = getSelection().getRangeAt(0).cloneRange();
  if (down) rest.setEnd(at.cell, at.cell.childNodes.length);
  else rest.setStart(at.cell, 0);
  // Still lines of this cell to go through first.
  if ([...rest.cloneContents().querySelectorAll('br')].some(br => br.nextSibling)) return false;
  const p = el('p', {}, el('br'));
  changeRich(() => { if (down) outer.after(p); else outer.before(p); });
  caretIn(p);
  return true;
}

function onKey(e) {
  if (e.isComposing || e.keyCode === 229 || e.altKey) return;
  if (!['Tab', 'Enter', 'Backspace', 'Delete', 'ArrowUp', 'ArrowDown'].includes(e.key)) return;
  const at = here(), plain = !e.metaKey && !e.ctrlKey;
  if (!at) return;
  if (e.key === 'Tab' && plain) step(at, e.shiftKey ? -1 : 1);
  else if (e.key === 'Enter' && isMod(e)) apply(at, 'rowBelow');
  else if (!isRich() || !plain) return;
  // Not a new paragraph, which a cell cannot hold.
  else if (e.key === 'Enter') { app.exec('insertLineBreak'); }
  else if (/^(Backspace|Delete)$/.test(e.key) && several(at)) apply(at, 'clear');
  else if (!(/^Arrow/.test(e.key) && !e.shiftKey && leaveRich(at, e.key === 'ArrowDown'))) return;
  e.preventDefault();
  e.stopImmediatePropagation();
}

// The text of a copied cell. Spreadsheets wrap their HTML, so only a <br> or
// a new block is a line break.
function cellText(cell) {
  for (const br of cell.querySelectorAll('br')) br.replaceWith('\u0001');
  for (const block of cell.querySelectorAll('p, div, li')) block.before('\u0001');
  return cell.textContent.replace(/[\s\u00a0]+/g, ' ').split('\u0001').map(s => s.trim())
    .join('\n').trim();
}

// Rows of text, when what was copied is a table and nothing else.
function copiedTable(data) {
  const html = data.getData('text/html');
  if (!/<table\b/i.test(html)) return null;
  const doc = new DOMParser().parseFromString(html, 'text/html');
  for (const n of doc.querySelectorAll('style, script')) n.remove();
  const table = doc.querySelector('table');
  const rows = [...table.rows].map(tr => [...tr.cells].map(cellText)).filter(row => row.length);
  table.remove();
  return rows.length && !doc.body.textContent.trim() ? rows : null;
}

function onPaste(e) {
  const data = e.clipboardData, at = data && here();
  if (!data || (!at && isRich())) return;
  const text = data.getData('text/plain').replace(/\r\n?/g, '\n').replace(/\n+$/, '');
  let grid = copiedTable(data);
  if (!at) {
    const { doc, selection } = view.state;
    if (!grid || grid[0].length < 2 || inFence(doc, doc.lineAt(selection.main.head).number)) return;
    const cols = Math.max(...grid.map(row => row.length));
    const [head, ...body] = grid.map(row => mdLine(Array.from({ length: cols }, (_, c) => mdCell(row[c] ?? ''))));
    app.mdBlock([head, mdLine(Array(cols).fill('---')), ...body].join('\n'));
  } else {
    if (!grid && text.split('\n').every(line => line.includes('\t')) && !data.getData('text/html')) {
      grid = text.split('\n').map(line => line.split('\t').map(s => s.trim()));
    }
    if (grid && (grid.length > 1 || grid[0].length > 1)) apply(at, 'paste', grid);
    // Paragraphs and lists would not fit in the cell; their text does.
    else if (isRich() && text && (text.includes('\n') ||
             /<(p|div|h[1-6]|ul|ol|pre|blockquote|table)\b/i.test(data.getData('text/html')))) {
      app.exec('insertHTML', text.split(/\n+/).map(app.escapeHTML).join('<br>'));
    } else return;
  }
  e.preventDefault();
  e.stopImmediatePropagation();
}

for (const surface of [richEl, view.dom]) {
  surface.addEventListener('keydown', onKey, true);
  surface.addEventListener('paste', onPaste, true);
}

// ---- 插入表格：选大小 -----------------------------------------------------

const picker = $('#palTable'), PICK_ROWS = 8, PICK_COLS = 8;
const pickLabel = el('div', { className: 'size' });
const pickCells = Array.from({ length: PICK_ROWS * PICK_COLS }, (_, i) => {
  const rows = Math.floor(i / PICK_COLS) + 1, cols = i % PICK_COLS + 1;
  const b = el('button', { type: 'button' });
  b.setAttribute('aria-label', T`${rows} 行 ${cols} 列`);
  b.onmouseenter = b.onfocus = () => showSize(rows, cols);
  b.onclick = () => { app.closePalettes(); formatCommand('table', { rows, cols }); };
  return b;
});
function showSize(rows, cols) {
  pickCells.forEach((b, i) => b.classList.toggle('on', i % PICK_COLS < cols && i < rows * PICK_COLS));
  pickLabel.textContent = T`${rows} 行 × ${cols} 列（含表头）`;
}
picker.append(...pickCells, pickLabel);
picker.addEventListener('mousedown', e => e.preventDefault());
const insertBtn = $('#fmt [data-fmt="table"]');
insertBtn.onclick = () => {
  if (here()) { toast(T('光标已经在表格里了')); return; }
  showSize(3, 3);
  app.togglePalette(insertBtn, picker);
};

// ---- 表格工具条 ----------------------------------------------------------

const bar = $('#tableBar'), addRow = $('#tableAddRow'), addCol = $('#tableAddCol'), bubble = $('#bubble');

const ROW_MENU = [
  [T('在上方插入一行'), 'plus', 'rowAbove'], [T('在下方插入一行'), 'plus', 'rowBelow'], null,
  [T('上移'), '', 'rowUp'], [T('下移'), '', 'rowDown'], [T('复制一份'), 'copy', 'rowCopy'], null,
  [T('删除行'), 'trash', 'rowDelete'],
];
const COL_MENU = [
  [T('在左侧插入一列'), 'plus', 'colLeft'], [T('在右侧插入一列'), 'plus', 'colRight'], null,
  [T('左移'), '', 'colBack'], [T('右移'), '', 'colForward'], null,
  [T('删除列'), 'trash', 'colDelete'],
];
const CELL_MENU = [
  ...ROW_MENU.slice(0, 2), ...COL_MENU.slice(0, 2), null,
  [T('左对齐'), 'left', 'align', 'left'], [T('居中'), 'center', 'align', 'center'], [T('右对齐'), 'right', 'align', 'right'], null,
  [T('清空内容'), 'eraser', 'clear'], [T('删除行'), 'trash', 'rowDelete'], [T('删除列'), 'trash', 'colDelete'],
  [T('删除表格'), 'trash', 'remove'],
];
const openMenu = (rect, menu, at) => showMenu(rect, menu.map(item => item && {
  label: item[0], icon: item[1], danger: item[1] === 'trash', run: () => apply(at, ...item.slice(2)),
}));

bar.innerHTML = `
  <button data-menu="row" title="${T('插入、移动、删除行')}">${icon('rows')}${T('行')}</button>
  <button data-menu="col" title="${T('插入、移动、删除列')}">${icon('cols')}${T('列')}</button><span class="sep"></span>
  <button data-align="left" title="${T('左对齐')}">${icon('left')}</button>
  <button data-align="center" title="${T('居中')}">${icon('center')}</button>
  <button data-align="right" title="${T('右对齐')}">${icon('right')}</button><span class="sep"></span>
  <button data-remove title="${T('删除表格')}">${icon('trash')}</button>`;
for (const b of bar.querySelectorAll('button')) b.type = 'button';

bar.addEventListener('click', e => {
  const b = e.target.closest('button'), at = here();
  if (!b || !at) return;
  if (b.dataset.menu) openMenu(b.getBoundingClientRect(), b.dataset.menu === 'row' ? ROW_MENU : COL_MENU, at);
  else if (b.dataset.align) apply(at, 'align', b.dataset.align);
  else { apply(at, 'remove'); toast(T('已删除表格，⌘Z 可以撤销')); }
});
addRow.onclick = () => { const at = here(); if (at) apply({ ...at, r1: at.rows - 1 }, 'rowBelow'); };
addCol.onclick = () => { const at = here(); if (at) apply({ ...at, c1: at.cols - 1 }, 'colRight'); };
for (const part of [bar, addRow, addCol]) part.addEventListener('mousedown', e => e.preventDefault());   // keep the caret

// The right button would otherwise select a word, losing the chosen cells.
// With Shift it opens the system's own menu.
richEl.addEventListener('mousedown', e => {
  if (e.button === 2 && !e.shiftKey && cellOf(e.target)) e.preventDefault();
});
richEl.addEventListener('contextmenu', e => {
  const cell = cellOf(e.target);
  if (!cell || e.shiftKey) return;
  e.preventDefault();
  let at = richAt();
  const { rowIndex: r } = cell.parentElement, c = cell.cellIndex;
  if (at?.table !== cell.closest('table') || r < at.r0 || r > at.r1 || c < at.c0 || c > at.c1) {
    caretIn(cell, true);
    at = richPlace(cell.closest('table'), cell);
  }
  openMenu(pointRect(e), CELL_MENU, at);
});

const overlap = (a, b) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;

// Where the table is on screen, and the pane it scrolls in.
function tableRect(at) {
  if (isRich()) return [at.table.getBoundingClientRect(), richEl.getBoundingClientRect()];
  const { doc } = view.state, content = view.contentDOM.getBoundingClientRect();
  const y = n => view.lineBlockAt(doc.line(n).from);
  return [{
    left: content.left + 14, right: content.right,
    top: view.documentTop + y(at.first).top, bottom: view.documentTop + y(at.end).bottom,
  }, view.scrollDOM.getBoundingClientRect()];
}

function drawBar() {
  const at = here();
  bar.hidden = addRow.hidden = addCol.hidden = true;
  if (!at) return;
  const [table, pane] = tableRect(at);
  if (table.bottom < pane.top + 24 || table.top > pane.bottom - 24) return;

  bar.hidden = false;
  for (const b of bar.querySelectorAll('[data-align]')) b.setAttribute('aria-pressed', b.dataset.align === at.align);
  const w = bar.offsetWidth, h = bar.offsetHeight;
  let top = table.top - h - 2;
  // The top of the table is scrolled away: stay in view, but off the cell
  // being written in.
  if (top < pane.top + 2) {
    top = pane.top + 2;
    const cell = isRich() ? at.cell.getBoundingClientRect() : view.coordsAtPos(view.state.selection.main.head);
    if (cell && cell.top < top + h + 4) top = Math.min(table.bottom + 24, pane.bottom - h - 8);
  }
  const left = isRich() ? Math.min(table.right, pane.right) - w : table.left;
  bar.style.left = Math.max(8, Math.min(left, innerWidth - w - 8)) + 'px';
  bar.style.top = top + 'px';
  if (!bubble.hidden && overlap(bar.getBoundingClientRect(), bubble.getBoundingClientRect())) bar.hidden = true;

  if (!isRich()) return;
  const y0 = Math.max(table.top, pane.top), y1 = Math.min(table.bottom, pane.bottom);
  addCol.hidden = table.right + 20 > pane.right;
  Object.assign(addCol.style, { left: table.right + 3 + 'px', top: y0 + 'px', height: y1 - y0 + 'px' });
  addRow.hidden = table.bottom + 20 > pane.bottom;
  Object.assign(addRow.style, {
    left: table.left + 'px', top: table.bottom + 3 + 'px', width: Math.min(table.right, pane.right) - table.left + 'px',
  });
}

let frame = 0;
function schedule() {
  cancelAnimationFrame(frame);
  frame = requestAnimationFrame(drawBar);
}
for (const name of ['selection', 'content', 'mode', 'opened', 'left']) hooks.addEventListener(name, schedule);
for (const scroller of [view.scrollDOM, richEl]) scroller.addEventListener('scroll', schedule, { passive: true });
new ResizeObserver(schedule).observe($('#panes'));
new MutationObserver(schedule).observe(bubble, { attributes: true, attributeFilter: ['hidden', 'style'] });
