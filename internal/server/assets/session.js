// Operating the app by voice without holding a key. The button in the top
// bar starts listening and it goes on until it is ended: what is said is cut
// at the pauses, heard by the same service as spoken commands, and carried
// out, plain operations at once (voice.js) and everything else by the
// writing model with the tools in agent.js.
//
// The person's own hands come first: a click or a key stops what is being
// done, and questions can only be answered by the person.

import * as app from './app.js';
import { T, fromServer } from './i18n.js';
import { Fail, Stopped, direct, forget, instruct, nameOf, pressed, undoLast, unmark } from './agent.js';
import { closeTop, onWindows, plain, pressByName, topDialog } from './screen.js';
import { nameFor, perform } from './voice.js';
import { assistant } from './writing.js';

const { $, api, hooks, toast } = app;

const PAUSE_MS = 800;         // silence that ends an utterance
const LEAD_MS = 320;          // kept from before it was noticed
const LEAST_MS = 140;         // shorter than this is a knock or a click
const LONGEST_MS = 30_000;
const IDLE_MS = 60_000;       // without a word before listening ends
const TWICE_MS = 1200;        // between two presses of Esc

const wake = $('#voiceWake'), bar = $('#voiceBar');
const heardEl = $('#voiceHeard'), stepEl = $('#voiceStep'), stopBtn = $('#voiceStop');

let mic = null;        // while listening; what it takes to let go of it
let opening = null;    // the start that is waiting for the microphone
let running = null;    // the AbortController of the instruction under way
let queue = [];        // said while another is under way
let lastWord = 0;      // when anything was last said or done
let handled = false;   // the person changed the text since the last instruction
let failures = 0;
let escaped = 0;       // when Esc was last pressed
let halted = '';       // why the last instruction was stopped

// ---- listening ------------------------------------------------------------

// Cuts the microphone into utterances. What counts as speech is measured
// against the quietest moment of the last seconds, so that a fan does not.
function listen(stream, onUtterance) {
  const ctx = new (window.AudioContext || window.webkitAudioContext)();
  const source = ctx.createMediaStreamSource(stream);
  const tap = ctx.createScriptProcessor(2048, 1, 1);
  const mute = ctx.createGain();   // it runs only if it leads somewhere
  mute.gain.value = 0;
  const frame = 2048 / ctx.sampleRate * 1000;
  const quietest = [];             // one a frame, over three seconds
  let lead = [], said = null, voiced = 0, silent = 0, near = 0;

  const end = () => {
    const clip = said, long = voiced * frame >= LEAST_MS;
    said = null;
    voiced = silent = near = 0;
    bar.classList.remove('hearing');
    if (long) onUtterance(app.encodeWav16k(clip, ctx.sampleRate));
  };
  tap.onaudioprocess = e => {
    const pcm = new Float32Array(e.inputBuffer.getChannelData(0));
    let sum = 0;
    for (const x of pcm) sum += x * x;
    const level = Math.sqrt(sum / pcm.length);
    bar.style.setProperty('--level', Math.min(1, level * 12).toFixed(2));
    // Dictation has the microphone to itself.
    if (app.micWanted) { lead = []; said = null; voiced = silent = near = 0; return; }

    quietest.push(level);
    if (quietest.length > 3000 / frame) quietest.shift();
    const floor = Math.min(...quietest);
    const loud = level > Math.max(said ? 0.006 : 0.009, floor * (said ? 2 : 3));
    if (!said) {
      lead.push(pcm);
      if (lead.length > LEAD_MS / frame + 1) lead.shift();
      near = loud ? near + 1 : 0;
      if (near < 2) return;
      said = lead;
      lead = [];
      voiced = near;
      lastWord = performance.now();
      bar.classList.add('hearing');
      return;
    }
    said.push(pcm);
    if (loud) { voiced++; silent = 0; } else silent++;
    if (silent * frame >= PAUSE_MS || said.length * frame >= LONGEST_MS) end();
  };
  source.connect(tap);
  tap.connect(mute);
  mute.connect(ctx.destination);
  ctx.resume().catch(() => {});
  stream.getAudioTracks()[0]?.addEventListener('ended', () => stop(T('麦克风断开了，语音操作已结束')));
  return () => {
    tap.onaudioprocess = null;
    for (const node of [tap, source, mute]) node.disconnect();
    for (const t of stream.getTracks()) t.stop();
    ctx.close().catch(() => {});
  };
}

// Utterances are put into words one after another, to keep their order.
let hearing = Promise.resolve();
function understand(wav) {
  const session = mic;
  hearing = hearing.then(async () => {
    if (!mic || mic !== session) return;
    const fd = new FormData();
    fd.append('audio', wav, 'clip.wav');
    try {
      const res = await fetch('/api/voice/command', { method: 'POST', body: fd });
      const r = await res.json();
      if (!res.ok) throw new Error(fromServer(r.error) || res.statusText);
      failures = 0;
      if (mic === session && r.text) hear(r);
    } catch (err) {
      if (mic !== session) return;
      show({ step: T('没有听清：') + err.message });
      if (++failures >= 3) stop(T('语音转写连续失败，语音操作已结束：') + err.message);
    }
  });
}

