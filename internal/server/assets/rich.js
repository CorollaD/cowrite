// Undo for rich text, and changes to it made by moving nodes.
//
// The browser's own undo is not used. It only knows what typing and editing
// commands did, and goes wrong once anything else has touched the same
// nodes, as moving blocks and cleaning up after a paste do: it then puts
// text back twice, or stops working. So every state of the article is kept
// here instead, whatever brought it about.

import * as app from './app.js';
import { isMod } from './ui.js';

const { hooks, richEl, richChanged, setRichRange } = app;

const LIMIT = 300;
// Typing without a pause this long is undone in one go.
const PAUSE = 500;

// A state is a copy of each block, and where the caret was. Blocks that did
// not change are shared between states, so a long article costs little.
let now = { blocks: [], caret: null }, done = [], undone = [];
let last = { kind: '', time: 0 };   // what the latest step was
let turn = '';                      // what has been recorded in this event
let restoring = false;

// Puts the caret at the start of a node, or at its end.
export function caretIn(node, atEnd = false) {
  richEl.focus({ preventScroll: true });
  const range = document.createRange();
  range.selectNodeContents(node);
  // The break that keeps an empty line open is not text to stand after.
  if (atEnd && node.lastChild?.nodeName === 'BR') range.setEndBefore(node.lastChild);
  range.collapse(!atEnd);
  const sel = getSelection();
  sel.removeAllRanges();
  sel.addRange(range);
  setRichRange(range.cloneRange());
}

// ---- states --------------------------------------------------------------

// How many nodes at the start and at the end are the same in both lists.
function common(a, b) {
  const max = Math.min(a.length, b.length);
  let head = 0, tail = 0;
  while (head < max && a[head].isEqualNode(b[head])) head++;
  while (tail < max - head && a[a.length - 1 - tail].isEqualNode(b[b.length - 1 - tail])) tail++;
  return [head, tail];
}

// A place in the article as child positions from the top, which still means
// something once the nodes have been replaced by copies.
function pathTo(node, offset) {
  const path = [offset];
  for (; node !== richEl; node = node.parentNode) path.unshift([...node.parentNode.childNodes].indexOf(node));
  return path;
}
function placeAt(path) {
  let node = richEl;
  for (const i of path.slice(0, -1)) {
    if (!node.childNodes[i]) return [node, node.childNodes.length];
    node = node.childNodes[i];
  }
  const size = node.nodeType === Node.TEXT_NODE ? node.length : node.childNodes.length;
  return [node, Math.min(path.at(-1), size)];
}

function readCaret() {
  const sel = getSelection();
  if (!sel.rangeCount || !richEl.contains(sel.anchorNode) || !richEl.contains(sel.focusNode)) return null;
  const from = pathTo(sel.anchorNode, sel.anchorOffset);
  return [from, sel.isCollapsed ? from : pathTo(sel.focusNode, sel.focusOffset)];
}

const htmlOf = nodes => nodes.map(n => n.outerHTML ?? n.data).join('');

// Notes the article as it is now, if it is not as last noted.
function record(kind) {
  const live = [...richEl.childNodes], old = now.blocks;
  const [head, tail] = common(live, old);
  if (head === live.length && head === old.length) return;
  const changed = live.slice(head, live.length - tail);
  const next = {
    blocks: [...old.slice(0, head), ...changed.map(n => n.cloneNode(true)), ...old.slice(old.length - tail)],
    caret: readCaret() || now.caret,
  };
  // Text split over other nodes than before looks the same: not a step.
  if (htmlOf(changed) === htmlOf(old.slice(head, old.length - tail))) { now = next; return; }

  // A command may take several edits, which are undone together. What was
  // typed to set it off, such as the space after "##", is a step before it.
  const time = performance.now();
  const joins = (turn && turn !== 'type') || (kind && kind === last.kind && time - last.time < PAUSE);
  if (!joins) {
    done.push(now);
    if (done.length > LIMIT) done.shift();
  }
  now = next;
  undone = [];
  last = { kind: turn && turn !== 'type' ? '' : kind, time };
  if (!turn) setTimeout(() => {
    // Whatever the command did after its last event belongs to it too.
    if (turn !== 'type') record('');
    turn = '';
  });
  turn = kind || 'command';
  hooks.dispatchEvent(new Event('history'));
}

