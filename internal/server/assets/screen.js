// What is on the screen, for operating the app by voice: the buttons and
// fields that can be seen, by number, and pressing and filling them in.
//
// This reaches whatever has no tool of its own in agent.js, so the limits
// are here as well: what voice may not touch, and what it has to ask about.

import * as app from './app.js';
import { T } from './i18n.js';

const { $, ask } = app;
const sleep = ms => new Promise(r => setTimeout(r, ms));

// Something that did not work, in words for the model.
export class Fail extends Error {}
// The person said stop, or took over.
export class Stopped extends Error {}

// Keys and passwords, programs to run, and deleting for good are left to
// the person's own hands: speech can be misheard, and what the model does
// may have been put in its head by something it read.
const OFF_LIMITS = [
  ['input[type="password"], #wxAppId, #vVolcAppId, #serverURL, #vServerURL', '密钥、账号和服务器地址要用户自己填写'],
  ['#mcpText, #mcpSave, #connectCmd, #connectJSON', 'MCP 配置要用户自己修改'],
  ['#trashEmpty, .trash-row .danger', '彻底删除要用户自己操作'],
  ['#openFile, #openFolder, #importFiles, #importFolder, #soundPick, #matUploadLocal, #matUploadLib, .picks-file, input[type="file"]',
    '系统的文件选择框只能由用户自己打开'],
  ['a[href^="http"]', '外部网页要用户自己打开'],
];
// Not to be undone with a word, or going out of the app.
const ASKS_FIRST = '.danger, #histRestore, #hubInstall, #skillSave, #aiSave, #wxTest, #vLocalDownload, #pubSendAll, ' +
  '#pubDialog .pub-item-bar .primary, .mat-del, .del';

const tidy = s => (s || '').replace(/\s+/g, ' ').trim();
const clip = (s, n) => s.length > n ? s.slice(0, n) + '…' : s;
export const plain = s => (s || '').toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');

// Its words, without pictures made of letters.
function wordsOf(node) {
  if (!node.querySelector('[aria-hidden="true"]')) return node.textContent;
  const copy = node.cloneNode(true);
  for (const n of copy.querySelectorAll('[aria-hidden="true"]')) n.remove();
  return copy.textContent;
}

export function labelOf(node) {
  const by = node.id && document.querySelector(`label[for="${CSS.escape(node.id)}"]`);
  const around = node.closest('label');
  const field = /^(INPUT|SELECT|TEXTAREA)$/.test(node.tagName);
  const wrapped = around && [...around.childNodes].filter(n => n.nodeType === Node.TEXT_NODE).map(n => n.data).join(' ');
  return clip(tidy(node.getAttribute('aria-label') || (by && by.textContent) || wrapped ||
    (!field && plain(wordsOf(node)) && (node.querySelector(':scope > .n')?.textContent || wordsOf(node))) ||
    node.title || node.placeholder || node.textContent || ''), 60);
}

// Windows in the order they were opened, which is not their order in the page.
let stack = [];
const inOrder = () => {
  const open = [...document.querySelectorAll('dialog[open]')];
  return stack = [...stack.filter(d => open.includes(d)), ...open.filter(d => !stack.includes(d))];
};
const watchers = [];
// Calls back when a window opens or closes.
export const onWindows = f => watchers.push(f);
new MutationObserver(() => { inOrder(); for (const f of watchers) f(); })
  .observe(document.body, { attributes: true, attributeFilter: ['open'], subtree: true });

// The window in front, if one is open. The voice bar is not part of it.
export const topDialog = () => inOrder().at(-1) || null;
const MENUS = '#moreMenu, #wsMenu, #partnerMenu';   // their items work without opening them
const CONTROLS = 'button, a[href], input:not([type="hidden"]), select, textarea, summary, .pcard, .pal-row, .ver, .board-card, [role="option"]';

// A window fades in, and shows some of its buttons only under the pointer.
const seen = node => node.checkVisibility({ visibilityProperty: true, opacityProperty: !node.closest('dialog') }) &&
  node.getClientRects().length > 0;
