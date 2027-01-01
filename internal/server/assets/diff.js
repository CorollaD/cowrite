// Lightweight line + inline diff renderer for AI rewrites and version history.

import { T } from './i18n.js';

const MAX_LCS_CELLS = 400000;

function splitLines(text) {
  if (!text) return [];
  return String(text).replace(/\r\n/g, '\n').split('\n');
}

// Computes line-level diff ops: { type: 'eq' | 'del' | 'add', text: string }.
export function diffLines(beforeText, afterText) {
  const a = splitLines(beforeText);
  const b = splitLines(afterText);

  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length - 1, endB = b.length - 1;
  while (endA >= start && endB >= start && a[endA] === b[endB]) { endA--; endB--; }

  const out = [];
  for (let i = 0; i < start; i++) out.push({ type: 'eq', text: a[i] });

  const midA = a.slice(start, endA + 1);
  const midB = b.slice(start, endB + 1);
  const m = midA.length, n = midB.length;

  if (m === 0) {
    for (const line of midB) out.push({ type: 'add', text: line });
  } else if (n === 0) {
    for (const line of midA) out.push({ type: 'del', text: line });
  } else if (m * n <= MAX_LCS_CELLS) {
    const dp = Array.from({ length: m + 1 }, () => new Uint32Array(n + 1));
    for (let i = m - 1; i >= 0; i--) {
      for (let j = n - 1; j >= 0; j--) {
        dp[i][j] = midA[i] === midB[j]
          ? dp[i + 1][j + 1] + 1
          : (dp[i + 1][j] >= dp[i][j + 1] ? dp[i + 1][j] : dp[i][j + 1]);
      }
    }
    let i = 0, j = 0;
    while (i < m && j < n) {
      if (midA[i] === midB[j]) {
        out.push({ type: 'eq', text: midA[i] });
        i++; j++;
      } else if (dp[i + 1][j] >= dp[i][j + 1]) {
        out.push({ type: 'del', text: midA[i++] });
      } else {
        out.push({ type: 'add', text: midB[j++] });
      }
    }
    while (i < m) out.push({ type: 'del', text: midA[i++] });
    while (j < n) out.push({ type: 'add', text: midB[j++] });
  } else {
    // Fallback for very long documents so the UI never freezes.
    for (const line of midA) out.push({ type: 'del', text: line });
    for (const line of midB) out.push({ type: 'add', text: line });
  }

  for (let i = endA + 1; i < a.length; i++) out.push({ type: 'eq', text: a[i] });
  return out;
}

// Highlights the changed middle span between two paired lines.
function inlineSpans(a, b) {
  const ca = [...a], cb = [...b];
  let p = 0;
  while (p < ca.length && p < cb.length && ca[p] === cb[p]) p++;
  let sa = ca.length - 1, sb = cb.length - 1;
  while (sa >= p && sb >= p && ca[sa] === cb[sb]) { sa--; sb--; }
  return {
    del: [ca.slice(0, p).join(''), ca.slice(p, sa + 1).join(''), ca.slice(sa + 1).join('')],
    add: [cb.slice(0, p).join(''), cb.slice(p, sb + 1).join(''), cb.slice(sb + 1).join('')],
  };
}

function makeLine(type, text, parts = null) {
  const row = document.createElement('div');
  row.className = 'diff-line ' + type;
  const sign = document.createElement('span');
  sign.className = 'diff-sign';
  sign.textContent = type === 'add' ? '+' : type === 'del' ? '−' : ' ';
  const body = document.createElement('span');
  body.className = 'diff-body';
  if (parts) {
    if (parts[0]) body.append(parts[0]);
    if (parts[1]) {
      const mark = document.createElement(type === 'add' ? 'ins' : 'del');
      mark.textContent = parts[1];
      body.append(mark);
    }
    if (parts[2]) body.append(parts[2]);
  } else {
    body.textContent = text || ' ';
  }
  row.append(sign, body);
  return row;
}

