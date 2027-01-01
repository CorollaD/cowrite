// What the AI writes into an article goes in here, whichever panel it comes
// from: the article is snapshotted first, what changed is marked, and it can
// be taken back afterwards, without what the person wrote elsewhere since.

import * as app from './app.js';
import { T } from './i18n.js';
import { changed } from './doc.js';
import { takeBack } from './diff.js';
import { keepImages } from './figures.js';

const { $, api, hooks, editor, richEl, toast } = app;
const isRich = () => app.mode === 'rich';
const same = (a, b) => a.trimEnd() === b.trimEnd();

// ---- marking --------------------------------------------------------------

// Rich text shows changes with the browser's own highlights, which are not
// part of the page and so cannot end up in the file.
const mark = ranges => {
  if (!window.Highlight || !CSS.highlights) return;
  if (ranges.length) CSS.highlights.set('voiced', new Highlight(...ranges));
  else CSS.highlights.delete('voiced');
};
let marked = false;   // by apply, which has no end of an instruction to wait for
export function unmark() {
  marked = false;
  mark([]);
  app.markText(null);
}
const richBlocks = () => [...richEl.children].map(n => n.outerHTML);
function markRich(before) {
  const now = [...richEl.children];
  let from = 0, tail = 0;
  while (from < now.length && now[from].outerHTML === before[from]) from++;
  while (tail < now.length - from && now[now.length - 1 - tail].outerHTML === before[before.length - 1 - tail]) tail++;
  const fresh = now.slice(from, now.length - tail);
  mark(fresh.map(n => { const r = document.createRange(); r.selectNodeContents(n); return r; }));
  (fresh[0] || now[Math.min(from, now.length - 1)])?.scrollIntoView({ block: 'center' });
}

// Replaces the article's text and marks what is different.
export async function write(text) {
  const old = editor.value, before = isRich() ? richBlocks() : null;
  if (!await app.editMarkdown(text)) toast(T('还有内容没保存，先处理一下'));
  if (before) markRich(before);
  else app.markText(changed(old, text));
}

// Gone once the person goes on writing.
for (const pane of [richEl, editor.view.dom]) {
  pane.addEventListener('beforeinput', () => { if (marked) unmark(); });
}

// ---- writing and taking back ----------------------------------------------

let last = null;   // { id, before, after } of the latest change

function remember(change) {
  last = change;
  hooks.dispatchEvent(new Event('ai-edit'));
}
hooks.addEventListener('moved', ({ ids }) => { if (last && ids[last.id]) last.id = ids[last.id]; });

// For a result whose place has been written in since, which must not be
// replaced.
export async function copyInstead(out) {
  try {
    await navigator.clipboard.writeText(out);
    toast(T('原来的位置已经变了，结果已复制到剪贴板'));
  } catch { toast(T('请手动复制上面的内容')); }
}

const withBack = (msg, back) => back ? msg + T`，并补回 AI 漏掉的 ${back} 张图片` : msg;
const undoable = msg => toast(msg, [T('撤回'), revert]);

// Puts a result into the open article. put(text) does it; base is the text
// it replaces, if any, and said what was asked for, to see whether images
// are missing by mistake. snap: false is for words of the person's own.
export async function apply(out, put, { base = '', said = '', msg = T('已应用到文档'), snap = true } = {}) {
  const post = app.current;
  await app.syncRichToEditor();
  if (!post || app.current !== post) return false;
  const before = editor.value;
  if (snap && await app.flush()) await api('POST', `/posts/${post.id}/versions?before=ai`).catch(() => {});
  await app.syncRichToEditor();
  if (app.current !== post || editor.value !== before) { await copyInstead(out); return false; }
  const { text, back } = keepImages(base, out, said);
  const blocks = isRich() ? richBlocks() : null;
  await put(text);
  await app.syncRichToEditor();
  if (app.current !== post) return true;
  const after = editor.value;
  if (after === before) { toast(T('内容没有变化')); return true; }
  if (blocks) markRich(blocks); else app.markText(changed(before, after));
  marked = true;
  remember({ id: post.id, before, after });
  undoable(withBack(msg, back));
  return true;
}

// The same for an article that is not open. Throws if it cannot be saved.
export async function applyTo(target, out, said, msg) {
  await api('POST', `/posts/${target.id}/versions?before=ai`).catch(() => {});
  const { text, back } = keepImages(target.body, out, said);
  await api('PUT', `/posts/${target.id}`, { body: text, baseHash: target.hash });
  await app.refreshList();
  remember({ id: target.id, before: target.body, after: text });
  undoable(withBack(msg, back));
}

export const canRevert = () => Boolean(last && last.id === app.current?.id);

export async function revert() {
  if (!last) return;
  const change = last, here = change.id === app.current?.id;
  try {
    let now, hash;
    if (here) {
      await app.syncRichToEditor();
      if (app.current?.id !== change.id) return;
      now = editor.value;
    } else ({ body: now, hash } = await api('GET', `/posts/${change.id}`));
    if (same(now, change.before)) { toast(T('已经撤回过了')); remember(null); return; }
    // What is saved may end in another number of line breaks.
    const text = same(now, change.after) ? change.before : takeBack(change.before, change.after, now);
    if (text === null) {
      toast(T('这部分后来又改过，没有撤回。之前的内容在版本历史里'),
        here ? [T('版本历史'), () => $('#hist').click()] : [T('打开查看'), () => app.open(change.id)]);
      return;
    }
    if (here) {
      unmark();
      await app.editMarkdown(text);
    } else {
      await api('PUT', `/posts/${change.id}`, { body: text, baseHash: hash });
      await app.refreshList();
    }
    remember(null);
    toast(T('已撤回 AI 的修改'));
  } catch (err) { toast(T('撤回失败：') + err.message); }
}

const buttons = [$('#partnerRevert'), $('#aiRevert')];
function update() { for (const b of buttons) b.hidden = !canRevert(); }
for (const name of ['ai-edit', 'opened', 'left']) hooks.addEventListener(name, () => {
  if (name !== 'ai-edit') unmark();
  update();
});
for (const b of buttons) b.onclick = revert;
update();

app.setApplyAI(apply);
