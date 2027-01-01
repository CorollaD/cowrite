// Talking to the app: the keys that are held to do it, and spoken commands,
// which are carried out instead of written down. The server turns the words
// into an action (internal/voice/intent.go); this carries it out. What is
// not a known operation goes to the writing partner as a prompt.
//
// Talking without holding a key, for more than one command, is session.js.
//
// Nothing here changes an article or sends it anywhere by itself: results
// of the model wait to be accepted, and "publish" only opens the window.

import * as app from './app.js';
import { T } from './i18n.js';
import { assistant } from './writing.js';
import { chooseTemplate, palette, showBoard, showTrash } from './library.js';
import { closeTop } from './screen.js';
import { isMac } from './ui.js';

const { $, hooks, toast } = app;

const micEl = $('#partnerMic'), heardEl = $('#partnerHeard');
let heard = '';

function say(text) {
  heardEl.textContent = text;
  heardEl.hidden = !text;
}

// The partner shows what the model answers. It may be folded away, and a
// narrow window or focus mode hides it whatever its button says.
function showPartner() {
  if (document.body.classList.contains('nopartner')) $('#partnerToggle').click();
  return $('#partner').offsetParent !== null;
}

// Where the partner has no room, the result panel and the AI box do its work.
function write(cmd, { text, whole }) {
  if (!app.current) return toast(T('先打开一篇文章'));
  const instruction = cmd === 'ask' || cmd === 'edit' ? text : '';
  if (showPartner()) return assistant.run(cmd, instruction, { whole });
  return cmd === 'ask' ? assistant.ask(text) : app.runCommand(cmd, { instruction, whole });
}

const press = sel => () => $(sel).click();
// These are about the article being written.
const here = run => r => app.current ? run(r) : toast(T('先打开一篇文章'));
const onResult = what => () => { if (!assistant.press(what)) toast(T('现在没有可以操作的结果')); };
const setMode = mode => here(() => {
  const select = $('#mode');
  select.value = mode;
  select.dispatchEvent(new Event('change'));
});

const plain = s => s.toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');
// How many characters have to change to turn a into b.
function distance(a, b) {
  let row = [...b, ''].map((_, j) => j);
  [...a].forEach((x, i) => {
    const next = [i + 1];
    [...b].forEach((y, j) => next.push(Math.min(row[j] + (x === y ? 0 : 1), row[j + 1] + 1, next[j] + 1)));
    row = next;
  });
  return row.at(-1);
}

// The recognizer writes a title by its sound, often with another character
// of the same one. Up to a third of them may differ, for the closest title.
function soundsLike(names, arg) {
  const near = names.map(x => ({ ...x, off: distance(x.name, arg) }))
    .filter(x => x.off <= Math.floor([...x.name].length / 3));
  const least = Math.min(...near.map(x => x.off));
  return near.filter(x => x.off === least);
}

// The article whose title was said, if it is clear which.
export function nameFor(arg) {
  const names = app.allPosts.map(p => ({ p, name: plain(p.title || '') })).filter(x => x.name);
  const found = [names.filter(x => x.name === arg), names.filter(x => x.name.includes(arg)), soundsLike(names, arg)]
    .find(list => list.length) || [];
  return found.length === 1 ? found[0].p : null;
}

function openByName({ arg }) {
  const p = nameFor(arg);
  if (p) return app.open(p.id);
  palette(arg);   // none or several: let the person pick
}

const ACTIONS = {
  prompt: r => write('ask', r),
  edit: r => write('edit', r),
  polish: r => write('polish', r),
  continue: r => write('continue', r),
  title: r => write('title', r),
  summary: r => write('summary', r),

  apply: onResult('apply'),
  discard: onResult('discard'),
  stop: onResult('stop'),
  cancel: onResult('cancel'),
  compare: onResult('compare'),
  confirm: onResult('apply'),
  close: () => { if (!closeTop()) toast(T('没有打开的窗口')); },
  exit: () => {},

  undo: here(press('#undo')),
  redo: here(press('#redo')),
  save: here(async () => { if (await app.flush()) toast(T('已保存')); }),
  new: () => app.newPost(),
  template: () => chooseTemplate(),
  open: openByName,
  search: ({ arg }) => palette(arg),

  settings: () => app.openSettings(),
  publish: here(press('#pub')),
  export: here(press('#export')),
  history: here(press('#hist')),
  copy: here(press('#copy')),
  board: () => showBoard(),
  trash: () => showTrash(),

  sidebar: press('#sideToggle'),
  outline: press('#outlineToggle'),
  preview: press('#toggle'),
  markdown: setMode('markdown'),
  rich: setMode('rich'),
  focus: setMode('focus'),
};

export const perform = r => (ACTIONS[r.action] || ACTIONS.prompt)(r);

hooks.addEventListener('voice-command', ({ heard: r }) => {
  heard = r.text;
  say(T`你说的：${r.text}`);
  if ($('#partner').offsetParent === null) toast(heardEl.textContent);
  // A window in front has a question of its own, and acting behind it
  // would go unseen.
  if (r.action !== 'close' && document.querySelector('dialog[open]')) {
    toast(T('先关掉打开的窗口，再说这个指令'));
    return;
  }
  perform(r);
});

