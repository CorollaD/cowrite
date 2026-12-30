// Runs in the platform's page. Each function here is called by name from Go,
// with the rest of this file around it.

const seen = el => {
  const r = el.getBoundingClientRect();
  return r.width > 0 && r.height > 0 && r.right > 0 && getComputedStyle(el).visibility !== 'hidden';
};
const all = selector => [...document.querySelectorAll(selector)].filter(seen);
const squash = text => (text || '').replace(/[\s\u200b\ufeff]+/g, '');

// The innermost element that says exactly this. A click on it reaches the
// button around it.
function saying(text) {
  const found = [...document.querySelectorAll('button, a, div, span, p, li')]
    .filter(el => el.textContent.trim() === text && seen(el));
  return found.find(el => !found.some(other => other !== el && el.contains(other)));
}

function click(text) {
  const el = saying(text);
  if (el) el.click();
  return Boolean(el);
}

const pictures = file => /image|\.(jpe?g|png|webp)/i.test(file.accept || '');
const imageInput = () => {
  const inputs = [...document.querySelectorAll('input[type="file"]')].filter(pictures);
  return inputs.find(i => i.multiple) || inputs[0];
};

// What is on the page: 'ready' once the form is there, 'login' or 'check'
// if the platform wants the person first, and '' while there is nothing yet.
function look({ ready, images, enter, login }) {
  if (ready ? all(ready).length : images && imageInput()) return 'ready';
  if (/^\/login\b/.test(location.pathname) || login.some(saying)) return 'login';
  if (['安全验证', '身份验证', '请完成验证', '扫码验证'].some(saying)) return 'check';
  // Clicked once: twice would start two articles.
  if (enter && document.readyState === 'complete' && !window.__cowriteEntered && click(enter)) {
    window.__cowriteEntered = true;
  }
  return '';
}

const shown = selector => all(selector).length > 0;
const gone = text => !saying(text);

// Set through the native setter, with the events the frameworks listen for:
// they keep the value themselves and write it back over a plain assignment.
async function setValue(selector, value) {
  const el = all(selector)[0];
  if (!el) return false;
  el.focus();
  const proto = el.tagName === 'INPUT' ? HTMLInputElement.prototype : HTMLTextAreaElement.prototype;
  Object.getOwnPropertyDescriptor(proto, 'value').set.call(el, value);
  el.dispatchEvent(new Event('input', { bubbles: true }));
  el.dispatchEvent(new Event('change', { bubbles: true }));
  await new Promise(r => setTimeout(r, 200));
  return el.value === value;
}

function paste(el, data) {
  el.focus();
  el.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: data }));
}

const written = selector => squash(all(selector)[0]?.innerText).length;

// Whether at least a share of so many characters is in the editor.
const holds = (selector, length) => written(selector) >= length;

function pasteText(selector, html, text) {
  const data = new DataTransfer();
  if (html) data.setData('text/html', html);
  data.setData('text/plain', text);
  paste(all(selector)[0], data);
}

function select(range) {
  const selection = getSelection();
  selection.removeAllRanges();
  selection.addRange(range);
}

function toEnd(selector) {
  const el = all(selector)[0], range = document.createRange();
  el.focus();
  range.selectNodeContents(el);
  range.collapse(false);
  select(range);
}

// The picture as a file the platforms take, which is JPEG or PNG: others are
// drawn as PNG. Null if it cannot be shown, or is smaller than least.
async function asFile({ name, type, data }, least) {
  const bytes = Uint8Array.from(atob(data), c => c.charCodeAt(0));
  const img = new Image();
  img.src = `data:${type};base64,${data}`;
  try { await img.decode(); } catch { return null; }
  let { naturalWidth: w, naturalHeight: h } = img;
  const base = name.split('/').pop().replace(/\.\w+$/, '') || 'image';
  const plain = type === 'image/jpeg' || type === 'image/png';
  if (plain) return Math.min(w, h) < least ? null : new File([bytes], `${base}.${type.slice(6)}`, { type });
  if (type === 'image/svg+xml') { w = (w || 600) * 2; h = (h || 400) * 2; } // sharp on phones
  if (Math.min(w, h) < least) return null;
  const canvas = Object.assign(document.createElement('canvas'), { width: w, height: h });
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = '#fff';
  ctx.fillRect(0, 0, w, h);
  ctx.drawImage(img, 0, 0, w, h);
  const blob = await new Promise(r => canvas.toBlob(r, 'image/png'));
  return blob && new File([blob], base + '.png', { type: 'image/png' });
}

// Selects the text that stands where a picture goes.
function selectMark(selector, mark) {
  const walk = document.createTreeWalker(all(selector)[0], NodeFilter.SHOW_TEXT);
  while (walk.nextNode()) {
    const at = walk.currentNode.data.indexOf(mark);
    if (at < 0) continue;
    const range = document.createRange();
    range.setStart(walk.currentNode, at);
    range.setEnd(walk.currentNode, at + mark.length);
    walk.currentNode.parentElement.scrollIntoView({ block: 'center' });
    select(range);
    return true;
  }
  return false;
}

const inEditor = selector => all(selector)[0]?.querySelectorAll('img:not(.ProseMirror-separator)').length || 0;
const hasImages = (selector, count) => inEditor(selector) >= count;

// Whether the platform is done with the pictures: until then they show from
// this computer.
const uploaded = selector => ![...all(selector)[0].querySelectorAll('img')].some(i => /^(blob|data):/.test(i.src));

async function pasteImage(selector, image, least) {
  const file = await asFile(image, least);
  if (!file) return false;
  const data = new DataTransfer();
  data.items.add(file);
  paste(all(selector)[0], data);
  return true;
}

// Pictures are handed over one at a time, as together they can be more than
// fits in one message, and kept until all are here.
async function keep(image, least) {
  const file = await asFile(image, least);
  if (file) (window.__cowriteFiles ||= []).push(file);
  return Boolean(file);
}

function choose(input) {
  const data = new DataTransfer();
  const files = window.__cowriteFiles || [];
  for (const file of input.multiple ? files : files.slice(0, 1)) data.items.add(file);
  delete window.__cowriteFiles;
  input.files = data.files;
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.dispatchEvent(new Event('change', { bubbles: true }));
  return data.files.length;
}

const chooseImages = () => choose(imageInput());

// How many pictures the form of a post shows.
const count = selector => selector ? document.querySelectorAll(selector).length
  : Number(/已添加\s*(\d+)\s*张/.exec(document.body.innerText)?.[1] || 0);
const counted = (selector, wanted) => count(selector) >= wanted;
