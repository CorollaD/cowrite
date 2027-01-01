// Publishing: the dialog that sends an article out, one row to a platform,
// and the accounts it needs, which are set up on the settings page.

import * as app from './app.js';
import { T, fromServer, locale } from './i18n.js';
import { STAGES, coverURL, pickCover, saveProps, setStage, showBoard, uploadCover } from './library.js';
import { el, icon, showMenu } from './ui.js';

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

let browserInfo = null;

async function loadBrowser() {
  browserInfo = await api('GET', '/publish/browser');
  const browser = $('#browserState');
  browser.textContent = browserInfo.browser || T('没有找到');
  browser.className = 'pill ' + (browserInfo.browser ? 'ok' : 'bad');
}

const settingsDlg = $('#aiDialog');
hooks.addEventListener('settings', async () => {
  try {
    await Promise.all([loadAccounts(), loadBrowser()]);
  } catch (err) { toast(T('读取设置失败：') + err.message); }
});
settingsDlg.addEventListener('close', () => { wxSecret.value = ''; });

// ---- 发布弹窗（发布看板视图） -------------------------------------------

const pubDlg = $('#pubDialog'), digest = $('#pubDigest'),
      boardList = $('#pubBoardList'), sendAllBtn = $('#pubSendAll'),
      heroTitle = $('#pubHeroTitle'), stageBadge = $('#pubStageBadge'),
      stageText = $('#pubStageText'), prepEl = $('#pubPrep'), prepState = $('#pubPrepState');
const TITLE_LIMIT = 32, DIGEST_LIMIT = 120, WORD_LIMIT = 20000;

const STAGE_NAMES = { draft: T('草稿'), ready: T('待发布'), sent: T('待确认'), published: T('已发布') };
const MANUAL_PLATFORMS = [
  { id: 'zhihu', glyph: '知', name: T('知乎'), url: 'https://zhuanlan.zhihu.com/write', openLabel: T('打开知乎写作') },
  { id: 'juejin', glyph: '掘', name: T('掘金'), url: 'https://juejin.cn/editor/drafts/new', openLabel: T('打开掘金写作') },
];

let article = null;        // the post being published
let info = null;           // what it goes out with
let records = [];          // where it went before, newest first
const said = new Map();    // by platform: what came of sending it just now
const sending = new Set();
const pickedForm = new Map();   // by browser platform: chosen 'note' or 'article'
const customTitles = new Map(); // by platform: custom title override
const editingTitle = new Set(); // by platform: custom title input open
const expanded = new Set();     // platform IDs expanded in the board list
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
    api('GET', `/posts/${cur.id}/publish`), api('GET', `/posts/${cur.id}/publishes`), loadAccounts(), loadBrowser(),
  ]);
  if (article !== cur) return;
  info = i;
  records = r;
  draw();
}

function reload() {
  return load().catch(err => toast(err.message));
}

const API_PLATFORMS = [{ id: 'wechat', glyph: '微', name: T('微信公众号') }];
const SOCIAL_GLYPHS = { xiaohongshu: '红', douyin: '抖' };

const formsOf = id => browserInfo?.browserPlatforms?.find(p => p.id === id)?.forms;
const fitsNote = limit => info.noteImages > 0 && info.noteImages <= limit.images && info.noteLength <= limit.text;

function activeForm(p) {
  const chosen = pickedForm.get(p.id);
  if (chosen && p.forms[chosen]) return chosen;
  return fitsNote(p.forms.note) ? 'note' : 'article';
}

const effectiveTitle = id => (customTitles.has(id) ? customTitles.get(id) : info.title || '').trim();

