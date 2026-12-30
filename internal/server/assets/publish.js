// Publishing: the dialog that sends an article out, one row to a platform,
// and the accounts it needs, which are set up on the settings page.

import * as app from './app.js';
import { T, fromServer, locale } from './i18n.js';
import { coverURL, pickCover, saveProps, uploadCover } from './library.js';
import { el, icon } from './ui.js';

const { $, api, confirmPublish, hooks, toast } = app;

// ---- 账号设置 -----------------------------------------------------------

const wxAppId = $('#wxAppId'), wxSecret = $('#wxSecret'), wxAuthor = $('#wxAuthor'), wxMsg = $('#wxMsg');
let accounts = null;   // as last read; null when that has not worked

const wechatReady = () => Boolean(accounts?.appId && accounts.hasSecret);

function wechatMessage(text, kind = '') {
  wxMsg.textContent = text;
  wxMsg.className = kind;
}

async function loadAccounts() {
  accounts = null;
  accounts = (await api('GET', '/publish/config')).wechat;
  wxAppId.value = accounts.appId || '';
  wxAuthor.value = accounts.author || '';
  wxSecret.value = '';
  wxSecret.placeholder = accounts.hasSecret ? T('已保存，留空则不修改') : T('粘贴 AppSecret');
  wechatMessage('');
}

async function saveAccounts() {
  if (!accounts) return;
  const next = { appId: wxAppId.value.trim(), author: wxAuthor.value.trim(), appSecret: wxSecret.value.trim() };
  if (next.appId === (accounts.appId || '') && next.author === (accounts.author || '') && !next.appSecret) return;
  await api('PUT', '/publish/config', next);
  await loadAccounts();
}
app.settingsSavers.push(saveAccounts);

$('#wxTest').onclick = async () => {
  const btn = $('#wxTest');
  btn.disabled = true;
  try {
    await saveAccounts();
    wechatMessage(T('测试中…'));
    await api('POST', '/publish/wechat/validate');
    wechatMessage(T('连接正常'));
  } catch (err) {
    wechatMessage(err.message, 'bad');
  } finally {
    btn.disabled = false;
  }
};

let bridge = null;

async function loadBridge() {
  bridge = await api('GET', '/publish/bridge');
  $('#bridgeToken').value = bridge.token;
  $('#bridgePort').textContent = location.port;
  const state = $('#bridgeState');
  state.textContent = bridge.connected ? T('已连接') : T('未连接');
  state.className = 'pill ' + (bridge.connected ? 'ok' : 'bad');
  const browser = $('#browserState');
  browser.textContent = bridge.browser || T('没有找到');
  browser.className = 'pill ' + (bridge.browser ? 'ok' : 'bad');
}

const settingsDlg = $('#aiDialog');
hooks.addEventListener('settings', async () => {
  try {
    await Promise.all([loadAccounts(), loadBridge()]);
  } catch (err) { toast(T('读取设置失败：') + err.message); }
});
settingsDlg.addEventListener('close', () => { wxSecret.value = ''; });

// ---- 发布弹窗 -----------------------------------------------------------

const pubDlg = $('#pubDialog'), digest = $('#pubDigest'), rows = $('#pubPlatforms'),
      sendAllBtn = $('#pubSendAll');
const socialSec = $('#pubSocial'), socialCards = $('#pubSocialCards'), browserPill = $('#pubBrowserPill');
const TITLE_LIMIT = 32, DIGEST_LIMIT = 120, WORD_LIMIT = 20000;

let article = null;        // the post being published
let info = null;           // what it goes out with
let records = [];          // where it went before, newest first
const said = new Map();    // by platform: what came of sending it just now
const sending = new Set();
const pickedForm = new Map();   // by browser platform: chosen 'note' or 'article'
const customTitles = new Map(); // by platform: custom title override
const editingTitle = new Set(); // by platform: custom title input open
let coverPreviewRatio = '16:9';
let batchSending = false;

