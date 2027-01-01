//go:build cgo

package voice

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

// LocalASRSupported reports whether this binary was compiled with CGO and
// includes the sherpa-onnx offline speech recognizer.
const LocalASRSupported = true

// LocalASR wraps a reusable sherpa-onnx SenseVoice-Small (int8)
// OfflineRecognizer paired with a Silero VAD VoiceActivityDetector.
//
// The OfflineRecognizer is initialized once and reused across calls; every
// recognition allocates its own OfflineStream and frees it with defer.
type LocalASR struct {
	cfg        LocalASRConfig
	mu         sync.RWMutex
	closed     bool
	recognizer *sherpa.OfflineRecognizer

	vadMu sync.Mutex
	vad   *sherpa.VoiceActivityDetector
}

// NewLocalASR loads the SenseVoice-Small (int8) model and Silero VAD model
// once for reuse across transcription calls.
func NewLocalASR(cfg LocalASRConfig) (*LocalASR, error) {
	resolved := cfg.Resolve()
	if !fileNonEmpty(resolved.ModelPath) {
		return nil, fmt.Errorf("未找到本地语音模型文件 %s，请先下载模型", SenseVoiceModelFile)
	}
	if !fileNonEmpty(resolved.TokensPath) {
		return nil, fmt.Errorf("未找到词表文件 %s，请先下载模型", SenseVoiceTokensFile)
	}
	if !fileNonEmpty(resolved.VADModelPath) {
		return nil, fmt.Errorf("未找到静音切分模型 %s，请先下载模型", SileroVADFile)
	}

	itn := 0
	if resolved.UseITN {
		itn = 1
	}

	recCfg := sherpa.OfflineRecognizerConfig{
		FeatConfig: sherpa.FeatureConfig{
			SampleRate: TargetSampleRate,
			FeatureDim: 80,
		},
		ModelConfig: sherpa.OfflineModelConfig{
			SenseVoice: sherpa.OfflineSenseVoiceModelConfig{
				Model:                       resolved.ModelPath,
				Language:                    resolved.Language,
				UseInverseTextNormalization: itn,
			},
			Tokens:     resolved.TokensPath,
			NumThreads: resolved.NumThreads,
			Provider:   resolved.Provider,
			Debug:      0,
		},
	}

	recognizer := sherpa.NewOfflineRecognizer(&recCfg)
	if recognizer == nil {
		return nil, fmt.Errorf("初始化本地语音模型失败，请检查模型文件是否完整")
	}

	vadCfg := sherpa.VadModelConfig{
		SileroVad: sherpa.SileroVadModelConfig{
			Model:              resolved.VADModelPath,
			Threshold:          resolved.VADThreshold,
			MinSilenceDuration: resolved.MinSilenceSec,
			MinSpeechDuration:  resolved.MinSpeechSec,
			WindowSize:         sileroVADWindowSize,
			MaxSpeechDuration:  resolved.MaxSpeechSec,
		},
		SampleRate: TargetSampleRate,
		NumThreads: 1,
		Provider:   resolved.Provider,
		Debug:      0,
	}

	vad := sherpa.NewVoiceActivityDetector(&vadCfg, 60)
	if vad == nil {
		sherpa.DeleteOfflineRecognizer(recognizer)
		return nil, fmt.Errorf("初始化 Silero VAD 失败，请检查 %s 是否完整", SileroVADFile)
	}

	return &LocalASR{
		cfg:        resolved,
		recognizer: recognizer,
		vad:        vad,
	}, nil
}

// Config returns the resolved configuration this recognizer was built with.
func (a *LocalASR) Config() LocalASRConfig {
	return a.cfg
}

// Close releases the underlying native OfflineRecognizer and VAD resources.
// It is safe to call multiple times.
func (a *LocalASR) Close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	a.closed = true

	a.vadMu.Lock()
	if a.vad != nil {
		sherpa.DeleteVoiceActivityDetector(a.vad)
		a.vad = nil
	}
	a.vadMu.Unlock()

	if a.recognizer != nil {
		sherpa.DeleteOfflineRecognizer(a.recognizer)
		a.recognizer = nil
	}
}

