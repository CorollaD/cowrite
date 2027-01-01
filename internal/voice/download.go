package voice

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	// SenseVoiceInt8URL is the official sherpa-onnx release archive for
	// SenseVoice-Small quantized to int8 (~160MB compressed).
	SenseVoiceInt8URL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2"
	// SileroVADURL is the official sherpa-onnx release file for Silero VAD (~630KB).
	SileroVADURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx"
)

// DownloadProgress reports progress while fetching local ASR models.
type DownloadProgress struct {
	Downloading bool   `json:"downloading"`
	Stage       string `json:"stage"` // vad, model, extract, done, error
	Downloaded  int64  `json:"downloaded"`
	Total       int64  `json:"total"`
	Percent     int    `json:"percent"`
	Err         string `json:"error,omitempty"`
}

// DownloadLocalModels downloads Silero VAD and SenseVoice-Small (int8) into
// modelDir, skipping files that are already present.
//
// Set COWRITE_MODEL_MIRROR (for example a GitHub release mirror prefix) to
// override the default GitHub release host.
func DownloadLocalModels(ctx context.Context, modelDir string, onProgress func(DownloadProgress)) error {
	resolved := DefaultLocalASRConfig(modelDir).Resolve()
	if err := os.MkdirAll(resolved.ModelDir, 0o755); err != nil {
		return fmt.Errorf("创建模型目录失败: %w", err)
	}

	report := func(p DownloadProgress) {
		if onProgress != nil {
			onProgress(p)
		}
	}

	if !fileNonEmpty(resolved.VADModelPath) {
		vadURL := applyMirror(SileroVADURL)
		vadDst := filepath.Join(resolved.ModelDir, SileroVADFile)
		if err := downloadFile(ctx, vadURL, vadDst, func(got, total int64) {
			report(DownloadProgress{
				Downloading: true,
				Stage:       "vad",
				Downloaded:  got,
				Total:       total,
				Percent:     calcPercent(got, total),
			})
		}); err != nil {
			return fmt.Errorf("下载静音切分模型失败: %w", err)
		}
	}

	if !fileNonEmpty(resolved.ModelPath) || !fileNonEmpty(resolved.TokensPath) {
		archivePath := filepath.Join(resolved.ModelDir, SenseVoiceArchiveDir+".tar.bz2.tmp")
		defer os.Remove(archivePath)

		modelURL := applyMirror(SenseVoiceInt8URL)
		if err := downloadFile(ctx, modelURL, archivePath, func(got, total int64) {
			report(DownloadProgress{
				Downloading: true,
				Stage:       "model",
				Downloaded:  got,
				Total:       total,
				Percent:     calcPercent(got, total),
			})
		}); err != nil {
			return fmt.Errorf("下载 SenseVoice 模型失败: %w", err)
		}

		report(DownloadProgress{
			Downloading: true,
			Stage:       "extract",
			Percent:     100,
		})
		if err := extractSenseVoiceArchive(archivePath, resolved.ModelDir); err != nil {
			return fmt.Errorf("解压 SenseVoice 模型失败: %w", err)
		}
	}

	st := CheckModelStatus(resolved.ModelDir)
	if !st.HasModel || !st.HasTokens || !st.HasVAD {
		return fmt.Errorf("模型下载后文件仍不完整")
	}

	report(DownloadProgress{
		Downloading: false,
		Stage:       "done",
		Percent:     100,
	})
	return nil
}

func applyMirror(rawURL string) string {
	mirror := strings.TrimSpace(os.Getenv("COWRITE_MODEL_MIRROR"))
	if mirror == "" {
		return rawURL
	}
	return strings.TrimSuffix(mirror, "/") + "/" + strings.TrimPrefix(rawURL, "https://")
}

func downloadFile(ctx context.Context, url, dst string, onBytes func(got, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// Download client shares transport (including proxy settings) with no
	// short total timeout since the model archive is ~160MB.
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("服务器返回 %s: %s", resp.Status, snippet(body))
	}

	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		f.Close()
		if cleanup {
			os.Remove(tmp)
		}
	}()

	buf := make([]byte, 64<<10)
	var downloaded int64
	total := resp.ContentLength
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if onBytes != nil {
				onBytes(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// extractSenseVoiceArchive extracts model.int8.onnx and tokens.txt from the
// release .tar.bz2 directly into dstDir.
func extractSenseVoiceArchive(archivePath, dstDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	tr := tar.NewReader(bzip2.NewReader(f))
	want := map[string]bool{
		SenseVoiceModelFile:  true,
		SenseVoiceTokensFile: true,
	}
	extracted := 0

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := path.Base(hdr.Name)
		if !want[base] {
			continue
		}

		dst := filepath.Join(dstDir, base)
		tmp := dst + ".part"
		out, err := os.Create(tmp)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, tr)
		closeErr := out.Close()
		if copyErr != nil {
			os.Remove(tmp)
			return copyErr
		}
		if closeErr != nil {
			os.Remove(tmp)
			return closeErr
		}
		if err := os.Rename(tmp, dst); err != nil {
			os.Remove(tmp)
			return err
		}
		delete(want, base)
		extracted++
		if extracted == 2 {
			break
		}
	}
	if len(want) > 0 {
		return fmt.Errorf("压缩包缺少模型文件")
	}
	return nil
}

func calcPercent(got, total int64) int {
	if total <= 0 {
		return 0
	}
	p := int(got * 100 / total)
	if p > 100 {
		return 100
	}
	if p < 0 {
		return 0
	}
	return p
}