const button = (label, run, props = {}) => {
  const b = el('button', { type: 'button', textContent: label, ...props });
  b.onclick = run;
  return b;
};
const when = t => new Date(t * 1000).toLocaleString(locale, { dateStyle: 'short', timeStyle: 'short' });

async function load() {
  const cur = article;
  const [i, r] = await Promise.all([
    api('GET', `/posts/${cur.id}/publish`), api('GET', `/posts/${cur.id}/publishes`), loadAccounts(), loadBridge(),
  ]);
  if (article !== cur) return;
  info = i;
  records = r;
  draw();
}

function reload() {
  return load().catch(err => toast(err.message));
}

// Platforms with an interface of their own use it once it is set up; the
// extension is the other way in.
function channels(id) {
  const out = [];
  if (id === 'wechat' && wechatReady()) out.push('api');
  if (bridge.connected) out.push('extension');
  return out;
}

const formsOf = id => bridge.browserPlatforms.find(p => p.id === id)?.forms;
const fitsNote = limit => info.noteImages > 0 && info.noteImages <= limit.images && info.noteLength <= limit.text;

function activeForm(p) {
  const chosen = pickedForm.get(p.id);
  if (chosen && p.forms[chosen]) return chosen;
  return fitsNote(p.forms.note) ? 'note' : 'article';
}

const effectiveTitle = id => (customTitles.has(id) ? customTitles.get(id) : info.title || '').trim();

function socialProblems(p, form) {
  if (!bridge.browser) return [{ stop: true, text: T('需要安装 Chrome 或 Edge') }];
  const out = [], limit = p.forms[form];
  if (info.coverMissing) out.push({ stop: true, text: T('封面图找不到了，请重新添加') });
  else if (limit.cover && !info.cover) out.push({ stop: true, text: T('长文必须有封面'), action: { label: T('添加封面'), run: pickCover } });
  if (form === 'note' && info.noteImages === 0) {
    out.push({ stop: true, text: T('图文至少要有 1 张图片：在正文插入图片，或添加封面') });
  }
  const titleLen = [...effectiveTitle(p.id)].length;
  if (titleLen > limit.title) out.push({ text: T`标题超出 ${limit.title} 字上限，可点上方标题改短` });
  if (form === 'note' && info.noteImages > limit.images) {
    out.push({ text: T`图片共 ${info.noteImages} 张，最多 ${limit.images} 张，超出部分可能传不上` });
  }
  if (limit.text && info.noteLength > limit.text) {
    out.push({ text: T`正文约 ${info.noteLength} 字，最多 ${limit.text} 字，要在编辑器里删短` });
  }
  const digestLen = [...digest.value.trim()].length;
  if (limit.summary && digestLen > limit.summary) {
    out.push({ text: T`摘要有 ${digestLen} 个字，最多 ${limit.summary} 个，发送时不会填` });
  }
  return out;
}

// What stands in the way of sending the article, or may go wrong.
function problems(id, channel) {
  const out = [];
  if (!channel) {
    out.push({ stop: true, text: id === 'wechat' ? T('填好 AppID 和 AppSecret，或连接浏览器扩展后可用') : T('连接浏览器扩展后可用') });
    return out;
  }
  if (id === 'wechat' && channel === 'api') {
    if (info.coverMissing) out.push({ stop: true, text: T('封面图找不到了，请重新添加') });
    else if (!info.cover) out.push({ stop: true, text: T('公众号必须有封面，先在上面添加') });
    const titleLen = [...effectiveTitle(id)].length;
    if (titleLen > TITLE_LIMIT) out.push({ text: T`标题有 ${titleLen} 个字，公众号接口最多 32 个，可点「专用标题」改短` });
    if (info.words >= WORD_LIMIT) out.push({ text: T`正文约 ${info.words} 字，公众号接口要求少于 2 万字符，可能被拒绝` });
  } else if (id === 'wechat') {
    out.push({ mild: true, text: T('走扩展时，封面和摘要要在公众号编辑器里填') });
  }
  return out;
}

