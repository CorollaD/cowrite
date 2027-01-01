// How the app looks while writing: colours, fonts and spacing, set on the
// settings page and, for some, in the ⋯ menu. None of it touches the files
// or what is published.

import * as app from './app.js';
import { T } from './i18n.js';
import { el } from './ui.js';

const { $, editor } = app;
const root = document.documentElement;

const SKINS = [
  ['paper', T('纸白')], ['sepia', T('米黄')], ['mint', T('薄荷')],
  ['sage', T('淡绿')], ['sky', T('天青')],
  ['dark', T('深褐')], ['nord', T('极夜')], ['ink', T('墨蓝')],
];
// The first is what app.css has. The rest name what macOS, Windows and
// Linux have of each kind.
const FONTS = [
  ['sans', T('黑体'), ''],
  ['song', T('宋体'), '"Songti SC", STSong, "Noto Serif CJK SC", "Source Han Serif SC", SimSun, serif'],
  ['kai', T('楷体'), '"Kaiti SC", STKaiti, KaiTi, "LXGW WenKai", "AR PL UKai CN", serif'],
  ['fang', T('仿宋'), 'STFangsong, FangSong, FangSong_GB2312, serif'],
  ['round', T('圆体'), '"Yuanti SC", YouYuan, ui-rounded, "PingFang SC", "Microsoft YaHei", sans-serif'],
  ['mono', T('等宽'), 'ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, "PingFang SC", "Microsoft YaHei", monospace'],
];
const OTHER = 'name:';   // followed by the name of a font on this computer
const SIZES = ['14', '16', '18', '20', '22', '24'];
const LEADINGS = [['1.6', T('紧凑')], ['1.85', T('标准')], ['2.1', T('宽松')], ['2.4', T('很宽')]];
const WIDTHS = [['720px', T('窄')], ['1040px', T('标准')], ['1280px', T('宽')], ['100vw', T('全宽')]];
const WIDTH_MIGRATE = { '620px': '720px', '760px': '1040px', '920px': '1280px' };

const DEFAULTS = { skin: 'paper', font: 'sans', ui: 'sans', size: '16', leading: '1.85', width: '1040px' };
const KEYS = { skin: 'cw.skin', font: 'cw.font', ui: 'cw.uifont', size: 'cw.size', leading: 'cw.leading', width: 'cw.width' };
const STYLES = [
  [T('简洁'), { skin: 'paper', font: 'sans', leading: '1.85', width: '1040px' }],
  [T('书卷'), { skin: 'sepia', font: 'song', leading: '2.1', width: '720px' }],
  [T('手札'), { skin: 'mint', font: 'kai', leading: '2.1', width: '1040px' }],
  [T('清新'), { skin: 'sky', font: 'round', leading: '1.85', width: '1040px' }],
  [T('夜读'), { skin: 'dark', font: 'song', leading: '2.1', width: '1040px' }],
  [T('终端'), { skin: 'nord', font: 'mono', leading: '1.85', width: '1280px' }],
];

const has = list => v => list.some(x => (Array.isArray(x) ? x[0] : x) === v);
const isFont = v => has(FONTS)(v) || (v.startsWith(OTHER) && v.length > OTHER.length);
const VALID = { skin: has(SKINS), font: isFont, ui: isFont, size: has(SIZES), leading: has(LEADINGS), width: has(WIDTHS) };

function familyOf(font) {
  if (!font.startsWith(OTHER)) return FONTS.find(f => f[0] === font)[2];
  return `"${font.slice(OTHER.length).replace(/["\\]/g, '')}", "PingFang SC", "Microsoft YaHei", sans-serif`;
}

const look = {};
for (const [k, key] of Object.entries(KEYS)) {
  let saved = localStorage.getItem(key);
  if (k === 'width' && saved && WIDTH_MIGRATE[saved]) {
    saved = WIDTH_MIGRATE[saved];
    localStorage.setItem(key, saved);
  }
  look[k] = saved && VALID[k](saved) ? saved : DEFAULTS[k];
}

const controls = [];   // each brings itself in line with look

function setVar(name, value) {
  if (value) root.style.setProperty(name, value);
  else root.style.removeProperty(name);
}

function apply() {
  // What the browser wrote into rich text to keep it looking as it did
  // would otherwise stand out from now on, and be saved.
  app.dropInherited();
  root.dataset.skin = look.skin;
  setVar('--write-font', familyOf(look.font));
  setVar('--heading-font', look.font === 'sans' || look.font === 'song' ? '' : familyOf(look.font));
  setVar('--ui-font', familyOf(look.ui));
  setVar('--leading', look.leading);
  document.body.style.setProperty('--scale', look.size / 16);
  document.body.style.setProperty('--measure', look.width);
  for (const draw of controls) draw();
  // Asked to measure, CodeMirror still skips the lines while the height of
  // it all is the same, as with a short article. It sets this itself once
  // fonts have loaded.
  editor.view.viewState.mustMeasureContent = 'refresh';
  editor.view.requestMeasure();
}

