package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/corollad/cowrite/internal/ai"
	"github.com/corollad/cowrite/internal/voice"
)

const (
	settingVoiceProvider = "voice.provider"
	settingVoiceBaseURL  = "voice.base_url"
	settingVoiceModel    = "voice.model"
	settingVoiceLanguage = "voice.language"
	settingVocabulary    = "voice.vocabulary"
	// Volcengine authenticates with an appid/token/cluster triple rather
	// than a single key, so it needs its own settings.
	settingVolcAppID     = "voice.volc_appid"
	settingVolcCluster   = "voice.volc_cluster"
	settingLocalModelDir = "voice.local_model_dir"
	secretVolcToken      = "volcengine"
)

// providerVolcengine is handled by a dedicated client: its ASR API is not
// OpenAI-compatible. providerLocal runs offline via sherpa-onnx.
const (
	providerVolcengine = "volcengine"
	providerLocal      = "local"
)

type localDownloadState struct {
	mu       sync.Mutex
	progress voice.DownloadProgress
}

func (d *localDownloadState) snapshot() voice.DownloadProgress {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.progress
}

func (d *localDownloadState) set(p voice.DownloadProgress) {
	d.mu.Lock()
	d.progress = p
	d.mu.Unlock()
}

// maxAudioBytes caps an upload. A few minutes of opus is well under this;
// the limit exists so a stray request cannot exhaust memory.
const maxAudioBytes = 25 << 20

type voiceConfig struct {
	ProviderID    string            `json:"providerId"`
	BaseURL       string            `json:"baseURL"`
	Model         string            `json:"model"`
	Language      string            `json:"language"`
	Vocabulary    string            `json:"vocabulary"`
	HasKey        bool              `json:"hasKey"`
	VolcAppID     string            `json:"volcAppId"`
	VolcCluster   string            `json:"volcCluster"`
	LocalModelDir string            `json:"localModelDir"`
	LocalStatus   voice.ModelStatus `json:"localStatus"`
}

func (s *Server) voiceSettings() (voiceConfig, error) {
	var c voiceConfig
	for _, f := range []struct {
		key string
		dst *string
	}{
		{settingVoiceProvider, &c.ProviderID},
		{settingVoiceBaseURL, &c.BaseURL},
		{settingVoiceModel, &c.Model},
		{settingVoiceLanguage, &c.Language},
		{settingVocabulary, &c.Vocabulary},
		{settingVolcAppID, &c.VolcAppID},
		{settingVolcCluster, &c.VolcCluster},
		{settingLocalModelDir, &c.LocalModelDir},
	} {
		v, err := s.db.GetSetting(f.key)
		if err != nil {
			return c, err
		}
		*f.dst = v
	}
	if p, ok := ai.FindProvider(c.ProviderID); ok {
		c.Model = p.CurrentVoiceModel(c.Model)
	}
	if c.ProviderID != "" && c.ProviderID != providerLocal {
		key, err := s.secrets.Get(voiceSecretKey(c.ProviderID, c.BaseURL))
		if err != nil {
			return c, err
		}
		c.HasKey = key != ""
	}
	c.LocalStatus = voice.CheckModelStatus(c.LocalModelDir)
	return c, nil
}

func (s *Server) handleGetVoiceConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.voiceSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read voice config", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":    cfg,
		"providers": ai.Catalog,
	})
}

type saveVoiceConfigRequest struct {
	ProviderID    string `json:"providerId"`
	BaseURL       string `json:"baseURL"`
	Model         string `json:"model"`
	Language      string `json:"language"`
	Vocabulary    string `json:"vocabulary"`
	APIKey        string `json:"apiKey"`
	VolcAppID     string `json:"volcAppId"`
	VolcCluster   string `json:"volcCluster"`
	LocalModelDir string `json:"localModelDir"`
}