// Where an article stands on a platform.
function standing(id) {
  const all = records.filter(r => r.platform === id), sent = all.find(r => r.status !== 'failed');
  const out = el('div', { className: 'state' });
  if (!sent) {
    out.textContent = all.length ? T`上次没有发成功 · ${when(all[0].createdAt)}` : T('还没有发过');
    if (all.length) out.title = fromServer(all[0].error);
    return out;
  }
  const label = { draft: T('已进草稿箱'), filled: T('已填进编辑器'), published: T('已发布') }[sent.status] || sent.status;
  out.append(`${label} · ${when(sent.createdAt)}`);
  if (sent.contentHash !== app.current?.hash) out.append(' · ', el('span', { className: 'warn', textContent: T('之后有改动') }));
  if (sent.status !== 'published') {
    out.append(button(T('确认已发布'), async () => {
      if (!await confirmPublish(article.id, sent)) return;
      said.delete(id);
      reload();
    }, { className: 'link' }));
  } else if (sent.remoteUrl) {
    out.append(el('a', { href: sent.remoteUrl, target: '_blank', rel: 'noopener', textContent: T('查看文章') }));
  }
  return out;
}

function platformRow(p) {
  const name = fromServer(p.name), [channel, other] = channels(p.id);
  const found = problems(p.id, channel), busy = sending.has(p.id);
  const label = busy ? T('发送中…') : { api: T('发到草稿箱') }[channel] || T('填进编辑器');
  const actions = el('div', { className: 'go' });
  const isWechatAPI = p.id === 'wechat' && channel === 'api';
  const titleText = effectiveTitle(p.id), titleLen = [...titleText].length;
  const customized = customTitles.has(p.id) && titleText !== (info.title || '').trim();
  if (isWechatAPI && !busy) {
    actions.append(button(T('专用标题'), () => {
      if (editingTitle.has(p.id) && !customized && titleLen <= TITLE_LIMIT) editingTitle.delete(p.id);
      else editingTitle.add(p.id);
      draw();
      rows.querySelector(`.pub-row[data-platform="${p.id}"] .pub-custom input`)?.focus();
    }, { className: 'link', title: T('为公众号单独设置短标题，不改原文件') }));
  }
  if (other && !busy) {
    actions.append(button(T('改用扩展'), () => send(p, other), {
      className: 'link', title: T('不用官方接口，由浏览器扩展填进公众号编辑器'),
    }));
  }
  actions.append(channel
    ? button(label, () => send(p, channel), { className: 'primary', disabled: busy || found.some(f => f.stop) })
    : button(T('去设置'), openAccounts));
  const row = el('div', { className: 'pub-row' },
    el('div', { className: 'who' }, el('strong', { textContent: name }), standing(p.id)), actions);
  row.dataset.platform = p.id;
  if (isWechatAPI && (editingTitle.has(p.id) || customized || titleLen > TITLE_LIMIT)) {
    const count = el('span', { className: titleLen > TITLE_LIMIT ? 'over' : '', textContent: `${titleLen} / ${TITLE_LIMIT}` });
    const resetBtn = button(T('恢复'), () => {
      customTitles.delete(p.id);
      editingTitle.delete(p.id);
      draw();
    }, { className: 'link', hidden: !customized });
    const input = el('input', {
      type: 'text',
      value: customTitles.has(p.id) ? customTitles.get(p.id) : (info.title || ''),
      placeholder: T('输入发往公众号的短标题（最多 32 字）'),
      disabled: busy,
    });
    input.oninput = () => {
      const val = input.value;
      if (val.trim() === (info.title || '').trim()) customTitles.delete(p.id);
      else customTitles.set(p.id, val);
      const len = [...effectiveTitle(p.id)].length;
      const isCust = customTitles.has(p.id) && effectiveTitle(p.id) !== (info.title || '').trim();
      count.textContent = `${len} / ${TITLE_LIMIT}`;
      count.className = len > TITLE_LIMIT ? 'over' : '';
      resetBtn.hidden = !isCust;
    };
    row.append(el('div', { className: 'pub-custom' },
      el('div', { className: 'pub-custom-head' },
        el('span', { textContent: T('专用标题（不改原文件）') }),
        el('span', {}, resetBtn, ' ', count)),
      input));
  }
  for (const f of found) {
    row.append(el('div', { className: 'note' + (f.mild || !channel ? '' : f.stop ? ' stop' : ' warn'), textContent: f.text }));
  }
  const s = said.get(p.id);
  if (s) {
    const note = el('div', { className: 'note ' + s.kind, textContent: s.text, role: 'status' });
    if (s.url) note.append(' ', el('a', { href: s.url, target: '_blank', rel: 'noopener', textContent: T('打开公众号后台') }));
    row.append(note);
  }
  return row;
}

