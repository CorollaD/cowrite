// The undo and redo buttons, and the desktop app's menu items. Each way of
// writing keeps its own history: rich.js for rich text, CodeMirror's for
// markdown.

import * as app from './app.js';
import { T } from './i18n.js';
import { undoRich, redoRich, canUndoRich, canRedoRich } from './rich.js';
import { keymap } from './vendor/codemirror.js';
import { isMac } from './ui.js';

const { $, hooks, editor } = app;
const view = editor.view;
const isRich = () => app.mode === 'rich';

// The bundle does not export CodeMirror's undo, but the shortcuts have it.
const bound = test => view.state.facet(keymap).flat().find(test).run;
const mdUndo = bound(b => b.key === 'Mod-z'), mdRedo = bound(b => b.key === 'Mod-y');
// Told to do nothing with it, a command still says whether it could run.
const could = command => command({ state: view.state, dispatch() {} });

const undoBtn = $('#undo'), redoBtn = $('#redo');
undoBtn.title = T`撤销（${isMac ? '⌘Z' : 'Ctrl+Z'}）`;
redoBtn.title = T`重做（${isMac ? '⌘⇧Z' : 'Ctrl+Y'}）`;

function run(redo) {
  if (!app.current) return;
  if (isRich()) { (redo ? redoRich : undoRich)(); return; }
  (redo ? mdRedo : mdUndo)(view);
  view.focus();
}

let frame = 0;
function update() {
  cancelAnimationFrame(frame);
  frame = requestAnimationFrame(() => {
    const on = Boolean(app.current);
    undoBtn.disabled = !on || !(isRich() ? canUndoRich() : could(mdUndo));
    redoBtn.disabled = !on || !(isRich() ? canRedoRich() : could(mdRedo));
  });
}
for (const name of ['history', 'content', 'selection', 'mode', 'opened', 'left']) hooks.addEventListener(name, update);
update();

for (const [btn, redo] of [[undoBtn, false], [redoBtn, true]]) {
  // Keeps the caret, and an open keyboard, where they are.
  btn.addEventListener('mousedown', e => e.preventDefault());
  btn.onclick = () => run(redo);
}

// From the desktop app's menu. Left alone in a title, a search box or a
// dialog, where the app falls back to the browser's undo.
addEventListener('cowrite-undo', e => {
  if (!app.current || document.querySelector('dialog[open]') ||
      /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement?.tagName)) return;
  e.preventDefault();
  run(e.detail === 'redo');
});