hooks.addEventListener('voice-state', ({ state }) => {
  micEl.classList.toggle('rec', state === 'listening');
  micEl.setAttribute('aria-pressed', String(state === 'listening'));
  if (state === 'idle') {
    if (!heard) say('');
    return;
  }
  heard = '';
  const now = state === 'working' ? T('识别中…')
    : down?.held || f4 ? T('正在听指令… 松开执行，Esc 取消')
    : T`正在听指令… 按一下${COMMAND_KEY}执行，Esc 取消`;
  say(now);
  if ($('#partner').offsetParent === null) toast(now);
});

heardEl.onclick = () => {
  if (!heard) return;
  const input = $('#partnerPrompt');
  input.value = heard;
  input.dispatchEvent(new Event('input'));
  input.focus();
};

// Keep the selection: a command is often about it.
micEl.addEventListener('mousedown', e => e.preventDefault());
// A voice session is listening already.
const inSession = () => document.body.classList.contains('voice-on');
micEl.onclick = () => {
  if (inSession()) toast(T('正在持续收听，直接说就行'));
  else if (app.micWanted) app.stopRecording();
  else app.startCommand();
};
micEl.oncontextmenu = e => { e.preventDefault(); app.openSettings('voice'); };

// ---- 按键 ---------------------------------------------------------------

// The modifiers on the right, under the thumb, which type nothing. Held
// alone they record until let go; pressed twice, the one for commands
// records without being held, until it is pressed again. With another key
// they are the modifier they always were.
//
// The right Alt types characters on many Windows and Linux keyboards, so
// there it is the right Ctrl, and dictation has only F2.
const KEYS = isMac ? { AltRight: 'command', MetaRight: 'dictation' } : { ControlRight: 'command' };
const COMMAND_KEY = isMac ? T('右 ⌥ ') : T('右 Ctrl ');
const HOLD_MS = 250;     // shorter is a tap
const TWICE_MS = 400;    // from one tap to the next

let down = null;   // the key being held: { code, purpose, timer, held, ends }
let f4 = false;    // held in its place
let tapped = 0;    // when the command key was last tapped

const begin = purpose => {
  if (purpose === 'command') { if (!inSession()) app.startCommand(); }
  else if (app.current) app.startRecording();
};

// Something else happened while the key was down, so it was not for talking.
function letGo() {
  if (!down) return;
  clearTimeout(down.timer);
  if (down.held && app.micWanted) app.cancelRecording();
  down = null;
  tapped = 0;
}

addEventListener('keydown', e => {
  if (e.key === 'Escape' && app.micWanted) {
    e.preventDefault();
    e.stopPropagation();
    if (down) { clearTimeout(down.timer); down = null; }
    app.cancelRecording();
    return;
  }
  if (e.code === 'F4' && !e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
    e.preventDefault();
    if (!e.repeat && !app.micWanted && !inSession()) { f4 = true; app.startCommand(); }
    return;
  }
  if (down) {
    if (e.code !== down.code) letGo();
    return;
  }
  const purpose = KEYS[e.code];
  const others = [e.altKey, e.ctrlKey, e.metaKey, e.shiftKey].filter(Boolean).length > 1;
  if (!purpose || others || e.repeat || e.isComposing) { tapped = 0; return; }
  if (app.micWanted) {
    // Ends what runs by itself, once it is let go without another key.
    if (app.recordingFor === purpose) down = { code: e.code, purpose, ends: true };
    return;
  }
  const press = down = { code: e.code, purpose };
  press.timer = setTimeout(() => { press.held = true; tapped = 0; begin(purpose); }, HOLD_MS);
}, true);

addEventListener('keyup', e => {
  if (e.code === 'F4' && f4) {
    e.preventDefault();
    f4 = false;
    if (app.recordingFor === 'command') app.stopRecording();
    return;
  }
  if (e.code !== down?.code) return;
  const { purpose, timer, held, ends } = down;
  clearTimeout(timer);
  down = null;
  if (held || ends) { app.stopRecording(); return; }
  if (purpose !== 'command') return;
  const now = performance.now();
  if (tapped && now - tapped < TWICE_MS) { tapped = 0; begin(purpose); }
  else tapped = now;
}, true);

// ⌥-click and Ctrl-scroll are not for talking either, and a key let go in
// another window is never heard of here.
addEventListener('pointerdown', () => { if (!down?.held) letGo(); tapped = 0; }, true);
addEventListener('wheel', () => { if (!down?.held) letGo(); }, { capture: true, passive: true });
addEventListener('blur', () => {
  letGo();
  if (f4) { f4 = false; app.cancelRecording(); }
});

micEl.title = isMac
  ? T('按住右 ⌥ 说指令，松开执行；双击右 ⌥ 不用按住，再按一下执行。例如「润色这段」「写一段结尾」「采纳」「打开设置」')
  : T('按住右 Ctrl 说指令，松开执行；双击右 Ctrl 不用按住，再按一下执行。例如「润色这段」「写一段结尾」「采纳」「打开设置」');
if (isMac) $('#mic').title = T('按住右 ⌘ 说话，或点击开始/停止。选中文字后说指令可直接修改，例如「改短一点」');