function metric(label, value, kind = '', onClick = null, title = '') {
  const node = el(onClick ? 'button' : 'span', {
    className: 'pub-metric' + (kind ? ' ' + kind : ''),
    ...(onClick ? { type: 'button', onclick: onClick } : {}),
    ...(title ? { title } : {}),
  }, label, ' ', el('b', { textContent: value }));
  return node;
}

function socialCard(p) {
  const name = fromServer(p.name), form = activeForm(p), limit = p.forms[form], busy = sending.has(p.id);
  const found = socialProblems(p, form);
  const titleText = effectiveTitle(p.id), titleLen = [...titleText].length;
  const customized = customTitles.has(p.id) && titleText !== (info.title || '').trim();
  const digestLen = [...digest.value.trim()].length;

  const seg = el('div', { className: 'pub-seg', role: 'group', ariaLabel: T('发布方式') },
    ...[['note', T('图文')], ['article', T('长文')]].map(([f, label]) => {
      const b = button(label, () => {
        if (busy || f === form) return;
        pickedForm.set(p.id, f);
        said.delete(p.id);
        drawSocial();
      }, { disabled: busy });
      b.setAttribute('aria-pressed', String(f === form));
      return b;
    }));

  const head = el('div', { className: 'pub-card-head' },
    el('div', { className: 'pub-card-who' }, el('strong', { textContent: name }), standing(p.id)),
    seg);

  const titleBtn = metric(
    T('标题'), `${titleLen}/${limit.title}`,
    titleLen > limit.title ? 'warn' : customized ? 'ok' : '',
    () => {
      if (editingTitle.has(p.id) && !customized && titleLen <= limit.title) editingTitle.delete(p.id);
      else editingTitle.add(p.id);
      drawSocial();
      socialCards.querySelector(`.pub-card[data-platform="${p.id}"] .pub-custom input`)?.focus();
    },
    T('点此自定义该平台专用标题'),
  );

  const metrics = el('div', { className: 'pub-metrics' }, titleBtn);
  metrics.append(metric(
    T('正文'), limit.text ? `${info.noteLength}/${limit.text}` : String(info.noteLength),
    limit.text && info.noteLength > limit.text ? 'warn' : '',
  ));
  metrics.append(metric(
    T('图片'), limit.images ? `${info.noteImages}/${limit.images}` : String(info.noteImages),
    form === 'note' && info.noteImages === 0 ? 'stop'
      : limit.images && info.noteImages > limit.images ? 'warn'
        : form === 'note' && info.noteImages > 0 ? 'ok' : '',
  ));
  if (limit.summary) {
    metrics.append(metric(T('摘要'), `${digestLen}/${limit.summary}`, digestLen > limit.summary ? 'warn' : ''));
  }
  if (limit.cover) {
    const status = info.coverMissing ? [T('丢失'), 'stop'] : !info.cover ? [T('未添'), 'stop'] : [T('已添'), 'ok'];
    metrics.append(metric(T('封面'), status[0], status[1], pickCover, T('添加封面')));
  }

  const card = el('div', { className: 'pub-card' + (busy ? ' sending' : '') }, head, metrics);
  card.dataset.platform = p.id;

  const showCustom = editingTitle.has(p.id) || customized || titleLen > limit.title;
  const notes = el('div', { className: 'pub-notes' });

  const renderNotes = list => {
    notes.replaceChildren();
    if (busy) {
      notes.append(el('div', { className: 'note box', textContent: T('正在打开浏览器并填入内容… 首次发送请在打开的窗口里登录') }));
    } else {
      for (const f of list) {
        const line = el('div', { className: 'note ' + (f.stop ? 'stop' : 'warn'), textContent: f.text });
        if (f.action) line.append(' ', button(f.action.label, f.action.run, { className: 'link' }));
        notes.append(line);
      }
    }
    const s = said.get(p.id);
    if (s) notes.append(el('div', { className: 'note box ' + s.kind, textContent: s.text, role: 'status' }));
  };

  if (showCustom) {
    const count = el('span', { className: titleLen > limit.title ? 'over' : '', textContent: `${titleLen} / ${limit.title}` });
    const resetBtn = button(T('恢复'), () => {
      customTitles.delete(p.id);
      editingTitle.delete(p.id);
      drawSocial();
    }, { className: 'link', hidden: !customized });
    const input = el('input', {
      type: 'text',
      value: customTitles.has(p.id) ? customTitles.get(p.id) : (info.title || ''),
      placeholder: T('输入发往该平台的标题'),
      disabled: busy,
    });
    input.oninput = () => {
      const val = input.value;
      if (val.trim() === (info.title || '').trim()) customTitles.delete(p.id);
      else customTitles.set(p.id, val);
      const len = [...effectiveTitle(p.id)].length;
      const isCust = customTitles.has(p.id) && effectiveTitle(p.id) !== (info.title || '').trim();
      count.textContent = `${len} / ${limit.title}`;
      count.className = len > limit.title ? 'over' : '';
      titleBtn.querySelector('b').textContent = `${len}/${limit.title}`;
      titleBtn.className = 'pub-metric' + (len > limit.title ? ' warn' : isCust ? ' ok' : '');
      resetBtn.hidden = !isCust;
      renderNotes(socialProblems(p, form));
    };
    card.append(el('div', { className: 'pub-custom' },
      el('div', { className: 'pub-custom-head' },
        el('span', { textContent: T('专用标题（不改原文件）') }),
        el('span', {}, resetBtn, ' ', count)),
      input));
  }

  renderNotes(found);
  if (notes.childNodes.length || showCustom) card.append(notes);

  const foot = el('div', { className: 'pub-card-foot' });
  if (!bridge.browser) {
    foot.append(button(T('去设置'), openAccounts, { className: 'setup' }));
  } else {
    const label = busy ? T('发送中…') : form === 'note' ? T('填进图文') : T('填进长文');
    foot.append(button(label, () => send(p, form), {
      className: 'primary',
      disabled: busy || found.some(f => f.stop),
    }));
  }
  card.append(foot);
  return card;
}

