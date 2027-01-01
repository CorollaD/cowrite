// The images of an article as markdown: finding those that stand on their
// own, moving them, and putting back what a rewrite left out. Everything here
// is text in, text out, and the words of the article are never touched.

import { blocksOf } from './doc.js';

const DEST = String.raw`\(\s*(<[^>\n]*>|(?:[^\s()]|\([^\s()]*\))*)(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)`;
const IMG = String.raw`!\[((?:\\.|[^\]\\])*)\]` + DEST;
const TAG = String.raw`<img\b[^>]*>`;
// With the link around it, if there is one.
const ONE = String.raw`\[\s*${IMG}\s*\]${DEST}|${IMG}|${TAG}`;

const attr = (tag, name) => tag.match(new RegExp(String.raw`\b${name}\s*=\s*(?:"([^"]*)"|'([^']*)')`, 'i'))?.slice(1).find(x => x !== undefined) || '';
function read(md) {
  if (md.startsWith('<')) return { md, src: attr(md, 'src').replaceAll('&amp;', '&'), alt: attr(md, 'alt') };
  const m = md.match(new RegExp(IMG));
  return { md, alt: m[1].replace(/\\(.)/g, '$1'), src: m[2].replace(/^<|>$/g, '') };
}

// Every image in a text, but not those that are only code.
export function imagesIn(text) {
  const out = [];
  for (const b of blocksOf(text)) {
    if (b.kind === 'code' || b.kind === 'math') continue;
    const plain = b.text.replace(/(`+)[^`]+?\1/g, s => ' '.repeat(s.length));
    for (const m of plain.matchAll(new RegExp(`${IMG}|${TAG}`, 'gi'))) {
      const md = b.text.slice(m.index, m.index + m[0].length);
      out.push({ ...read(md), at: b.from + m.index });
    }
  }
  return out;
}

// A short line of its own right after an image, which says what it shows.
const CAPTION = /^(\*[^*\n]+\*|_[^_\n]+_|<(center|small|em|figcaption)\b[^\n]*>|(图|表|Figure|Fig\.?)\s*[\d一二三四五六七八九十]+[^\n]*)$/i;
const isCaption = s => s.length <= 90 && CAPTION.test(s.trim());

// Takes an article apart into its blocks of text and the images between
// them: gaps[k] are the images after the kth block, gaps[0] those before the
// first. Images within a sentence, a list or a table are part of the text.
export function figuresOf(text) {
  const texts = [], gaps = [[]], all = [];
  let last = null;
  const add = (md, from, to, img) => {
    last = { n: all.length + 1, md, src: img.src, alt: img.alt, from, to, gap: texts.length };
    all.push(last);
    gaps.at(-1).push(last);
  };
  for (const b of blocksOf(text)) {
    const indented = /^(\s{2,}|\t)/.test(b.text);
    if (!indented && /^(image|para|html)$/.test(b.kind)) {
      const found = [...b.text.matchAll(new RegExp(ONE, 'gi'))];
      const rest = b.text.replace(new RegExp(ONE, 'gi'), '').replace(/<br\s*\/?>|\\$|&nbsp;/gim, '');
      if (found.length && !rest.trim()) {
        for (const m of found) add(m[0], b.from + m.index, b.from + m.index + m[0].length, read(m[0]));
        continue;
      }
      // With its caption, or in a box of HTML, it moves as a whole.
      const words = b.kind === 'html' ? rest.replace(/<figcaption\b[^]*?<\/figcaption>/gi, '').replace(/<[^>]*>/g, '') : rest;
      if (found.length && (b.kind === 'html' ? !words.trim() : found.length === 1 && found[0].index === 0 && isCaption(words))) {
        add(b.text, b.from, b.to, read(found[0][0]));
        last = null;   // it has its caption
        continue;
      }
    }
    if (last && !indented && /^(para|html)$/.test(b.kind) && isCaption(b.text)) {
      last.md = text.slice(last.from, b.to);
      last.to = b.to;
      last = null;
      continue;
    }
    last = null;
    texts.push(b);
    gaps.push([]);
  }
  return { text, texts, gaps, all };
}

// Where an image may go when put after block k: not above the title, and
// not within a list, which it would cut in two.
function allowed(texts, k) {
  k = Math.max(texts[0]?.kind === 'h1' ? 1 : 0, Math.min(k, texts.length));
  // A list may follow a line of text with nothing between, so lines count.
  const listed = line => /^(\s{2,}|\t|\s*([-*+]|\d+[.)])\s)/.test(line);
  while (k > 0 && k < texts.length && listed(texts[k - 1].text.split('\n').pop()) && listed(texts[k].text.split('\n')[0])) k++;
  return k;
}

