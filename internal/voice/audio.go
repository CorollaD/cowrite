package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os/exec"
)

// TargetSampleRate is the sample rate expected by SenseVoice and Silero VAD.
const TargetSampleRate = 16000

const (
	wavFormatPCM        = 1
	wavFormatIEEEFloat  = 3
	wavFormatExtensible = 0xFFFE
)

// DecodeAudioToMono16k decodes uploaded audio into 16kHz mono float32 PCM
// samples normalized to [-1, 1].
//
// Standard WAV files are decoded directly in Go with no external dependency.
// Other container formats (such as webm/opus from MediaRecorder, mp3 or m4a)
// are converted through ffmpeg if it is available on PATH.
func DecodeAudioToMono16k(ctx context.Context, audio []byte, filename string) ([]float32, error) {
	if len(audio) == 0 {
		return nil, fmt.Errorf("没有收到音频")
	}
	if isWAV(audio) {
		return DecodeWAVToMono16k(audio)
	}
	return decodeViaFFmpeg(ctx, audio)
}

func isWAV(data []byte) bool {
	return len(data) >= 12 &&
		string(data[0:4]) == "RIFF" &&
		string(data[8:12]) == "WAVE"
}

// DecodeWAVToMono16k parses a RIFF/WAVE file, converts it to mono float32 PCM
// in [-1, 1], and resamples to 16kHz when needed.
func DecodeWAVToMono16k(data []byte) ([]float32, error) {
	if !isWAV(data) {
		return nil, fmt.Errorf("不是有效的 WAV 音频")
	}

	var (
		hasFmt        bool
		audioFormat   uint16
		numChannels   uint16
		sampleRate    uint32
		bitsPerSample uint16
		pcmData       []byte
	)

	offset := 12
	for offset+8 <= len(data) {
		chunkID := string(data[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		offset += 8

		if chunkSize < 0 {
			return nil, fmt.Errorf("WAV 音频块长度异常")
		}
		end := offset + chunkSize
		// Streaming WAV recorders sometimes write 0xFFFFFFFF as the data size.
		if chunkID == "data" && (end > len(data) || chunkSize == 0xFFFFFFFF) {
			end = len(data)
		}
		if end > len(data) {
			return nil, fmt.Errorf("WAV 音频数据不完整")
		}

		chunk := data[offset:end]
		switch chunkID {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, fmt.Errorf("WAV 格式头不完整")
			}
			audioFormat = binary.LittleEndian.Uint16(chunk[0:2])
			numChannels = binary.LittleEndian.Uint16(chunk[2:4])
			sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			if audioFormat == wavFormatExtensible && len(chunk) >= 40 {
				// SubFormat GUID's first two bytes store the underlying format tag.
				audioFormat = binary.LittleEndian.Uint16(chunk[24:26])
			}
			hasFmt = true
		case "data":
			pcmData = chunk
		}

		// RIFF chunks are word-aligned (padded with one byte if odd-sized).
		offset = end
		if chunkSize%2 == 1 && offset < len(data) {
			offset++
		}
		if hasFmt && pcmData != nil {
			break
		}
	}

	if !hasFmt || pcmData == nil {
		return nil, fmt.Errorf("WAV 音频缺少格式头或音频数据")
	}
	if numChannels == 0 || sampleRate == 0 {
		return nil, fmt.Errorf("WAV 采样率或声道数无效")
	}

	mono, err := decodePCMToMonoFloat32(pcmData, audioFormat, int(numChannels), int(bitsPerSample))
	if err != nil {
		return nil, err
	}
	if int(sampleRate) != TargetSampleRate {
		mono = resampleLinear(mono, int(sampleRate), TargetSampleRate)
	}
	return mono, nil
}

// PCM16ToFloat32 converts little-endian 16-bit signed mono PCM bytes into
// float32 samples normalized to [-1, 1].
func PCM16ToFloat32(pcm []byte) []float32 {
	n := len(pcm) / 2
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		v := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		out[i] = float32(v) / 32768.0
	}
	return out
}