// SegmentSpeech runs Silero VAD over 16kHz mono float32 PCM samples and returns
// the detected non-silent speech segments.
func (a *LocalASR) SegmentSpeech(samples []float32) ([][]float32, error) {
	if len(samples) == 0 {
		return nil, nil
	}

	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.vad == nil {
		return nil, fmt.Errorf("本地语音识别器已关闭")
	}

	a.vadMu.Lock()
	defer a.vadMu.Unlock()
	a.vad.Reset()
	defer a.vad.Reset()

	var segments [][]float32
	drain := func() {
		for !a.vad.IsEmpty() {
			seg := a.vad.Front()
			a.vad.Pop()
			if seg != nil && len(seg.Samples) > 0 {
				segments = append(segments, seg.Samples)
			}
		}
	}

	for offset := 0; offset < len(samples); offset += sileroVADWindowSize {
		end := offset + sileroVADWindowSize
		var window []float32
		if end <= len(samples) {
			window = samples[offset:end]
		} else {
			// Silero VAD expects exact 512-sample frames at 16kHz.
			window = make([]float32, sileroVADWindowSize)
			copy(window, samples[offset:])
		}
		a.vad.AcceptWaveform(window)
		drain()
	}

	a.vad.Flush()
	drain()
	return segments, nil
}

// RecognizeSamples segments 16kHz mono float32 PCM audio with Silero VAD and
// transcribes each speech segment using the reused OfflineRecognizer.
func (a *LocalASR) RecognizeSamples(ctx context.Context, samples []float32) (string, error) {
	if len(samples) == 0 {
		return "", fmt.Errorf("没有收到音频")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	segments, err := a.SegmentSpeech(samples)
	if err != nil {
		return "", err
	}
	if len(segments) == 0 {
		return "", nil
	}

	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.recognizer == nil {
		return "", fmt.Errorf("本地语音识别器已关闭")
	}

	var parts []string
	for _, seg := range segments {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if len(seg) == 0 {
			continue
		}
		text := a.decodeSegmentLocked(seg)
		if text != "" {
			parts = append(parts, text)
		}
	}
	return joinSegments(parts), nil
}

// decodeSegmentLocked creates a dedicated OfflineStream for one speech segment,
// decodes it on the shared OfflineRecognizer, and frees the stream via defer.
func (a *LocalASR) decodeSegmentLocked(samples []float32) string {
	stream := sherpa.NewOfflineStream(a.recognizer)
	defer sherpa.DeleteOfflineStream(stream)

	stream.AcceptWaveform(TargetSampleRate, samples)
	a.recognizer.Decode(stream)

	res := stream.GetResult()
	if res == nil {
		return ""
	}
	return strings.TrimSpace(res.Text)
}

// Transcribe decodes raw audio bytes (WAV or ffmpeg-supported container) into
// 16kHz mono float32 PCM, splits silence with Silero VAD, and transcribes with
// SenseVoice-Small (int8).
func (a *LocalASR) Transcribe(ctx context.Context, audio []byte, filename string) (string, error) {
	samples, err := DecodeAudioToMono16k(ctx, audio, filename)
	if err != nil {
		return "", err
	}
	if len(samples) == 0 {
		return "", nil
	}
	return a.RecognizeSamples(ctx, samples)
}

// joinSegments combines VAD-split transcripts without inserting spaces between
// Chinese/Japanese/Korean segments, while keeping spaces between Latin words.
func joinSegments(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if b.Len() > 0 && needsSpaceBetween(b.String(), p) {
			b.WriteByte(' ')
		}
		b.WriteString(p)
	}
	return b.String()
}

func needsSpaceBetween(prev, next string) bool {
	prevRunes := []rune(prev)
	nextRunes := []rune(next)
	if len(prevRunes) == 0 || len(nextRunes) == 0 {
		return false
	}
	last := prevRunes[len(prevRunes)-1]
	first := nextRunes[0]
	return isLatinOrDigit(last) && isLatinOrDigit(first)
}

func isLatinOrDigit(r rune) bool {
	return (r <= unicode.MaxASCII) && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
