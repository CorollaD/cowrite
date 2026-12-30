// Publishing: the dialog that sends an article out, one row to a platform,
// and the accounts it needs, which are set up on the settings page.

import * as app from './app.js';
import { T, fromServer, locale } from './i18n.js';
import { coverURL, pickCover, saveProps } from './library.js';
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

const pubDlg = $('#pubDialog'), digest = $('#pubDigest'), rows = $('#pubPlatforms');
const TITLE_LIMIT = 32, DIGEST_LIMIT = 120, WORD_LIMIT = 20000;

let article = null;      // the post being published
let info = null;         // what it goes out with
let records = [];        // where it went before, newest first
const said = new Map();  // by platform: what came of sending it just now
const sending = new Set();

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
//
// Platforms filled in by a browser that cowrite runs have a channel to each
// form: pictures with a short text where the article fits that, else a long
// article, which it always is good for.
function channels(id) {
  const out = [];
  const forms = formsOf(id);
  if (forms) return !bridge.browser ? [] : fitsNote(forms.note) ? ['note', 'article'] : ['article'];
  if (id === 'wechat' && wechatReady()) out.push('api');
  if (bridge.connected) out.push('extension');
  return out;
}

const formsOf = id => bridge.browserPlatforms.find(p => p.id === id)?.forms;
const fitsNote = limit => info.noteImages > 0 && info.noteImages <= limit.images && info.noteLength <= limit.text;

function browserProblems(id, channel) {
  if (!channel) return [{ stop: true, text: T('需要安装 Chrome 或 Edge') }];
  const out = [], { note, article: long } = formsOf(id), limit = channel === 'note' ? note : long;
  if (info.coverMissing) out.push({ stop: true, text: T('封面图找不到了，请重新添加') });
  else if (limit.cover && !info.cover) out.push({ stop: true, text: T('文章必须有封面，先在上面添加') });
  if (info.titleLength > limit.title) out.push({ text: T`标题有 ${info.titleLength} 个字，最多 ${limit.title} 个，要在编辑器里改短` });
  const digestLength = [...digest.value.trim()].length;
  if (limit.summary && digestLength > limit.summary) out.push({ text: T`摘要有 ${digestLength} 个字，最多 ${limit.summary} 个，不会填` });
  if (channel === 'article') {
    if (limit.text && info.noteLength > limit.text) out.push({ text: T`正文约 ${info.noteLength} 字，最多 ${limit.text} 字，要在编辑器里删短` });
    if (!fitsNote(note)) out.push({ mild: true, text: T`按长文发。想发图文：要有 1 到 ${note.images} 张图，正文不超过 ${note.text} 字` });
  }
  return out;
}

// What stands in the way of sending the article, or may go wrong.
function problems(id, channel) {
  if (formsOf(id)) return browserProblems(id, channel);
  const out = [];
  if (!channel) {
    out.push({ stop: true, text: id === 'wechat' ? T('填好 AppID 和 AppSecret，或连接浏览器扩展后可用') : T('连接浏览器扩展后可用') });
    return out;
  }
  if (id === 'wechat' && channel === 'api') {
    if (info.coverMissing) out.push({ stop: true, text: T('封面图找不到了，请重新添加') });
    else if (!info.cover) out.push({ stop: true, text: T('公众号必须有封面，先在上面添加') });
    if (info.titleLength > TITLE_LIMIT) out.push({ text: T`标题有 ${info.titleLength} 个字，公众号接口最多 32 个，可能被拒绝` });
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
  const label = busy ? T('发送中…') : { api: T('发到草稿箱'), note: T('填进图文'), article: T('填进长文') }[channel] || T('填进编辑器');
  const actions = el('div', { className: 'go' });
  if (other === 'article' && !busy) {
    actions.append(button(T('改发长文'), () => send(p, other), {
      className: 'link', disabled: problems(p.id, other).some(f => f.stop),
      title: problems(p.id, other).map(f => f.text).join('\n'),
    }));
  } else if (other && !busy) {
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

function drawCover() {
  const box = $('#pubCover'), shown = info.cover && !info.coverMissing;
  const face = button('', pickCover, { className: 'face', title: shown ? T('更换封面') : T('添加封面') });
  if (shown) face.append(el('img', { src: coverURL(article.id, info.cover), alt: '' }));
  else face.innerHTML = icon('image');
  const acts = el('div', { className: 'acts' }, button(shown ? T('更换封面') : T('添加封面'), pickCover));
  if (info.firstImage && info.firstImage !== info.cover) {
    let path = info.firstImage;
    try { path = decodeURIComponent(path); } catch { /* a percent sign of its own */ }
    if (path !== info.cover) acts.append(button(T('用正文第一张图'), () => saveProps({ cover: path })));
  }
  if (info.cover) acts.append(button(T('去掉封面'), () => saveProps({ cover: '' })));
  box.replaceChildren(face, el('div', { className: 'about' },
    el('div', { className: 'title', textContent: info.title || T('无标题') }), acts));
}

function countDigest() {
  const n = [...digest.value.trim()].length;
  const count = $('#pubDigestCount');
  count.textContent = `${n} / ${DIGEST_LIMIT}`;
  count.classList.toggle('over', n > DIGEST_LIMIT);
}
digest.oninput = countDigest;

function draw() {
  drawCover();
  const gone = info.missingImages;
  $('#pubMissing').textContent = gone.length ? T`有 ${gone.length} 张图片找不到，发出去会缺图：${gone.join(T('、'))}` : '';
  // WeChat first: it is the one with the most to get ready.
  const order = p => (p.id === 'wechat' ? 0 : 1);
  rows.replaceChildren(...[...bridge.platforms, ...bridge.browserPlatforms].sort((a, b) => order(a) - order(b)).map(platformRow));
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
      const r = await api('POST', `/posts/${cur.id}/publish/wechat`, { digest: digest.value.trim(), theme: app.theme });
      result = { kind: 'ok', text: T('已进草稿箱，去公众号后台确认后群发'), url: r.remoteUrl };
    } else if (formsOf(p.id)) {
      const r = await api('POST', `/posts/${cur.id}/publish/browser`, { platform: p.id, form: channel });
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
  if (article !== app.current) said.clear();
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
$('#pubAccounts').onclick = openAccounts;
$('#pubClose').onclick = () => pubDlg.close();
pubDlg.addEventListener('close', saveDigest);
hooks.addEventListener('props', () => { if (pubDlg.open) reload(); });

// The extension is connected in the browser, which may be another window.
window.addEventListener('focus', () => {
  if (pubDlg.open && !sending.size) reload();
  else if (settingsDlg.open) loadBridge().catch(() => {});
});
