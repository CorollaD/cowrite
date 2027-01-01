// The article as numbered blocks, for finding "the second paragraph" and
// changing it. Everything here is text in, text out.

const PREFIX = /^(\s*(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?|#{1,6}\s+|>\s?)/;

function kindOf(line) {
  const h = line.match(/^(#{1,6})\s/);
  if (h) return 'h' + h[1].length;
  if (/^\s{0,3}(```|~~~)/.test(line)) return 'code';
  if (/^\$\$/.test(line)) return 'math';
  if (/^\s*([-*+]|\d+[.)])\s/.test(line)) return 'list';
  if (/^\s{0,3}>/.test(line)) return 'quote';
  if (/^\s*\|/.test(line)) return 'table';
  if (/^\s*!\[[^\]]*\]\([^)]*\)\s*$/.test(line)) return 'image';
  if (/^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(line)) return 'hr';
  if (/^\s*</.test(line)) return 'html';
  return 'para';
}
const NAMES = { code: '代码', math: '公式', list: '列表', quote: '引用', table: '表格', image: '图片', hr: '分割线', html: 'HTML' };

// Blocks as { n, from, to, text, kind, para }, where para counts only
// paragraphs of text, from 1, which is what people count.
export function blocksOf(text) {
  const out = [];
  let open = null, fence = '', at = 0, para = 0;
  const end = () => {
    if (!open) return;
    open.text = text.slice(open.from, open.to);
    open.n = out.length + 1;
    if (open.kind === 'para') open.para = ++para;
    out.push(open);
    open = null;
  };
  for (const line of text.split('\n')) {
    const from = at, to = at + line.length;
    at = to + 1;
    if (fence) {
      open.to = to;
      if (fence === '$$' ? line.trimEnd().endsWith('$$') : new RegExp(`^\\s{0,3}${fence[0]}{${fence.length},}\\s*$`).test(line)) { fence = ''; end(); }
      continue;
    }
    if (!line.trim()) { end(); continue; }
    const kind = kindOf(line);
    if (open && (/^(h\d|code|math)$/.test(kind) || (kind === 'hr' && open.kind !== 'para'))) end();
    if (!open) open = { from, to, kind };
    open.to = to;
    if (kind === 'code') fence = line.trim().match(/^(`+|~+)/)[1];
    else if (kind === 'math' && !/^\$\$.*\S.*\$\$\s*$/.test(line)) fence = '$$';
    else if (/^h\d$/.test(kind)) end();
  }
  end();
  return out;
}

const clip = (s, n) => s.length > n ? s.slice(0, n) + '…' : s;

// Blocks in words for the model. What does not fit in room characters is
// cut short, block by block, so that every block is still there.
export function listBlocks(blocks, room = 6000) {
  if (!blocks.length) return '（空的）';
  const total = blocks.reduce((n, b) => n + b.text.length, 0);
  const each = total <= room ? Infinity : Math.max(24, Math.floor(room / blocks.length));
  const lines = blocks.slice(0, 400).map(b => {
    const what = b.para ? `第${b.para}段` : b.kind[0] === 'h' && b.kind.length === 2 && b.kind !== 'hr' ? `${b.kind[1]}级标题` : NAMES[b.kind];
    return `[${b.n}·${what}] ${clip(b.text, each)}`;
  });
  if (blocks.length > 400) lines.push(`……还有 ${blocks.length - 400} 块`);
  if (each < Infinity) lines.push('（有的块只显示了开头，要看全文用 read_article）');
  return lines.join('\n');
}

// Puts markdown in as a block of its own after block n, or first for 0.
export function insertAfter(text, blocks, n, md) {
  md = md.trim();
  if (!blocks.length) return md + '\n';
  if (n <= 0) return md + '\n\n' + text.replace(/^\n+/, '');
  const at = blocks[Math.min(n, blocks.length) - 1].to;
  const rest = text.slice(at).replace(/^\n+/, '');
  return text.slice(0, at) + '\n\n' + md + '\n' + (rest ? '\n' + rest : '');
}

export function removeBlocks(text, blocks, from, to) {
  const head = text.slice(0, blocks[from - 1].from).replace(/\n+$/, '');
  const tail = text.slice(blocks[to - 1].to).replace(/^\n+/, '');
  return head + (head && tail ? '\n\n' : '') + tail + (head && !tail ? '\n' : '');
}

const WRAPS = { bold: ['**', '**'], italic: ['*', '*'], strike: ['~~', '~~'], underline: ['<u>', '</u>'], code: ['`', '`'] };
const STYLES = { color: 'color', highlight: 'background-color', size: 'font-size', font: 'font-family' };
export const INLINE = [...Object.keys(WRAPS), ...Object.keys(STYLES), 'link'];
export const BLOCK = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'paragraph', 'quote', 'ul', 'ol', 'todo'];

// Gives words a style, or takes it away. What is already so stays as it is.
export function styleWords(s, style, value, remove) {
  if (style === 'link') {
    const bare = s.replace(/^\[([^\]]*)\]\([^)]*\)$/, '$1');
    return remove ? bare : `[${bare}](${value})`;
  }
  if (WRAPS[style]) {
    const [a, b] = WRAPS[style];
    const has = s.length > a.length + b.length && s.startsWith(a) && s.endsWith(b) &&
      (style !== 'italic' || !s.startsWith('**') || s.startsWith('***'));
    if (has) return remove ? s.slice(a.length, -b.length) : s;
    return remove ? s : a + s + b;
  }
  const prop = STYLES[style];
  const bare = s.replace(new RegExp(`^<span style="${prop}: [^"]*">([^]*)</span>$`), '$1');
  return remove ? bare : `<span style="${prop}: ${value}">${bare}</span>`;
}

// The same for whole lines, leaving alone what the line begins with.
export function styleLines(text, style, value, remove) {
  return text.split('\n').map(line => {
    const mark = line.match(PREFIX)?.[0] || '', body = line.slice(mark.length);
    return body.trim() ? mark + styleWords(body, style, value, remove) : line;
  }).join('\n');
}

export function setBlock(text, kind) {
  let n = 0;
  return text.split('\n').map(line => {
    const body = line.replace(PREFIX, '');
    if (!body.trim()) return line;
    n++;
    if (/^h\d$/.test(kind)) return '#'.repeat(kind[1]) + ' ' + body;
    return ({ quote: '> ', ul: '- ', ol: `${n}. `, todo: '- [ ] ' }[kind] ?? '') + body;
  }).join('\n');
}

// Where two texts differ, as a range in the second.
export function changed(a, b) {
  let from = 0, tail = 0;
  const max = Math.min(a.length, b.length);
  while (from < max && a[from] === b[from]) from++;
  while (tail < max - from && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++;
  return { from, to: b.length - tail };
}
