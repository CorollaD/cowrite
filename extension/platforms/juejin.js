export const juejin = {
  id: 'juejin',
  name: '掘金',
  editorURL: 'https://juejin.cn/editor/drafts/new',
  loginCookie: { url: 'https://juejin.cn', name: 'sessionid' },

  // Juejin's editor is markdown-native, so the markdown goes in directly
  // and renders with its own pipeline rather than pasted HTML.
  //
  // images are files on this computer; template is the markdown with each
  // one's address replaced by its ref. Returns the images that did not make
  // it as failed, whose addresses are left as they were.
  fill: async function ({ title, markdown, template, images }) {
    try {
      const titleEl = await window.__cw_waitFor('input[placeholder*="标题"]');
      if (!titleEl) throw new Error('找不到掘金的标题输入框，编辑器结构可能变了');
      window.__cw_setValue(titleEl, title);

      const cm = await window.__cw_waitFor('.CodeMirror, .bytemd-editor .CodeMirror, textarea');
      if (!cm) throw new Error('找不到掘金的正文编辑器，编辑器结构可能变了');

      const failed = [];
      if (cm.CodeMirror) {
        let text = markdown;
        if (images?.length) {
          const urls = await window.__cw_uploadImages(cm.CodeMirror, images);
          text = template;
          for (const image of images) {
            text = text.split(image.ref).join(urls[image.ref] || image.src);
            if (!urls[image.ref]) failed.push(image.name);
          }
        }
        cm.CodeMirror.setValue(text);
      } else {
        if (!window.__cw_setValue(cm, markdown)) throw new Error('无法填入掘金正文');
        failed.push(...(images || []).map(image => image.name));
      }
      return { ok: true, url: location.href, failed };
    } catch (err) {
      return { error: err.message };
    }
  },
};
