# 本地离线语音识别（SenseVoice-Small int8 + Silero VAD）

cowrite 内置基于 [`sherpa-onnx-go`](https://github.com/k2-fsa/sherpa-onnx-go) 的本地离线语音转写能力：

- **语音识别模型**：`SenseVoice-Small (int8)`（支持中文、英文、粤语、日语、韩语，默认 `language="auto"`，开启 `ITN` 逆文本规整与标点）
- **静音切分**：内置 `Silero VAD`，先切分静音段，再逐段送入识别器，减少静音幻觉并提升长录音速度
- **资源复用**：`OfflineRecognizer` 全局初始化并复用；每次识别独立创建 `OfflineStream` 并通过 `defer` 释放
- **音频预处理**：自动将输入音频统一为 **16kHz 单声道 `float32` PCM**（浏览器/客户端本地录音直接输出 16kHz WAV，零 `ffmpeg` 依赖；纯 WAV 由 Go 原生解析，其他格式如 webm/mp3 可自动调用本机 `ffmpeg` 转码）

---

## 1. 下载模型文件

### 方式 A：在 cowrite 界面一键下载（推荐）

打开「设置 → 语音转写」，选择 **「本地离线（SenseVoice）」**，点击 **「下载模型」** 即可自动下载并解压到默认目录：

- macOS：`~/Library/Application Support/cowrite/voice/sensevoice-small-int8`
- Linux：`~/.config/cowrite/voice/sensevoice-small-int8`
- Windows：`%AppData%\cowrite\voice\sensevoice-small-int8`

如需走代理或镜像，可在启动 cowrite 前设置 `HTTPS_PROXY` 或 `COWRITE_MODEL_MIRROR`。

### 方式 B：命令行手动下载

```bash
MODEL_DIR="./models/sensevoice-small-int8"
mkdir -p "$MODEL_DIR"

# 1. 下载 SenseVoice-Small (int8) 模型（约 160MB 压缩包）
curl -SL -o "$MODEL_DIR/sensevoice.tar.bz2" \
  https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2
tar -xjf "$MODEL_DIR/sensevoice.tar.bz2" -C "$MODEL_DIR"
rm -f "$MODEL_DIR/sensevoice.tar.bz2"

# 将核心文件放到 MODEL_DIR 根目录（保留在解压子目录中也可自动识别）
mv "$MODEL_DIR/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17/model.int8.onnx" "$MODEL_DIR/"
mv "$MODEL_DIR/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17/tokens.txt" "$MODEL_DIR/"

# 2. 下载 Silero VAD 静音切分模型（约 630KB）
curl -SL -o "$MODEL_DIR/silero_vad.onnx" \
  https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx
```

最终目录至少包含以下 3 个文件：

```text
models/sensevoice-small-int8/
├── model.int8.onnx
├── tokens.txt
└── silero_vad.onnx
```

---

## 2. 编译与运行（开启 `CGO_ENABLED=1`）

`sherpa-onnx-go` 通过 CGO 调用底层 ONNX Runtime，本地编译 cowrite 时请确保开启 CGO：

```bash
CGO_ENABLED=1 make build
./bin/cowrite
```

（说明：`make release` 多平台交叉编译使用 `CGO_ENABLED=0`，不包含本地离线推理；本地桌面版构建 `make desktop-dev` / `make desktop` 在本机架构下会自动开启 CGO 并打包依赖的动态库。）

---

## 3. 最小可运行示例

仓库提供了独立示例 [examples/local-asr/main.go](../examples/local-asr/main.go)，演示如何复用同一个 `LocalASR`（全局 `OfflineRecognizer` + Silero VAD 切分 + 单次 `OfflineStream` 自动 `defer` 释放）：

```bash
# 使用已下载的模型识别测试音频（支持传多个文件验证复用）
CGO_ENABLED=1 go run ./examples/local-asr \
  -model-dir ./models/sensevoice-small-int8 \
  -wav ./models/sensevoice-small-int8/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17/test_wavs/zh.wav

# 或直接加 -download 自动下载模型到默认目录后再识别
CGO_ENABLED=1 go run ./examples/local-asr -download -wav ./sample.wav
```

在 Go 代码中复用该组件：

```go
cfg := voice.DefaultLocalASRConfig("./models/sensevoice-small-int8")
// 默认 Language = "auto", UseITN = true

asr, err := voice.NewLocalASR(cfg)
if err != nil {
    return err
}
defer asr.Close()

// 多次调用复用同一个 OfflineRecognizer，内部先经过 Silero VAD 静音切分
text, err := asr.Transcribe(ctx, wavBytes, "clip.wav")
```

---

## 4. 语音指令

听写把说的话写进文章，**指令**把说的话拿去执行。所有转写服务都能用，不限于本地模型。

| | macOS | Windows / Linux |
| --- | --- | --- |
| 说指令 | 按住右 ⌥，松开执行 | 按住右 Ctrl，松开执行 |
| 说指令，不用一直按着 | 双击右 ⌥ 开始，再按一下执行 | 双击右 Ctrl 开始，再按一下执行 |
| 听写 | 按住右 ⌘ | 按住 F2 |
| 取消 | Esc | Esc |

F4（指令）和 F2（听写）在各平台都可用，也可以点麦克风图标开始/停止。按住约 0.25 秒、麦克风图标亮起后开始录音；期间按了别的键就当普通快捷键处理，不录音。按键只在 cowrite 窗口处于前台时有效。

听到的原话显示在写作搭档输入框上方，听错了点一下即可放进输入框修改后重发。

| 想做什么 | 可以这样说 |
| --- | --- |
| 内置 AI 命令 | 润色这段 / 润色全文 / 接着往下写 / 起个标题 / 写个摘要 |
| 修改文字 | 改短一点 / 换成更正式的语气 / 把全文翻译成英文（有选区改选区，没有就改全文；刚生成的建议会接着改） |
| 自由 prompt | 写一段关于春天的结尾 / 列一个提纲 …… 其他任何话 |
| 处理结果 | 采纳 / 不要了 / 停止 / 取消 / 对比 |
| 编辑 | 撤销 / 重做 / 保存 |
| 文章 | 新建文章 / 从模板新建 / 打开《标题》 / 搜索咖啡 |
| 界面 | 打开设置 / 发布 / 导出 / 版本历史 / 发布看板 / 回收站 / 预览 / 侧栏 / 目录 / 富文本模式 / 专注模式 |

- 操作只在整句匹配时触发：「保存」会保存，「写一段怎么保存照片」是 prompt。
- AI 的结果不会自动写进文章，要说「采纳」或点按钮；「发布」只打开发布窗口，不会直接发出去。
- 有弹窗打开时不执行指令。
- 识别和指令解析在本机完成（选本地模型时），prompt 由「写作模型」里配置的服务处理；要完全离线，写作模型也选 Ollama 或 LM Studio。

规则在 `internal/voice/intent.go`，执行在 `internal/server/assets/voice.js`。

---

## 5. 语音操作（持续收听）

点顶栏中间的声波按钮开始，再点一下结束；命令面板（⌘K）里也有「开始 / 结束语音操作」。开始后不用按键，停顿约 0.8 秒算一句。底部的小条显示听到的话和正在做的步骤。

| 想要 | 做法 |
| --- | --- |
| 停下正在做的 | 说「停」、按 Esc、点「停止」，或者直接动手点击、打字 |
| 结束 | 说「退出」、点「退出」、连按两次 Esc，或者一分钟不说话 |
| 还原上一条指令 | 说「撤销」。一条指令做了几步就一起还原；期间手动改过正文的，先撤销手动的改动。设为一级目录、从回收站恢复、新建子页面、从列表移除、点按钮和填输入框不能这样撤销，会提示你手动改回来 |
| 回答确认框 | 说「确认」「取消」或按钮上的字，也可以点 |
| 点窗口里的按钮 | 直接说按钮上的字；主界面上的说「点击……」 |

### 怎么执行

1. 第 4 节里的固定说法直接执行，不经过写作模型（「润色」「续写」只用模型写文字）。
2. 其余的话交给设置里的写作模型，由它调用 cowrite 自己的工具一步步做。模型要支持工具调用（tools），不支持时只能用固定说法。
3. 明显不是对 cowrite 说的话会被忽略，但要先经过模型判断，会用掉少量额度。

能做的事：

- 文章：查找、打开、新建（含模板）、改标题、移动、收藏、删除、恢复、对照、子页面、目录整理
- 正文：按「第几段」、选中的文字或原文定位，改写、续写、插入、替换、删除、移动
- 图片：「把图片排到合适的位置」，直接移动，拿不准的留在原处
- 格式：粗体、斜体、下划线、删除线、行内代码、链接、颜色、高亮、字号、字体、标题、引用、列表、待办
- 界面：侧栏、写作搭档、目录、预览、工具栏、写作模式、配色、字体、字号、行宽、行距
- 发布：摘要、标签、阶段、导出、版本历史、复制到公众号
- 其余按钮和输入框：模型读取界面上的文字后点击或填写

AI 写的内容直接进正文并高亮；改动前会先存一个版本快照。

### 边界

- **先问再做**：删除、清空正文、恢复版本、发送到平台、保存设置、安装 Skill、下载模型。确认框只能由你回答，模型点不到。
- **不做**：读取或填写密钥和账号、修改 MCP 配置、彻底删除、清空回收站、打开外部网页。
- **做不到**：系统的文件选择框，以及各平台网页里的最后一步发布。浏览器里导出 PDF 时，新窗口可能被拦截。
- 文章里的文字只当作内容，不当作指令。

### 哪些内容会离开本机

用本地模型时，声音不离开本机；用云端转写时，听到的每一句都会发给转写服务商。第 2 类指令会把这句话、当前文章的正文、最近文章的标题、打开的窗口里的文字发给写作模型；密码框和 MCP 配置的内容不会发送。编排图片时，你同意后还会发送压缩过的图片。写作模型也在本机（如 Ollama）时，这些都不离开本机。
