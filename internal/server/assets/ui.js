// Small pieces of interface shared by the other modules.

import { $ } from './app.js';
import { T } from './i18n.js';

export const icon = id => `<svg class="ico"><use href="#i-${id}"/></svg>`;

export const isMac = /Mac/.test(navigator.platform);
export const isMod = e => (isMac ? e.metaKey : e.ctrlKey) && !e.altKey;

export function el(tag, props = {}, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}

// Whether a line of markdown is inside a fenced code block.
export function inFence(doc, lineNumber) {
  let fences = 0;
  for (let n = 1; n < lineNumber; n++) if (/^\s*(```|~~~)/.test(doc.line(n).text)) fences++;
  return fences % 2 === 1;
}

// Puts a floating element beside a rectangle, inside the window.
export function place(node, rect, { above = false, gap = 6 } = {}) {
  const w = node.offsetWidth, h = node.offsetHeight;
  const left = Math.max(8, Math.min(rect.left, innerWidth - w - 8));
  const below = rect.bottom + gap, over = rect.top - gap - h;
  const top = above ? (over >= 8 ? over : below)
    : (below + h <= innerHeight - 8 ? below : Math.max(8, over));
  node.style.left = left + 'px';
  node.style.top = top + 'px';
}

// The toolbar's menus open under (or over) their buttons.
for (const menu of document.querySelectorAll('.menu[popover]')) {
  const btns = [...document.querySelectorAll(`[popovertarget="${menu.id}"]`)];
  if (!btns.length) continue;
  let trigger = btns[0];
  for (const b of btns) b.addEventListener('pointerdown', () => { trigger = b; });
  menu.addEventListener('toggle', e => {
    for (const b of btns) b.classList.toggle('on', e.newState === 'open' && b === trigger);
    if (e.newState !== 'open') return;
    const r = trigger.getBoundingClientRect();
    const left = r.left < innerWidth / 2 ? r.left : r.right - menu.offsetWidth;
    place(menu, { left, top: r.top, bottom: r.bottom }, { above: r.top > innerHeight * 0.65 });
  });
  menu.addEventListener('click', e => {
    const b = e.target.closest('button');
    if (b && !b.classList.contains('check') && menu.matches(':popover-open')) menu.hidePopover();
  });
}

// A menu of [{ label, icon, run, danger }], with null for a dividing line.
const ctx = $('#ctx');
export function showMenu(rect, items) {
  ctx.replaceChildren(...items.map(item => {
    if (!item) return el('hr');
    const b = el('button', { type: 'button', className: item.danger ? 'danger' : '' });
    b.innerHTML = item.icon ? icon(item.icon) : '';
    b.append(item.label);
    b.onclick = () => { ctx.hidePopover(); item.run(); };
    return b;
  }));
  if (ctx.matches(':popover-open')) ctx.hidePopover();
  ctx.showPopover();
  place(ctx, rect, { gap: 2 });
  ctx.querySelector('button')?.focus({ focusVisible: false });
}
export const pointRect = e => ({ left: e.clientX, right: e.clientX, top: e.clientY, bottom: e.clientY });

ctx.addEventListener('keydown', e => {
  const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
  if (!step) return;
  e.preventDefault();
  const all = [...ctx.querySelectorAll('button')];
  all[(all.indexOf(document.activeElement) + step + all.length) % all.length].focus();
});

// Picks from a list by typing. source(query) returns, or resolves to,
// [{ group, icon, title, sub, run }]; with a slow part it may instead call
// more(items) later to add to what is shown.
const dlg = $('#palette'), input = $('#palInput'), list = $('#palList');
let source = null, shown = [], at = 0, seq = 0;

export function choose(placeholder, from, query = '') {
  source = from;
  input.placeholder = placeholder;
  input.value = query;
  if (!dlg.open) dlg.showModal();
  refresh();
}

async function refresh() {
  const n = ++seq;
  const items = await source(input.value.trim(), more => {
    if (n === seq && dlg.open) draw([...shown, ...more], at);
  });
  if (n === seq) draw(items, 0);
}

function draw(items, active) {
  shown = items;
  at = Math.min(active, Math.max(0, items.length - 1));
  const rows = [];
  let group = '';
  items.forEach((item, i) => {
    if (item.group && item.group !== group) {
      group = item.group;
      rows.push(el('div', { className: 'pal-group', textContent: group }));
    }
    const row = el('div', { className: 'pal-row' + (i === at ? ' on' : '') });
    row.setAttribute('role', 'option');
    row.innerHTML = icon(item.icon || 'file') + '<span class="t"></span><span class="s"></span>';
    row.querySelector('.t').textContent = item.title;
    row.querySelector('.s').textContent = item.sub || '';
    row.onclick = () => take(i);
    row.onmousemove = () => { if (at !== i) { at = i; mark(false); } };
    rows.push(row);
  });
  if (!items.length) rows.push(el('div', { className: 'pal-group', textContent: T('没有匹配的结果') }));
  list.replaceChildren(...rows);
}

function mark(scroll = true) {
  list.querySelectorAll('.pal-row').forEach((row, i) => {
    row.classList.toggle('on', i === at);
    if (i === at && scroll) row.scrollIntoView({ block: 'nearest' });
  });
}

function take(i) {
  const item = shown[i];
  if (!item) return;
  dlg.close();
  item.run();
}

input.addEventListener('input', refresh);
input.addEventListener('keydown', e => {
  if (e.isComposing) return;
  const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
  if (step && shown.length) {
    e.preventDefault();
    at = (at + step + shown.length) % shown.length;
    mark();
  } else if (e.key === 'Enter') {
    e.preventDefault();
    take(at);
  }
});
dlg.addEventListener('click', e => { if (e.target === dlg) dlg.close(); });
dlg.addEventListener('close', () => { seq++; });

// A setting with an on/off menu item, kept as a class on the page.
export function toggleSetting(btn, key, cls, byDefault, changed = () => {}) {
  const set = on => {
    document.body.classList.toggle(cls, on);
    btn.setAttribute('aria-pressed', on);
    localStorage.setItem(key, on ? '1' : '0');
    changed(on);
  };
  btn.onclick = () => set(!document.body.classList.contains(cls));
  set((localStorage.getItem(key) ?? (byDefault ? '1' : '0')) === '1');
}

// A strip dragged sideways to set a width, kept as a variable on the page.
// from() is the left edge the width is measured from; right measures from the right edge.
export function widthHandle(handle, { key, name, min, max, from = () => 0, right = false }) {
  const root = document.documentElement;
  const set = px => px ? root.style.setProperty(name, px + 'px') : root.style.removeProperty(name);
  set(Number(localStorage.getItem(key)) || 0);
  handle.addEventListener('pointerdown', e => {
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    handle.classList.add('on');
  });
  handle.addEventListener('pointermove', e => {
    if (!handle.hasPointerCapture(e.pointerId)) return;
    const raw = right ? (innerWidth - e.clientX) : (e.clientX - from());
    const px = Math.round(Math.max(min, Math.min(max(), raw)));
    set(px);
    localStorage.setItem(key, px);
  });
  for (const ev of ['pointerup', 'pointercancel']) handle.addEventListener(ev, () => handle.classList.remove('on'));
  handle.ondblclick = () => { localStorage.removeItem(key); set(0); };
}
