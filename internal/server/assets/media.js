// The link or image that was clicked in rich text: a bar over it, and
// images as something that can be selected.

import * as app from './app.js';
import { T } from './i18n.js';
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
    else toast(T('没有找到这个位置'));
    return;
  }
  const parts = app.current.path.split('/').slice(0, -1);
  for (const part of path.split('#')[0].split('/')) {
    if (part === '..') parts.pop();
    else if (part && part !== '.') parts.push(part);
  }
  const post = app.allPosts.find(p => p.path === parts.join('/'));
  if (post) app.open(post.id);
  else toast(T('没有找到链接的文章'));
}

function showLink(a) {
  const href = a.getAttribute('href');
  show(a,
    el('span', { className: 'address', textContent: href, title: href }), line(),
    button(T('打开'), () => { hide(); follow(href); }, { title: T('也可以按住 ⌘ / Ctrl 点击链接') }),
    button(T('编辑'), async () => {
      const post = app.current;
      hide();
      const next = await askInput(T('链接地址'), href);
      if (!next || app.current !== post || !a.isConnected) return;
      changeRich(() => a.setAttribute('href', next));
    }),
    button(T('复制'), async () => {
      hide();
      try { await navigator.clipboard.writeText(href); toast(T('已复制链接')); } catch { toast(T('复制失败')); }
    }),
    button(T('取消链接'), () => {
      hide();
      changeRich(() => a.replaceWith(...a.childNodes));
    }));
}

// ---- 图片 ---------------------------------------------------------------

const SIZES = ['25%', '50%', '75%', ''];

function showImage(img) {
  const p = img.parentElement, now = img.getAttribute('width') || '';
  const change = fn => { changeRich(fn); if (img.isConnected) showImage(img); };
  const remove = button('', () => {
    hide();
    changeRich(() => { img.remove(); if (!p.childNodes.length) p.append(el('br')); });
    toast(T('已删除图片，⌘Z 可以撤销'));
  }, { title: T('删除图片') });
  remove.innerHTML = icon('trash');
  show(img,
    ...SIZES.map(size => {
      const b = button(size || T('原始'), () => change(() => {
        img.removeAttribute('height');
        if (size) img.setAttribute('width', size);
        else img.removeAttribute('width');
      }));
      b.setAttribute('aria-pressed', now === size);
      return b;
    }), line(),
    button(T('图注'), async () => {
      const post = app.current;
      hide();
      const title = await askInput(T('图注（显示在图片下方，发布时也有；留空则去掉）'), img.title);
      if (title === null || app.current !== post || !img.isConnected) return;
      changeRich(() => {
        if (title) img.title = title;
        else img.removeAttribute('title');
        app.showCaption(img);
      });
      if (title && !p.dataset.caption) toast(T('图片和文字在同一段里，单独成段才会显示图注'));
    }), line(), remove);
}

// ---- 选中图片 -------------------------------------------------------------

// The browser does not select an image that is clicked, so that Delete,
// copy and typing would go to wherever the caret was before.
function pick(img) {
  const at = [...img.parentNode.childNodes].indexOf(img);
  richEl.focus({ preventScroll: true });
  getSelection().setBaseAndExtent(img.parentNode, at, img.parentNode, at + 1);
}

// The image that is all there is to the selection.
function picked() {
  const sel = getSelection();
  if (!sel.rangeCount || !richEl.contains(sel.anchorNode)) return null;
  const { startContainer: box, startOffset: from, endContainer, endOffset: to } = sel.getRangeAt(0);
  const node = box === endContainer && to === from + 1 ? box.childNodes[from] : null;
  return node?.nodeName === 'IMG' ? node : null;
}

// Selected images are framed by a style rule that names their place. A class
// on them would be part of the article, and end up in the file and in undo.
const frames = new CSSStyleSheet();
document.adoptedStyleSheets.push(frames);
const placeOf = node => {
  const steps = [];
  for (; node !== richEl; node = node.parentElement) {
    steps.unshift(`:nth-child(${[...node.parentElement.children].indexOf(node) + 1})`);
  }
  return ['#rich', ...steps].join(' > ');
};
let framed = '';
function frame() {
  const sel = getSelection();
  const range = app.mode === 'rich' && sel.rangeCount && !sel.isCollapsed && richEl.contains(sel.anchorNode)
    ? sel.getRangeAt(0) : null;
  const places = range ? [...richEl.querySelectorAll('img')].filter(img => sel.containsNode(img)).map(placeOf) : [];
  const css = places.length
    ? `:is(${places.join(', ')}) { outline: 3px solid var(--accent); outline-offset: 2px; }` : '';
  if (css !== framed) frames.replaceSync(framed = css);
}
for (const name of ['selection', 'opened', 'left', 'mode']) hooks.addEventListener(name, frame);

// Enter goes on below the image, where the browser would put the new
// paragraph in its place.
richEl.addEventListener('keydown', e => {
  if (e.key !== 'Enter' || e.isComposing || e.metaKey || e.ctrlKey || e.altKey || !picked()) return;
  e.preventDefault();
  getSelection().collapseToEnd();
  app.exec('insertParagraph');
});

// ---- 出现与消失 -----------------------------------------------------------

richEl.addEventListener('click', e => {
  if (e.target.closest('.cw-html')) return;   // kept as written, not edited here
  const a = e.target.closest('a[href]'), img = e.target.closest('img');
  if (a && !img) {
    const href = a.getAttribute('href');
    if (isMod(e) || a.matches('.footnote-ref, .footnote-backref')) { e.preventDefault(); follow(href); }
    else if (getSelection().isCollapsed) showLink(a);
  } else if (img) {
    if (!e.shiftKey) pick(img);
    showImage(img);
  }
});
bar.addEventListener('mousedown', e => e.preventDefault());   // keep the caret
document.addEventListener('mousedown', e => { if (!bar.contains(e.target)) hide(); }, true);
document.addEventListener('keydown', e => { if (e.key === 'Escape') hide(); });
richEl.addEventListener('input', () => {
  if (target && !target.isConnected) hide();
  // A paragraph split from the image's, or left by it, is not its caption's.
  for (const p of richEl.querySelectorAll('p[data-caption]:not(:has(> img))')) delete p.dataset.caption;
});
richEl.addEventListener('keydown', hide);
richEl.addEventListener('scroll', hide, { passive: true });
addEventListener('resize', hide);
for (const name of ['opened', 'left', 'mode']) hooks.addEventListener(name, hide);
