// Tools at the place of writing: the slash menu, the bubble over selected
// text, the contents of the page, and the handle for moving blocks in rich text.

import * as app from './app.js';
import { apply, applyTo, copyInstead } from './aiedit.js';
import { openArrange } from './arrange.js';
import { renderDiff } from './diff.js';
import { T, fromServer } from './i18n.js';
import { caretIn, changeRich } from './rich.js';
import { el, icon, inFence, isMod, place, showMenu, toggleSetting, widthHandle } from './ui.js';

const { $, api, hooks, editor, richEl, toast, formatCommand } = app;
const view = editor.view;
const isRich = () => app.mode === 'rich';

const aiReady = () => Boolean(app.aiCfg?.baseURL && app.aiCfg?.model);

// ---- 斜杠菜单 -----------------------------------------------------------

const slash = $('#slash');
let skills = [];
async function loadSkills() {
  try { skills = (await api('GET', '/skills')).skills.filter(s => !s.error); } catch { /* none to offer */ }
}
loadSkills();
$('#aiDialog').addEventListener('close', loadSkills);

const mdInsert = (text, from, len) => {
  const { state } = view, line = state.doc.lineAt(state.selection.main.head);
  const start = line.from + from;
  view.dispatch({
    changes: { from: line.from, to: line.to, insert: text },
    selection: { anchor: start, head: start + len },
    userEvent: 'input',
  });
  view.focus();
};

const pickImage = el('input', { type: 'file', accept: 'image/*', multiple: true });
pickImage.onchange = () => {
  const files = [...pickImage.files];
  pickImage.value = '';
  if (!files.length) return;
  if (isRich()) app.restoreRich();
  app.insertImages(files);
};

const fmt = (...args) => () => formatCommand(...args);
const LEVELS = [1, 2, 3, 4, 5, 6];
const BLOCKS = [
  ...LEVELS.map(n => [T`标题 ${n}`, 'heading', `h${n} biaoti bt ${n}`, fmt('block', 'h' + n)]),
  [T('无序列表'), 'ul', 'ul list liebiao lb wuxu', fmt('ul')],
  [T('有序列表'), 'ol', 'ol list liebiao lb youxu', fmt('ol')],
  [T('待办列表'), 'check', 'todo task daiban db', fmt('todo')],
  [T('引用'), 'quote', 'quote yinyong yy', fmt('quote')],
  [T('代码块'), 'codeblock', 'code daima dm', fmt('codeblock')],
  [T('表格'), 'table', 'table biaoge bg', fmt('table')],
  [T('分割线'), 'hr', 'hr line fengexian fgx', fmt('hr')],
  [T('公式'), 'math', 'math gongshi gs latex', () => mdInsert('$$\nE = mc^2\n$$', 3, 8), 'md'],
  [T('图片'), 'image', 'image img tupian tp', () => pickImage.click()],
  [T('从素材库插图'), 'image', 'material sucai image img tupian tp', () => hooks.dispatchEvent(new Event('pick-body-image'))],
  [T('链接'), 'link', 'link lianjie lj', fmt('link')],
];

function slashItems(q) {
  const inCell = isRich() && app.inRichCell();
  const raw = q.trim();
  const items = [
    { group: 'AI', label: T('问 AI…'), icon: 'spark', keys: 'ai ask write xie wen 对话 生成 提问',
      run: rect => openAIBox({ rect }) },
    ...BLOCKS.filter(b => (b[4] !== 'md' || !isRich()) && (!inCell || ['image', 'link'].includes(b[1])))
      .map(([label, ic, keys, run]) => ({ group: T('插入'), label, icon: ic, keys, run })),
  ];
  if (aiReady()) {
    items.push(
      { group: 'AI', label: T('续写'), icon: 'spark', keys: 'ai continue xuxie xx', run: () => app.runCommand('continue') },
      { group: 'AI', label: T('润色全文'), icon: 'spark', keys: 'ai polish runse rs', run: () => app.runCommand('polish') },
      { group: 'AI', label: T('起标题'), icon: 'spark', keys: 'ai title biaoti qbt', run: () => app.runCommand('title') },
      { group: 'AI', label: T('编排图片'), icon: 'image', keys: 'ai image arrange bianpai tupian bp tp 排图', run: openArrange },
      { group: 'AI', label: T('写摘要'), icon: 'spark', keys: 'ai summary zhaiyao zy', run: () => app.runCommand('summary') },
      ...skills.map(s => ({
        group: T('Skill（润色全文）'), label: s.name, icon: 'brush', keys: 'skill ' + (s.description || ''),
        run: () => app.runCommand('polish', { skill: s.name }),
      })));
  }
  const low = raw.toLowerCase();
  const matched = items.filter(i => !low || i.label.toLowerCase().includes(low) ||
    i.keys.toLowerCase().split(/\s+/).some(k => k.startsWith(low)));
  if (raw && !matched.length) {
    matched.push({
      group: 'AI',
      label: T`让 AI 写「${raw}」`,
      icon: 'spark',
      keys: '',
      run: rect => openAIBox({ rect, prompt: raw }),
    });
  }
  return matched;
}

// What was typed after a slash that starts a line. The Chinese keyboard
// gives 、 for the same key. Ignore // so code-style comments do not pop up.
const SLASH = /^\s*[/、](?![/、])([^\n]{0,60})$/;

function slashQuery() {
  if (!app.current) return null;
  if (!isRich()) {
    const { state } = view, { main } = state.selection;
    if (!main.empty) return null;
    const line = state.doc.lineAt(main.head);
    const m = state.sliceDoc(line.from, main.head).match(SLASH);
    if (!m || main.head !== line.to) return null;
    if (m[1].length > 0 && !m[1].trim()) return null;
    // Inside a code block a slash is only a slash.
    if (inFence(state.doc, line.number)) return null;
    return { q: m[1], length: m[1].length + 1, rect: view.coordsAtPos(main.head) };
  }
  const sel = getSelection();
  if (!sel.isCollapsed || !richEl.contains(sel.anchorNode)) return null;
  const at = sel.anchorNode.nodeType === Node.TEXT_NODE ? sel.anchorNode.parentElement : sel.anchorNode;
  if (at.closest('pre, code')) return null;
  const block = at.closest('p, div, li, h1, h2, h3, h4, h5, h6, blockquote, td, th') || richEl;
  const before = document.createRange();
  before.setStart(block, 0);
  before.setEnd(sel.anchorNode, sel.anchorOffset);
  const m = before.toString().match(SLASH);
  if (!m || !before.toString().trim()) return null;
  if (m[1].length > 0 && !m[1].trim()) return null;
  const caret = sel.getRangeAt(0).cloneRange();
  const rect = caret.getClientRects()[0] || block.getBoundingClientRect();
  return { q: m[1], length: Array.from(m[1]).length + 1, rect };
}

let slashRows = [], slashAt = 0, slashDismissed = false;

function closeSlash() { slash.hidden = true; slashRows = []; }

function updateSlash() {
  const found = slashQuery();
  if (!found) { slashDismissed = false; closeSlash(); return; }
  if (slashDismissed) return;
  slashRows = slashItems(found.q);
  if (!slashRows.length || !found.rect) { closeSlash(); return; }
  slashAt = 0;
  let group = '';
  const rows = [];
  slashRows.forEach((item, i) => {
    if (item.group !== group) {
      group = item.group;
      rows.push(el('div', { className: 'menu-head', textContent: group }));
    }
    const b = el('button', { type: 'button' });
    b.innerHTML = icon(item.icon);
    b.append(item.label);
    b.onclick = () => runSlash(i);
    b.onmousemove = () => { if (slashAt !== i) { slashAt = i; markSlash(false); } };
    rows.push(b);
  });
  slash.replaceChildren(...rows);
  slash.hidden = false;
  slash.scrollTop = 0;
  place(slash, found.rect);
  markSlash();
}

function markSlash(scroll = true) {
  slash.querySelectorAll('button').forEach((b, i) => {
    b.classList.toggle('on', i === slashAt);
    if (i === slashAt && scroll) b.scrollIntoView({ block: 'nearest' });
  });
}

function runSlash(i) {
  const item = slashRows[i], found = slashQuery();
  closeSlash();
  if (!item || !found) return;
  if (isRich()) {
    const sel = getSelection();
    for (let n = 0; n < found.length; n++) sel.modify('extend', 'backward', 'character');
    app.exec('delete');
    app.setRichRange(sel.getRangeAt(0).cloneRange());
    richEl.dispatchEvent(new Event('input'));
  } else {
    const { head } = view.state.selection.main;
    view.dispatch({ changes: { from: head - found.length, to: head }, userEvent: 'delete' });
  }
  item.run(found.rect);
}

