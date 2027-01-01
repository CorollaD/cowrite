package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func buildTestWAV(t *testing.T, sampleRate, channels, bits int, format uint16, samples []float32, extraChunk bool) []byte {
	t.Helper()
	var pcm bytes.Buffer
	for _, s := range samples {
		switch format {
		case wavFormatPCM:
			switch bits {
			case 8:
				v := byte(math.Round(float64(s)*128.0 + 128.0))
				pcm.WriteByte(v)
			case 16:
				v := int16(math.Round(float64(s) * 32767.0))
				_ = binary.Write(&pcm, binary.LittleEndian, v)
			case 24:
				v := int32(math.Round(float64(s) * 8388607.0))
				pcm.Write([]byte{byte(v), byte(v >> 8), byte(v >> 16)})
			case 32:
				v := int32(math.Round(float64(s) * 2147483647.0))
				_ = binary.Write(&pcm, binary.LittleEndian, v)
			}
		case wavFormatIEEEFloat:
			_ = binary.Write(&pcm, binary.LittleEndian, s)
		}
	}

	var body bytes.Buffer
	body.WriteString("WAVE")

	// fmt chunk
	body.WriteString("fmt ")
	_ = binary.Write(&body, binary.LittleEndian, uint32(16))
	_ = binary.Write(&body, binary.LittleEndian, format)
	_ = binary.Write(&body, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&body, binary.LittleEndian, uint32(sampleRate))
	byteRate := uint32(sampleRate * channels * (bits / 8))
	blockAlign := uint16(channels * (bits / 8))
	_ = binary.Write(&body, binary.LittleEndian, byteRate)
	_ = binary.Write(&body, binary.LittleEndian, blockAlign)
	_ = binary.Write(&body, binary.LittleEndian, uint16(bits))

	if extraChunk {
		// Odd-sized metadata chunk to verify word-alignment handling.
		body.WriteString("JUNK")
		_ = binary.Write(&body, binary.LittleEndian, uint32(3))
		body.Write([]byte{1, 2, 3, 0})
	}

	body.WriteString("data")
	_ = binary.Write(&body, binary.LittleEndian, uint32(pcm.Len()))
	body.Write(pcm.Bytes())

	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestDecodeWAVToMono16k(t *testing.T) {
	// 16kHz mono 16-bit PCM with extra odd-sized chunk.
	in := []float32{0.0, 0.5, -0.5, 0.25}
	wav := buildTestWAV(t, 16000, 1, 16, wavFormatPCM, in, true)

	got, err := DecodeWAVToMono16k(wav)
	if err != nil {
		t.Fatalf("DecodeWAVToMono16k: %v", err)
	}
	if len(got) != len(in) {
		t.Fatalf("len = %d, want %d", len(got), len(in))
	}
	for i := range in {
		if math.Abs(float64(got[i]-in[i])) > 1e-3 {
			t.Errorf("sample[%d] = %v, want %v", i, got[i], in[i])
		}
	}
}

func TestDecodeWAVStereoAndResample48kTo16k(t *testing.T) {
	// 48kHz stereo float32 -> 16kHz mono (downmix average, 3:1 downsample).
	const frames = 480 // 10ms at 48kHz -> 160 samples at 16kHz
	stereo := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		stereo[i*2] = 0.6   // left
		stereo[i*2+1] = 0.2 // right -> mono avg 0.4
	}
	wav := buildTestWAV(t, 48000, 2, 32, wavFormatIEEEFloat, stereo, false)

	got, err := DecodeWAVToMono16k(wav)
	if err != nil {
		t.Fatalf("DecodeWAVToMono16k: %v", err)
	}
	if len(got) != 160 {
		t.Fatalf("len = %d, want 160", len(got))
	}
	for i, s := range got {
		if math.Abs(float64(s-0.4)) > 1e-4 {
			t.Fatalf("sample[%d] = %v, want 0.4", i, s)
		}
	}
}

func TestDecodeWAV24BitPCM(t *testing.T) {
	in := []float32{0.0, 0.5, -0.5}
	wav := buildTestWAV(t, 16000, 1, 24, wavFormatPCM, in, false)
	got, err := DecodeWAVToMono16k(wav)
	if err != nil {
		t.Fatalf("DecodeWAVToMono16k 24-bit: %v", err)
	}
	if len(got) != 3 || math.Abs(float64(got[1]-0.5)) > 1e-3 || math.Abs(float64(got[2]+0.5)) > 1e-3 {
		t.Errorf("got = %v", got)
	}
}

func TestDecodeWAVInvalid(t *testing.T) {
	if _, err := DecodeWAVToMono16k([]byte("not-a-wav")); err == nil {
		t.Error("expected error on invalid WAV")
	}
	if _, err := DecodeAudioToMono16k(context.Background(), nil, "a.wav"); err == nil {
		t.Error("expected error on empty audio")
	}
}

func TestLocalASRConfigResolveAndStatus(t *testing.T) {
	dir := t.TempDir()
	st := CheckModelStatus(dir)
	if st.Ready || st.HasModel || st.HasTokens || st.HasVAD {
		t.Fatalf("empty dir should not be ready: %+v", st)
	}

	// Simulate manual extraction into nested release folder + top-level silero_vad.onnx.
	nested := filepath.Join(dir, SenseVoiceArchiveDir)
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		filepath.Join(nested, SenseVoiceModelFile),
		filepath.Join(nested, SenseVoiceTokensFile),
		filepath.Join(dir, SileroVADFile),
	} {
		if err := os.WriteFile(f, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := DefaultLocalASRConfig(dir)
	cfg.Language = "zh-CN"
	resolved := cfg.Resolve()
	if resolved.Language != "zh" {
		t.Errorf("language = %q, want zh", resolved.Language)
	}
	if !resolved.UseITN {
		t.Error("UseITN should default to true")
	}
	if resolved.ModelPath != filepath.Join(nested, SenseVoiceModelFile) {
		t.Errorf("ModelPath = %q", resolved.ModelPath)
	}

	st = CheckModelStatus(dir)
	if !st.HasModel || !st.HasTokens || !st.HasVAD {
		t.Errorf("expected all model files detected: %+v", st)
	}
	if st.Ready != LocalASRSupported {
		t.Errorf("Ready = %v, want %v", st.Ready, LocalASRSupported)
	}
}

func TestNewLocalASRValidatesMissingFiles(t *testing.T) {
	_, err := NewLocalASR(DefaultLocalASRConfig(t.TempDir()))
	if err == nil {
		t.Fatal("expected error when model files are missing")
	}
}

func TestPCM16ToFloat32(t *testing.T) {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, int16(0))
	_ = binary.Write(&buf, binary.LittleEndian, int16(16384))
	_ = binary.Write(&buf, binary.LittleEndian, int16(-32768))

	got := PCM16ToFloat32(buf.Bytes())
	if len(got) != 3 || got[0] != 0 || math.Abs(float64(got[1]-0.5)) > 1e-4 || got[2] != -1.0 {
		t.Errorf("got = %v", got)
	}
}
