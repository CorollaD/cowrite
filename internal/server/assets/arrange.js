// Putting the images of an article where they belong. The writing model only
// says after which block each one goes; the moving is done here, so not a
// word of the article changes.

import * as app from './app.js';
import { T, fromServer, language } from './i18n.js';
import { figuresOf, moveFigures, movesOf } from './figures.js';
import { apply } from './aiedit.js';
import { el } from './ui.js';

const { $, api, ask, editor, toast } = app;
const clip = (s, n) => s.length > n ? s.slice(0, n) + '…' : s;

// ---- asking ---------------------------------------------------------------

const provider = () => (app.providers || []).find(p => p.id === app.aiCfg?.providerId);
// Remembered by where the images would go to.
const lookKey = () => `cw.look:${app.aiCfg.providerId}:${app.aiCfg.baseURL}`;
const setLook = look => localStorage.setItem(lookKey(), look ? 'yes' : 'no');

// Whether the model may see the images, asking the first time. A model on
// this computer may: they do not leave it.
export async function mayLook(question = ask) {
  const known = localStorage.getItem(lookKey());
  if (known) return known === 'yes';
  if (provider()?.auth === 'none') return true;
  const picked = await question(T('让 AI 看图片吗？'),
    T`看了图片，位置会准得多。图片会压缩后发给「${provider()?.name || app.aiCfg.providerId}」，只在编排时发送。`,
    [['cancel', T('取消')], ['no', T('不看，只按文字')], ['yes', T('让 AI 看图'), 'primary']]);
  if (picked === 'once') return false;   // not now, which is no answer for later
  if (picked !== 'yes' && picked !== 'no') return null;
  setLook(picked === 'yes');
  return picked === 'yes';
}

function listing(texts, room = 16000) {
  const total = texts.reduce((n, b) => n + b.text.length, 0);
  const each = total <= room ? Infinity : Math.max(40, Math.floor(room / texts.length));
  return texts.map((b, i) => `[${i + 1}] ${clip(b.text, each)}`).join('\n');
}

// Resolves to { text, figs, moves: [{ figure, to, why }], unsure: [figure],
// seen }, or throws an error worded for the person.
export async function suggest(look, signal) {
  const post = app.current;
  await app.syncRichToEditor();
  if (!post || app.current !== post) throw new Error(T('先打开一篇文章'));
  const text = editor.value, figs = figuresOf(text);
  if (!figs.all.length) throw new Error(T('文章里没有单独成段的图片'));
  if (!figs.texts.length) throw new Error(T('文章里还没有文字，不知道图片该放哪里'));
  const res = await fetch('/api/ai/arrange', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, signal,
    body: JSON.stringify({
      postId: post.id, article: listing(figs.texts), blocks: figs.texts.length, look, lang: language,
      images: figs.all.map(f => ({ src: f.src, alt: f.alt, now: f.gap })),
    }),
  });
  const r = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(fromServer(r.error) || res.statusText);
  const sure = r.places.filter(p => p.sure);
  const moves = movesOf(figs, sure.map(p => [p.image, p.after]))
    .map(m => ({ ...m, why: sure.find(p => p.image === m.figure.n).why || '' }));
  return { text, figs, moves, seen: r.seen, unsure: figs.all.filter(f => !sure.some(p => p.image === f.n)) };
}

// ---- the window -----------------------------------------------------------

const dlg = $('#arrangeDialog'), list = $('#arrangeList'), note = $('#arrangeNote'),
      applyBtn = $('#arrangeApply'), againBtn = $('#arrangeAgain'), lookBox = $('#arrangeLook');
let found = null, running = null;

