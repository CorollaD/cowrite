// A bar over the link or image that was clicked in rich text.

import * as app from './app.js';
import { changeRich } from './rich.js';
import { el, icon, isMod, place } from './ui.js';

const { $, hooks, richEl, toast, askInput } = app;
const bar = $('#objectBar');
let target = null;

function hide() { bar.hidden = true; target = null; }

function show(node, ...parts) {
  target = node;
  bar.replaceChildren(...parts);
  bar.hidden = false;
  const r = node.getClientRects()[0] || node.getBoundingClientRect(), pane = richEl.getBoundingClientRect();
  // The top of a tall image may be scrolled away.
  place(bar, { left: r.left, top: Math.max(r.top, pane.top + 44), bottom: r.bottom }, { above: true, gap: 6 });
}

const button = (label, run, props = {}) => {
  const b = el('button', { type: 'button', textContent: label, ...props });
  b.onclick = run;
  return b;
};
const line = () => el('span', { className: 'sep' });

// ---- 链接 ---------------------------------------------------------------

// Follows a link: a page outside, another article, or a place in this one.
export function follow(href) {
  if (/^(https?:|mailto:)/i.test(href)) { window.open(href, '_blank', 'noopener'); return; }
  let path = href;
  try { path = decodeURIComponent(href); } catch { /* as it is, then */ }
  if (path.startsWith('#')) {
    const to = richEl.querySelector('#' + CSS.escape(path.slice(1)));
    if (to) to.scrollIntoView({ block: 'start' });
    else toast('没有找到这个位置');
    return;
  }
  const parts = app.current.path.split('/').slice(0, -1);
  for (const part of path.split('#')[0].split('/')) {
    if (part === '..') parts.pop();
    else if (part && part !== '.') parts.push(part);
  }
  const post = app.allPosts.find(p => p.path === parts.join('/'));
  if (post) app.open(post.id);
  else toast('没有找到链接的文章');
}

function showLink(a) {
  const href = a.getAttribute('href');
  show(a,
    el('span', { className: 'address', textContent: href, title: href }), line(),
    button('打开', () => { hide(); follow(href); }, { title: '也可以按住 ⌘ / Ctrl 点击链接' }),
    button('编辑', async () => {
      const post = app.current;
      hide();
      const next = await askInput('链接地址', href);
      if (!next || app.current !== post || !a.isConnected) return;
      changeRich(() => [a], () => a.setAttribute('href', next));
    }),
    button('复制', async () => {
      hide();
      try { await navigator.clipboard.writeText(href); toast('已复制链接'); } catch { toast('复制失败'); }
    }),
    button('取消链接', () => {
      const parent = a.parentNode;
      hide();
      changeRich(() => [parent, a], () => a.replaceWith(...a.childNodes));
    }));
}

// ---- 图片 ---------------------------------------------------------------

const SIZES = ['25%', '50%', '75%', ''];

function showImage(img) {
  const p = img.parentElement, now = img.getAttribute('width') || '';
  const change = fn => { changeRich(() => [p, img], fn); if (img.isConnected) showImage(img); };
  const remove = button('', () => {
    hide();
    changeRich(() => [p], () => { img.remove(); if (!p.childNodes.length) p.append(el('br')); });
    toast('已删除图片，⌘Z 可以撤销');
  }, { title: '删除图片' });
  remove.innerHTML = icon('trash');
  show(img,
    ...SIZES.map(size => {
      const b = button(size || '原始', () => change(() => {
        img.removeAttribute('height');
        if (size) img.setAttribute('width', size);
        else img.removeAttribute('width');
      }));
      b.setAttribute('aria-pressed', now === size);
      return b;
    }), line(),
    button('图注', async () => {
      const post = app.current;
      hide();
      const title = await askInput('图注（显示在图片下方，发布时也有；留空则去掉）', img.title);
      if (title === null || app.current !== post || !img.isConnected) return;
      changeRich(() => [p, img], () => {
        if (title) img.title = title;
        else img.removeAttribute('title');
        app.showCaption(img);
      });
      if (title && !p.dataset.caption) toast('图片和文字在同一段里，单独成段才会显示图注');
    }), line(), remove);
}

// ---- 出现与消失 -----------------------------------------------------------

richEl.addEventListener('click', e => {
  const a = e.target.closest('a[href]'), img = e.target.closest('img');
  if (a && !img) {
    const href = a.getAttribute('href');
    if (isMod(e) || a.matches('.footnote-ref, .footnote-backref')) { e.preventDefault(); follow(href); }
    else if (getSelection().isCollapsed) showLink(a);
  } else if (img) showImage(img);
});
bar.addEventListener('mousedown', e => e.preventDefault());   // keep the caret
document.addEventListener('mousedown', e => { if (!bar.contains(e.target)) hide(); }, true);
document.addEventListener('keydown', e => { if (e.key === 'Escape') hide(); });
richEl.addEventListener('input', () => { if (target && !target.isConnected) hide(); });
richEl.addEventListener('keydown', hide);
richEl.addEventListener('scroll', hide, { passive: true });
addEventListener('resize', hide);
for (const name of ['opened', 'left', 'mode']) hooks.addEventListener(name, hide);
