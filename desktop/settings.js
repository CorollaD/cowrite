// Desktop-only settings: where the articles are, the port, the window size,
// the language if one was chosen.
const fs = require('node:fs');
const path = require('node:path');

function openSettings(dir, defaults) {
  const file = path.join(dir, 'desktop.json');
  let stored = {};
  try {
    const parsed = JSON.parse(fs.readFileSync(file, 'utf8'));
    if (parsed && typeof parsed === 'object') stored = parsed;
  } catch { /* first run, or unreadable: use the defaults */ }

  const data = { ...defaults };
  if (typeof stored.workspace === 'string' && path.isAbsolute(stored.workspace)) data.workspace = stored.workspace;
  if (Number.isInteger(stored.port) && stored.port > 0 && stored.port <= 65535) data.port = stored.port;
  if (['zh', 'en'].includes(stored.language)) data.language = stored.language;
  if (stored.bounds && ['x', 'y', 'width', 'height'].every(k => Number.isInteger(stored.bounds[k]))) {
    data.bounds = stored.bounds;
  }

  return {
    get: key => data[key],
    set(changes) {
      Object.assign(data, changes);
      fs.mkdirSync(dir, { recursive: true });
      const tmp = file + '.tmp';
      fs.writeFileSync(tmp, JSON.stringify(data, null, 2));
      fs.renameSync(tmp, file);
    },
  };
}

module.exports = { openSettings };
