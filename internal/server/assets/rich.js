// Changes to rich text made by moving nodes rather than by typing. The
// browser's own undo does not know of these, so they have a history here.

import { hooks, richEl, richChanged, setRichRange } from './app.js';
import { isMod } from './ui.js';

const LIMIT = 100;
let done = [], undone = [], changing = false;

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

// What the nodes hold, with the nodes themselves rather than copies: the
// browser's undo steps refer to them, and go on working once they are back.
function capture(nodes) {
  const sel = getSelection();
  return {
    parts: [...nodes].map(node => ({
      node, data: node.data, children: [...node.childNodes],
      attrs: node === richEl || !node.attributes ? null : [...node.attributes].map(a => [a.name, a.value]),
    })),
    caret: sel.rangeCount ? [sel.anchorNode, sel.anchorOffset, sel.focusNode, sel.focusOffset] : null,
    html: richEl.innerHTML,
  };
}

function restore({ parts, caret }) {
  for (const { node, data, children, attrs } of parts) {
    if (data !== undefined) { node.data = data; continue; }
    if (children.length !== node.childNodes.length || children.some((c, i) => c !== node.childNodes[i])) {
      node.replaceChildren(...children);
    }
    if (!attrs) continue;
    for (const { name } of [...node.attributes]) node.removeAttribute(name);
    for (const [name, value] of attrs) node.setAttribute(name, value);
    // Once clicked, a box no longer follows its attribute.
    if (node.type === 'checkbox') node.checked = node.hasAttribute('checked');
  }
  if (!caret || !richEl.contains(caret[0]) || !richEl.contains(caret[2])) return;
  const size = n => n.nodeType === Node.TEXT_NODE ? n.length : n.childNodes.length;
  getSelection().setBaseAndExtent(caret[0], Math.min(caret[1], size(caret[0])),
    caret[2], Math.min(caret[3], size(caret[2])));
}

function changed() {
  changing = true;
  try { richChanged(); } finally { changing = false; }
}

// Runs a change so that it is saved and can be undone. scope() lists every
// node whose children, attributes or text the change may touch.
export function changeRich(scope, fn) {
  const nodes = new Set(scope()), before = capture(nodes);
  fn();
  for (const node of scope()) nodes.add(node);
  const after = capture(nodes);
  if (after.html === before.html) return;
  done.push({ before, after });
  if (done.length > LIMIT) done.shift();
  undone = [];
  changed();
}

// A step here is next in line when the text is just as that step left it.
// Otherwise something was typed since, which is the browser's to undo.
richEl.addEventListener('keydown', e => {
  if (!isMod(e)) return;
  const key = e.key.toLowerCase();
  const redo = key === 'y' || (key === 'z' && e.shiftKey);
  if (!redo && key !== 'z') return;
  const [from, to] = redo ? [undone, done] : [done, undone];
  const step = from.at(-1);
  if (!step || step[redo ? 'before' : 'after'].html !== richEl.innerHTML) return;
  e.preventDefault();
  to.push(from.pop());
  restore(step[redo ? 'after' : 'before']);
  changed();
});
richEl.addEventListener('input', e => {
  if (!changing && !/^history/.test(e.inputType || '')) undone = [];
});

const forget = () => { done = []; undone = []; };
hooks.addEventListener('opened', forget);
hooks.addEventListener('mode', forget);
