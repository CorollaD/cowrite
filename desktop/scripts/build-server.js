// Builds the Go server for the desktop app. Run directly for this machine;
// electron-builder calls it before packing each platform and architecture.
const { execFileSync } = require('node:child_process');
const path = require('node:path');

const root = path.join(__dirname, '..', '..');
const GOOS = { darwin: 'darwin', win32: 'windows', linux: 'linux' };
const GOARCH = { x64: 'amd64', arm64: 'arm64' };

function build(platform, arch) {
  if (!GOOS[platform] || !GOARCH[arch]) throw new Error(`unsupported target ${platform}-${arch}`);
  let version = 'dev';
  if (process.env.VERSION) version = process.env.VERSION;
  else try {
    version = execFileSync('git', ['describe', '--tags', '--always', '--dirty'], { cwd: root, encoding: 'utf8' }).trim();
  } catch { /* not a git checkout */ }
  const out = path.join(__dirname, '..', 'build', 'server', `${platform}-${arch}`,
    platform === 'win32' ? 'cowrite.exe' : 'cowrite');
  execFileSync(process.env.GO || 'go',
    ['build', '-ldflags', `-s -w -X main.version=${version}`, '-o', out, './cmd/cowrite'], {
      cwd: root, stdio: 'inherit',
      env: { ...process.env, CGO_ENABLED: '0', GOOS: GOOS[platform], GOARCH: GOARCH[arch] },
    });
}

module.exports = context => {
  const { Arch } = require('electron-builder');
  build(context.electronPlatformName, Arch[context.arch]);
};

if (require.main === module) build(process.platform, process.arch);