// ---- the bar --------------------------------------------------------------

// A window in front makes everything outside it unusable, so the bar goes
// along into the window.
function place() {
  const home = topDialog() || document.body;
  if (bar.parentNode !== home) home.append(bar);
  if (!bar.matches(':popover-open')) bar.showPopover();
}
onWindows(() => { if (mic) place(); });

function show({ heard, step }) {
  if (heard !== undefined) heardEl.textContent = heard;
  if (step !== undefined) { stepEl.textContent = step; stepEl.title = step; }
  const busy = Boolean(running);
  stopBtn.hidden = !busy;
  bar.classList.toggle('busy', busy);
}
const hint = () => T('说吧，例如「打开昨天的周报」「把第二段改短一点」');

// ---- what was said ---------------------------------------------------------

const FILLER = /^(嗯|呃|额|啊|哦|噢|唔|诶|哎|哼|um|uh|hmm|oh|ah)*$/;

function hear(r) {
  lastWord = performance.now();
  const words = plain(r.text);
  if (FILLER.test(words)) return;

  if (r.action === 'exit') return stop(T('语音操作已结束'));
  const question = $('#askDialog');
  if (question.open && !$('#askText').querySelector('input, textarea')) return answer(question, r, words);
  if (r.action === 'stop') {
    show({ heard: r.text });
    if (running || queue.length) return halt();
    assistant.press('stop');
    return show({ step: T('已停止') });
  }
  queue.push(r);
  if (running) show({ step: T`等这一步做完就做：${r.text}` });
  else next();
}

// Questions take a plain yes or no, or what one of their buttons says.
function answer(question, r, words) {
  const buttons = [...$('#askActions').children];
  const button = buttons.find(b => plain(b.textContent) === words) ||
    (r.action === 'confirm' && buttons.find(b => b.classList.contains('primary')));
  show({ heard: r.text });
  if (button) button.click();
  else if (['cancel', 'discard', 'stop'].includes(r.action) || /^(不|不用|不行|不是|no)$/.test(words)) question.close();
  else show({ step: T('请说「确认」或「取消」') });
}

async function next() {
  while (mic && !running && queue.length) {
    const r = queue.shift();
    const control = running = new AbortController();
    show({ heard: r.text, step: '' });
    let said;
    try {
      said = await carryOut(r, control.signal);
    } catch (err) {
      said = err instanceof Stopped ? halted : err instanceof Fail ? failed() : err.message;
    }
    if (running === control) running = null;
    if (!['undo', 'redo'].includes(r.action)) handled = false;
    lastWord = performance.now();
    if (said === null) show({ heard: '', step: hint() });
    else show({ step: said || T('好了') });
  }
}

// A Fail is worded for the model.
const failed = () => app.current ? T('没有做成，换个说法试试') : T('先打开一篇文章');

const turn = signal => ({
  signal, step: step => show({ step }), text: sofar => sofar && show({ step: sofar.slice(-80) }),
});
// What the model wrote is in the article at once; say how to get rid of it.
const written = result => result.startsWith('已写入') ? T('改好了。不满意就说「撤销」') : T('内容没有变化');

const WINDOWS = {
  settings: 'settings_model', publish: 'publish', export: 'export', history: 'history',
  board: 'board', trash: 'trash', template: 'templates',
};
const VIEWS = { sidebar: 'sidebar', outline: 'outline', preview: 'split_preview' };
const onOff = words => /打开|展开|open/.test(words) ? 'on' : /关|收/.test(words) ? 'off' : 'toggle';

// Resolves to what to say about it; null if it was not meant for the app.
async function carryOut(r, signal) {
  const shows = turn(signal), words = plain(r.text);
  const use = (name, args) => direct(r.text, name, args, signal, shows);
  // In a window, its own buttons go first: "保存" is the one in front.
  const named = words.replace(/^(点击|点一下|点|按一下|按下|按)/, '');
  if (named && (topDialog() || named !== words) && await pressByName(named, shows)) { pressed(r.text); return ''; }

  switch (r.action) {
    case 'undo': {
      const back = !handled && await undoLast();
      if (back) return back;
      unmark();
      break;
    }
    case 'close':
    case 'cancel':
      if (closeTop()) return '';
      return T('没有打开的窗口');
    case 'polish':
      return written(await use('rewrite', { whole: r.whole, instruction: '润色：修正错别字和语病，让表达更通顺，保留原意、语气和格式。' }));
    case 'continue':
      return written(await use('write', { instruction: '接着文章最后的内容自然地往下写一段。' }));
    case 'new':
      await use('new_article', {});
      return '';
    case 'markdown':
    case 'rich':
    case 'focus':
      await use('set_view', { name: 'mode', value: r.action });
      return '';
    case 'open': {
      const p = nameFor(r.arg);
      if (!p) break;
      await use('open_article', { id: nameOf(p.id) });
      return '';
    }
  }
  if (WINDOWS[r.action]) { await use('open_window', { name: WINDOWS[r.action] }); return ''; }
  if (VIEWS[r.action]) { await use('set_view', { name: VIEWS[r.action], value: onOff(words) }); return ''; }
  if (!['prompt', 'edit', 'open', 'title', 'summary', 'confirm'].includes(r.action)) {
    await perform(r);
    return '';
  }
  const { reply, undoable } = await instruct(r.text, signal, shows);
  if (reply === null) return null;
  return (reply || T('好了')) + (undoable ? ' ' + T('（说「撤销」可还原）') : '');
}