function pictureOf(figure) {
  const img = el('img', { alt: figure.alt, loading: 'lazy' });
  const { src } = figure;
  if (/^(https?:|data:image\/)/i.test(src)) img.src = src;
  else {
    let path = src;
    try { path = decodeURIComponent(src); } catch { /* as it is */ }
    img.src = path.includes('..') ? `/api/posts/${app.current.id}/files/?p=${encodeURIComponent(path)}`
      : `/api/posts/${app.current.id}/files/${path.split('/').map(encodeURIComponent).join('/')}`;
  }
  return img;
}
const afterWhat = k => k === 0 ? T('放到最前面')
  : T`移到「${clip(app.stripInline(found.figs.texts[k - 1].text.split('\n').pop().replace(/^(#{1,6}|>|[-*+]|\d+[.)])\s+/, '')), 36)}」后面`;

function sync() {
  const picked = list.querySelectorAll('input:checked').length;
  applyBtn.disabled = Boolean(running) || !picked;
  applyBtn.textContent = picked ? T`移动 ${picked} 张` : T('应用');
  againBtn.disabled = lookBox.disabled = Boolean(running);
}

function show() {
  const { figs, moves, unsure, seen } = found;
  const rows = moves.map((m, i) => {
    const box = el('input', { type: 'checkbox', checked: true, onchange: sync });
    box.dataset.move = i;
    return el('label', { className: 'fig-row' }, box, pictureOf(m.figure), el('div', { className: 'txt' },
      el('div', { textContent: afterWhat(m.to) }), el('div', { className: 'd', textContent: m.why })));
  });
  for (const f of unsure) {
    rows.push(el('div', { className: 'fig-row' }, el('span', { className: 'gap' }), pictureOf(f), el('div', { className: 'txt' },
      el('div', { textContent: T('拿不准，留在原处') }), el('div', { className: 'd', textContent: f.alt }))));
  }
  list.replaceChildren(...rows);
  const fine = figs.all.length - moves.length - unsure.length;
  note.textContent = [
    !moves.length && !unsure.length ? T('图片都已经在合适的位置') : fine ? T`另外 ${fine} 张已经在合适的位置` : '',
    lookBox.checked && !seen.length ? T('这个模型看不了这些图片，只按文字判断') : '',
    lookBox.checked && seen.length && seen.length < figs.all.length ? T`AI 看到了 ${figs.all.length} 张里的 ${seen.length} 张，其余按文字判断` : '',
  ].filter(Boolean).join(T('。'));
}

async function run() {
  const mine = running = new AbortController();
  found = null;
  list.replaceChildren();
  note.textContent = T('正在看文章和图片…');
  sync();
  try {
    const r = await suggest(lookBox.checked, mine.signal);
    if (running !== mine) return;
    found = r;
    show();
  } catch (err) {
    if (running === mine) note.textContent = err.message;
  } finally {
    if (running === mine) { running = null; sync(); }
  }
}

export async function openArrange() {
  if (!app.current) { toast(T('先打开一篇文章')); return; }
  if (!app.aiCfg?.baseURL || !app.aiCfg.model) {
    toast(T('AI 尚未配置，请先在设置里选择模型'));
    app.openSettings('chat');
    return;
  }
  await app.syncRichToEditor();
  if (!figuresOf(editor.value).all.length) { toast(T('文章里没有单独成段的图片')); return; }
  const look = await mayLook();
  if (look === null || !app.current || dlg.open) return;
  lookBox.checked = look;
  dlg.showModal();
  run();
}

lookBox.onchange = () => { setLook(lookBox.checked); run(); };
againBtn.onclick = run;
$('#arrangeCancel').onclick = () => dlg.close();
dlg.addEventListener('close', () => { running?.abort(); running = null; });
applyBtn.onclick = async () => {
  const { text, figs, moves } = found;
  const picked = [...list.querySelectorAll('input:checked')].map(b => moves[b.dataset.move]);
  dlg.close();
  await app.syncRichToEditor();
  if (editor.value !== text) { toast(T('正文在这期间改过，请重新编排')); return; }
  await apply(moveFigures(figs, picked), app.editMarkdown, { msg: T`已移动 ${picked.length} 张图片` });
};
$('#partnerArrange').onclick = openArrange;
$('#aiArrange').onclick = openArrange;