slash.addEventListener('mousedown', e => e.preventDefault());   // keep the caret
// Before the editors see the key.
document.addEventListener('keydown', e => {
  if (slash.hidden || e.isComposing || e.metaKey || e.ctrlKey) return;
  const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
  if (step) {
    slashAt = (slashAt + step + slashRows.length) % slashRows.length;
    markSlash();
  } else if (e.key === 'Enter' || e.key === 'Tab') {
    runSlash(slashAt);
  } else if (e.key === 'Escape') {
    slashDismissed = true;
    closeSlash();
  } else return;
  e.preventDefault();
  e.stopImmediatePropagation();
}, true);

// Opens only on typing; moving the caret can only close it.
let typed = false;
hooks.addEventListener('content', () => { typed = true; });
let frame = 0;
hooks.addEventListener('selection', () => {
  cancelAnimationFrame(frame);
  frame = requestAnimationFrame(() => {
    if (typed) updateSlash();
    else if (!slash.hidden && !slashQuery()) closeSlash();
    typed = false;
    updateBubble();
  });
});
richEl.addEventListener('input', () => { typed = true; hooks.dispatchEvent(new Event('selection')); });

// ---- 内联 AI 对话框（由 / 或 AI 菜单唤醒） --------------------------------

const aiBox = $('#aiBox');
const AI_PROMPTS = [
  [T('接着往下写'), '接着当前内容自然往下写一段'],
  [T('列个提纲'), '根据当前主题列出清晰的文章提纲'],
  [T('写一段总结'), '给当前文章写一段自然有力的总结结尾'],
  [T('头脑风暴'), '围绕当前主题给出 5 个有价值的切入点或观点'],
];

aiBox.innerHTML = `
  <div class="ai-head">
    <span class="ai-badge">${icon('spark')}<span class="ai-title">${T('问 AI')}</span></span>
    <span class="ai-status" role="status"></span>
    <div class="seg ai-view" role="group" aria-label="${T('显示方式')}" hidden>
      <button type="button" data-view="diff" aria-pressed="false">${T('对比')}</button>
      <button type="button" data-view="plain" aria-pressed="true">${T('预览')}</button>
    </div>
    <button type="button" class="icon ai-close" title="${T('关闭（Esc）')}">×</button>
  </div>
  <div class="ai-out" hidden></div>
  <div class="ai-diff diff-box" hidden></div>
  <div class="ai-note" role="status" hidden></div>
  <div class="ai-acts" hidden>
    <button type="button" class="primary" data-act="file" hidden></button>
    <button type="button" class="primary" data-act="insert">${T('插入到光标处')}</button>
    <button type="button" data-act="replace">${T('替换全文')}</button>
    <button type="button" data-act="retry">${T('重新生成')}</button>
    <button type="button" data-act="copy">${T('复制')}</button>
    <button type="button" data-act="stop" hidden>${T('停止')}</button>
  </div>
  <div class="ai-refs" hidden></div>
  <div class="ai-mention menu" role="listbox" hidden></div>
  <div class="ai-prompt">
    <textarea rows="1" placeholder="${T('输入指令（可用 @文件名 引用或修改文件），按回车发送')}" aria-label="${T('向 AI 提问')}"></textarea>
    <button type="button" class="primary ai-send">${T('发送')}</button>
  </div>
  <div class="ai-bar">
    <label>${T('模型')}<select class="ai-model" aria-label="${T('模型')}"></select></label>
    <label>${T('Skill')}<select class="ai-skill" aria-label="${T('写作规范')}"></select></label>
  </div>
  <div class="ai-chips"></div>`;

const aiTitleEl = aiBox.querySelector('.ai-title'),
      aiStatusEl = aiBox.querySelector('.ai-status'),
      aiViewEl = aiBox.querySelector('.ai-view'),
      aiOutEl = aiBox.querySelector('.ai-out'),
      aiDiffEl = aiBox.querySelector('.ai-diff'),
      aiNoteEl = aiBox.querySelector('.ai-note'),
      aiActsEl = aiBox.querySelector('.ai-acts'),
      aiRefsEl = aiBox.querySelector('.ai-refs'),
      aiMentionEl = aiBox.querySelector('.ai-mention'),
      aiPromptEl = aiBox.querySelector('textarea'),
      aiSendBtn = aiBox.querySelector('.ai-send'),
      aiModelSel = aiBox.querySelector('.ai-model'),
      aiSkillSel = aiBox.querySelector('.ai-skill'),
      aiChipsEl = aiBox.querySelector('.ai-chips');

aiChipsEl.append(...AI_PROMPTS.map(([label, prompt]) => {
  const b = el('button', { type: 'button', textContent: label });
  b.onclick = () => sendAI(prompt);
  return b;
}));