// Renders a compact contextual diff into a DocumentFragment.
export function renderDiff(beforeText, afterText, { context = 2 } = {}) {
  const frag = document.createDocumentFragment();
  const ops = diffLines(beforeText, afterText);
  let added = 0, removed = 0;
  for (const op of ops) {
    if (op.type === 'add') added++;
    else if (op.type === 'del') removed++;
  }

  const head = document.createElement('div');
  head.className = 'diff-summary';
  if (!added && !removed) {
    head.textContent = T('内容没有变化');
    frag.append(head);
    return frag;
  }
  const addSpan = document.createElement('span');
  addSpan.className = 'diff-stat-add';
  addSpan.textContent = `+${added}`;
  const delSpan = document.createElement('span');
  delSpan.className = 'diff-stat-del';
  delSpan.textContent = `−${removed}`;
  head.append(T('改动：'), addSpan, ' ', delSpan);
  frag.append(head);

  // Decide which equal lines to keep around changes.
  const keep = new Uint8Array(ops.length);
  for (let i = 0; i < ops.length; i++) {
    if (ops[i].type === 'eq') continue;
    const lo = Math.max(0, i - context), hi = Math.min(ops.length - 1, i + context);
    for (let k = lo; k <= hi; k++) keep[k] = 1;
  }

  const box = document.createElement('div');
  box.className = 'diff-lines';
  let skipped = 0;
  for (let i = 0; i < ops.length; i++) {
    if (!keep[i]) { skipped++; continue; }
    if (skipped > 0) {
      const gap = document.createElement('div');
      gap.className = 'diff-gap';
      gap.textContent = T`… 省略 ${skipped} 行未改动 …`;
      box.append(gap);
      skipped = 0;
    }
    // Pair single del followed by single add for sharper inline highlighting.
    if (ops[i].type === 'del' && ops[i + 1]?.type === 'add' &&
      ops[i - 1]?.type !== 'del' && ops[i + 2]?.type !== 'add') {
      const spans = inlineSpans(ops[i].text, ops[i + 1].text);
      box.append(makeLine('del', ops[i].text, spans.del), makeLine('add', ops[i + 1].text, spans.add));
      i++;
      continue;
    }
    box.append(makeLine(ops[i].type, ops[i].text));
  }
  if (skipped > 0) {
    const gap = document.createElement('div');
    gap.className = 'diff-gap';
    gap.textContent = T`… 省略 ${skipped} 行未改动 …`;
    box.append(gap);
  }
  frag.append(box);
  return frag;
}

// Takes one change back out of a text that may have been changed elsewhere
// since: before became after, and after became now. Null if what was changed
// then has itself been changed again.
export function takeBack(before, after, now) {
  if (now === after) return before;
  // Where each line of after is in now, or -1.
  const at = [];
  let n = 0;
  for (const op of diffLines(after, now)) {
    if (op.type === 'eq') at.push(n++);
    else if (op.type === 'del') at.push(-1);
    else n++;
  }
  const lines = splitLines(now), edits = [];
  let i = 0, open = null;
  const close = () => {
    if (!open) return true;
    const { from, put } = open;
    open = null;
    if (i === from) {
      // Lines that had been taken out: back between the same neighbours.
      const where = from === 0 ? 0 : at[from - 1] >= 0 ? at[from - 1] + 1 : from < at.length ? at[from] : -1;
      if (where < 0) return false;
      edits.push([where, 0, put]);
      return true;
    }
    for (let k = from; k < i; k++) if (at[k] < 0 || at[k] !== at[from] + k - from) return false;
    // A line written right against it is part of the same paragraph.
    const above = at[from] - 1, below = at[from] + i - from;
    const apart = (line, old) => !lines[line]?.trim() || at[old] === line;
    if (lines[at[from]].trim() && !apart(above, from - 1) || lines[below - 1].trim() && !apart(below, i)) return false;
    edits.push([at[from], i - from, put]);
    return true;
  };
  for (const op of diffLines(after, before)) {
    if (op.type === 'eq') { if (!close()) return null; i++; continue; }
    open ||= { from: i, put: [] };
    if (op.type === 'del') i++; else open.put.push(op.text);
  }
  if (!close()) return null;
  for (const [from, count, put] of edits.reverse()) lines.splice(from, count, ...put);
  return lines.join('\n');
}