function socialProblems(p, form) {
  if (!browserInfo?.browser) return [{ stop: true, text: T('需要安装 Chrome 或 Edge') }];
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
function problems(id) {
  const out = [];
  if (!wechatReady()) {
    out.push({ stop: true, text: T('填好 AppID 和 AppSecret 后可用') });
    return out;
  }
  if (info.coverMissing) out.push({ stop: true, text: T('封面图找不到了，请重新添加') });
  else if (!info.cover) out.push({ stop: true, text: T('公众号必须有封面，先在上面添加') });
  const titleLen = [...effectiveTitle(id)].length;
  if (titleLen > TITLE_LIMIT) out.push({ text: T`标题有 ${titleLen} 个字，公众号接口最多 32 个，可点「专用标题」改短` });
  if (info.words >= WORD_LIMIT) out.push({ text: T`正文约 ${info.words} 字，公众号接口要求少于 2 万字符，可能被拒绝` });
  return out;
}

function lastSent(id) {
  return records.filter(r => r.platform === id).find(r => r.status !== 'failed');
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

function metric(label, value, kind = '', onClick = null, title = '') {
  return el(onClick ? 'button' : 'span', {
    className: 'pub-metric' + (kind ? ' ' + kind : ''),
    ...(onClick ? { type: 'button', onclick: onClick } : {}),
    ...(title ? { title } : {}),
  }, label, ' ', el('b', { textContent: value }));
}

function boardRow(id, glyph, name, statusLabel, statusKind, bodyNodes) {
  const isOpen = expanded.has(id);
  const item = el('div', { className: 'pub-item' + (isOpen ? ' open' : '') });
  item.dataset.platform = id;

  const right = el('span', { className: 'pub-item-right ' + statusKind });
  right.append(statusLabel);
  right.insertAdjacentHTML('beforeend', icon('check'));

  const glyphEl = el('span', { className: 'pub-icon', textContent: glyph, ariaHidden: 'true' });
  glyphEl.dataset.p = id;

  const head = el('button', { type: 'button', className: 'pub-item-head' },
    glyphEl,
    el('div', { className: 'pub-item-main' }, el('div', { className: 'pub-item-name', textContent: name })),
    right);
  head.setAttribute('aria-expanded', String(isOpen));
  head.onclick = () => {
    if (expanded.has(id)) expanded.delete(id);
    else expanded.add(id);
    drawBoardList();
  };

  const body = el('div', { className: 'pub-item-body', hidden: !isOpen }, ...bodyNodes);
  item.append(head, body);
  return item;
}

function wechatBoardRow(p) {
  const ready = wechatReady(), found = problems(p.id), busy = sending.has(p.id);
  const sent = lastSent(p.id);
  const canSend = ready && !found.some(f => f.stop);
  let statusLabel = canSend ? T('准备就绪') : T('查看方式');
  let statusKind = canSend ? 'ready' : 'guide';
  if (busy) { statusLabel = T('发送中…'); statusKind = 'ready'; }
  else if (sent?.status === 'published') { statusLabel = T('已发布'); statusKind = 'sent'; }
  else if (sent?.status === 'draft') { statusLabel = T('已进草稿箱'); statusKind = 'sent'; }

  const body = [standing(p.id)];
  const titleText = effectiveTitle(p.id), titleLen = [...titleText].length;
  const customized = customTitles.has(p.id) && titleText !== (info.title || '').trim();

  if (ready && (editingTitle.has(p.id) || customized || titleLen > TITLE_LIMIT)) {
    const count = el('span', { className: titleLen > TITLE_LIMIT ? 'over' : '', textContent: `${titleLen} / ${TITLE_LIMIT}` });
    const resetBtn = button(T('恢复'), () => {
      customTitles.delete(p.id);
      editingTitle.delete(p.id);
      drawBoardList();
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
    body.push(el('div', { className: 'pub-custom' },
      el('div', { className: 'pub-custom-head' },
        el('span', { textContent: T('专用标题（不改原文件）') }),
        el('span', {}, resetBtn, ' ', count)),
      input));
  }

  for (const f of found) {
    const line = el('div', { className: 'note' + (!ready ? '' : f.stop ? ' stop' : ' warn'), textContent: f.text });
    if (ready && !info.cover && f.stop) {
      line.append(' ', button(T('添加封面'), pickCover, { className: 'link' }));
    }
    body.push(line);
  }
  const s = said.get(p.id);
  if (s) {
    const note = el('div', { className: 'note box ' + s.kind, textContent: s.text, role: 'status' });
    if (s.url) note.append(' ', el('a', { href: s.url, target: '_blank', rel: 'noopener', textContent: T('打开公众号后台') }));
    body.push(note);
  }

  const bar = el('div', { className: 'pub-item-bar' });
  if (ready) {
    bar.append(button(busy ? T('发送中…') : T('发到草稿箱'), () => send(p, 'api'), {
      className: 'primary', disabled: busy || !canSend,
    }));
    if (!busy) {
      bar.append(button(T('专用标题'), () => {
        if (editingTitle.has(p.id) && !customized && titleLen <= TITLE_LIMIT) editingTitle.delete(p.id);
        else editingTitle.add(p.id);
        drawBoardList();
        boardList.querySelector(`.pub-item[data-platform="${p.id}"] .pub-custom input`)?.focus();
      }, { title: T('为公众号单独设置短标题，不改原文件') }));
    }
  } else {
    bar.append(button(T('去设置'), openAccounts));
  }
  bar.append(button(T('复制到公众号'), () => { pubDlg.close(); $('#copy').click(); }));
  body.push(bar);

  return boardRow(p.id, p.glyph, p.name, statusLabel, statusKind, body);
}

function socialBoardRow(p) {
  const name = fromServer(p.name), form = activeForm(p), limit = p.forms[form], busy = sending.has(p.id);
  const found = socialProblems(p, form), sent = lastSent(p.id);
  const canSend = Boolean(browserInfo?.browser) && !found.some(f => f.stop);
  let statusLabel = canSend ? T('准备就绪') : T('查看方式');
  let statusKind = canSend ? 'ready' : 'guide';
  if (busy) { statusLabel = T('发送中…'); statusKind = 'ready'; }
  else if (sent?.status === 'published') { statusLabel = T('已发布'); statusKind = 'sent'; }
  else if (sent?.status === 'filled') { statusLabel = T('已填进编辑器'); statusKind = 'sent'; }

  const titleText = effectiveTitle(p.id), titleLen = [...titleText].length;
  const customized = customTitles.has(p.id) && titleText !== (info.title || '').trim();
  const digestLen = [...digest.value.trim()].length;

  const seg = el('div', { className: 'pub-seg', role: 'group' },
    ...[['note', T('图文')], ['article', T('长文')]].map(([f, label]) => {
      const b = button(label, () => {
        if (busy || f === form) return;
        pickedForm.set(p.id, f);
        said.delete(p.id);
        drawBoardList();
      }, { disabled: busy });
      b.setAttribute('aria-pressed', String(f === form));
      return b;
    }));
  seg.setAttribute('aria-label', T('发布方式'));

  const titleBtn = metric(
    T('标题'), `${titleLen}/${limit.title}`,
    titleLen > limit.title ? 'warn' : customized ? 'ok' : '',
    () => {
      if (editingTitle.has(p.id) && !customized && titleLen <= limit.title) editingTitle.delete(p.id);
      else editingTitle.add(p.id);
      drawBoardList();
      boardList.querySelector(`.pub-item[data-platform="${p.id}"] .pub-custom input`)?.focus();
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

  const body = [
    el('div', { className: 'pub-item-bar' }, standing(p.id), seg),
    metrics,
  ];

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

  if (editingTitle.has(p.id) || customized || titleLen > limit.title) {
    const count = el('span', { className: titleLen > limit.title ? 'over' : '', textContent: `${titleLen} / ${limit.title}` });
    const resetBtn = button(T('恢复'), () => {
      customTitles.delete(p.id);
      editingTitle.delete(p.id);
      drawBoardList();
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
    body.push(el('div', { className: 'pub-custom' },
      el('div', { className: 'pub-custom-head' },
        el('span', { textContent: T('专用标题（不改原文件）') }),
        el('span', {}, resetBtn, ' ', count)),
      input));
  }

  renderNotes(found);
  if (notes.childNodes.length) body.push(notes);

  const bar = el('div', { className: 'pub-item-bar' });
  if (!browserInfo?.browser) {
    bar.append(button(T('去设置'), openAccounts));
  } else {
    const label = busy ? T('发送中…') : form === 'note' ? T('填进图文') : T('填进长文');
    bar.append(button(label, () => send(p, form), { className: 'primary', disabled: busy || !canSend }));
  }
  body.push(bar);

  return boardRow(p.id, SOCIAL_GLYPHS[p.id] || name[0], name, statusLabel, statusKind, body);
}

function manualBoardRow(m) {
  const sent = lastSent(m.id);
  const statusLabel = sent?.status === 'published' ? T('已发布') : T('查看方式');
  const statusKind = sent?.status === 'published' ? 'sent' : 'guide';
  const body = [
    el('div', { className: 'note', textContent: T('复制正文 Markdown 后，在平台编辑器里直接粘贴发布。') }),
    el('div', { className: 'pub-item-bar' },
      button(T('复制 Markdown'), async () => {
        try {
          await app.syncRichToEditor();
          await navigator.clipboard.writeText(app.editor.value);
          toast(T('已复制到剪贴板'));
        } catch { toast(T('复制失败')); }
      }, { className: 'primary' }),
      el('a', { href: m.url, target: '_blank', rel: 'noopener', textContent: m.openLabel })),
  ];
  return boardRow(m.id, m.glyph, m.name, statusLabel, statusKind, body);
}

function drawBoardList() {
  const items = [
    ...API_PLATFORMS.map(wechatBoardRow),
    ...(browserInfo?.browserPlatforms || []).map(socialBoardRow),
    ...MANUAL_PLATFORMS.map(manualBoardRow),
  ];
  boardList.replaceChildren(...items);
  updateSendAll();
}

function drawCover() {
  const box = $('#pubCover'), shown = info.cover && !info.coverMissing;
  const face = button('', pickCover, { className: 'face', title: shown ? T('更换封面或裁切叠字') : T('添加封面') });
  face.dataset.ratio = coverPreviewRatio;
  if (shown) face.append(el('img', { src: coverURL(article.id, info.cover), alt: '' }));
  else face.innerHTML = icon('image');
  const acts = el('div', { className: 'acts' },
    button(T('素材库 / 做封面'), pickCover),
    button(T('本地上传'), uploadCover, { className: 'picks-file' }));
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

  const dLen = [...digest.value.trim()].length;
  prepState.textContent = info.coverMissing
    ? T('封面丢失')
    : shown
      ? (dLen ? T`已设封面 · 摘要 ${dLen} 字` : T('已设封面'))
      : T('待添加封面');
  prepState.className = 'pub-prep-state' + (!shown ? ' warn' : '');
}

function readyTargets() {
  if (!browserInfo || !info) return [];
  const targets = [];
  for (const p of API_PLATFORMS) {
    if (!wechatReady() || sending.has(p.id)) continue;
    if (problems(p.id).some(f => f.stop)) continue;
    targets.push({ p, channel: 'api' });
  }
  for (const p of (browserInfo.browserPlatforms || [])) {
    if (!browserInfo.browser || sending.has(p.id)) continue;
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
  if (info && browserInfo && !boardList.contains(document.activeElement)) {
    drawCover();
    drawBoardList();
  }
}
digest.oninput = countDigest;

function draw() {
  heroTitle.textContent = info.title || T('无标题');
  const postMeta = (app.allPosts || []).find(p => p.id === article?.id);
  const st = postMeta?.stage || 'draft';
  stageBadge.dataset.stage = st;
  stageText.textContent = STAGE_NAMES[st] || STAGE_NAMES.draft;

  drawCover();
  const gone = info.missingImages;
  $('#pubMissing').textContent = gone.length ? T`有 ${gone.length} 张图片找不到，发出去会缺图：${gone.join(T('、'))}` : '';
  drawBoardList();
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
  expanded.add(p.id);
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
    expanded.clear();
  }
  article = app.current;
  try { await load(); } catch (err) { toast(err.message); return; }
  if (article !== app.current) return;
  digest.value = info.summary;
  if (prepEl) prepEl.open = Boolean(info.coverMissing);
  countDigest();
  if (!pubDlg.open) pubDlg.showModal();
}

// Goes to the settings and back.
function openAccounts() {
  pubDlg.close();
  settingsDlg.addEventListener('close', openPublish, { once: true });
  app.openSettings('publish');
}

stageBadge.onclick = e => {
  const postMeta = (app.allPosts || []).find(p => p.id === article?.id);
  if (!postMeta) return;
  showMenu(e.currentTarget.getBoundingClientRect(), [
    ...STAGES.map(([s, label]) => ({
      label: (postMeta.stage === s ? '✓ ' : '') + label,
      icon: 'board',
      run: async () => { await setStage(postMeta, s); draw(); },
    })),
    null,
    { label: T('查看全部文章看板…'), icon: 'board', run: () => { pubDlg.close(); showBoard(); } },
  ]);
};

$('#pub').onclick = () => { said.clear(); openPublish(); };
sendAllBtn.onclick = async () => {
  const targets = readyTargets();
  if (targets.length < 2 || batchSending) return;
  const cur = article;
  batchSending = true;
  updateSendAll();
  for (const { p, channel } of targets) {
    // Closed meanwhile, or opened again for another article.
    if (!pubDlg.open || article !== cur) break;
    await send(p, channel);
  }
  batchSending = false;
  if (pubDlg.open) draw();
};
$('#pubAccounts').onclick = openAccounts;
$('#pubClose').onclick = () => pubDlg.close();
pubDlg.addEventListener('click', e => { if (e.target === pubDlg && !sending.size) pubDlg.close(); });
pubDlg.addEventListener('close', saveDigest);
hooks.addEventListener('props', () => { if (pubDlg.open) reload(); });

// Refresh browser availability when returning to this window.
window.addEventListener('focus', () => {
  if (pubDlg.open && !sending.size) reload();
  else if (settingsDlg.open) loadBrowser().catch(() => {});
});