function controls() {
  const dialog = topDialog();
  const popover = [...document.querySelectorAll('.menu:popover-open')].at(-1);
  const all = popover ? [...popover.querySelectorAll(CONTROLS)]
    : [...(dialog || document.body).querySelectorAll(CONTROLS)];
  return all.filter(n => !n.closest('#voiceBar, #voiceWake, #list, .cm-editor, #ctx:not(:popover-open)') &&
    (seen(n) || (!dialog && !popover && n.closest(MENUS))));
}

const KINDS = { INPUT: '输入框', TEXTAREA: '输入框', SELECT: '选项', A: '链接' };
let numbered = new Map(), count = 0;

function describe(node) {
  let id = [...numbered].find(([, n]) => n === node)?.[0];
  if (!id) numbered.set(id = 'e' + ++count, node);
  const kind = node.type === 'checkbox' ? '勾选框' : node.type === 'range' ? '滑块' : KINDS[node.tagName] || '按钮';
  const notes = [];
  if (node.disabled) notes.push('不可用');
  if (node.type === 'checkbox') notes.push(node.checked ? '已勾选' : '未勾选');
  else if (node.getAttribute('aria-pressed') === 'true' || node.classList.contains('on')) notes.push('已选中');
  // What may not be changed may not be read either: there are keys in it.
  if (OFF_LIMITS.some(([sel]) => node.matches(sel))) notes.push('只能由用户自己操作');
  else if (node.tagName === 'SELECT') {
    notes.push(`当前「${tidy(node.selectedOptions[0]?.textContent)}」，可选：${
      [...node.options].slice(0, 30).map(o => tidy(o.textContent)).join('、')}`);
  } else if (/^(INPUT|TEXTAREA)$/.test(node.tagName) && node.type !== 'checkbox') {
    notes.push(node.value ? `内容「${clip(tidy(node.value), 80)}」` : '空');
  }
  if (node.closest(MENUS)) notes.push('在菜单里');
  return `${id} ${kind}「${labelOf(node)}」${notes.length ? `（${notes.join('；')}）` : ''}`;
}

// The screen in words, each thing that can be used with its number.
export function readScreen() {
  const dialog = topDialog();
  numbered = new Map([...numbered].filter(([, n]) => n.isConnected));
  const list = controls();
  const lines = list.slice(0, 120).map(describe);
  const head = dialog?.querySelector('h2');
  const title = dialog && tidy([...head?.childNodes || []].find(n => plain(n.textContent))?.textContent || dialog.getAttribute('aria-label'));
  const notes = dialog ? [...dialog.querySelectorAll('.note, [role="status"], #askText')]
    .filter(seen).map(n => clip(tidy(n.textContent), 160)).filter(Boolean).slice(0, 12) : [];
  return [
    dialog ? `打开的窗口：${title || '（无标题）'}` : '主界面（没有打开窗口）',
    ...(notes.length ? ['上面写着：' + notes.join(' | ')] : []),
    ...lines,
    ...(list.length > 120 ? [`……还有 ${list.length - 120} 个没有列出`] : []),
  ].join('\n');
}

function find(id) {
  const node = numbered.get(id);
  if (!node?.isConnected || !(seen(node) || node.closest(MENUS))) throw new Fail(`${id} 已经不在界面上，先用 read_screen 再看一次`);
  return node;
}

// Questions are for the person. One that asks for a name or an address can
// be filled in, since nothing is being agreed to.
function check(node) {
  for (const [sel, why] of OFF_LIMITS) if (node.matches(sel)) throw new Fail(why);
  if (node.closest('#askDialog') && !$('#askText').querySelector('input, textarea')) {
    throw new Fail('这个问题要用户自己回答');
  }
  if (node.disabled) throw new Fail(`「${labelOf(node)}」现在不可用`);
}