func decodePCMToMonoFloat32(raw []byte, format uint16, channels, bits int) ([]float32, error) {
	bytesPerSample := bits / 8
	if bytesPerSample <= 0 || bits%8 != 0 {
		return nil, fmt.Errorf("不支持的 WAV 位深: %d", bits)
	}
	frameBytes := bytesPerSample * channels
	frames := len(raw) / frameBytes
	if frames == 0 {
		return nil, nil
	}

	out := make([]float32, frames)
	invCh := float32(1.0 / float64(channels))

	switch format {
	case wavFormatPCM:
		switch bits {
		case 8:
			for i := 0; i < frames; i++ {
				var sum float32
				base := i * frameBytes
				for ch := 0; ch < channels; ch++ {
					sum += (float32(raw[base+ch]) - 128.0) / 128.0
				}
				out[i] = clampSample(sum * invCh)
			}
		case 16:
			for i := 0; i < frames; i++ {
				var sum float32
				base := i * frameBytes
				for ch := 0; ch < channels; ch++ {
					p := base + ch*2
					v := int16(binary.LittleEndian.Uint16(raw[p : p+2]))
					sum += float32(v) / 32768.0
				}
				out[i] = clampSample(sum * invCh)
			}
		case 24:
			for i := 0; i < frames; i++ {
				var sum float32
				base := i * frameBytes
				for ch := 0; ch < channels; ch++ {
					p := base + ch*3
					v := int32(raw[p]) | int32(raw[p+1])<<8 | int32(int8(raw[p+2]))<<16
					sum += float32(v) / 8388608.0
				}
				out[i] = clampSample(sum * invCh)
			}
		case 32:
			for i := 0; i < frames; i++ {
				var sum float32
				base := i * frameBytes
				for ch := 0; ch < channels; ch++ {
					p := base + ch*4
					v := int32(binary.LittleEndian.Uint32(raw[p : p+4]))
					sum += float32(float64(v) / 2147483648.0)
				}
				out[i] = clampSample(sum * invCh)
			}
		default:
			return nil, fmt.Errorf("不支持的 PCM 位深: %d", bits)
		}
	case wavFormatIEEEFloat:
		if bits != 32 {
			return nil, fmt.Errorf("不支持的浮点 WAV 位深: %d", bits)
		}
		for i := 0; i < frames; i++ {
			var sum float32
			base := i * frameBytes
			for ch := 0; ch < channels; ch++ {
				p := base + ch*4
				v := math.Float32frombits(binary.LittleEndian.Uint32(raw[p : p+4]))
				sum += v
			}
			out[i] = clampSample(sum * invCh)
		}
	default:
		return nil, fmt.Errorf("不支持的 WAV 编码格式: %d", format)
	}
	return out, nil
}

func clampSample(v float32) float32 {
	if v > 1.0 {
		return 1.0
	}
	if v < -1.0 {
		return -1.0
	}
	return v
}

// resampleLinear resamples mono float32 audio from srcRate to dstRate using
// linear interpolation.
func resampleLinear(in []float32, srcRate, dstRate int) []float32 {
	if len(in) == 0 || srcRate == dstRate || srcRate <= 0 || dstRate <= 0 {
		return in
	}
	outLen := int(math.Round(float64(len(in)) * float64(dstRate) / float64(srcRate)))
	if outLen <= 0 {
		return nil
	}
	out := make([]float32, outLen)
	ratio := float64(srcRate) / float64(dstRate)
	last := len(in) - 1
	for i := 0; i < outLen; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		if idx >= last {
			out[i] = in[last]
			continue
		}
		frac := float32(pos - float64(idx))
		out[i] = in[idx]*(1-frac) + in[idx+1]*frac
	}
	return out
}

// decodeViaFFmpeg converts arbitrary container audio (webm/opus, mp3, m4a...)
// to 16kHz mono float32 little-endian PCM using an installed ffmpeg binary.
func decodeViaFFmpeg(ctx context.Context, audio []byte) ([]float32, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("本地语音识别需要 WAV 音频或安装 ffmpeg 来解码当前格式")
	}
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-i", "pipe:0",
		"-ar", "16000",
		"-ac", "1",
		"-f", "f32le",
		"pipe:1",
	)
	cmd.Stdin = bytes.NewReader(audio)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := snippet(stderr.Bytes())
		if msg != "" {
			return nil, fmt.Errorf("音频转码失败: %s", msg)
		}
		return nil, fmt.Errorf("音频转码失败: %w", err)
	}

	raw := stdout.Bytes()
	n := len(raw) / 4
	samples := make([]float32, n)
	for i := 0; i < n; i++ {
		samples[i] = clampSample(math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4 : i*4+4])))
	}
	return samples, nil
}
