package voice

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// SenseVoiceArchiveDir is the top-level directory inside the official
	// SenseVoice-Small (int8) release tarball.
	SenseVoiceArchiveDir = "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17"
	// SenseVoiceModelFile is the quantized int8 ONNX model filename.
	SenseVoiceModelFile = "model.int8.onnx"
	// SenseVoiceTokensFile is the vocabulary tokens filename.
	SenseVoiceTokensFile = "tokens.txt"
	// SileroVADFile is the Silero VAD ONNX model filename.
	SileroVADFile = "silero_vad.onnx"

	sileroVADWindowSize = 512
)

// LocalASRConfig configures the local offline SenseVoice-Small (int8) + Silero VAD
// speech recognizer.
type LocalASRConfig struct {
	// ModelDir holds model.int8.onnx, tokens.txt and silero_vad.onnx.
	// Explicit file paths below override files resolved inside ModelDir.
	ModelDir     string
	ModelPath    string
	TokensPath   string
	VADModelPath string

	// Language is "auto" (default), "zh", "en", "yue", "ja", or "ko".
	Language string
	// UseITN enables SenseVoice's inverse text normalization and punctuation.
	UseITN bool
	// NumThreads defaults to min(NumCPU, 4).
	NumThreads int
	// Provider defaults to "cpu".
	Provider string

	// Silero VAD parameters. Zero values fall back to tuned defaults.
	VADThreshold  float32
	MinSilenceSec float32
	MinSpeechSec  float32
	MaxSpeechSec  float32
}

// DefaultModelDir returns the default per-user directory for local ASR models.
func DefaultModelDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "cowrite", "voice", "sensevoice-small-int8")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cowrite", "voice", "sensevoice-small-int8")
	}
	return filepath.Join(".", "models", "sensevoice-small-int8")
}

// DefaultLocalASRConfig returns a ready-to-use configuration for SenseVoice-Small
// (int8) with language set to "auto", ITN enabled, and Silero VAD defaults.
func DefaultLocalASRConfig(modelDir string) LocalASRConfig {
	if strings.TrimSpace(modelDir) == "" {
		modelDir = DefaultModelDir()
	}
	return LocalASRConfig{
		ModelDir:      modelDir,
		Language:      "auto",
		UseITN:        true,
		NumThreads:    defaultNumThreads(),
		Provider:      "cpu",
		VADThreshold:  0.5,
		MinSilenceSec: 0.25,
		MinSpeechSec:  0.25,
		MaxSpeechSec:  20.0,
	}
}

func defaultNumThreads() int {
	n := runtime.NumCPU()
	if n > 4 {
		return 4
	}
	if n < 1 {
		return 1
	}
	return n
}

// Resolve fills in default paths and VAD parameters without mutating the caller's value.
func (c LocalASRConfig) Resolve() LocalASRConfig {
	out := c
	out.ModelDir = strings.TrimSpace(out.ModelDir)
	if out.ModelDir == "" {
		out.ModelDir = DefaultModelDir()
	}
	if out.ModelPath == "" {
		out.ModelPath = findFile(out.ModelDir, SenseVoiceModelFile)
	}
	if out.TokensPath == "" {
		out.TokensPath = findFile(out.ModelDir, SenseVoiceTokensFile)
	}
	if out.VADModelPath == "" {
		out.VADModelPath = findFile(out.ModelDir, SileroVADFile)
	}
	out.Language = normalizeSenseVoiceLanguage(out.Language)
	if out.NumThreads <= 0 {
		out.NumThreads = defaultNumThreads()
	}
	if out.Provider == "" {
		out.Provider = "cpu"
	}
	if out.VADThreshold <= 0 {
		out.VADThreshold = 0.5
	}
	if out.MinSilenceSec <= 0 {
		out.MinSilenceSec = 0.25
	}
	if out.MinSpeechSec <= 0 {
		out.MinSpeechSec = 0.25
	}
	if out.MaxSpeechSec <= 0 {
		out.MaxSpeechSec = 20.0
	}
	return out
}

// findFile looks in dir directly first, then in the extracted release
// subdirectory so users who unpack the tarball manually into ModelDir work too.
func findFile(dir, name string) string {
	direct := filepath.Join(dir, name)
	if fileNonEmpty(direct) {
		return direct
	}
	nested := filepath.Join(dir, SenseVoiceArchiveDir, name)
	if fileNonEmpty(nested) {
		return nested
	}
	return direct
}

func fileNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func normalizeSenseVoiceLanguage(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch l {
	case "", "auto":
		return "auto"
	case "zh", "zh-cn", "zh-tw", "chinese":
		return "zh"
	case "en", "en-us", "en-gb", "english":
		return "en"
	case "yue", "zh-hk", "cantonese":
		return "yue"
	case "ja", "jp", "japanese":
		return "ja"
	case "ko", "kr", "korean":
		return "ko"
	default:
		return "auto"
	}
}

// ModelStatus reports whether the local ASR runtime and required model files
// are present and ready to use.
type ModelStatus struct {
	Supported   bool   `json:"supported"`
	Ready       bool   `json:"ready"`
	ModelDir    string `json:"modelDir"`
	HasModel    bool   `json:"hasModel"`
	HasTokens   bool   `json:"hasTokens"`
	HasVAD      bool   `json:"hasVad"`
	ModelSizeMB int64  `json:"modelSizeMB,omitempty"`
}

// CheckModelStatus inspects modelDir and reports which local ASR assets exist.
func CheckModelStatus(modelDir string) ModelStatus {
	cfg := DefaultLocalASRConfig(modelDir).Resolve()
	st := ModelStatus{
		Supported: LocalASRSupported,
		ModelDir:  cfg.ModelDir,
		HasModel:  fileNonEmpty(cfg.ModelPath),
		HasTokens: fileNonEmpty(cfg.TokensPath),
		HasVAD:    fileNonEmpty(cfg.VADModelPath),
	}
	var totalBytes int64
	for _, p := range []string{cfg.ModelPath, cfg.TokensPath, cfg.VADModelPath} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			totalBytes += info.Size()
		}
	}
	if totalBytes > 0 {
		st.ModelSizeMB = (totalBytes + (1<<20 - 1)) >> 20
	}
	st.Ready = st.Supported && st.HasModel && st.HasTokens && st.HasVAD
	return st
}
