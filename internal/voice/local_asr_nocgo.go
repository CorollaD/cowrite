//go:build !cgo

package voice

import (
	"context"
	"fmt"
)

// LocalASRSupported is false when built with CGO_ENABLED=0.
const LocalASRSupported = false

// LocalASR is unavailable in non-CGO builds.
type LocalASR struct {
	cfg LocalASRConfig
}

// NewLocalASR returns an error in non-CGO builds.
func NewLocalASR(cfg LocalASRConfig) (*LocalASR, error) {
	return nil, fmt.Errorf("当前构建未开启 CGO，不支持本地离线语音识别（请使用 CGO_ENABLED=1 编译）")
}

func (a *LocalASR) Config() LocalASRConfig {
	if a == nil {
		return LocalASRConfig{}
	}
	return a.cfg
}

func (a *LocalASR) Close() {}

func (a *LocalASR) SegmentSpeech(samples []float32) ([][]float32, error) {
	return nil, fmt.Errorf("当前构建未开启 CGO，不支持本地离线语音识别（请使用 CGO_ENABLED=1 编译）")
}

func (a *LocalASR) RecognizeSamples(ctx context.Context, samples []float32) (string, error) {
	return "", fmt.Errorf("当前构建未开启 CGO，不支持本地离线语音识别（请使用 CGO_ENABLED=1 编译）")
}

func (a *LocalASR) Transcribe(ctx context.Context, audio []byte, filename string) (string, error) {
	return "", fmt.Errorf("当前构建未开启 CGO，不支持本地离线语音识别（请使用 CGO_ENABLED=1 编译）")
}