function drawSocial() {
  const list = bridge?.browserPlatforms || [];
  socialSec.hidden = !list.length;
  if (!list.length) return;
  browserPill.textContent = bridge.browser || T('未检测到浏览器');
  browserPill.className = 'pill ' + (bridge.browser ? 'ok' : 'bad');
  socialCards.replaceChildren(...list.map(socialCard));
}

function drawCover() {
  const box = $('#pubCover'), shown = info.cover && !info.coverMissing;
  const face = button('', pickCover, { className: 'face', title: shown ? T('更换封面或裁切叠字') : T('添加封面') });
  face.dataset.ratio = coverPreviewRatio;
  if (shown) face.append(el('img', { src: coverURL(article.id, info.cover), alt: '' }));
  else face.innerHTML = icon('image');
  const acts = el('div', { className: 'acts' },
    button(T('素材库 / 做封面'), pickCover),
    button(T('本地上传'), uploadCover));
  if (info.firstImage && info.firstImage !== info.cover) {
    let path = info.firstImage;
    try { path = decodeURIComponent(path); } catch { /* a percent sign of its own */ }
    if (path !== info.cover) acts.append(button(T('用正文第一张图'), () => saveProps({ cover: path })));
  }
  if (info.cover) acts.append(button(T('去掉封面'), () => saveProps({ cover: '' })));
  const about = el('div', { className: 'about' },
    el('div', { className: 'title', textContent: info.title || T('无标题') }), acts);
  if (shown) {
    const ratios = el('div', { className: 'pub-ratios' },
      el('span', { className: 'pub-ratio-lbl', textContent: T('裁切预览') }),
      ...[['16:9', '16:9'], ['2.35:1', T('头条 2.35:1')], ['1:1', T('次条 1:1')], ['3:4', T('小红书 3:4')]].map(([r, lbl]) => {
        const b = button(lbl, () => { coverPreviewRatio = r; drawCover(); });
        b.setAttribute('aria-pressed', String(coverPreviewRatio === r));
        return b;
      }));
    about.append(ratios);
  }
  box.replaceChildren(face, about);
}