const MENTION_RE = /(^|[\s，。；：、！？（(【\[])@([^\s@]{0,40})$/;
const MENTION_TOKEN_RE = /(?:^|[\s，。；：、！？（(【\[])@([^\s@，。；：！？（(【\])）】]+)/g;
const MAX_REF_CHARS = 24000;

let aiAnchor = null, aiRect = null, aiStream = null, aiJobId = null;
let aiState = 'idle';   // 'idle' | 'running' | 'done' | 'partial'
let aiLastPrompt = '', aiLastCmd = 'ask', aiLastBase = '', aiLastRefs = [];
let aiMentioned = [];   // [{ id, title, path }] picked or resolved via @
let aiLoadedRefs = [];  // [{ id, title, path, body, hash, truncated }] sent in current session
let aiViewMode = 'plain'; // 'diff' | 'plain'
let aiFollowBase = null;  // original text when continuing a rewrite from #result
let aiDoc = '';           // the article when it was asked about
let aiSaid = '';          // everything asked for about the result there is
let mentionRows = [], mentionAt = 0;

function syncAIControls() {
  const curModel = app.aiCfg?.model || '';
  const provider = (app.providers || []).find(p => p.id === app.aiCfg?.providerId);
  const models = [...new Set([curModel, ...(provider?.models || [])].filter(Boolean))];
  const prevModel = aiModelSel.value;
  aiModelSel.replaceChildren(...models.map(m => el('option', { value: m, textContent: m })));
  aiModelSel.value = models.includes(prevModel) ? prevModel : curModel;
  aiModelSel.disabled = !models.length;

  const prevSkill = aiSkillSel.value;
  aiSkillSel.replaceChildren(
    el('option', { value: '__default__', textContent: T('默认启用') }),
    el('option', { value: '__none__', textContent: T('不使用') }),
    ...skills.map(s => el('option', { value: s.name, textContent: s.name })),
  );
  aiSkillSel.value = [...aiSkillSel.options].some(o => o.value === prevSkill) ? prevSkill : '__default__';
}

function aiCompareSource() {
  if (aiLoadedRefs.length === 1 && !aiLoadedRefs[0].truncated) return aiLoadedRefs[0].body;
  if (aiFollowBase !== null) return aiFollowBase;
  if (editor.value.trim()) return editor.value;
  return null;
}

aiViewEl.addEventListener('click', e => {
  const b = e.target.closest('button[data-view]');
  if (!b) return;
  aiViewMode = b.dataset.view;
  syncAIBoxUI(aiNoteEl.textContent);
});

const postStem = path => (path || '').split(/[\\/]/).pop().replace(/\.md$/i, '');
const postLabel = p => p.title || postStem(p.path) || T('无标题');

function renderAIRefs() {
  const shown = aiMentioned.length ? aiMentioned : aiLoadedRefs;
  aiRefsEl.hidden = !shown.length;
  aiRefsEl.replaceChildren(...shown.map(r => {
    const chip = el('span', { className: 'ai-ref-chip' }, '@' + r.title);
    if (aiState !== 'running') {
      const x = el('button', { type: 'button', textContent: '×', title: T('移除引用') });
      x.onclick = () => {
        aiMentioned = aiMentioned.filter(m => m.id !== r.id);
        aiLoadedRefs = aiLoadedRefs.filter(m => m.id !== r.id);
        renderAIRefs();
        syncAIBoxUI(aiNoteEl.textContent);
      };
      chip.append(x);
    }
    return chip;
  }));
}

function mentionQuery() {
  const pos = aiPromptEl.selectionStart ?? aiPromptEl.value.length;
  const before = aiPromptEl.value.slice(0, pos);
  const m = before.match(MENTION_RE);
  if (!m) return null;
  return { q: m[2], start: pos - m[2].length - 1, end: pos };
}

function matchMentionPosts(q) {
  const low = q.trim().toLowerCase();
  const list = app.allPosts || [];
  const scored = [];
  for (const p of list) {
    const label = postLabel(p), stem = postStem(p.path), path = p.path || '';
    const ll = label.toLowerCase(), sl = stem.toLowerCase(), pl = path.toLowerCase();
    let score = 0;
    if (!low) score = p.id === app.current?.id ? 4 : 1;
    else if (ll === low || sl === low) score = 5;
    else if (ll.startsWith(low) || sl.startsWith(low)) score = 4;
    else if (ll.includes(low) || sl.includes(low)) score = 3;
    else if (pl.includes(low)) score = 2;
    if (score) scored.push({ p, label, score });
  }
  scored.sort((a, b) => b.score - a.score);
  return scored.slice(0, 12);
}

function closeMention() {
  aiMentionEl.hidden = true;
  mentionRows = [];
}

function markMention(scroll = true) {
  aiMentionEl.querySelectorAll('button').forEach((b, i) => {
    b.classList.toggle('on', i === mentionAt);
    if (i === mentionAt && scroll) b.scrollIntoView({ block: 'nearest' });
  });
}

function updateMention() {
  const found = mentionQuery();
  if (!found || aiState === 'running') { closeMention(); return; }
  mentionRows = matchMentionPosts(found.q);
  if (!mentionRows.length) { closeMention(); return; }
  mentionAt = 0;
  aiMentionEl.replaceChildren(...mentionRows.map(({ p, label }, i) => {
    const sub = p.id === app.current?.id ? T('当前文档') : (p.path || '').replace(/^posts\//, '');
    const b = el('button', { type: 'button' });
    b.innerHTML = icon('file');
    b.append(el('span', { className: 'm-name', textContent: label }), el('small', { textContent: sub }));
    b.onclick = () => pickMention(i);
    b.onmousemove = () => { if (mentionAt !== i) { mentionAt = i; markMention(false); } };
    return b;
  }));
  aiMentionEl.hidden = false;
  aiMentionEl.scrollTop = 0;
  markMention();
  placeAIBox();
}

function pickMention(i) {
  const row = mentionRows[i], found = mentionQuery();
  closeMention();
  if (!row || !found) return;
  const { p, label } = row;
  const insert = '@' + label + ' ';
  const v = aiPromptEl.value;
  aiPromptEl.value = v.slice(0, found.start) + insert + v.slice(found.end);
  const caret = found.start + insert.length;
  aiPromptEl.setSelectionRange(caret, caret);
  if (!aiMentioned.some(m => m.id === p.id)) {
    aiMentioned.push({ id: p.id, title: label, path: p.path });
    renderAIRefs();
  }
  fitAIBoxPrompt();
  aiPromptEl.focus();
  placeAIBox();
}

aiMentionEl.addEventListener('mousedown', e => e.preventDefault());

function resolveTypedMentions(text) {
  const list = app.allPosts || [];
  for (const m of text.matchAll(MENTION_TOKEN_RE)) {
    const tok = m[1].trim();
    if (!tok) continue;
    const low = tok.toLowerCase();
    if (aiMentioned.some(r => r.title.toLowerCase() === low || postStem(r.path).toLowerCase() === low)) continue;
    let found = list.find(p => postLabel(p).toLowerCase() === low || postStem(p.path).toLowerCase() === low ||
      (p.path || '').split(/[\\/]/).pop().toLowerCase() === low);
    if (!found) {
      const partial = list.filter(p => postLabel(p).toLowerCase().includes(low) || postStem(p.path).toLowerCase().includes(low));
      if (partial.length === 1) found = partial[0];
    }
    if (found && !aiMentioned.some(r => r.id === found.id)) {
      aiMentioned.push({ id: found.id, title: postLabel(found), path: found.path });
    }
  }
}

async function loadReferencedPosts(list) {
  const out = [];
  for (const m of list) {
    if (m.id === app.current?.id) {
      const body = editor.value;
      out.push({ id: m.id, title: m.title, path: m.path, body, hash: app.current.hash, truncated: [...body].length > MAX_REF_CHARS });
    } else {
      const p = await api('GET', `/posts/${m.id}`);
      const body = p.body || '';
      out.push({ id: p.id, title: p.title || m.title, path: p.path, body, hash: p.hash, truncated: [...body].length > MAX_REF_CHARS });
    }
  }
  return out;
}

function stopAIBoxStream() {
  if (aiStream) { aiStream.close(); aiStream = null; }
  if (aiJobId) { api('DELETE', `/ai/stream/${aiJobId}`).catch(() => {}); aiJobId = null; }
}

function captureAnchor() {
  if (isRich()) {
    const sel = getSelection();
    if (sel.rangeCount && richEl.contains(sel.anchorNode)) {
      const r = sel.getRangeAt(0).cloneRange();
      const rect = r.getClientRects()[0] || richEl.getBoundingClientRect();
      return { range: r, rect };
    }
    const r = app.selectionScope()?.range || null;
    return { range: r, rect: r?.getClientRects()[0] || richEl.getBoundingClientRect() };
  }
  const start = editor.selectionStart, end = editor.selectionEnd;
  const rect = view.coordsAtPos(end) || view.scrollDOM.getBoundingClientRect();
  return { start, end, rect };
}

function fitAIBoxPrompt() {
  aiPromptEl.style.height = 'auto';
  aiPromptEl.style.height = Math.min(aiPromptEl.scrollHeight, 120) + 'px';
}

function placeAIBox() {
  if (aiBox.hidden) return;
  const pane = (isRich() ? richEl : view.scrollDOM).getBoundingClientRect();
  const rect = aiRect || { left: pane.left + 40, top: pane.top + 48, bottom: pane.top + 48 };
  const w = aiBox.offsetWidth, h = aiBox.offsetHeight;
  const left = Math.max(12, Math.min(rect.left, innerWidth - w - 12));
  const below = rect.bottom + 8, over = rect.top - 8 - h;
  const top = below + h <= innerHeight - 12 ? below : Math.max(12, over >= 12 ? over : innerHeight - h - 12);
  aiBox.style.left = left + 'px';
  aiBox.style.top = top + 'px';
}

function syncAIBoxUI(note = '') {
  const hasOut = Boolean(aiOutEl.textContent);
  const running = aiState === 'running';
  const hasDoc = Boolean(editor.value.trim());
  const singleRef = aiLoadedRefs.length === 1 ? aiLoadedRefs[0] : null;
  const canApplyFile = Boolean(singleRef && !singleRef.truncated && !running && hasOut && aiState === 'done');
  if (singleRef?.truncated && !running && hasOut && !note) {
    note = T`「${singleRef.title}」较长，已省略中间内容，不会直接覆盖原文件。`;
  }

  const compareBase = !running && hasOut && aiState === 'done' ? aiCompareSource() : null;
  const canDiff = compareBase !== null;
  aiViewEl.hidden = !canDiff;
  const showDiff = canDiff && aiViewMode === 'diff';
  aiOutEl.hidden = !hasOut || showDiff;
  aiDiffEl.hidden = !showDiff;
  if (showDiff) {
    aiDiffEl.replaceChildren(renderDiff(compareBase, aiOutEl.textContent));
  }
  for (const b of aiViewEl.querySelectorAll('button')) {
    b.setAttribute('aria-pressed', String(b.dataset.view === (showDiff ? 'diff' : 'plain')));
  }

  aiNoteEl.hidden = !note;
  aiNoteEl.textContent = note;
  aiActsEl.hidden = !running && !hasOut;
  aiChipsEl.hidden = running || hasOut || aiMentioned.length > 0;
  aiSendBtn.disabled = running;
  aiPromptEl.placeholder = hasOut
    ? T('继续告诉 AI 怎么改（例如：再精简一点），按回车')
    : T('输入指令（可用 @文件名 引用或修改文件），按回车发送');

  const btn = act => aiActsEl.querySelector(`[data-act="${act}"]`);
  btn('stop').hidden = !running;
  btn('file').hidden = !canApplyFile;
  if (canApplyFile) btn('file').textContent = T`应用到「${singleRef.title}」`;
  btn('insert').hidden = running || !hasOut;
  btn('insert').textContent = aiFollowBase !== null && !canApplyFile ? T('替换选区') : T('插入到光标处');
  btn('insert').classList.toggle('primary', !canApplyFile);
  btn('replace').hidden = running || !hasOut || !hasDoc || aiState !== 'done' || Boolean(singleRef) || aiFollowBase !== null;
  btn('retry').hidden = running || !aiLastPrompt;
  btn('copy').hidden = running || !hasOut;
  renderAIRefs();
  placeAIBox();
}

function closeAIBox(restoreFocus = false) {
  stopAIBoxStream();
  closeMention();
  aiBox.hidden = true;
  aiAnchor = null;
  aiRect = null;
  aiState = 'idle';
  aiLastPrompt = '';
  aiLastBase = '';
  aiLastRefs = [];
  aiMentioned = [];
  aiLoadedRefs = [];
  aiFollowBase = null;
  aiViewMode = 'plain';
  if (restoreFocus && app.current) {
    if (isRich()) app.restoreRich(); else editor.focus();
  }
}

function openAIBox({ rect, prompt = '', initialOut = '', followBase = null, anchor = null } = {}) {
  if (!app.current) return;
  if (!aiReady()) {
    toast(T('AI 尚未配置，请先在设置里选择模型'));
    app.openSettings('chat');
    return;
  }
  hideBubble();
  closeSlash();
  stopAIBoxStream();
  closeMention();
  const captured = anchor || captureAnchor();
  aiAnchor = captured;
  aiRect = rect || captured.rect;
  aiState = initialOut ? 'done' : 'idle';
  aiLastPrompt = '';
  aiLastCmd = 'ask';
  aiLastBase = '';
  aiLastRefs = [];
  aiMentioned = [];
  aiLoadedRefs = [];
  aiFollowBase = followBase;
  aiSaid = '';
  aiViewMode = followBase !== null ? 'diff' : 'plain';
  aiTitleEl.textContent = T('问 AI');
  aiStatusEl.textContent = '';
  aiOutEl.textContent = initialOut;
  aiDiffEl.replaceChildren();
  aiPromptEl.value = '';
  syncAIControls();
  fitAIBoxPrompt();
  aiBox.hidden = false;
  syncAIBoxUI();
  aiPromptEl.focus();
  if (prompt) sendAI(prompt);
}

async function sendAI(prompt, { retry = false } = {}) {
  const instruction = (prompt ?? aiPromptEl.value).trim();
  if (!instruction || aiState === 'running') return;
  closeMention();
  stopAIBoxStream();

  await app.syncRichToEditor();
  const prevOut = aiOutEl.textContent.trim();
  const hadMentions = aiMentioned.length;
  resolveTypedMentions(instruction);
  const newMentionAdded = aiMentioned.length > hadMentions;
  const cmd = retry ? aiLastCmd : (prevOut && !newMentionAdded ? 'edit' : 'ask');

  let refsToSend = [];
  if (retry) {
    refsToSend = aiLastRefs;
  } else if (cmd === 'ask' && aiMentioned.length) {
    try {
      aiLoadedRefs = await loadReferencedPosts(aiMentioned);
    } catch (err) {
      toast(T('读取引用文件失败：') + err.message);
      return;
    }
    refsToSend = aiLoadedRefs.map(({ title, path, body }) => ({ title, path, body }));
  } else if (cmd === 'ask') {
    aiLoadedRefs = [];
  }

  const baseText = retry ? aiLastBase : (cmd === 'edit' ? prevOut : editor.value);

  if (!retry && cmd === 'ask') aiDoc = editor.value;
  if (!retry) aiSaid = (cmd === 'edit' ? aiSaid + '\n' : '') + instruction;
  aiLastPrompt = instruction;
  aiLastCmd = cmd;
  aiLastBase = baseText;
  aiLastRefs = refsToSend;
  aiPromptEl.value = '';
  fitAIBoxPrompt();
  aiState = 'running';
  aiTitleEl.textContent = T('AI 生成中…');
  aiStatusEl.textContent = '';
  aiOutEl.textContent = '';
  syncAIBoxUI();

  try {
    const payload = {
      command: cmd,
      text: baseText,
      instruction,
      refs: refsToSend.length ? refsToSend : undefined,
      model: aiModelSel.value && aiModelSel.value !== app.aiCfg?.model ? aiModelSel.value : undefined,
    };
    if (aiSkillSel.value === '__none__') payload.skills = [];
    else if (aiSkillSel.value && aiSkillSel.value !== '__default__') payload.skills = [aiSkillSel.value];
    const { jobId } = await api('POST', '/ai/run', payload);
    aiJobId = jobId;
    const es = new EventSource(`/api/ai/stream/${jobId}`);
    aiStream = es;

    es.addEventListener('delta', e => {
      aiOutEl.textContent += JSON.parse(e.data);
      aiOutEl.scrollTop = aiOutEl.scrollHeight;
      if (aiOutEl.hidden) syncAIBoxUI();
    });
    es.addEventListener('reset', () => { aiOutEl.textContent = ''; });
    es.addEventListener('status', e => {
      aiStatusEl.textContent = fromServer(JSON.parse(e.data)) || '';
    });
    es.addEventListener('notice', e => toast(fromServer(JSON.parse(e.data))));
    es.addEventListener('approve', e => app.approveTool(JSON.parse(e.data)));
    es.addEventListener('done', () => {
      es.close(); aiStream = null; aiJobId = null;
      aiState = 'done';
      if (aiLoadedRefs.length === 1 && !aiLoadedRefs[0].truncated) aiViewMode = 'diff';
      aiTitleEl.textContent = T('问 AI');
      aiStatusEl.textContent = '';
      syncAIBoxUI();
      aiPromptEl.focus();
    });
    es.addEventListener('error', e => {
      es.close(); aiStream = null; aiJobId = null;
      const why = e.data ? fromServer(e.data) : T('连接断开');
      aiState = 'partial';
      aiTitleEl.textContent = aiOutEl.textContent ? T('没写完') : T('失败');
      aiStatusEl.textContent = '';
      syncAIBoxUI(why);
    });
  } catch (err) {
    aiState = 'partial';
    aiTitleEl.textContent = T('失败');
    aiStatusEl.textContent = '';
    syncAIBoxUI(err.message);
  }
}

aiBox.querySelector('.ai-close').onclick = () => closeAIBox(true);
aiSendBtn.onclick = () => sendAI();
aiPromptEl.addEventListener('input', () => { fitAIBoxPrompt(); updateMention(); });
aiPromptEl.addEventListener('click', updateMention);
aiPromptEl.addEventListener('keydown', e => {
  if (e.isComposing) return;
  if (!aiMentionEl.hidden) {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (step) {
      e.preventDefault();
      mentionAt = (mentionAt + step + mentionRows.length) % mentionRows.length;
      markMention();
      return;
    }
    if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      pickMention(mentionAt);
      return;
    }
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      closeMention();
      return;
    }
  }
  if (e.key === 'Escape') { e.preventDefault(); closeAIBox(true); return; }
  if (e.key === 'Enter' && isMod(e) && !aiPromptEl.value.trim() && aiState !== 'running' && aiOutEl.textContent) {
    e.preventDefault();
    const fileBtn = aiActsEl.querySelector('[data-act="file"]');
    applyAIBox(!fileBtn.hidden ? 'file' : 'insert');
    return;
  }
  if (e.key === 'Enter' && !e.shiftKey) {
    e.preventDefault();
    sendAI();
  }
});

// If its place has been written in since, a result is copied and the box
// stays open.
async function applyAIBox(how) {
  const out = aiOutEl.textContent;
  if (!out) return;
  const post = app.current, said = aiSaid;
  await app.syncRichToEditor();
  if (!post || app.current !== post || aiOutEl.textContent !== out) return;
  if (how === 'file') {
    const target = aiLoadedRefs[0];
    if (!target || target.truncated) return;
    if (target.id === app.current?.id) {
      if (editor.value !== target.body) return copyInstead(out);
      closeAIBox(false);
      await apply(out, app.replaceDocument, { base: target.body, said, msg: T`已更新「${target.title}」` });
      return;
    }
    const btn = aiActsEl.querySelector('[data-act="file"]');
    btn.disabled = true;
    try {
      await applyTo(target, out, said, T`已更新「${target.title}」`);
      closeAIBox(false);
    } catch (err) {
      if (err.status === 409) {
        toast(T`「${target.title}」在别处被改过，未能覆盖，请重试或复制结果`);
      } else {
        toast(T('保存失败：') + err.message);
      }
    } finally {
      btn.disabled = false;
    }
    return;
  }
  const anchor = aiAnchor, text = editor.value;
  if (how === 'replace' && text !== aiDoc) return copyInstead(out);
  let whole = null;
  if (how === 'insert' && aiFollowBase !== null) {
    if (anchor?.range) {
      if (!isRich() || !richEl.contains(anchor.range.startContainer)) return copyInstead(out);
    } else {
      // An insertion point has nothing in it to compare.
      const { start, end } = anchor || {};
      if (start === undefined || (end > start && text.slice(start, end) !== aiFollowBase)) return copyInstead(out);
      // Rich text has no such places, so there the markdown is changed.
      if (isRich()) whole = text.slice(0, start) + out + text.slice(end);
    }
  }
  const base = how === 'replace' ? aiDoc : aiFollowBase || '';
  closeAIBox(false);
  await apply(out, md => how === 'replace' ? app.replaceDocument(md)
    : whole !== null ? app.replaceDocument(text.slice(0, anchor.start) + md + text.slice(anchor.end))
      : app.applyTextAt(anchor, md), { base, said, msg: how === 'replace' ? T('已替换全文') : undefined });
}

aiActsEl.addEventListener('click', async e => {
  const b = e.target.closest('button[data-act]');
  if (!b) return;
  const act = b.dataset.act;
  if (act === 'stop') {
    stopAIBoxStream();
    aiState = 'partial';
    aiTitleEl.textContent = T('已停止');
    aiStatusEl.textContent = '';
    syncAIBoxUI();
  } else if (act === 'file' || act === 'insert' || act === 'replace') {
    await applyAIBox(act);
  } else if (act === 'retry') {
    sendAI(aiLastPrompt, { retry: true });
  } else if (act === 'copy') {
    try {
      await navigator.clipboard.writeText(aiOutEl.textContent);
      toast(T('已复制到剪贴板'));
    } catch { toast(T('请手动复制上面的内容')); }
  }
});

$('#aiAskBtn').onclick = () => openAIBox();
hooks.addEventListener('ai-followup', e => {
  const { text, base, scope } = e;
  const anchor = scope?.range ? { range: scope.range } : (scope?.start !== undefined ? { start: scope.start, end: scope.end } : null);
  openAIBox({ initialOut: text, followBase: base ?? null, anchor });
});
hooks.addEventListener('opened', () => closeAIBox(false));
hooks.addEventListener('left', () => closeAIBox(false));
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && !aiBox.hidden) { e.preventDefault(); closeAIBox(true); }
});
document.addEventListener('mousedown', e => {
  if (!aiBox.hidden && !aiBox.contains(e.target) && !e.target.closest('#aiAskBtn, #slash') &&
      aiState === 'idle' && !aiOutEl.textContent && !aiPromptEl.value.trim()) {
    closeAIBox(false);
  }
}, true);