// Asks the person, who can answer by voice or by hand. A question still
// open when the instruction is stopped goes away with it.
export async function consent(turn, title, text, yes) {
  const close = () => $('#askDialog').close();
  turn.signal.addEventListener('abort', close);
  turn.step(T('等你确认…'), true);
  try {
    const answer = await ask(title, text, [['no', T('取消')], ['yes', yes, 'primary']]);
    if (turn.signal.aborted) throw new Stopped();
    return answer === 'yes';
  } finally {
    turn.signal.removeEventListener('abort', close);
  }
}
export const refused = '用户没有同意，没有执行。不要再试，直接结束。';

// Shows what is about to be used, long enough to follow.
async function point(node, turn) {
  if (seen(node)) {
    node.scrollIntoView({ block: 'nearest' });
    node.classList.add('voice-target');
    await sleep(matchMedia('(prefers-reduced-motion: reduce)').matches ? 80 : 320);
    node.classList.remove('voice-target');
  }
  if (turn.signal.aborted) throw new Stopped();
}

async function use(node, turn) {
  check(node);
  const name = labelOf(node), before = topDialog();
  if (node.matches(ASKS_FIRST) && !await consent(turn, T`点「${name}」？`, T('这一步要你同意才会执行。'), T('确认'))) return refused;
  turn.step(T`点「${name}」`);
  await point(node, turn);
  node.click();
  await settle();
  const after = topDialog();
  return `已点「${name}」` + (after || after !== before ? '\n' + readScreen() : '');
}
export const press = (id, turn) => use(find(id), turn);

// Presses what has exactly these words on it, if there is one such thing.
// Resolves to whether there was.
export async function pressByName(words, turn) {
  const same = controls().filter(n => !/^(INPUT|TEXTAREA|SELECT)$/.test(n.tagName) && !n.disabled && plain(labelOf(n)) === words);
  if (same.length !== 1) return false;
  await use(same[0], turn);
  return true;
}

export async function fill(id, value, enter, turn) {
  const node = find(id);
  check(node);
  const name = labelOf(node);
  turn.step(T`填写「${name}」`);
  await point(node, turn);
  if (node.tagName === 'SELECT') pick(node, value);
  else if (node.type === 'checkbox') { if (node.checked !== /^(true|1|on|是|开)$/i.test(value)) node.click(); }
  else if (/^(INPUT|TEXTAREA)$/.test(node.tagName)) {
    node.focus();
    node.value = value;
    node.dispatchEvent(new Event('input', { bubbles: true }));
    if (enter) node.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
    node.dispatchEvent(new Event('change', { bubbles: true }));
  } else throw new Fail(`${id} 不能填写，用 press`);
  await settle();
  return `已填写「${name}」` + (topDialog() ? '\n' + readScreen() : '');
}

// Chooses an option by what it is called, as far as that is clear.
export function pick(select, value) {
  const want = plain(value), options = [...select.options];
  const one = list => list.length === 1 ? list[0] : null;
  const option = options.find(o => o.value === value) || options.find(o => plain(o.textContent) === want) ||
    (want && (one(options.filter(o => plain(o.textContent).startsWith(want))) || one(options.filter(o => plain(o.textContent).includes(want)))));
  if (!option) throw new Fail(`没有「${value}」，可选：${options.map(o => tidy(o.textContent)).join('、')}`);
  select.value = option.value;
  select.dispatchEvent(new Event('change', { bubbles: true }));
  return tidy(option.textContent);
}

// Lets what was pressed draw itself.
export const settle = () => sleep(250);

// Waits for a window to open, which some do after asking the server.
export async function opened(before, ms = 3000) {
  for (const end = performance.now() + ms; performance.now() < end; await sleep(60)) {
    const now = topDialog();
    if (now && now !== before) { await settle(); return now; }
  }
  return null;
}

export function closeTop() {
  const menu = [...document.querySelectorAll('.menu:popover-open')].at(-1);
  if (menu) { menu.hidePopover(); return true; }
  const dialog = topDialog();
  dialog?.close();
  return Boolean(dialog);
}
