// The desktop app's own texts in Chinese or English. As in the page
// (assets/i18n.js there), the Chinese is the key for the English.
const en = {
  '还有内容没保存': 'Some text is not saved yet',
  '自动保存没有成功。返回后可以查看原因，或先把内容复制出来。': 'Saving did not work. Go back to see why, or copy your text first.',
  '返回编辑': 'Back to Editing',
  '放弃改动并关闭': 'Discard Changes and Close',
  '在浏览器中打开链接': 'Open Link in Browser',
  '剪切': 'Cut',
  '复制': 'Copy',
  '粘贴': 'Paste',
  '粘贴为纯文本': 'Paste as Plain Text',
  '全选': 'Select All',
  '导出 PDF 失败': 'Could not export the PDF',
  '没有麦克风权限': 'No access to the microphone',
  '在「系统设置 → 隐私与安全性 → 麦克风」里允许 cowrite，然后重新打开。': 'Allow cowrite under System Settings → Privacy & Security → Microphone, then open it again.',
  '打开文件夹': 'Open Folder',
  '直接编辑里面的 Markdown 文件，不会复制': 'Edits the Markdown files in it in place, without copying',
  '打开文件': 'Open File',
  '直接编辑原文件，不会复制': 'Edits the original file, without copying',
  'Markdown 和文本': 'Markdown and Text',
  '有文件没能打开': 'Some files could not be opened',
  '选择文章目录': 'Choose Articles Folder',
  '选择存放文章的目录': 'Choose the folder to keep your articles in',
  '切换文章目录？': 'Change the articles folder?',
  '{0}\n\ncowrite 会在里面建 posts/ 和 .cowrite/，然后重新打开。原目录里的文章不会移动。': '{0}\n\ncowrite creates posts/ and .cowrite/ in it and opens again. Articles in the old folder are not moved.',
  '切换并重新打开': 'Change and Reopen',
  '取消': 'Cancel',
  '打不开目录': 'Could not open the folder',
  '设置…': 'Settings…',
  '关于 cowrite': 'About cowrite',
  '隐藏 cowrite': 'Hide cowrite',
  '隐藏其他': 'Hide Others',
  '全部显示': 'Show All',
  '退出 cowrite': 'Quit cowrite',
  '文件': 'File',
  '新建文章': 'New Article',
  '新建文件夹…': 'New Folder…',
  '打开文件…': 'Open File…',
  '打开文件夹…': 'Open Folder…',
  '导入文件…': 'Import Files…',
  '导入文件夹…': 'Import Folder…',
  '导出…': 'Export…',
  '发布…': 'Publish…',
  '打开文章目录': 'Show Articles Folder',
  '更换文章目录…': 'Change Articles Folder…',
  '关闭窗口': 'Close Window',
  '退出': 'Quit',
  '编辑': 'Edit',
  '撤销': 'Undo',
  '重做': 'Redo',
  '显示': 'View',
  '显示 / 隐藏预览': 'Show / Hide Preview',
  '实际大小': 'Actual Size',
  '放大': 'Zoom In',
  '缩小': 'Zoom Out',
  '全屏': 'Full Screen',
  '窗口': 'Window',
  '帮助': 'Help',
  '打开日志目录': 'Open Logs Folder',
  '开发者工具': 'Developer Tools',
  '写作服务意外停止': 'The writing service stopped unexpectedly',
  '重新启动后，没保存的内容会自动再保存一次。\n\n': 'Once it is restarted, unsaved text is saved again by itself.\n\n',
  '重新启动': 'Restart',
  'cowrite 启动失败': 'cowrite could not start',
  '文章目录：{0}\n\n{1}': 'Articles folder: {0}\n\n{1}',
  '重试': 'Try Again',
  '端口 {0} 及其后 50 个端口都被占用': 'Port {0} and the 50 after it are all in use',
  '写作服务启动超时\n': 'The writing service took too long to start\n',
  '无法运行 {0}：{1}': 'Could not run {0}: {1}',
  '写作服务启动后立即退出': 'The writing service quit right after starting',
};

let language = 'zh';
const setLanguage = to => { language = to; };

// T('保存'), or T`端口 ${port}`, whose key is '端口 {0}'.
function T(text, ...values) {
  const key = typeof text === 'string' ? text
    : text.reduce((out, part, i) => `${out}{${i - 1}}${part}`);
  return ((language === 'en' && en[key]) || key).replace(/\{(\d+)\}/g, (_, i) => values[i]);
}

module.exports = { T, en, setLanguage };
