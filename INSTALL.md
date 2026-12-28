# 安装与部署

cowrite 是一个本地运行的写作程序。它只有一个可执行文件，不需要装数据库、
不需要装运行时、也不用配置环境。下载、双击、打开浏览器，就能开始写。

文章以普通 `.md` 文件存在你自己的目录里，随时可以用别的编辑器打开，
也可以用 git 管理。卸载 cowrite 不会带走你的文章。

---

## 目录

- [选择你的版本](#选择你的版本)
- [macOS](#macos)
- [Windows](#windows)
- [Linux](#linux)
- [桌面客户端](#桌面客户端)
- [首次启动](#首次启动)
- [配置 AI](#配置-ai)
- [常用参数](#常用参数)
- [开机自启](#开机自启)
- [从源码构建](#从源码构建)
- [升级与卸载](#升级与卸载)
- [常见问题](#常见问题)

---

## 选择你的版本

都在 [Releases](https://github.com/CorollaD/cowrite/releases) 页面。想要独立窗口的应用，见[桌面客户端](#桌面客户端)。

| 你的电脑 | 下载这个 |
|---|---|
| Mac（M1/M2/M3/M4 芯片） | `cowrite-darwin-arm64` |
| Mac（Intel 芯片） | `cowrite-darwin-amd64` |
| Windows | `cowrite-windows-amd64.exe` |
| Linux（普通 PC / 服务器） | `cowrite-linux-amd64` |
| Linux（树莓派 / ARM 服务器） | `cowrite-linux-arm64` |

**不确定 Mac 是哪种芯片？** 点左上角苹果图标 → 「关于本机」，
写着「Apple M 系列」就选 arm64，写着「Intel」就选 amd64。

---

## macOS

### 1. 下载并放好

把下载的文件改名成 `cowrite`，放到一个固定位置，比如：

```bash
mkdir -p ~/Applications
mv ~/Downloads/cowrite-darwin-arm64 ~/Applications/cowrite
chmod +x ~/Applications/cowrite
```

`chmod +x` 是给文件加上「可执行」权限，下载来的文件默认没有。

### 2. 绕过安全提示

macOS 会拦截未签名的程序。第一次运行前执行：

```bash
xattr -d com.apple.quarantine ~/Applications/cowrite
```

> 如果不做这一步，双击会弹「无法打开，因为无法验证开发者」。
> 也可以在弹窗后去「系统设置 → 隐私与安全性」点「仍要打开」。

### 3. 启动

```bash
~/Applications/cowrite
```

看到这行就说明起来了：

```
level=INFO msg="cowrite listening" url=http://127.0.0.1:8080
```

浏览器打开 <http://127.0.0.1:8080>。

### 想放进 PATH，随处输 `cowrite` 启动

```bash
sudo ln -s ~/Applications/cowrite /usr/local/bin/cowrite
```

之后任何终端里输 `cowrite` 就能启动。

---

## Windows

### 1. 下载并放好

把 `cowrite-windows-amd64.exe` 改名成 `cowrite.exe`，
放到一个固定文件夹，比如 `C:\Users\你的用户名\cowrite\`。

### 2. 绕过 SmartScreen

双击时 Windows 可能弹「已保护你的电脑」蓝色窗口。
点 **「更多信息」→「仍要运行」**。

这是因为程序没有购买代码签名证书，不是有问题。

### 3. 启动

双击 `cowrite.exe`，会弹出一个黑色命令行窗口并保持打开——
**这个窗口不能关**，关了服务就停了。可以最小化。

浏览器打开 <http://127.0.0.1:8080>。

### 不想看到黑窗口

新建一个 `启动cowrite.vbs`，内容：

```vbs
CreateObject("WScript.Shell").Run """C:\Users\你的用户名\cowrite\cowrite.exe""", 0, False
```

双击这个 vbs 就会在后台启动，没有窗口。
停止的话去任务管理器结束 `cowrite.exe`。

---

## Linux

### 1. 下载并放好

```bash
sudo mv ~/Downloads/cowrite-linux-amd64 /usr/local/bin/cowrite
sudo chmod +x /usr/local/bin/cowrite
```

### 2. 启动

```bash
cowrite
```

浏览器打开 <http://127.0.0.1:8080>。

### 桌面版需要装一个包（可选但建议）

cowrite 把 AI 密钥存进系统密钥环。桌面 Linux 需要 Secret Service：

```bash
# Debian / Ubuntu
sudo apt install gnome-keyring

# Fedora
sudo dnf install gnome-keyring

# Arch
sudo pacman -S gnome-keyring
```

**没装也能用**——cowrite 会自动降级成一个权限 `0600` 的文件
（`~/cowrite/.cowrite/secrets.json`），只有你自己能读。
服务器上没有图形界面，走的就是这条路，不用管。

---

## 桌面客户端

有独立窗口，不用开终端和浏览器。在 [Releases](https://github.com/CorollaD/cowrite/releases) 下载：

| 系统 | 文件 |
|---|---|
| Mac（M 系列 / Intel） | `cowrite-desktop-*-mac-arm64.dmg` / `*-mac-x64.dmg` |
| Windows | `cowrite-desktop-*-win-x64.exe` |
| Linux | `cowrite-desktop-*-linux-*.deb`（Debian / Ubuntu）或 `.AppImage` |

也可以自己用 `make desktop` 打包，结果在 `dist/desktop/`。默认按当前电脑的系统和芯片打包；给另一种 Mac 芯片打包用
`make desktop DESKTOP_ARGS=--arm64`（或 `--x64`）。

Linux 优先用 `.deb`。AppImage 需要系统里有 FUSE 2，报 `error loading libfuse.so.2` 就是缺它：

```bash
sudo apt install libfuse2t64   # Ubuntu 24.04 及以后；更早的版本叫 libfuse2
chmod +x cowrite-desktop-*.AppImage
```

安装包没有开发者证书签名。macOS 上从网上下载的，拖进「应用程序」后先执行：

```bash
xattr -dr com.apple.quarantine /Applications/cowrite.app
```

从图标启动的程序读不到 `.zshrc` 里设置的环境变量，
所以 AI 密钥请在设置里填（存进系统密钥环），不要靠 `export`。

国内下载 Electron 慢的话，打包前设置镜像：

```bash
export ELECTRON_MIRROR=https://npmmirror.com/mirrors/electron/
export ELECTRON_BUILDER_BINARIES_MIRROR=https://npmmirror.com/mirrors/electron-builder-binaries/
```

---

## 首次启动

第一次运行会在你的家目录建一个工作区：

```
~/cowrite/
├── posts/              ← 你的文章都在这里，普通 .md 文件
│   └── 2026/09/
├── templates/          ← 你存的模板
└── .cowrite/           ← 程序自己用的，平时不用管
    ├── index.db        ← 搜索索引、设置、版本和发布记录
    ├── versions/       ← 版本快照的内容
    ├── trash/          ← 回收站
    ├── skills/         ← 安装的和自己写的 Skill
    ├── order.json      ← 手动排的顺序
    ├── sounds/         ← 环境音
    ├── logs/           ← 运行日志
    └── secrets.json    ← 仅在没有系统密钥环时出现
```

其中大部分用到了才会出现。

**`posts/` 是你的东西，`.cowrite/` 是程序的东西。**
最省事的备份是退出 cowrite 后复制整个 `~/cowrite`。只备份 `posts/` 能保住文章和图片，
但模板、版本历史、回收站、Skill、手动排的顺序和设置不会跟着走。

想换个地方放文章：

```bash
cowrite --workspace ~/Documents/我的文章
```

---

## 配置 AI

AI 功能（润色、续写、起标题、摘要、改写、语音整理）需要一个模型。
打开界面点侧栏底部的 **设置**，在「写作模型」里选。

### 三种选择

**一、本地模型，完全免费，稿件不出本机**

先装 [Ollama](https://ollama.com)，然后：

```bash
ollama pull qwen3
```

cowrite 会自动探测到本机的 Ollama，设置里选它即可，不用填 key。

**二、在线模型，中文写作推荐 DeepSeek**

去 [platform.deepseek.com](https://platform.deepseek.com) 注册拿 key，
在设置里选 DeepSeek，粘贴 key，模型用默认的 `deepseek-flash`，点「测试连接」确认后保存。

也可以选智谱 GLM、MiniMax、OpenAI、Claude、Gemini 等，步骤一样，每家都有「获取 API Key」的链接。

**三、免费额度**

设置里带「免费额度」标签的服务商都有免费额度或免费模型，按提示填 key 即可。

内置的模型名会过时。填好 key 后点「拉取最新列表」，看服务商现在有哪些模型。

### 语音转写

在设置的「语音转写」里单独选服务商：Groq、硅基流动、OpenAI 或火山引擎。
和写作模型用同一家时，key 只填一次；火山引擎要另外填 AppID 和 Access Token。

转写后的整理（去口水词、理顺句子）用的是「写作模型」，没配的话只给出原始转写。

### 密钥存在哪

按这个顺序找：

1. 环境变量，比如 `DEEPSEEK_API_KEY`、`OPENAI_API_KEY`
2. 系统密钥环（macOS 钥匙串 / Windows 凭据管理器 / Linux gnome-keyring）
3. 上述都不可用时，降级到 `0600` 权限的文件

**密钥不会写进你的文章目录，也不会传回浏览器。**
用环境变量的话，key 根本不落盘：

```bash
export DEEPSEEK_API_KEY=sk-xxxxx
cowrite
```

---

## 常用参数

```bash
cowrite --port 9000                      # 换端口（默认 8080 被占用时）
cowrite --workspace ~/Documents/写作      # 换文章目录
cowrite --version                        # 看版本
cowrite --help                           # 看全部参数
```

### ⚠️ 关于 `--host`

默认只监听 `127.0.0.1`，即只有本机能访问。

**这个程序没有任何登录和密码。** 如果你改成 `--host 0.0.0.0`，
同一个网络里的任何人都能打开你的文章、用你的 AI 额度、
以你的身份往各平台发内容。

另外，为了防 DNS rebinding，服务只认用 IP、`localhost` 或 `--host` 指定的名字来访问。
绑了 `0.0.0.0` 之后用 `http://192.168.x.x:8080` 能打开，
用 `http://mymac.local:8080` 这类主机名会返回 403——要用主机名，就把 `--host` 设成它。

真要在服务器上跑给自己远程用，正确做法是**保持默认绑定，用 SSH 隧道**：

```bash
# 在你自己的电脑上执行
ssh -L 8080:127.0.0.1:8080 你的用户名@服务器地址
```

然后在本机浏览器打开 <http://127.0.0.1:8080>，流量走加密隧道，
服务器上的端口不对外暴露。

---

## 开机自启

### macOS

新建 `~/Library/LaunchAgents/com.cowrite.plist`：

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.cowrite</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Users/你的用户名/Applications/cowrite</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
</dict>
</plist>
```

加载：

```bash
launchctl load ~/Library/LaunchAgents/com.cowrite.plist
```

取消开机自启：

```bash
launchctl unload ~/Library/LaunchAgents/com.cowrite.plist
```

### Windows

按 `Win + R`，输入 `shell:startup` 回车，
把上面那个 `启动cowrite.vbs` 的快捷方式拖进打开的文件夹。

### Linux（systemd 用户服务）

新建 `~/.config/systemd/user/cowrite.service`：

```ini
[Unit]
Description=cowrite

[Service]
ExecStart=/usr/local/bin/cowrite
Restart=on-failure

[Install]
WantedBy=default.target
```

启用：

```bash
systemctl --user daemon-reload
systemctl --user enable --now cowrite
systemctl --user status cowrite      # 看运行状态
journalctl --user -u cowrite -f      # 看日志
```

---

## 从源码构建

需要 **Go 1.26.4 或更高**（公式渲染库的要求）。

```bash
git clone https://github.com/CorollaD/cowrite.git
cd cowrite
make build          # 产物在 bin/cowrite
make test           # 跑测试
make release        # 交叉编译全部五个平台，产物在 dist/
```

不用装 C 编译器——SQLite 用的是纯 Go 实现，`CGO_ENABLED=0`。
前端是原生 JavaScript（ES module），没有构建步骤，也不需要 Node。
页面在 `internal/server/assets/`：`index.html` 是结构，`app.css` 是样式，逻辑在几个 `.js` 文件里。
改前端时用 `./bin/cowrite --dev`（在仓库根目录运行）直接读磁盘上的文件，刷新浏览器即可，不用重新编译。

`make` 默认用 PATH 里的 `go`；如果模块缓存里已经有本平台的 Go 1.26 工具链，会优先用它。
想指定别的 Go，用 `make GO=/path/to/go build`。

---

## 升级与卸载

### 升级

下载新版本，覆盖掉旧的那个文件，重启即可。
文章、设置、版本历史都不受影响。

```bash
# macOS / Linux 示例
mv ~/Downloads/cowrite-darwin-arm64 ~/Applications/cowrite
chmod +x ~/Applications/cowrite
```

### 卸载

删掉可执行文件就行。想连数据一起删：

```bash
rm -rf ~/cowrite          # ⚠️ 这会删掉你所有的文章
```

密钥存在系统密钥环里的话，去钥匙串 / 凭据管理器搜 `cowrite` 手动删。

---

## 常见问题

**打不开 <http://127.0.0.1:8080>**

先看终端有没有 `cowrite listening` 那行。有的话再确认端口对不对——
如果 8080 被别的程序占了，换一个：`cowrite --port 9000`。

**提示端口被占用**

```bash
# macOS / Linux 查谁占了
lsof -i :8080

# Windows
netstat -ano | findstr :8080
```

**macOS 说「无法打开，因为无法验证开发者」**

见 [macOS 第 2 步](#2-绕过安全提示)。

**Windows 弹蓝色「已保护你的电脑」**

点「更多信息」→「仍要运行」。

**文章不见了**

文章是普通文件，去 `~/cowrite/posts/` 看一眼还在不在。
在的话先重启一次，会重新扫描。如果之前选过「只从列表移除」，用别的编辑器改一下那个文件，它会重新出现。

不在的话看侧栏底部的「回收站」，删除的文章都在那里，可以恢复。

不要轻易删 `~/cowrite/.cowrite/index.db`：文章列表和搜索会自动重建，
但设置、版本历史的记录和发布记录也在里面，删了找不回来。

**搜不到刚写的内容**

索引是保存时更新的。如果是在 cowrite 外面用别的编辑器改的文件，
它会自动检测到；实在不行重启一次会全量重扫。

**AI 菜单里的命令是灰的**

先打开一篇文章。还没配模型的话，点「AI」会直接打开设置，见[配置 AI](#配置-ai)。

**AI 报错**

在设置里点「测试连接」，会说明原因：

| 提示 | 怎么办 |
|---|---|
| API Key 不对，或者没有填 | 重新复制一遍 key，确认是这家服务商的 |
| 账户余额不足 | 去服务商那里充值，或换一家有免费额度的 |
| 找不到这个模型 | 点「拉取最新列表」，换一个 |
| 请求太频繁，或额度已经用完 | 等一会儿再试，或换一个模型 |
| 连不上服务商 | 检查网络；国外的服务商可能需要代理，启动前设置 `HTTPS_PROXY` |

**发布报错「你的 IP 不在白名单」**

这是微信公众号的接口限制，不是 AI 的问题。
去公众号后台「设置与开发 → 基本配置 → IP 白名单」加上你的公网 IP。
家用宽带 IP 会变，变了要重新加。

**语音录音没反应**

浏览器需要麦克风权限，第一次用会弹窗询问，要点允许。
另外 Chrome 只在 `localhost` 或 https 下允许录音——
用默认的 `127.0.0.1` 访问就没问题。

**想换个地方放文章**

```bash
cowrite --workspace /你想要的/路径
```

已有的文章可以直接把 `posts/` 整个目录拷过去。