func (s *Server) handleSaveVoiceConfig(w http.ResponseWriter, r *http.Request) {
	var req saveVoiceConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}

	req.APIKey = strings.TrimSpace(req.APIKey)
	req.LocalModelDir = strings.TrimSpace(req.LocalModelDir)
	baseURL := req.BaseURL
	if p, ok := ai.FindProvider(req.ProviderID); ok && baseURL == "" {
		baseURL = p.BaseURL
	}
	if req.ProviderID == ai.SelfHosted {
		var err error
		if baseURL, err = serverURL(req.BaseURL); err != nil {
			s.fail(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		if err := s.saveOwn(ownVoice, baseURL, req.Model); err != nil {
			s.fail(w, http.StatusInternalServerError, "save voice config", err)
			return
		}
	}
	for k, v := range map[string]string{
		settingVoiceProvider: req.ProviderID,
		settingVoiceBaseURL:  baseURL,
		settingVoiceModel:    req.Model,
		settingVoiceLanguage: req.Language,
		settingVocabulary:    req.Vocabulary,
		settingVolcAppID:     req.VolcAppID,
		settingVolcCluster:   req.VolcCluster,
		settingLocalModelDir: req.LocalModelDir,
	} {
		if err := s.db.SetSetting(k, v); err != nil {
			s.fail(w, http.StatusInternalServerError, "save voice config", err)
			return
		}
	}
	if req.APIKey != "" && req.ProviderID != "" && req.ProviderID != providerLocal {
		if err := s.secrets.Set(voiceSecretKey(req.ProviderID, baseURL), req.APIKey); err != nil {
			s.fail(w, http.StatusInternalServerError, "save api key", err)
			return
		}
	}

	// Reload or release the local recognizer if local settings changed.
	if req.ProviderID != providerLocal {
		s.closeLocalASR()
	} else {
		want := voice.DefaultLocalASRConfig(req.LocalModelDir)
		want.Language = req.Language
		want = want.Resolve()
		s.localASRMu.Lock()
		if s.localASR != nil {
			cur := s.localASR.Config()
			if cur.ModelPath != want.ModelPath || cur.TokensPath != want.TokensPath ||
				cur.VADModelPath != want.VADModelPath || cur.Language != want.Language {
				s.localASR.Close()
				s.localASR = nil
			}
		}
		s.localASRMu.Unlock()
	}

	cfg, err := s.voiceSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read voice config", err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) closeLocalASR() {
	s.localASRMu.Lock()
	defer s.localASRMu.Unlock()
	if s.localASR != nil {
		s.localASR.Close()
		s.localASR = nil
	}
}

// getLocalASR returns a globally reused LocalASR instance matching cfg,
// initializing it lazily on first use.
func (s *Server) getLocalASR(cfg voiceConfig) (*voice.LocalASR, error) {
	want := voice.DefaultLocalASRConfig(cfg.LocalModelDir)
	want.Language = cfg.Language
	want = want.Resolve()

	s.localASRMu.Lock()
	defer s.localASRMu.Unlock()
	if s.localASR != nil {
		cur := s.localASR.Config()
		if cur.ModelPath == want.ModelPath &&
			cur.TokensPath == want.TokensPath &&
			cur.VADModelPath == want.VADModelPath &&
			cur.Language == want.Language {
			return s.localASR, nil
		}
		s.localASR.Close()
		s.localASR = nil
	}
	asr, err := voice.NewLocalASR(want)
	if err != nil {
		return nil, err
	}
	s.localASR = asr
	return asr, nil
}

func (s *Server) handleLocalVoiceStatus(w http.ResponseWriter, r *http.Request) {
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	if dir == "" {
		if saved, err := s.db.GetSetting(settingLocalModelDir); err == nil {
			dir = saved
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   voice.CheckModelStatus(dir),
		"download": s.localDL.snapshot(),
	})
}

func (s *Server) handleLocalVoiceDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelDir string `json:"modelDir"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	dir := strings.TrimSpace(req.ModelDir)
	if dir == "" {
		if saved, err := s.db.GetSetting(settingLocalModelDir); err == nil {
			dir = saved
		}
	}

	s.localDL.mu.Lock()
	if s.localDL.progress.Downloading {
		prog := s.localDL.progress
		s.localDL.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"status":   voice.CheckModelStatus(dir),
			"download": prog,
		})
		return
	}
	start := voice.DownloadProgress{
		Downloading: true,
		Stage:       "vad",
	}
	s.localDL.progress = start
	s.localDL.mu.Unlock()

	go func() {
		err := voice.DownloadLocalModels(context.Background(), dir, func(p voice.DownloadProgress) {
			s.localDL.set(p)
		})
		if err != nil {
			s.localDL.set(voice.DownloadProgress{
				Downloading: false,
				Stage:       "error",
				Err:         err.Error(),
			})
			return
		}
		s.closeLocalASR()
		s.localDL.set(voice.DownloadProgress{
			Downloading: false,
			Stage:       "done",
			Percent:     100,
		})
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":   voice.CheckModelStatus(dir),
		"download": start,
	})
}

type transcribeResponse struct {
	Raw   string `json:"raw"`
	JobID string `json:"jobId,omitempty"`
	// Instruction is set when the transcript reads as a spoken edit
	// command rather than dictated prose.
	Instruction bool `json:"instruction,omitempty"`
}

// voiceSecretKey names the stored credential for a transcription provider.
func voiceSecretKey(providerID, address string) string {
	switch providerID {
	case providerVolcengine:
		return secretVolcToken
	case ai.SelfHosted:
		return ownVoice.secret(address)
	}
	return providerID
}

// ready reports whether a transcription service has been chosen.
func (c voiceConfig) ready() bool {
	return c.ProviderID != "" &&
		(c.ProviderID == providerVolcengine || c.ProviderID == providerLocal || c.BaseURL != "")
}

// transcribeUpload transcribes the "audio" file of a parsed multipart
// request, answering the request itself if that fails.
func (s *Server) transcribeUpload(w http.ResponseWriter, r *http.Request, cfg voiceConfig) (string, bool) {
	file, header, err := r.FormFile("audio")
	if err != nil {
		s.fail(w, http.StatusBadRequest, "缺少音频", err)
		return "", false
	}
	defer file.Close()

	audio, err := io.ReadAll(io.LimitReader(file, maxAudioBytes+1))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "读取音频失败", err)
		return "", false
	}
	if len(audio) > maxAudioBytes {
		s.fail(w, http.StatusRequestEntityTooLarge, "录音太长（上限 25MB）", nil)
		return "", false
	}

	var key string
	if cfg.ProviderID != providerLocal {
		key, err = s.secrets.Get(voiceSecretKey(cfg.ProviderID, cfg.BaseURL))
		if err != nil {
			s.fail(w, http.StatusInternalServerError, "read api key", err)
			return "", false
		}
	}

	var raw string
	switch cfg.ProviderID {
	case providerVolcengine:
		vc := &voice.Volcengine{AppID: cfg.VolcAppID, Token: key, Cluster: cfg.VolcCluster}
		raw, err = vc.Transcribe(r.Context(), audio,
			voice.FormatFromFilename(header.Filename), cfg.Language)
	case providerLocal:
		var asr *voice.LocalASR
		asr, err = s.getLocalASR(cfg)
		if err == nil {
			raw, err = asr.Transcribe(r.Context(), audio, header.Filename)
		}
	default:
		tr := &voice.Transcriber{BaseURL: cfg.BaseURL, APIKey: key, Model: cfg.Model}
		raw, err = tr.Transcribe(r.Context(), audio, header.Filename, cfg.Language, cfg.Vocabulary)
	}
	if err != nil {
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return "", false
	}
	return raw, true
}

// handlePartial transcribes one chunk of a recording that is still in
// progress, so text appears while the person is still talking instead of
// only after they stop.
//
// It deliberately skips the cleanup pass: partials are provisional and get
// replaced, and running a model over each chunk would cost more than it
// saves. Cleanup happens once, over the whole transcript, at the end.
func (s *Server) handlePartial(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.voiceSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read voice config", err)
		return
	}
	if !cfg.ready() {
		s.fail(w, http.StatusBadRequest, "语音尚未配置", nil)
		return
	}

	if err := r.ParseMultipartForm(maxAudioBytes); err != nil {
		s.fail(w, http.StatusBadRequest, "读取音频失败", err)
		return
	}
	raw, ok := s.transcribeUpload(w, r, cfg)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": raw})
}

type voiceCommandResponse struct {
	// Text is what was heard, empty if nothing was.
	Text string `json:"text"`
	voice.Intent
}

// handleVoiceCommand transcribes a spoken command and tells what it asks
// for. The page carries it out: most operations are its own, and one that
// needs the model goes through /ai/run like any other.
func (s *Server) handleVoiceCommand(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.voiceSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read voice config", err)
		return
	}
	if !cfg.ready() {
		s.fail(w, http.StatusBadRequest, "语音尚未配置，请先在设置里选择转写服务", nil)
		return
	}
	if err := r.ParseMultipartForm(maxAudioBytes); err != nil {
		s.fail(w, http.StatusBadRequest, "读取音频失败", err)
		return
	}
	raw, ok := s.transcribeUpload(w, r, cfg)
	if !ok {
		return
	}
	res := voiceCommandResponse{Text: strings.TrimSpace(raw)}
	if res.Text != "" {
		res.Intent = voice.ParseIntent(res.Text)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleTranscribe accepts recorded audio, transcribes it, and prepares the
// cleanup pass as a streaming job.
//
// The raw transcript comes back immediately so the user sees something at
// once and always has the unedited version to fall back to.
func (s *Server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.voiceSettings()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read voice config", err)
		return
	}
	if !cfg.ready() {
		s.fail(w, http.StatusBadRequest, "语音尚未配置，请先在设置里选择转写服务", nil)
		return
	}

	if err := r.ParseMultipartForm(maxAudioBytes); err != nil {
		s.fail(w, http.StatusBadRequest, "读取音频失败", err)
		return
	}

	// When text is selected the recording is treated as an instruction
	// about it, so "make this shorter" edits rather than being inserted.
	selection := r.FormValue("selection")

	// Chunked recordings arrive already transcribed; re-sending the audio
	// would repeat work the partials have done.
	if pre := strings.TrimSpace(r.FormValue("transcript")); pre != "" {
		s.finishTranscript(w, r, cfg, pre, selection)
		return
	}

	raw, ok := s.transcribeUpload(w, r, cfg)
	if !ok {
		return
	}
	s.finishTranscript(w, r, cfg, raw, selection)
}

// finishTranscript prepares the cleanup pass over a finished transcript,
// whether it arrived as one recording or as streamed chunks.
func (s *Server) finishTranscript(w http.ResponseWriter, r *http.Request,
	cfg voiceConfig, raw, selection string) {

	if raw == "" {
		writeJSON(w, http.StatusOK, transcribeResponse{Raw: ""})
		return
	}
	instruction := selection != "" && voice.LooksLikeInstruction(raw)

	// Cleanup runs through the chat model, which may be a different
	// provider than transcription; if none is set the raw text still stands
	// on its own.
	aiCfg, err := s.currentConfig()
	if err != nil || aiCfg.BaseURL == "" || aiCfg.Model == "" {
		writeJSON(w, http.StatusOK, transcribeResponse{Raw: raw})
		return
	}
	aiKey, err := s.secrets.Get(chatSecret(aiCfg.ProviderID, aiCfg.BaseURL))
	if err != nil {
		writeJSON(w, http.StatusOK, transcribeResponse{Raw: raw})
		return
	}

	req := ai.Request{
		System:      voice.CleanupSystem,
		Prompt:      voice.BuildCleanupPrompt(raw, cfg.Vocabulary),
		Model:       aiCfg.Model,
		Temperature: 0.1, // cleanup must be boring and repeatable
		// Dictation is only useful if it keeps up with speaking.
		NoThinking: true,
	}
	if instruction {
		req.System = voice.CommandSystem
		req.Prompt = voice.BuildCommandPrompt(raw, selection)
		req.Temperature = 0.5
		req.NoThinking = true
	}

	jobID := s.newJobID()
	s.jobs.add(jobID, &aiJob{
		client: ai.NewClient(aiCfg.BaseURL, aiKey),
		req:    req,
	})
	writeJSON(w, http.StatusOK, transcribeResponse{
		Raw: raw, JobID: jobID, Instruction: instruction,
	})
}
