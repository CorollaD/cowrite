// Builds the Go server for the desktop app. Run directly for this machine;
// electron-builder calls it before packing each platform and architecture.
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

const root = path.join(__dirname, '..', '..');
const GOOS = { darwin: 'darwin', win32: 'windows', linux: 'linux' };
const GOARCH = { x64: 'amd64', arm64: 'arm64' };

// Copies sherpa-onnx shared libraries alongside the server binary when CGO is
// enabled, so packaged desktop apps do not depend on the Go module cache.
function bundleSherpaLibs(goBin, platform, arch, outDir) {
  const pkgByPlatform = {
    darwin: 'github.com/k2-fsa/sherpa-onnx-go-macos',
    linux: 'github.com/k2-fsa/sherpa-onnx-go-linux',
    win32: 'github.com/k2-fsa/sherpa-onnx-go-windows',
  };
  const libSubdir = {
    'darwin-x64': 'x86_64-apple-darwin',
    'darwin-arm64': 'aarch64-apple-darwin',
    'linux-x64': 'x86_64-unknown-linux-gnu',
    'linux-arm64': 'aarch64-unknown-linux-gnu',
    'win32-x64': 'x86_64-pc-windows-gnu',
  };
  const mod = pkgByPlatform[platform];
  const sub = libSubdir[`${platform}-${arch}`];
  if (!mod || !sub) return;
  try {
    const modDir = execFileSync(goBin, ['list', '-m', '-f', '{{.Dir}}', mod], {
      cwd: root, encoding: 'utf8',
    }).trim();
    const srcDir = path.join(modDir, 'lib', sub);
    if (!fs.existsSync(srcDir)) return;
    for (const name of fs.readdirSync(srcDir)) {
      if (!/\.(dylib|so(\.\d+)*|dll)$/i.test(name)) continue;
      fs.copyFileSync(path.join(srcDir, name), path.join(outDir, name));
    }
  } catch { /* non-fatal: local dev still resolves via Go module cache rpath */ }
}

function build(platform, arch) {
  if (!GOOS[platform] || !GOARCH[arch]) throw new Error(`unsupported target ${platform}-${arch}`);
  let version = 'dev';
  if (process.env.VERSION) version = process.env.VERSION;
  else try {
    version = execFileSync('git', ['describe', '--tags', '--always', '--dirty'], { cwd: root, encoding: 'utf8' }).trim();
  } catch { /* not a git checkout */ }

  const outDir = path.join(__dirname, '..', 'build', 'server', `${platform}-${arch}`);
  fs.mkdirSync(outDir, { recursive: true });
  const out = path.join(outDir, platform === 'win32' ? 'cowrite.exe' : 'cowrite');

  const nativeHost = platform === process.platform && arch === process.arch;
  const cgoEnabled = process.env.CGO_ENABLED ?? (nativeHost ? '1' : '0');
  const goBin = process.env.GO || 'go';
  const env = { ...process.env, CGO_ENABLED: cgoEnabled, GOOS: GOOS[platform], GOARCH: GOARCH[arch] };

  if (cgoEnabled === '1') {
    const rpath = platform === 'darwin' ? '-Wl,-rpath,@executable_path'
      : platform === 'linux' ? '-Wl,-rpath,$ORIGIN' : '';
    if (rpath) {
      env.CGO_LDFLAGS = [env.CGO_LDFLAGS, rpath].filter(Boolean).join(' ');
    }
  }

  execFileSync(goBin,
    ['build', '-ldflags', `-s -w -X main.version=${version}`, '-o', out, './cmd/cowrite'], {
      cwd: root, stdio: 'inherit', env,
    });

  if (cgoEnabled === '1') {
    bundleSherpaLibs(goBin, platform, arch, outDir);
  }
}

module.exports = context => {
  const { Arch } = require('electron-builder');
  build(context.electronPlatformName, Arch[context.arch]);
};

if (require.main === module) build(process.platform, process.arch);
