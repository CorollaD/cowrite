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
