// The interface in Chinese or English. The Chinese text is written where it
// is used and serves as the key; en.js holds the English for it.

import en from './en.js';

const chosen = localStorage.getItem('cw.lang');   // 'zh', 'en', or none to go by the system
export const language = chosen === 'zh' || chosen === 'en' ? chosen
  : navigator.language.toLowerCase().startsWith('zh') ? 'zh' : 'en';
export const locale = language === 'zh' ? 'zh-CN'
  : navigator.language.startsWith('en') ? navigator.language : 'en-US';

const fill = (text, values) => typeof text === 'function' ? text(...values)
  : text.replace(/\{(\d+)\}/g, (_, i) => values[i]);

// T('保存'), or T`已导入 ${n} 个音频`, whose key is '已导入 {0} 个音频'.
export function T(text, ...values) {
  const key = typeof text === 'string' ? text
    : text.reduce((out, part, i) => `${out}{${i - 1}}${part}`);
  return fill(language === 'en' ? en[key] ?? key : key, values);
}

// What the server says is finished text, so keys with something filled in
// are matched as patterns, the most specific first.
let patterns = null;
const HAN = /[\u4e00-\u9fff（）：]/;
const escaped = s => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
function makePatterns() {
  return Object.keys(en).filter(k => /\{\d+\}/.test(k)).map(key => {
    const parts = key.split(/\{\d+\}/);
    return {
      key, size: parts.join('').length,
      // A name in 「」 is the user's own and stays as it is.
      own: parts.slice(0, -1).map(p => p.endsWith('「')),
      re: new RegExp('^' + parts.map(escaped).join('([^]*?)') + '$'),
    };
  }).sort((a, b) => b.size - a.size);
}
export function fromServer(text) {
  if (language !== 'en' || !text || !HAN.test(text)) return text;
  if (en[text] !== undefined) return fill(en[text], []);
  if (text.includes('\n')) return text.split('\n').map(fromServer).join('\n');
  patterns ||= makePatterns();
  for (const { key, own, re } of patterns) {
    const m = text.match(re);
    if (m) return fill(en[key], m.slice(1).map((v, i) => own[i] ? v : fromServer(v)));
  }
  // Something in English in front, as errors are passed up.
  const m = text.match(/^([\x20-\x7e]+: )([^]*)$/);
  return m ? m[1] + fromServer(m[2]) : text;
}

function translatePage() {
  document.documentElement.lang = 'en';
  const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
  for (let node = walk.currentNode; node; node = walk.nextNode()) {
    if (node.nodeType === Node.TEXT_NODE) {
      const key = node.data.trim().replace(/\s+/g, ' ');
      if (en[key] !== undefined) node.data = node.data.replace(/\S[^]*\S|\S/, () => en[key]);
      continue;
    }
    for (const name of ['title', 'placeholder', 'aria-label', 'data-placeholder']) {
      const key = node.getAttribute(name);
      if (key && en[key] !== undefined) node.setAttribute(name, en[key]);
    }
  }
  // The manuscript paper on the empty page, ten cells to a row.
  const cells = [...document.querySelectorAll('.paper i')];
  [...'  Pick oneor start anew page.'.padEnd(cells.length)].forEach((c, i) => {
    cells[i].textContent = c.trim();
    cells[i].classList.toggle('here', i === 29);
  });
}
if (language === 'en') translatePage();

// Changing it loads the page again; the caller saves first.
export const languageChoice = chosen || '';
export function setLanguage(choice) {
  if (choice) localStorage.setItem('cw.lang', choice);
  else localStorage.removeItem('cw.lang');
}
