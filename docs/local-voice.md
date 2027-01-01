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