// ---- 选中浮条 -----------------------------------------------------------

const bubble = $('#bubble');
const EDITS = [
  [T('润色'), () => app.runCommand('polish')],
  ...[
    [T('精简'), '精简这段文字，去掉重复和空话，保留全部信息点'],
    [T('扩写'), '在不编造事实的前提下，把意思展开说得更充分'],
    [T('更口语'), '改得更口语、更像在跟朋友说话'],
    [T('更正式'), '改得更正式、更书面'],
    [T('改错别字'), '只改正错别字、语病和标点，其他一律不动'],
  ].map(([label, instruction]) => [label, () => app.runCommand('edit', { instruction })]),
];

bubble.innerHTML = `
  <div class="row">
    <button data-ai title="${T('用 AI 修改')}">${icon('spark')}AI</button><span class="sep"></span>
    <button data-pal="palBlock" title="${T('段落样式')}"><span></span>${icon('chevron')}</button><span class="sep"></span>
    <button data-f="bold" title="${T('加粗')}"><b>B</b></button>
    <button data-f="italic" title="${T('斜体')}"><i>I</i></button>
    <button data-f="underline" title="${T('下划线')}"><u>U</u></button>
    <button data-f="strike" title="${T('删除线')}"><s>S</s></button>
    <button data-f="code" title="${T('行内代码')}">${icon('code')}</button>
    <button data-f="link" title="${T('链接（⌘K）')}">${icon('link')}</button>
    <button data-pal="palFont" title="${T('字体')}">${T('字体')}</button>
    <button data-pal="palSize" title="${T('字号')}">${T('字号')}</button>
    <button data-pal="palColor" title="${T('文字颜色')}"><span class="glyph-a">A</span></button>
    <button data-pal="palHilite" title="${T('背景高亮')}">${icon('hilite')}</button>
    <button data-f="quote" title="${T('引用')}">${icon('quote')}</button>
  </div>
  <div class="ai" hidden>
    <div class="row chips"></div>
    <input placeholder="${T('或者说说要怎么改，按回车')}" aria-label="${T('修改要求')}">
  </div>`;