// Puts the article together again with other images in the gaps. A gap with
// the same ones as before is left exactly as it was.
function build({ text, texts, gaps }, next) {
  let out = '', at = 0;
  for (let k = 0; k <= texts.length; k++) {
    const end = k < texts.length ? texts[k].from : text.length;
    if (next[k].length === gaps[k].length && next[k].every((f, i) => f === gaps[k][i])) out += text.slice(at, end);
    else {
      const mds = next[k].map(f => f.md).join('\n\n');
      out += k === 0 ? (mds && mds + '\n\n') : k === texts.length ? (mds && '\n\n' + mds) + '\n' : '\n\n' + (mds && mds + '\n\n');
    }
    if (k < texts.length) { out += texts[k].text; at = texts[k].to; }
  }
  return out;
}

// What moving images would come to: [{ figure, to }] for those that would
// change places. places is [[n, k]], image n after block k.
export function movesOf(figs, places) {
  return places.flatMap(([n, k]) => {
    const figure = figs.all[n - 1], to = figure && allowed(figs.texts, k);
    return !figure || to === figure.gap ? [] : [{ figure, to }];
  });
}

export function moveFigures(figs, moves) {
  const next = figs.gaps.map(g => g.filter(f => !moves.some(m => m.figure === f)));
  for (const { figure, to } of moves) next[to].push(figure);
  for (const g of next) g.sort((a, b) => a.n - b.n);
  return build(figs, next);
}

// ---- rewrites -------------------------------------------------------------

const nameOf = src => {
  const name = src.split(/[?#]/)[0].split(/[\\/]/).pop();
  try { return decodeURIComponent(name).toLowerCase(); } catch { return name.toLowerCase(); }
};

const pairs = s => {
  const out = new Map(), t = s.toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');
  for (let i = 0; i < t.length - 1; i++) out.set(t.slice(i, i + 2), (out.get(t.slice(i, i + 2)) || 0) + 1);
  return out;
};
function alike(a, b) {
  const x = pairs(a), y = pairs(b);
  let both = 0, total = 0;
  for (const [k, n] of x) { both += Math.min(n, y.get(k) || 0); total += n; }
  for (const n of y.values()) total += n;
  return total ? 2 * both / total : 0;
}

// Whether the person asked for images to go.
const DROPS = /(删|去掉|移除|不要|清除|拿掉)[^。，,.;；]{0,12}(图|照片|截图)|(图|照片|截图)[^。，,.;；]{0,8}(删|去掉|移除|不要|清除|拿掉)|\b(remove|delete|drop|without)\b[^.;]{0,24}\b(images?|pictures?|photos?|screenshots?|figures?)\b/i;

// Rewriting loses images now and then, or spoils their paths. Resolves to
// the rewritten text with those of the original in it, and how many it took.
export function keepImages(before, after, said = '') {
  if (!before || DROPS.test(said)) return { text: after, back: 0 };
  const left = imagesIn(after), missing = [];
  for (const img of imagesIn(before)) {
    const i = left.findIndex(x => x.src === img.src);
    if (i >= 0) left.splice(i, 1); else missing.push(img);
  }
  if (!missing.length) return { text: after, back: 0 };
  let text = after, back = 0;
  const lost = [], fixes = [];
  for (const img of missing) {
    const i = left.findIndex(x => nameOf(x.src) === nameOf(img.src) || (img.alt && x.alt === img.alt));
    if (i < 0) { lost.push(img); continue; }
    fixes.push([left[i], img]);
    left.splice(i, 1);
  }
  for (const [bad, good] of fixes.sort((a, b) => b[0].at - a[0].at)) {
    text = text.slice(0, bad.at) + good.md + text.slice(bad.at + bad.md.length);
    back++;
  }
  if (!lost.length) return { text, back };
  // A few words stay a few words.
  if (!before.trim().includes('\n') && !text.trim().includes('\n') && !figuresOf(before).all.length) {
    return { text: text + lost.map(i => i.md).join(''), back: back + lost.length };
  }
  const old = figuresOf(before), now = figuresOf(text);
  const next = now.gaps.map(g => [...g]);
  for (const img of lost) {
    // After the block most like the one it used to come after.
    const k = old.all.find(f => f.from <= img.at && img.at < f.to)?.gap ?? old.texts.findIndex(b => b.from <= img.at && img.at < b.to) + 1;
    let to = 0;
    if (k > 0 && now.texts.length) {
      const scores = now.texts.map(b => alike(b.text, old.texts[k - 1].text)), top = Math.max(...scores);
      to = top >= 0.3 ? scores.indexOf(top) + 1 : Math.round(k / old.texts.length * now.texts.length);
    }
    next[allowed(now.texts, to)].push({ md: img.md });
  }
  return { text: build(now, next), back: back + lost.length };
}