function show({ blocks, caret }) {
  const live = [...richEl.childNodes], [head, tail] = common(live, blocks);
  const gone = live.slice(head, live.length - tail), below = live[live.length - tail] || null;
  app.loseScopeIn(gone);
  for (const node of gone) node.remove();
  for (const node of blocks.slice(head, blocks.length - tail)) richEl.insertBefore(node.cloneNode(true), below);

  richEl.focus({ preventScroll: true });
  if (!caret) return;
  const [from, to] = caret.map(placeAt);
  getSelection().setBaseAndExtent(...from, ...to);
  const range = getSelection().getRangeAt(0);
  setRichRange(range.cloneRange());
  // An empty line has no box for the caret, but its element does.
  const at = to[0].nodeType === Node.TEXT_NODE ? to[0].parentElement : to[0];
  const r = range.getClientRects()[0] || (at !== richEl && at.getBoundingClientRect());
  const pane = richEl.getBoundingClientRect();
  if (r && (r.top < pane.top || r.bottom > pane.bottom)) {
    richEl.scrollTop += r.top - pane.top - pane.height / 3;
  }
}

function step(from, to) {
  record('');
  if (!from.length) return false;
  to.push(now);
  now = from.pop();
  last = { kind: '', time: 0 };
  turn = '';
  restoring = true;
  try {
    show(now);
    richChanged();
  } finally { restoring = false; }
  hooks.dispatchEvent(new Event('history'));
  return true;
}
export const undoRich = () => step(done, undone);
// Anything new since the last undo leaves nothing to redo.
export const redoRich = () => { record(''); return step(undone, done); };
export const canUndoRich = () => done.length > 0;
export const canRedoRich = () => undone.length > 0;

// Runs a change made by moving nodes, so that it is saved and can be undone.
export function changeRich(fn) {
  record('');
  const before = richEl.innerHTML;
  fn();
  if (richEl.innerHTML !== before) richChanged();
}

// ---- what is noted, and when ---------------------------------------------

richEl.addEventListener('input', e => {
  // Half-typed pinyin is not a state to go back to.
  if (restoring || e.isComposing) return;
  const type = e.inputType || '';
  record(type === 'insertText' ? 'type' : /^deleteContent/.test(type) ? 'delete' : '');
});
richEl.addEventListener('compositionend', () => record('type'));

// Typing somewhere else is another step, however soon.
const moved = () => { last.kind = ''; };
richEl.addEventListener('pointerdown', moved);
richEl.addEventListener('keydown', e => {
  if (/^(Arrow|Home|End|Page)/.test(e.key)) moved();
  if (!isMod(e) || e.isComposing) return;
  const key = e.key.toLowerCase();
  if (key !== 'z' && key !== 'y') return;
  // Also with nothing left: the browser's undo must never run.
  e.preventDefault();
  if (key === 'y' || e.shiftKey) redoRich(); else undoRich();
});
// Undo chosen from the browser's own menu.
richEl.addEventListener('beforeinput', e => {
  if (!/^history/.test(e.inputType)) return;
  e.preventDefault();
  if (e.inputType === 'historyRedo') redoRich(); else undoRich();
});
document.addEventListener('selectionchange', () => {
  const caret = app.mode === 'rich' && readCaret();
  if (caret) now.caret = caret;
});

hooks.addEventListener('replaced', () => record(''));

function startOver() {
  done = [];
  undone = [];
  last = { kind: '', time: 0 };
  now = { blocks: [...richEl.childNodes].map(n => n.cloneNode(true)), caret: null };
  hooks.dispatchEvent(new Event('history'));
}
hooks.addEventListener('opened', startOver);
hooks.addEventListener('mode', startOver);
