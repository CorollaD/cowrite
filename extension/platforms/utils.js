// Helpers injected into the page's main world.
//
// Platform editors are React or ProseMirror based, so assigning .value
// directly does not register: the framework tracks its own state and
// overwrites the DOM on the next render. Setting through the native
// setter and dispatching the events the framework listens for is what
// makes the change stick.
export function injectUtils() {
  window.__cw_waitFor = (selector, timeout = 15000) =>
    new Promise(resolve => {
      const found = document.querySelector(selector);
      if (found) return resolve(found);

      const observer = new MutationObserver(() => {
        const el = document.querySelector(selector);
        if (el) {
          observer.disconnect();
          resolve(el);
        }
      });
      observer.observe(document.body, { childList: true, subtree: true });
      setTimeout(() => {
        observer.disconnect();
        resolve(document.querySelector(selector));
      }, timeout);
    });

  window.__cw_setValue = (el, value) => {
    if (!el) return false;
    el.focus();
    if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
      const proto = el.tagName === 'INPUT'
        ? window.HTMLInputElement.prototype
        : window.HTMLTextAreaElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
      if (setter) setter.call(el, value); else el.value = value;
      el.dispatchEvent(new Event('input', { bubbles: true }));
      el.dispatchEvent(new Event('change', { bubbles: true }));
      return true;
    }
    if (el.isContentEditable) {
      el.innerHTML = value;
      el.dispatchEvent(new InputEvent('input', { bubbles: true }));
      return true;
    }
    return false;
  };

  // Pasting is how rich content reaches a contenteditable editor with the
  // platform's own sanitizer and image handling applied.
  window.__cw_pasteHTML = (el, html) => {
    if (!el) return false;
    el.focus();
    const dt = new DataTransfer();
    dt.setData('text/html', html);
    dt.setData('text/plain', html.replace(/<[^>]+>/g, ''));
    return el.dispatchEvent(new ClipboardEvent('paste', {
      bubbles: true, cancelable: true, clipboardData: dt,
    }));
  };

  // Has a markdown editor upload images the way it does when one is pasted:
  // it sends the file to the platform and writes ![](address) into the text,
  // where the address is read. Returns the addresses by ref.
  //
  // One at a time, and none after one that did not come back: its address
  // could still turn up and be taken for that of the next.
  window.__cw_uploadImages = async (cm, images, { each = 30000, all = 150000 } = {}) => {
    const urls = {};
    const end = Date.now() + all;
    for (const image of images) {
      const bytes = Uint8Array.from(atob(image.data), c => c.charCodeAt(0));
      const dt = new DataTransfer();
      dt.items.add(new File([bytes], image.name.split('/').pop(), { type: image.type }));
      cm.setValue('');
      cm.getInputField().dispatchEvent(new ClipboardEvent('paste', {
        bubbles: true, cancelable: true, clipboardData: dt,
      }));
      const until = Math.min(end, Date.now() + each);
      let url;
      while (!(url = /!\[[^\]]*\]\((https?:\/\/[^\s)]+)/.exec(cm.getValue())?.[1]) && Date.now() < until) {
        await new Promise(r => setTimeout(r, 100));
      }
      if (!url) break;
      urls[image.ref] = url;
    }
    return urls;
  };
}