// Stops what is being done and forgets what was waiting.
function halt(why = T('已停止')) {
  queue = [];
  halted = why;
  running?.abort();
  show({ step: why });
}

// ---- starting and ending ---------------------------------------------------

async function start() {
  if (mic || opening) return;
  if (!app.voiceCfg?.providerId) {
    toast(T('语音尚未配置，请先在设置里选择转写服务'));
    return app.openSettings('voice');
  }
  if (app.micWanted) app.cancelRecording();
  const mine = opening = {};
  wake.classList.add('on');
  let stream;
  try {
    stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
  } catch (err) {
    if (opening === mine) { opening = null; wake.classList.remove('on'); }
    return toast(T('无法录音：') + err.message);
  }
  if (opening !== mine) { for (const t of stream.getTracks()) t.stop(); return; }   // ended meanwhile
  opening = null;
  mic = listen(stream, understand);
  failures = 0;
  handled = false;
  lastWord = performance.now();
  forget();
  document.body.classList.add('voice-on');
  wake.setAttribute('aria-pressed', 'true');
  place();
  show({ heard: '', step: hint() });
  tellOnce();
  // The local model takes seconds to load; a moment of silence has it ready.
  if (app.voiceCfg.providerId === 'local') understand(app.encodeWav16k([new Float32Array(4800)], 16000));
}

// The microphone stays open, so who gets to hear it is worth saying once.
function tellOnce() {
  const who = app.voiceCfg.providerId;
  if (who === 'local' || localStorage.getItem('cw.voiceTold') === who) return;
  localStorage.setItem('cw.voiceTold', who);
  toast(T('听到的话会发给你选的转写服务。想只在本机识别，可以在设置里换成本地模型'));
}

export function stop(why = '') {
  opening = null;
  wake.classList.remove('on');
  if (!mic) return;
  halt('');
  mic();
  mic = null;
  document.body.classList.remove('voice-on');
  wake.setAttribute('aria-pressed', 'false');
  if (bar.matches(':popover-open')) bar.hidePopover();
  document.body.append(bar);
  bar.classList.remove('hearing');
  unmark();
  if (why) toast(why);
}

export const toggle = () => mic || opening ? stop() : start();
hooks.addEventListener('voice-session', toggle);   // from the command palette

// Keeps the selection, which the first instruction is often about.
for (const node of [wake, bar]) node.addEventListener('mousedown', e => e.preventDefault());
wake.onclick = toggle;
wake.oncontextmenu = e => { e.preventDefault(); app.openSettings('voice'); };
stopBtn.onclick = () => halt();
$('#voiceEnd').onclick = () => stop();

setInterval(() => {
  if (!mic) return;
  const busy = running && !$('#askDialog').open;   // a question may be left unanswered
  if (busy || app.micWanted || bar.classList.contains('hearing')) lastWord = performance.now();
  else if (performance.now() - lastWord > IDLE_MS) stop(T('一分钟没有听到说话，语音操作已结束'));
}, 1000);

// ---- the person's own hands -------------------------------------------------

const ours = node => node instanceof Element && node.closest('#voiceBar, #voiceWake, #askDialog');
const BARE = ['Shift', 'Control', 'Alt', 'Meta', 'CapsLock', 'Fn'];

function takeOver(e) {
  if (!mic || !e.isTrusted || ours(e.target)) return;
  lastWord = performance.now();
  if (running) halt(T('你在操作，已停下'));
}
addEventListener('pointerdown', takeOver, true);
addEventListener('input', e => {
  if (mic && e.isTrusted && !running && e.target.closest?.('#editor, #rich')) handled = true;
}, true);
addEventListener('keydown', e => {
  if (!mic || e.isComposing || BARE.includes(e.key)) return;
  if (e.key !== 'Escape') return takeOver(e);
  if (app.micWanted) return;   // Esc is for the dictation
  const now = performance.now();
  if (running) {
    e.preventDefault();
    e.stopPropagation();
    halt();
  } else if (now - escaped < TWICE_MS) {
    e.preventDefault();
    e.stopPropagation();
    return stop();
  } else if (topDialog()) return;   // closes the window
  escaped = now;
}, true);