function readyTargets() {
  if (!bridge || !info) return [];
  const targets = [];
  const order = p => (p.id === 'wechat' ? 0 : 1);
  for (const p of [...bridge.platforms].sort((a, b) => order(a) - order(b))) {
    const [channel] = channels(p.id);
    if (!channel || sending.has(p.id)) continue;
    if (problems(p.id, channel).some(f => f.stop)) continue;
    targets.push({ p, channel });
  }
  for (const p of (bridge.browserPlatforms || [])) {
    if (!bridge.browser || sending.has(p.id)) continue;
    const form = activeForm(p);
    if (socialProblems(p, form).some(f => f.stop)) continue;
    targets.push({ p, channel: form });
  }
  return targets;
}

function updateSendAll() {
  const ready = readyTargets();
  sendAllBtn.hidden = ready.length < 2 && !batchSending;
  sendAllBtn.disabled = batchSending || sending.size > 0 || ready.length < 2;
  sendAllBtn.textContent = batchSending
    ? T('批量发送中…')
    : T`一键发送到 ${ready.length} 个就绪平台`;
}

function countDigest() {
  const n = [...digest.value.trim()].length;
  const count = $('#pubDigestCount');
  count.textContent = `${n} / ${DIGEST_LIMIT}`;
  count.classList.toggle('over', n > DIGEST_LIMIT);
  if (info && bridge && !socialCards.contains(document.activeElement)) drawSocial();
}
digest.oninput = countDigest;

function draw() {
  drawCover();
  const gone = info.missingImages;
  $('#pubMissing').textContent = gone.length ? T`有 ${gone.length} 张图片找不到，发出去会缺图：${gone.join(T('、'))}` : '';
  // WeChat first: it is the one with the most to get ready.
  const order = p => (p.id === 'wechat' ? 0 : 1);
  rows.replaceChildren(...[...bridge.platforms].sort((a, b) => order(a) - order(b)).map(platformRow));
  drawSocial();
  updateSendAll();
}

// The summary is kept with the article. Saved on the way out rather than
// while typing, so that nothing is redrawn under a click.
async function saveDigest() {
  const summary = digest.value.trim();
  if (!info || summary === info.summary) return true;
  if (!await saveProps({ summary })) return false;
  info.summary = summary;
  return true;
}