const aiPart = bubble.querySelector('.ai'), aiInput = aiPart.querySelector('input');
aiPart.querySelector('.chips').append(...EDITS.map(([label, run]) => {
  const b = el('button', { type: 'button', textContent: label });
  b.onclick = () => { hideBubble(); run(); };
  return b;
}));

// What the selected paragraph can be turned into: [value, label, mark, command].
const STYLES = [
  ['p', T('正文'), 'T', 'block', 'p'],
  ...LEVELS.map(n => ['h' + n, T`标题 ${n}`, 'H' + n, 'block', 'h' + n]),
  null,
  ['ul', T('无序列表'), icon('ul'), 'ul'],
  ['ol', T('有序列表'), icon('ol'), 'ol'],
  ['codeblock', T('代码块'), icon('codeblock'), 'codeblock'],
];
const styleMenu = $('#palBlock'), styleBtn = bubble.querySelector('[data-pal="palBlock"]');
styleMenu.addEventListener('mousedown', e => e.preventDefault());   // the selection must stay
styleMenu.append(...STYLES.map(s => {
  if (!s) return el('hr');
  const [value, label, mark, ...command] = s;
  const b = el('button', { type: 'button' });
  b.dataset.style = value;
  b.innerHTML = `<span class="mark">${mark}</span>${label}`;
  b.onclick = () => { app.closePalettes(); formatCommand(...command); showStyle(); };
  return b;
}));

// The format bar, shown or not, keeps track of the paragraph at the cursor.
function showStyle() {
  const list = ['ul', 'ol'].find(name => $(`#fmt [data-fmt="${name}"]`).classList.contains('on'));
  const now = list || $('#fmtBlock').value;
  styleBtn.firstChild.textContent = STYLES.find(s => s?.[0] === now)[1];
  for (const b of styleMenu.querySelectorAll('button')) b.setAttribute('aria-pressed', b.dataset.style === now);
}

let mouseDown = false, bubbleDismissed = false;
function hideBubble() {
  if (!bubble.hidden) app.closePalettes();
  bubble.hidden = true;
  aiPart.hidden = true;
}

function selectionRect() {
  if (isRich()) {
    const sel = getSelection();
    if (!sel.rangeCount || !richEl.contains(sel.anchorNode) || !sel.toString().trim()) return null;
    return sel.getRangeAt(0).getBoundingClientRect();
  }
  const { main } = view.state.selection;
  if (!view.hasFocus || main.empty || !view.state.sliceDoc(main.from, main.to).trim()) return null;
  const a = view.coordsAtPos(main.from), z = view.coordsAtPos(main.to);
  if (!a && !z) return null;   // both ends are scrolled away
  const top = (a || z).top, bottom = (z || a).bottom;
  return { left: a?.left ?? z.left, top, bottom };
}

function updateBubble() {
  if (bubble.contains(document.activeElement)) return;
  const rect = app.current && !mouseDown && !app.painter ? selectionRect() : null;
  if (!rect) { bubbleDismissed = false; hideBubble(); return; }
  const pane = (isRich() ? richEl : view.scrollDOM).getBoundingClientRect();
  if (bubbleDismissed || rect.bottom < pane.top || rect.top > pane.bottom) { hideBubble(); return; }
  showStyle();
  bubble.hidden = false;
  placeBubble(rect, pane);
}
const placeBubble = (rect, pane) =>
  place(bubble, { left: rect.left, top: Math.max(rect.top, pane.top + 40), bottom: rect.bottom }, { above: true, gap: 8 });

document.addEventListener('mousedown', e => {
  if (bubble.contains(e.target)) {
    if (e.target !== aiInput) e.preventDefault();   // the selection must stay
    return;
  }
  mouseDown = true;
  if (e.target.closest('.palette')) return;
  hideBubble();
  if (!slash.contains(e.target)) closeSlash();
}, true);
document.addEventListener('mouseup', () => {
  mouseDown = false;
  setTimeout(updateBubble);
}, true);
for (const scroller of [view.scrollDOM, richEl]) {
  scroller.addEventListener('scroll', () => { updateBubble(); closeSlash(); }, { passive: true });
}
addEventListener('resize', () => { hideBubble(); closeSlash(); });
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape' || bubble.hidden) return;
  bubbleDismissed = true;
  hideBubble();
  if (isRich()) app.restoreRich(); else view.focus();
});

bubble.addEventListener('click', e => {
  const b = e.target.closest('button');
  if (!b) return;
  if (b.dataset.f) {
    const [name, arg] = b.dataset.f.split(':');
    formatCommand(name, arg);
  } else if (b.dataset.pal) {
    app.togglePalette(b, $('#' + b.dataset.pal));
  } else if ('ai' in b.dataset && !aiReady()) {
    bubbleDismissed = true;
    hideBubble();
    $('#aiSettings').click();
  } else if ('ai' in b.dataset) {
    const rect = selectionRect();
    aiPart.hidden = !aiPart.hidden;
    // Taller or shorter now, and it should not cover what is selected.
    if (rect) placeBubble(rect, (isRich() ? richEl : view.scrollDOM).getBoundingClientRect());
    if (!aiPart.hidden) aiInput.focus();
  }
});
// With the focus in the box, the browser no longer shows what is selected in
// rich text. CodeMirror does.
aiInput.addEventListener('focus', () => {
  const range = app.selectionScope()?.range;
  if (range) CSS.highlights?.set('cw-held', new Highlight(range));
});
aiInput.addEventListener('blur', () => CSS.highlights?.delete('cw-held'));
aiInput.addEventListener('keydown', e => {
  if (e.key !== 'Enter' || e.isComposing || !aiInput.value.trim()) return;
  e.preventDefault();
  const instruction = aiInput.value.trim();
  aiInput.value = '';
  hideBubble();
  app.runCommand('edit', { instruction });
});