function change(next) {
  const skin = look.skin;
  Object.assign(look, next);
  for (const k of Object.keys(next)) localStorage.setItem(KEYS[k], look[k]);
  apply();
  // The preview is a document of its own, which has to be told.
  if (look.skin !== skin) app.renderPreview();
}

// ---- controls -------------------------------------------------------------

function choice(select, k, options) {
  select.replaceChildren(...options.map(([value, textContent]) => el('option', { value, textContent })));
  select.onchange = () => change({ [k]: select.value });
  controls.push(() => { select.value = look[k]; });
}
const sizes = SIZES.map(s => [s, s === '16' ? T('16（标准）') : s]);
choice($('#skin'), 'skin', SKINS);
choice($('#fmtScale'), 'size', sizes);
choice($('#fmtWidth'), 'width', WIDTHS);
choice($('#lookSize'), 'size', sizes);
choice($('#lookLeading'), 'leading', LEADINGS);
choice($('#lookWidth'), 'width', WIDTHS);

// Whether a font is there: text set in it differs from its fallback.
const pen = document.createElement('canvas').getContext('2d');
function installed(name) {
  const width = family => { pen.font = `40px ${family}`; return pen.measureText('永字八法 mWil10').width; };
  return ['monospace', 'serif', 'sans-serif'].some(f => width(`"${name.replace(/["\\]/g, '')}", ${f}`) !== width(f));
}

function fontChoice(select, input, note, k) {
  select.replaceChildren(
    ...FONTS.map(([value, textContent, family]) => {
      const o = el('option', { value, textContent });
      o.style.fontFamily = family;
      return o;
    }),
    el('option', { value: OTHER, textContent: T('其他字体…') }));
  const check = () => {
    const name = input.value.trim();
    note.textContent = !select.value.startsWith(OTHER) || !name || installed(name) ? ''
      : T('这台电脑上没找到这个字体，检查一下名字');
  };
  select.onchange = () => {
    input.hidden = select.value !== OTHER;
    check();
    if (!input.hidden) { input.focus(); if (!input.value.trim()) return; }
    change({ [k]: input.hidden ? select.value : OTHER + input.value.trim() });
  };
  input.onchange = () => {
    const name = input.value.trim();
    check();
    if (name) change({ [k]: OTHER + name });
  };
  // Otherwise it would submit the form, which saves the AI settings.
  input.onkeydown = e => {
    if (e.key !== 'Enter' || e.isComposing) return;
    e.preventDefault();
    input.onchange();
  };
  controls.push(() => {
    const other = look[k].startsWith(OTHER);
    select.value = other ? OTHER : look[k];
    if (other) input.value = look[k].slice(OTHER.length);
    input.hidden = !other;
    check();
  });
}
fontChoice($('#lookFont'), $('#lookFontName'), $('#lookFontNote'), 'font');
fontChoice($('#lookUI'), $('#lookUIName'), $('#lookUINote'), 'ui');

// Quick writing-font picker in the ⋯ menu, kept in sync with look.font.
const quickFont = $('#fmtWriteFont');
if (quickFont) {
  const renderQuickFont = () => {
    const opts = FONTS.map(([value, textContent, family]) => {
      const o = el('option', { value, textContent });
      o.style.fontFamily = family;
      return o;
    });
    if (look.font.startsWith(OTHER)) {
      const name = look.font.slice(OTHER.length);
      const o = el('option', { value: look.font, textContent: name });
      o.style.fontFamily = familyOf(look.font);
      opts.push(o);
    }
    opts.push(el('option', { value: OTHER, textContent: T('其他字体…') }));
    quickFont.replaceChildren(...opts);
    quickFont.value = look.font;
  };
  quickFont.onchange = () => {
    if (quickFont.value === OTHER) {
      quickFont.value = look.font;
      $('#moreMenu')?.hidePopover?.();
      app.openSettings('look');
      setTimeout(() => {
        const sel = $('#lookFont'), input = $('#lookFontName');
        sel.value = OTHER;
        input.hidden = false;
        input.focus();
      });
      return;
    }
    change({ font: quickFont.value });
  };
  controls.push(renderQuickFont);
}

// A button that shows what it stands for: a skin, and text in a font.
function card(name, style) {
  const b = el('button', { type: 'button', className: 'look-card' }, el('b', { textContent: T('永'), ariaHidden: 'true' }), el('span', { textContent: name }));
  b.dataset.skin = style.skin;
  if (style.font) b.firstChild.style.fontFamily = familyOf(style.font) || 'inherit';
  b.onclick = () => change(style);
  controls.push(() => {
    b.setAttribute('aria-pressed', Object.entries(style).every(([k, v]) => look[k] === v));
  });
  return b;
}
$('#lookStyles').append(...STYLES.map(([name, style]) => card(name, style)));
$('#lookSkins').append(...SKINS.map(([skin, name]) => card(name, { skin })));

$('#lookReset').onclick = () => change({ ...DEFAULTS });
$('#lookDone').onclick = () => $('#aiDialog').close();
$('#lookMore').onclick = () => app.openSettings('look');

apply();
// It may have been drawn already, in the default colours.
app.renderPreview();