async function send(p, channel) {
  const cur = article, name = fromServer(p.name);
  if (sending.has(p.id)) return;
  sending.add(p.id);
  said.delete(p.id);
  draw();
  let result;
  try {
    if (!await saveDigest()) throw new Error(T('摘要没有保存，没有发送'));
    if (channel === 'api') {
      const payload = { digest: digest.value.trim(), theme: app.theme };
      const custom = effectiveTitle(p.id);
      if (customTitles.has(p.id) && custom && custom !== (info.title || '').trim()) payload.title = custom;
      const r = await api('POST', `/posts/${cur.id}/publish/wechat`, payload);
      result = { kind: 'ok', text: T('已进草稿箱，去公众号后台确认后群发'), url: r.remoteUrl };
    } else if (formsOf(p.id)) {
      const payload = { platform: p.id, form: channel };
      const custom = effectiveTitle(p.id);
      if (customTitles.has(p.id) && custom && custom !== (info.title || '').trim()) payload.title = custom;
      const r = await api('POST', `/posts/${cur.id}/publish/browser`, payload);
      const lines = r.notes.map(fromServer);
      if (r.missing.length) lines.unshift(T`有 ${r.missing.length} 张图片没有带上，要在${name}编辑器里手动上传：${r.missing.map(fromServer).join(T('、'))}`);
      result = lines.length ? { kind: 'warn', text: T`已填进${name}编辑器，还有几处要看一下：` + '\n' + lines.join('\n') }
        : { kind: 'ok', text: T`已填进${name}编辑器，检查后自己点发布` };
    } else {
      const r = await api('POST', `/posts/${cur.id}/publish/extension`, { platform: p.id, theme: app.theme });
      result = { kind: 'ok', text: T`已填进${name}编辑器，检查后自己点发布` };
      if (r.missing?.length) {
        result = { kind: 'warn', text: T`有 ${r.missing.length} 张图片没有带上，要在${name}编辑器里手动上传：${r.missing.join(T('、'))}` +
          (r.outdated ? '\n' + T('浏览器扩展是旧版。到 chrome://extensions 重新加载它，下次就能自动上传图片。') : '') };
      }
    }
  } catch (err) {
    result = { kind: 'stop', text: err.message };
  }
  sending.delete(p.id);
  app.refreshList();
  if (article === cur && pubDlg.open) {
    said.set(p.id, result);
    await reload();
  } else {
    toast(`${name}: ${result.text}`);
  }
}

async function openPublish() {
  if (!app.current) { toast(T('先打开一篇文章')); return; }
  if (!await app.flush()) return;
  if (article !== app.current) {
    said.clear();
    pickedForm.clear();
    customTitles.clear();
    editingTitle.clear();
  }
  article = app.current;
  try { await load(); } catch (err) { toast(err.message); return; }
  if (article !== app.current) return;
  digest.value = info.summary;
  countDigest();
  if (!pubDlg.open) pubDlg.showModal();
}

// Goes to the settings and back.
function openAccounts() {
  pubDlg.close();
  settingsDlg.addEventListener('close', openPublish, { once: true });
  app.openSettings('publish');
}

$('#pub').onclick = () => { said.clear(); openPublish(); };
sendAllBtn.onclick = async () => {
  const targets = readyTargets();
  if (targets.length < 2 || batchSending) return;
  batchSending = true;
  updateSendAll();
  for (const { p, channel } of targets) {
    if (!pubDlg.open) break;
    await send(p, channel);
  }
  batchSending = false;
  if (pubDlg.open) draw();
};
$('#pubAccounts').onclick = openAccounts;
$('#pubClose').onclick = () => pubDlg.close();
pubDlg.addEventListener('close', saveDigest);
hooks.addEventListener('props', () => { if (pubDlg.open) reload(); });

// The extension is connected in the browser, which may be another window.
window.addEventListener('focus', () => {
  if (pubDlg.open && !sending.size) reload();
  else if (settingsDlg.open) loadBridge().catch(() => {});
});