// ---- 本页目录 -----------------------------------------------------------

// The headings of the open page, in a column left of the text. Put away, or
// where there is no room for it, it shows over the text on hovering a button.
const toc = $('#toc'), tocList = $('#tocList'), tocOpen = $('#tocOpen'), tocTitle = $('#tocTitle');
const TOC_MIN = 160, TOC_MAX = 400;
let headings = [], tocTimer = 0, tocWanted = false;
let titled = false;          // whether the first heading is the page's title
let folded = new Set();      // headings whose subheadings are hidden, by key

function readHeadings() {
  if (isRich()) {
    return [...richEl.querySelectorAll('h1, h2, h3, h4, h5, h6')].map(h => ({
      level: +h.tagName[1], text: h.textContent.trim(), node: h,
    })).filter(h => h.text);
  }
  const out = [];
  let fence = null, n = 0;
  for (const line of view.state.doc.iterLines()) {
    n++;
    const f = line.match(/^\s*(```|~~~)/)?.[1];
    if (f) { if (!fence) fence = f; else if (fence === f) fence = null; continue; }
    const m = !fence && line.match(/^(#{1,6})\s+(.+?)[\s#]*$/);
    if (m) out.push({ level: m[1].length, text: app.stripInline(m[2]), line: n });
  }
  return out;
}

function goTo(h) {
  if (h.node) {
    richEl.scrollTo({ top: richEl.scrollTop + h.node.getBoundingClientRect().top - richEl.getBoundingClientRect().top - 24 });
    return;
  }
  const pos = view.state.doc.line(Math.min(h.line, view.state.doc.lines)).from;
  view.dispatch({ selection: { anchor: pos }, effects: view.constructor.scrollIntoView(pos, { y: 'start', yMargin: 24 }) });
  view.focus();
}

function drawToc() {
  headings = app.current ? readHeadings() : [];
  titled = headings[0]?.level === 1 && !headings.slice(1).some(h => h.level === 1);
  tocTitle.textContent = titled ? headings[0].text : T('本页目录');
  tocTitle.title = titled ? T('回到开头') : '';
  tocTitle.disabled = !titled;

  // Each heading knows the one it is under, and whether any are under it.
  const above = [], seen = {};
  for (const h of headings.slice(titled ? 1 : 0)) {
    while (above.length && above.at(-1).level >= h.level) above.pop();
    h.parent = above.at(-1);
    if (h.parent) h.parent.parts = true;
    h.depth = above.length;
    // The same text may head several sections.
    const name = `${h.level} ${h.text}`;
    h.key = `${name} ${seen[name] = (seen[name] || 0) + 1}`;
    above.push(h);
  }
  drawTocRows();
  fitToc();
}

const hiddenIn = h => { for (let p = h.parent; p; p = p.parent) if (folded.has(p.key)) return true; return false; };

function drawTocRows() {
  const focused = document.activeElement?.closest?.('.toc-row')?.dataset.key;
  tocList.replaceChildren(...headings.filter(h => h.key && !hiddenIn(h)).map(h => {
    const row = el('div', { className: 'toc-row' });
    row.dataset.key = h.key;
    row.style.setProperty('--depth', h.depth);
    if (h.parts) {
      const open = !folded.has(h.key);
      const b = el('button', { type: 'button', className: 'fold', title: open ? T('收起下级标题') : T('展开下级标题') });
      b.innerHTML = icon('chevron');
      b.setAttribute('aria-expanded', open);
      b.onclick = () => { if (open) folded.add(h.key); else folded.delete(h.key); drawTocRows(); };
      row.append(b);
    }
    const go = el('button', { type: 'button', className: 'go', textContent: h.text, title: h.text });
    go.onclick = () => { goTo(h); peek(false); };
    row.append(go);
    return row;
  }));
  if (focused) [...tocList.children].find(r => r.dataset.key === focused)?.querySelector('button').focus({ preventScroll: true });
  markToc();
}

function markToc() {
  if (toc.hidden && !document.body.classList.contains('toc')) return;
  // Scrolled while switching modes: these are the other editor's headings.
  if (headings.length && isRich() !== Boolean(headings[0].node)) return;
  let now = 0;
  if (isRich()) {
    const y = richEl.getBoundingClientRect().top + 60;
    headings.forEach((h, i) => { if (h.node.getBoundingClientRect().top <= y) now = i; });
  } else {
    const y = view.scrollDOM.getBoundingClientRect().top - view.documentTop + 40;
    const line = view.state.doc.lineAt(view.lineBlockAtHeight(Math.max(0, y)).from).number;
    headings.forEach((h, i) => { if (h.line <= line) now = i; });
  }
  // One that is folded away is stood for by the heading it is under.
  let h = headings[now];
  while (h && hiddenIn(h)) h = h.parent;
  for (const row of tocList.children) {
    const on = row.dataset.key === h?.key;
    if (on && !row.classList.contains('on')) {
      const top = row.offsetTop, end = top + row.offsetHeight;
      if (top < tocList.scrollTop) tocList.scrollTop = top;
      else if (end > tocList.scrollTop + tocList.clientHeight) tocList.scrollTop = end - tocList.clientHeight;
    }
    row.classList.toggle('on', on);
    if (on) row.lastChild.setAttribute('aria-current', 'location');
    else row.lastChild.removeAttribute('aria-current');
  }
}

// How much room is left for the contents once the text has what it needs.
function tocRoom() {
  const split = !isRich() && !document.body.classList.contains('solo');
  return $('#main').clientWidth - (split ? 760 : 560);
}
const tocWidth = () => parseInt(document.documentElement.style.getPropertyValue('--toc')) || 220;

function fitToc() {
  const any = headings.length > 1 && !document.body.classList.contains('focus');
  const docked = any && tocWanted && tocRoom() >= Math.min(tocWidth(), 220);
  const changed = docked !== document.body.classList.contains('toc');
  document.body.classList.toggle('toc', docked);
  if (docked || !any) peek(false);
  toc.hidden = !docked && !toc.classList.contains('peek');
  tocOpen.hidden = !any || docked;
  if (changed && docked) markToc();
}

let peekTimer = 0;
function peek(on) {
  clearTimeout(peekTimer);
  if (on === toc.classList.contains('peek')) return;
  toc.classList.toggle('peek', on);
  toc.hidden = !on && !document.body.classList.contains('toc');
  if (!on) return;
  const r = tocOpen.getBoundingClientRect();
  toc.style.setProperty('--x', r.left + 'px');
  toc.style.setProperty('--y', r.bottom + 6 + 'px');
  markToc();
}
const peekSoon = on => { clearTimeout(peekTimer); peekTimer = setTimeout(() => peek(on), on ? 120 : 250); };
for (const part of [tocOpen, toc]) {
  part.addEventListener('pointerenter', e => {
    if (e.pointerType === 'mouse' && !document.body.classList.contains('toc')) peekSoon(true);
  });
  part.addEventListener('pointerleave', e => { if (e.pointerType === 'mouse') peekSoon(false); });
}
document.addEventListener('pointerdown', e => {
  if (!toc.contains(e.target) && !tocOpen.contains(e.target)) peek(false);
});
addEventListener('keydown', e => { if (e.key === 'Escape') peek(false); });

toggleSetting($('#outlineToggle'), 'cw.outline', 'wants-toc', false, on => { tocWanted = on; fitToc(); });
tocOpen.onclick = () => {
  if (!tocWanted) $('#outlineToggle').click();
  // Still no room beside the text, so over it.
  if (!document.body.classList.contains('toc')) peek(true);
};
$('#tocClose').onclick = () => { $('#outlineToggle').click(); tocOpen.focus({ focusVisible: false }); };
tocTitle.onclick = () => { goTo(headings[0]); peek(false); };
toc.addEventListener('mousedown', e => { if (e.target.closest('button')) e.preventDefault(); });
widthHandle($('#tocResize'), {
  key: 'cw.toc', name: '--toc', min: TOC_MIN,
  max: () => Math.max(TOC_MIN, Math.min(TOC_MAX, tocRoom())),
  from: () => toc.getBoundingClientRect().left,
});

const laterToc = () => { clearTimeout(tocTimer); tocTimer = setTimeout(drawToc, 250); };
for (const name of ['opened', 'left', 'mode']) hooks.addEventListener(name, drawToc);
hooks.addEventListener('opened', () => { tocList.scrollTop = 0; });
hooks.addEventListener('content', laterToc);
let tocOf = null;
hooks.addEventListener('opened', () => {
  if (tocOf === app.current?.id) return;
  tocOf = app.current?.id;
  folded = new Set();
  drawTocRows();
});
new ResizeObserver(fitToc).observe($('#main'));
for (const scroller of [view.scrollDOM, richEl]) {
  scroller.addEventListener('scroll', markToc, { passive: true });
}

toggleSetting($('#fmtToggle'), 'cw.fmt', 'fmtbar', false);

const previewBtn = $('#toggle');
const syncPreview = () => previewBtn.setAttribute('aria-pressed', !document.body.classList.contains('solo'));
previewBtn.addEventListener('click', () => { syncPreview(); fitToc(); });
syncPreview();

// ---- 块手柄（富文本） ----------------------------------------------------

const grip = $('#grip'), dropLine = $('#dropLine');
let block = null, drag = null;

function blockAt(y) {
  let best = null, gap = 24;
  for (const child of richEl.children) {
    const r = child.getBoundingClientRect();
    if (y >= r.top && y <= r.bottom) return child;
    const d = Math.min(Math.abs(y - r.top), Math.abs(y - r.bottom));
    if (d < gap) { gap = d; best = child; }
  }
  return best;
}

function hideGrip() { if (!drag) { grip.hidden = true; block = null; } }

$('#panes').addEventListener('mousemove', e => {
  if (!isRich() || drag || grip.contains(e.target)) return;
  const found = !e.buttons && blockAt(e.clientY);
  if (!found) { hideGrip(); return; }
  if (found === block && !grip.hidden) return;
  block = found;
  grip.hidden = false;
  const r = block.getBoundingClientRect();
  const line = parseFloat(getComputedStyle(block).lineHeight) || 28;

  grip.style.left = Math.max(richEl.getBoundingClientRect().left, r.left - grip.offsetWidth - 4) + 'px';
  grip.style.top = r.top + Math.min(line, r.height) / 2 - grip.offsetHeight / 2 + 'px';
});
$('#panes').addEventListener('mouseleave', e => { if (!grip.contains(e.relatedTarget)) hideGrip(); });
richEl.addEventListener('scroll', hideGrip, { passive: true });
richEl.addEventListener('input', hideGrip);
hooks.addEventListener('mode', hideGrip);
hooks.addEventListener('opened', hideGrip);

// Runs a change to the list of blocks, so that it is saved and can be undone.
function changeBlocks(fn) {
  changeRich(fn);
  hideGrip();
}

grip.addEventListener('mousedown', e => e.preventDefault());
grip.querySelector('[data-act="add"]').onclick = () => {
  if (!block) return;
  const p = el('p', {}, el('br'));
  const after = block;
  changeBlocks(() => after.after(p));
  caretIn(p);
  document.execCommand('insertText', false, '/');
};

const handle = grip.querySelector('[data-act="drag"]');
handle.addEventListener('pointerdown', e => {
  if (e.button || !block) return;
  drag = { node: block, y: e.clientY, moved: false, target: null };
  handle.setPointerCapture(e.pointerId);
});
handle.addEventListener('pointermove', e => {
  if (!drag) return;
  if (!drag.moved && Math.abs(e.clientY - drag.y) < 5) return;
  drag.moved = true;
  drag.node.classList.add('moving');
  const pane = richEl.getBoundingClientRect();
  if (e.clientY < pane.top + 40) richEl.scrollTop -= 12;
  if (e.clientY > pane.bottom - 40) richEl.scrollTop += 12;
  // Before the first block whose middle is below the pointer.
  const next = [...richEl.children].find(c => {
    const r = c.getBoundingClientRect();
    return e.clientY < (r.top + r.bottom) / 2;
  });
  drag.target = next || null;
  const last = richEl.lastElementChild.getBoundingClientRect();
  const r = next ? next.getBoundingClientRect() : last;
  Object.assign(dropLine.style, {
    left: r.left + 'px', width: r.width + 'px', top: (next ? r.top - 4 : r.bottom + 4) + 'px',
  });
  dropLine.hidden = false;
});
const endDrag = drop => {
  const d = drag;
  drag = null;
  dropLine.hidden = true;
  if (!d) return;
  d.node.classList.remove('moving');
  if (!d.node.classList.length) d.node.removeAttribute('class');
  if (!drop) return;
  if (!d.moved) { blockMenu(d.node); return; }
  if (d.target === d.node || d.target === d.node.nextElementSibling) return;
  changeBlocks(() => richEl.insertBefore(d.node, d.target));
};
handle.addEventListener('pointerup', () => endDrag(true));
handle.addEventListener('pointercancel', () => endDrag(false));

function blockMenu(node) {
  const turn = (label, ic, name, arg) => ({
    label, icon: ic, run: () => { caretIn(node); formatCommand(name, arg); },
  });
  const plain = /^(P|H[1-6]|DIV|BLOCKQUOTE)$/.test(node.tagName);
  showMenu(grip.getBoundingClientRect(), [
    ...(plain ? [
      turn(T('转为正文'), 'pen', 'block', 'p'),
      ...LEVELS.map(n => turn(T`转为标题 ${n}`, 'heading', 'block', 'h' + n)),
      turn(T('转为无序列表'), 'ul', 'ul'), null] : []),
    { label: T('上移'), icon: 'columns', run: () => {
      const prev = node.previousElementSibling;
      if (prev) changeBlocks(() => prev.before(node));
    } },
    { label: T('下移'), icon: 'columns', run: () => {
      const next = node.nextElementSibling;
      if (next) changeBlocks(() => next.after(node));
    } },
    { label: T('复制一份'), icon: 'copy', run: () => changeBlocks(() => node.after(node.cloneNode(true))) },
    null,
    { label: T('删除'), icon: 'trash', danger: true, run: () => {
      changeBlocks(() => {
        node.remove();
        if (!richEl.childNodes.length) richEl.append(el('p', {}, el('br')));
      });
      richEl.focus();
      toast(T('已删除，⌘Z 可以撤销'));
    } },
  ]);
}

drawToc();

// ---- 右侧写作搭档面板 ---------------------------------------------------

// For spoken commands: the panel's buttons, and whatever else holds a result.
export const assistant = { ask: prompt => openAIBox({ prompt }) };

const partnerEl = $('#partner');
if (partnerEl) {
  const pSugEl = $('#partnerSuggestion'),
        pTitleEl = $('#partnerSuggestTitle'),
        pStatusEl = $('#partnerSuggestStatus'),
        pTextEl = $('#partnerSuggestText'),
        pDiffEl = $('#partnerSuggestDiff'),
        pNoteEl = $('#partnerSuggestNote'),
        pActsEl = $('#partnerSuggestActs'),
        pHintEl = $('#partnerEmptyHint'),
        pApplyBtn = $('#partnerApply'),
        pStopBtn = $('#partnerStop'),
        pPrevBtn = $('#partnerPreview'),
        pDiscardBtn = $('#partnerDiscard'),
        pPromptEl = $('#partnerPrompt'),
        pSendBtn = $('#partnerSend');

  let pStream = null, pJobId = null, pState = 'idle'; // idle | running | done | partial
  let pCmd = null, pBase = '', pAnchor = null, pPreviewDiff = false;
  let pSaid = '';   // everything asked for about the suggestion there is

  const fitPartnerPrompt = () => {
    pPromptEl.style.height = 'auto';
    pPromptEl.style.height = Math.min(pPromptEl.scrollHeight, 108) + 'px';
  };

  const stopPartner = () => {
    if (pStream) { pStream.close(); pStream = null; }
    if (pJobId) { api('DELETE', `/ai/stream/${pJobId}`).catch(() => {}); pJobId = null; }
  };

  const resetPartner = () => {
    stopPartner();
    pState = 'idle';
    pCmd = null;
    pBase = '';
    pAnchor = null;
    pPreviewDiff = false;
    pTextEl.textContent = '';
    pDiffEl.replaceChildren();
    pNoteEl.textContent = '';
    pStatusEl.textContent = '';
    syncPartner();
  };

  const replacesOriginal = () => pCmd === 'polish' || Boolean(pBase && !pAnchor?.append);

  function syncPartner(note = '') {
    const running = pState === 'running';
    const hasOut = Boolean(pTextEl.textContent);
    const active = running || hasOut || Boolean(note);
    pSugEl.hidden = !active;
    pActsEl.hidden = !active;
    pHintEl.hidden = active;

    const canDiff = !running && pState === 'done' && hasOut && Boolean(pBase);
    const showDiff = canDiff && pPreviewDiff;
    pTextEl.hidden = !hasOut || showDiff;
    pDiffEl.hidden = !showDiff;
    if (showDiff) pDiffEl.replaceChildren(renderDiff(pBase, pTextEl.textContent));

    pPrevBtn.hidden = !canDiff;
    pPrevBtn.setAttribute('aria-pressed', String(showDiff));
    pPrevBtn.textContent = showDiff ? T('看原文') : T('先预览');

    const partialSwap = pState === 'partial' && hasOut && replacesOriginal();
    if (partialSwap && !note) {
      note = T('结果不完整，不会替换原文，只能复制。');
    }
    pNoteEl.hidden = !note;
    pNoteEl.textContent = note;
    pStopBtn.hidden = !running;
    pApplyBtn.hidden = running || !hasOut;
    const copyOnly = pCmd === 'title' || partialSwap;
    pApplyBtn.querySelector('span').textContent =
      pCmd === 'summary' ? T('存为摘要') : copyOnly ? T('复制') : T('采纳建议');
    pSendBtn.disabled = running;
  }

  // whole runs polish and edit on the entire article despite a selection.
  async function runPartner(cmd, instruction = '', { whole = false } = {}) {
    if (!app.current) { toast(T('先打开一篇文章')); return; }
    if (!aiReady()) {
      toast(T('AI 尚未配置，请先在设置里选择模型'));
      app.openSettings('chat');
      return;
    }

    // Newly selected text is what an edit is about, not the last suggestion.
    const picked = cmd === 'edit' ? app.selectionScope()?.text : '';
    const sameText = !picked || picked === (pAnchor?.range?.toString() ?? pAnchor?.raw);
    const refining = (cmd === 'ask' || cmd === 'edit') && !whole && sameText && pState === 'done' && Boolean(pTextEl.textContent.trim());
    const prevOut = pTextEl.textContent.trim();
    stopPartner();
    await app.syncRichToEditor();

    let runCmd = cmd;
    let text = editor.value;
    let base = '';
    let anchor = captureAnchor();

    if (refining) {
      runCmd = 'edit';
      text = prevOut;
      base = pBase;
      anchor = pAnchor;
    } else if (cmd === 'polish' || cmd === 'edit') {
      const sel = whole ? null : app.selectionScope();
      if (sel?.text?.trim()) {
        text = sel.range ? (await app.richSelectionMarkdown(sel.range) || sel.text) : sel.text;
        base = text;
        anchor = sel.range ? { range: sel.range } : { start: sel.start, end: sel.end, raw: sel.text };
      } else {
        base = text;
        anchor = { full: true };
      }
    } else if (cmd === 'continue') {
      const cur = app.cursorScope();
      text = cur.text.trim() ? cur.text : editor.value;
      anchor = cur.range ? { range: cur.range, append: true } : { start: cur.start, end: cur.end, append: true };
    } else if (cmd === 'ask') {
      const sel = app.selectionScope();
      if (sel?.text?.trim()) {
        base = sel.range ? (await app.richSelectionMarkdown(sel.range) || sel.text) : sel.text;
        anchor = sel.range ? { range: sel.range } : { start: sel.start, end: sel.end, raw: sel.text };
      } else {
        anchor = { ...anchor, append: true };
      }
    }

    if (!text.trim() && runCmd !== 'ask') {
      toast(T('没有可处理的文字'));
      return;
    }

    pSaid = (refining ? pSaid + '\n' : '') + instruction;
    if (!refining) {
      pCmd = cmd;
      pBase = base;
      pAnchor = anchor;
    }
    pPreviewDiff = false;
    pState = 'running';
    pTitleEl.textContent = T('建议');
    pStatusEl.textContent = T('生成中…');
    pTextEl.textContent = '';
    pDiffEl.replaceChildren();
    syncPartner();

    try {
      const { jobId } = await api('POST', '/ai/run', {
        command: runCmd,
        text,
        instruction: instruction || undefined,
      });
      pJobId = jobId;
      const es = new EventSource(`/api/ai/stream/${jobId}`);
      pStream = es;
      es.addEventListener('delta', e => {
        pTextEl.textContent += JSON.parse(e.data);
        pTextEl.scrollTop = pTextEl.scrollHeight;
        if (pTextEl.hidden) syncPartner();
      });
      es.addEventListener('reset', () => { pTextEl.textContent = ''; });
      es.addEventListener('status', e => {
        pStatusEl.textContent = fromServer(JSON.parse(e.data)) || T('生成中…');
      });
      es.addEventListener('notice', e => toast(fromServer(JSON.parse(e.data))));
      es.addEventListener('approve', e => app.approveTool(JSON.parse(e.data)));
      es.addEventListener('done', () => {
        es.close(); pStream = null; pJobId = null;
        pState = 'done';
        pStatusEl.textContent = '';
        const same = pCmd === 'polish' && pBase && pTextEl.textContent.trim() === pBase.trim();
        syncPartner(same ? T('结果和原文没有变化，可以再试一次，或选中文字说明具体改法。') : '');
      });
      es.addEventListener('error', e => {
        es.close(); pStream = null; pJobId = null;
        pState = 'partial';
        pStatusEl.textContent = '';
        syncPartner(e.data ? fromServer(e.data) : T('连接断开'));
      });
    } catch (err) {
      pState = 'partial';
      pStatusEl.textContent = '';
      syncPartner(err.message);
    }
  }

  partnerEl.querySelector('.partner-actions')?.addEventListener('mousedown', e => e.preventDefault());
  for (const b of partnerEl.querySelectorAll('[data-partner-cmd]')) {
    b.onclick = () => runPartner(b.dataset.partnerCmd);
  }
  pPromptEl.addEventListener('input', fitPartnerPrompt);
  pSendBtn.onclick = () => {
    const q = pPromptEl.value.trim();
    if (!q || pState === 'running') return;
    pPromptEl.value = '';
    fitPartnerPrompt();
    runPartner('ask', q);
  };
  pPromptEl.addEventListener('keydown', e => {
    if (e.isComposing) return;
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      pSendBtn.click();
    }
  });
  pStopBtn.onclick = () => {
    stopPartner();
    pState = 'partial';
    pStatusEl.textContent = '';
    syncPartner();
  };
  pDiscardBtn.onclick = resetPartner;
  pPrevBtn.onclick = () => { pPreviewDiff = !pPreviewDiff; syncPartner(); };
  pApplyBtn.onclick = async () => {
    const out = pTextEl.textContent;
    if (!out) return;
    const cmd = pCmd, anchor = pAnchor, state = pState, base = pBase, said = pSaid;
    const partialSwap = state === 'partial' && replacesOriginal();
    if (cmd === 'title' || partialSwap) {
      try {
        await navigator.clipboard.writeText(out.trim());
        toast(T('已复制到剪贴板'));
      } catch { toast(T('请手动复制上面的内容')); }
      if (cmd === 'title') resetPartner();
      return;
    }
    if (cmd === 'summary') {
      resetPartner();
      const { saveProps } = await import('./library.js');
      if (await saveProps({ summary: out.trim() })) toast(T('已保存'));
      return;
    }
    await app.syncRichToEditor();
    // A whole article is replaced only if nothing was written in it since.
    const staleFull = anchor?.full && editor.value !== base;
    const staleRich = anchor?.range && (app.mode !== 'rich' || !richEl.contains(anchor.range.startContainer));
    const staleMd = !anchor?.full && !anchor?.append && anchor?.start !== undefined &&
      anchor.raw && editor.value.slice(anchor.start, anchor.end) !== anchor.raw;
    resetPartner();
    if (staleFull || staleRich || staleMd) { await copyInstead(out); return; }
    await apply(out, md => anchor?.full ? app.replaceDocument(md) : app.applyTextAt(anchor, md),
      { base: anchor?.append ? '' : base, said });
  };
  $('#partnerCfg')?.addEventListener('click', () => app.openSettings('chat'));
  $('#partnerAskDlg')?.addEventListener('click', () => openAIBox());
  $('#partnerTitleCmd')?.addEventListener('click', () => runPartner('title'));
  hooks.addEventListener('opened', resetPartner);
  hooks.addEventListener('left', resetPartner);

  // Of the places a result can be, the one on top: the result panel, the AI
  // box, then the partner. Each gives its buttons by what they do.
  const shows = b => b && !b.hidden && !b.disabled ? b : null;
  const aiAct = name => aiActsEl.querySelector(`[data-act="${name}"]`);
  const holder = () => {
    if ($('#result').classList.contains('show')) {
      return {
        running: false,   // discarding stops it as well
        apply: $('#resultInsert'), discard: $('#resultDismiss'), stop: $('#resultStop'),
        compare: $('#resultView').hidden ? null : $('#resultView [aria-pressed="false"]'),
      };
    }
    if (!aiBox.hidden) {
      return {
        running: aiState === 'running',
        apply: shows(aiAct('file')) || aiAct('insert'), discard: aiBox.querySelector('.ai-close'), stop: aiAct('stop'),
        compare: aiViewEl.hidden ? null : aiViewEl.querySelector('[aria-pressed="false"]'),
      };
    }
    if (pState === 'idle') return null;
    return { running: pState === 'running', apply: pApplyBtn, discard: pDiscardBtn, stop: pStopBtn, compare: pPrevBtn };
  };
  Object.assign(assistant, {
    run: runPartner,
    press(what) {
      const h = holder();
      const b = shows(h?.[what === 'cancel' ? (h.running ? 'stop' : 'discard') : what]);
      b?.click();
      return Boolean(b);
    },
  });
}
