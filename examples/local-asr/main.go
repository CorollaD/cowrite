// Minimal runnable example for local offline speech recognition using
// sherpa-onnx-go + SenseVoice-Small (int8) + Silero VAD.
//
// Build and run (requires CGO_ENABLED=1):
//
//	CGO_ENABLED=1 go run ./examples/local-asr \
//	  -model-dir ./models/sensevoice-small-int8 \
//	  -wav ./models/sensevoice-small-int8/test_wavs/zh.wav
//
// Pass -download to automatically fetch SenseVoice-Small (int8) and
// silero_vad.onnx into -model-dir if they are not present yet.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/corollad/cowrite/internal/voice"
)

func main() {
	modelDir := flag.String("model-dir", voice.DefaultModelDir(), "directory containing model.int8.onnx, tokens.txt and silero_vad.onnx")
	wavPath := flag.String("wav", "", "path to an input WAV (or ffmpeg-supported) audio file")
	lang := flag.String("lang", "auto", "language: auto, zh, en, yue, ja, ko")
	threads := flag.Int("threads", 0, "ONNX Runtime CPU threads (0 = auto)")
	download := flag.Bool("download", false, "download missing SenseVoice-Small (int8) and Silero VAD models")
	flag.Parse()

	files := flag.Args()
	if *wavPath != "" {
		files = append([]string{*wavPath}, files...)
	}

	ctx := context.Background()

	if *download {
		fmt.Printf("Checking / downloading models into %s ...\n", *modelDir)
		lastPct := -1
		err := voice.DownloadLocalModels(ctx, *modelDir, func(p voice.DownloadProgress) {
			if p.Stage == "model" && p.Percent != lastPct && p.Percent%10 == 0 {
				lastPct = p.Percent
				fmt.Printf("  downloading SenseVoice-Small (int8): %d%%\n", p.Percent)
			} else if p.Stage == "vad" && lastPct == -1 {
				fmt.Println("  downloading Silero VAD...")
			} else if p.Stage == "extract" {
				fmt.Println("  extracting model archive...")
			}
		})
		if err != nil {
			log.Fatalf("download models: %v", err)
		}
		fmt.Println("Models ready.")
	}

	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: CGO_ENABLED=1 go run ./examples/local-asr [-download] [-model-dir DIR] -wav FILE [FILE...]")
		os.Exit(2)
	}

	// 1. Initialize the reusable LocalASR once globally (reuses OfflineRecognizer + Silero VAD).
	cfg := voice.DefaultLocalASRConfig(*modelDir)
	cfg.Language = *lang
	cfg.UseITN = true
	if *threads > 0 {
		cfg.NumThreads = *threads
	}

	t0 := time.Now()
	asr, err := voice.NewLocalASR(cfg)
	if err != nil {
		log.Fatalf("init local ASR: %v", err)
	}
	defer asr.Close()
	fmt.Printf("Loaded SenseVoice-Small (int8) + Silero VAD in %v\n", time.Since(t0).Round(time.Millisecond))

	// 2. Reuse the same OfflineRecognizer across multiple audio files; each
	// segment creates its own OfflineStream and frees it via defer.
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("read %s: %v", path, err)
		}

		samples, err := voice.DecodeAudioToMono16k(ctx, raw, path)
		if err != nil {
			log.Fatalf("decode %s: %v", path, err)
		}

		start := time.Now()
		text, err := asr.RecognizeSamples(ctx, samples)
		if err != nil {
			log.Fatalf("recognize %s: %v", path, err)
		}
		durSec := float64(len(samples)) / float64(voice.TargetSampleRate)
		fmt.Printf("[%s] (%.2fs audio -> %v)\n%s\n\n",
			path, durSec, time.Since(start).Round(time.Millisecond), text)
	}
}
