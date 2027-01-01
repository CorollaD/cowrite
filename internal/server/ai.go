package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/corollad/cowrite/internal/ai"
	"github.com/corollad/cowrite/internal/skill"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	settingProviderID = "ai.provider"
	settingBaseURL    = "ai.base_url"
	settingModel      = "ai.model"
)

// aiJob is a prepared request waiting for its EventSource to connect.
//
// The work is split in two because EventSource cannot send a request body,
// and a whole document does not belong in a query string.
type aiJob struct {
	req    ai.Request
	parts  []ai.Part // the prompts, where a command made them; else req has it
	tools  bool      // offer the user's MCP tools
	page   bool      // its tools are carried out by the page
	client *ai.Client
	cancel context.CancelFunc
	added  time.Time
}

// jobTTL bounds how long a prepared job waits for its EventSource. The
// browser opens the stream immediately, so a job still waiting after this
// was abandoned (tab closed, network dropped) and is only holding memory
// and an API key.
const jobTTL = 2 * time.Minute

type jobRegistry struct {
	mu   sync.Mutex
	jobs map[string]*aiJob
	now  func() time.Time
}

func newJobRegistry() *jobRegistry {
	return &jobRegistry{jobs: make(map[string]*aiJob), now: time.Now}
}

func (r *jobRegistry) add(id string, j *aiJob) {
	r.mu.Lock()
	j.added = r.now()
	r.jobs[id] = j
	r.mu.Unlock()
}

func (r *jobRegistry) take(id string) (*aiJob, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	delete(r.jobs, id)
	if ok && r.now().Sub(j.added) > jobTTL {
		return nil, false
	}
	return j, ok
}

func (r *jobRegistry) cancel(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if ok {
		delete(r.jobs, id)
		if j.cancel != nil {
			j.cancel()
		}
	}
	return ok
}

// sweep drops jobs that were never streamed and returns how many it removed.
func (r *jobRegistry) sweep() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for id, j := range r.jobs {
		if r.now().Sub(j.added) > jobTTL {
			delete(r.jobs, id)
			if j.cancel != nil {
				j.cancel()
			}
			n++
		}
	}
	return n
}

func (r *jobRegistry) size() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.jobs)
}

// startSweeper sweeps every interval until the returned stop is called.
func (r *jobRegistry) startSweeper(every time.Duration) (stop func()) {
	t := time.NewTicker(every)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				r.sweep()
			case <-done:
				return
			}
		}
	}()
	return func() { t.Stop(); close(done) }
}

// newJobID mints an id for a prepared streaming job.
func (s *Server) newJobID() string { return uuid.NewString() }

type aiConfig struct {
	ProviderID string `json:"providerId"`
	BaseURL    string `json:"baseURL"`
	Model      string `json:"model"`
	HasKey     bool   `json:"hasKey"`
}

func (s *Server) currentConfig() (aiConfig, error) {
	var c aiConfig
	var err error
	if c.ProviderID, err = s.db.GetSetting(settingProviderID); err != nil {
		return c, err
	}
	if c.BaseURL, err = s.db.GetSetting(settingBaseURL); err != nil {
		return c, err
	}
	if c.Model, err = s.db.GetSetting(settingModel); err != nil {
		return c, err
	}
	if p, ok := ai.FindProvider(c.ProviderID); ok {
		c.Model = p.CurrentModel(c.Model)
	}
	if c.ProviderID != "" {
		key, err := s.secrets.Get(chatSecret(c.ProviderID, c.BaseURL))
		if err != nil {
			return c, err
		}
		c.HasKey = key != ""
	}
	return c, nil
}

func (s *Server) handleGetAIConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.currentConfig()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":    cfg,
		"providers": ai.Catalog,
		"commands":  ai.Commands,
	})
}

type saveAIConfigRequest struct {
	ProviderID string `json:"providerId"`
	BaseURL    string `json:"baseURL"`
	Model      string `json:"model"`
	APIKey     string `json:"apiKey"`
}

func (s *Server) handleSaveAIConfig(w http.ResponseWriter, r *http.Request) {
	var req saveAIConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}

	req.APIKey, req.Model = strings.TrimSpace(req.APIKey), strings.TrimSpace(req.Model)
	if req.ProviderID != "" && req.Model == "" {
		s.fail(w, http.StatusBadRequest, "还没有填写作模型的模型名", nil)
		return
	}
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
		if err := s.saveOwn(ownChat, baseURL, req.Model); err != nil {
			s.fail(w, http.StatusInternalServerError, "save ai config", err)
			return
		}
	}

	settings := map[string]string{
		settingProviderID: req.ProviderID,
		settingBaseURL:    baseURL,
		settingModel:      req.Model,
	}
	if req.ProviderID != "" {
		settings[settingModelFor(req.ProviderID)] = req.Model
	}
	for k, v := range settings {
		if err := s.db.SetSetting(k, v); err != nil {
			s.fail(w, http.StatusInternalServerError, "save ai config", err)
			return
		}
	}

	// An empty key means "leave what is stored alone", so that saving the
	// model does not wipe a key the browser never sees.
	if req.APIKey != "" && req.ProviderID != "" {
		if err := s.secrets.Set(chatSecret(req.ProviderID, baseURL), req.APIKey); err != nil {
			s.fail(w, http.StatusInternalServerError, "save api key", err)
			return
		}
	}

	cfg, err := s.currentConfig()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// handleDetectAI reports local providers that are running right now.
func (s *Server) handleDetectAI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, ai.DetectLocal(r.Context()))
}

// settingModelFor names the setting that remembers a provider's model while
// another provider is in use.
func settingModelFor(providerID string) string { return "ai.model." + providerID }

// handleSavedAI reports what is stored for one provider, for switching to it.
// Only the person's own servers differ between writing and ?use=voice.
func (s *Server) handleSavedAI(w http.ResponseWriter, r *http.Request) {
	p, ok := ai.FindProvider(r.URL.Query().Get("provider"))
	if !ok {
		s.fail(w, http.StatusNotFound, "没有这个服务商", nil)
		return
	}
	stored, address := ownServer{model: settingModelFor(p.ID), key: p.ID}, p.BaseURL
	if p.ID == ai.SelfHosted {
		stored = ownChat
		if r.URL.Query().Get("use") == "voice" {
			stored = ownVoice
		}
		var err error
		if address, err = s.db.GetSetting(stored.url); err != nil {
			s.fail(w, http.StatusInternalServerError, "read ai config", err)
			return
		}
		stored.key = stored.secret(address)
	}
	key, err := s.secrets.Get(stored.key)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read api key", err)
		return
	}
	model, err := s.db.GetSetting(stored.model)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hasKey": key != "", "model": p.CurrentModel(model), "baseURL": address,
	})
}

// draftAI reads settings that are still being filled in, and answers the
// request itself if they are not usable. A key that was not typed again is
// the stored one. The address is not taken from the request, as that would
// let it send a stored key anywhere, except for the person's own server,
// whose key is stored by address.
func (s *Server) draftAI(w http.ResponseWriter, r *http.Request) (cfg aiConfig, key string, ok bool) {
	var req saveAIConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return cfg, "", false
	}
	cfg, err := s.currentConfig()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return cfg, "", false
	}
	p, known := ai.FindProvider(req.ProviderID)
	if req.ProviderID != cfg.ProviderID || cfg.BaseURL == "" {
		cfg.BaseURL = p.BaseURL
	}
	if req.ProviderID == ai.SelfHosted {
		if cfg.BaseURL, err = serverURL(req.BaseURL); err != nil {
			s.fail(w, http.StatusBadRequest, err.Error(), nil)
			return cfg, "", false
		}
	}
	cfg.ProviderID, cfg.Model = req.ProviderID, strings.TrimSpace(req.Model)
	if cfg.ProviderID == "" || cfg.BaseURL == "" {
		s.fail(w, http.StatusBadRequest, "先选一个服务商", nil)
		return cfg, "", false
	}
	if key = strings.TrimSpace(req.APIKey); key == "" {
		if key, err = s.secrets.Get(chatSecret(cfg.ProviderID, cfg.BaseURL)); err != nil {
			s.fail(w, http.StatusInternalServerError, "read api key", err)
			return cfg, "", false
		}
	}
	if key == "" && known && p.Auth == ai.AuthAPIKey {
		s.fail(w, http.StatusBadRequest, fmt.Sprintf("先填 %s 的 API Key", p.Name), nil)
		return cfg, "", false
	}
	return cfg, key, true
}

func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	cfg, key, ok := s.draftAI(w, r)
	if !ok {
		return
	}
	models, err := ai.ListModels(r.Context(), cfg.BaseURL, key)
	if err != nil {
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	writeJSON(w, http.StatusOK, models)
}

// handleTestAI runs a tiny completion with settings that need not be saved:
// the only honest check that key, address and model all work together.
func (s *Server) handleTestAI(w http.ResponseWriter, r *http.Request) {
	cfg, key, ok := s.draftAI(w, r)
	if !ok {
		return
	}
	if cfg.Model == "" {
		s.fail(w, http.StatusBadRequest, "先填一个模型名", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	deltas, err := ai.NewClient(cfg.BaseURL, key).Stream(ctx, ai.Request{
		Model: cfg.Model, Prompt: "只回复一个字：好", Temperature: 0.3, NoThinking: true,
	})
	if err != nil {
		s.fail(w, http.StatusBadGateway, err.Error(), err)
		return
	}
	for d := range deltas {
		switch {
		case d.Err != nil:
			s.fail(w, http.StatusBadGateway, d.Err.Error(), d.Err)
			return
		case strings.TrimSpace(d.Text) != "":
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	if ctx.Err() != nil {
		s.fail(w, http.StatusGatewayTimeout, "等了一分钟没有回答，换一个快一点的模型", ctx.Err())
		return
	}
	s.fail(w, http.StatusBadGateway, "模型没有返回内容，换一个再试", nil)
}

type aiRunRequest struct {
	Command string `json:"command"`
	Text    string `json:"text"`
	// Instruction is what the edit command should do with the text.
	Instruction string `json:"instruction"`
	// Refs lists files mentioned with @filename in the AI dialog.
	Refs []ai.Ref `json:"refs,omitempty"`
	// Model overrides the configured model for this run when non-empty.
	Model string `json:"model,omitempty"`
	// Skill is applied to this run even if it is not enabled.
	Skill string `json:"skill"`
	// Skills, when non-nil, overrides the globally enabled skill list for this run.
	Skills *[]string `json:"skills,omitempty"`
	// Plain leaves out skills and tools, for testing the connection.
	Plain bool `json:"plain"`
}

// handleAIRun prepares a job and returns its id for the EventSource to open.
func (s *Server) handleAIRun(w http.ResponseWriter, r *http.Request) {
	var req aiRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body", err)
		return
	}

	cmd, ok := ai.FindCommand(req.Command)
	if !ok {
		s.fail(w, http.StatusBadRequest, "unknown command", nil)
		return
	}

	cfg, err := s.currentConfig()
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read ai config", err)
		return
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		s.fail(w, http.StatusBadRequest, "AI 尚未配置，请先在设置里选择模型", nil)
		return
	}

	if cmd.ID == ai.EditCommand && strings.TrimSpace(req.Instruction) == "" {
		s.fail(w, http.StatusBadRequest, "没有说要怎么改", nil)
		return
	}
	parts, err := cmd.PartsWithRefs(req.Text, req.Instruction, req.Refs)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err.Error(), err)
		return
	}

	key, err := s.secrets.Get(chatSecret(cfg.ProviderID, cfg.BaseURL))
	if err != nil {
		s.fail(w, http.StatusInternalServerError, "read api key", err)
		return
	}

	system := cmd.System
	if cmd.ID == ai.SkillCommand {
		creator, err := hubSkill(skill.Creator)
		if err != nil {
			s.fail(w, http.StatusInternalServerError, "read skill hub", err)
			return
		}
		system += "\n\n" + creator.Body()
		// How the person's articles should read has no say in this.
		req.Plain = true
	}
	if !req.Plain {
		var enabled []string
		if req.Skills != nil {
			enabled = append(enabled, (*req.Skills)...)
		} else {
			enabled, err = s.enabledSkills()
			if err != nil {
				s.fail(w, http.StatusInternalServerError, "read skill settings", err)
				return
			}
		}
		if req.Skill != "" {
			enabled = append(enabled, req.Skill)
		}
		extra, err := s.skills.Prompt(enabled)
		if err != nil {
			s.fail(w, http.StatusBadRequest, err.Error(), err)
			return
		}
		system += extra
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = cfg.Model
	}

	id := s.newJobID()
	s.jobs.add(id, &aiJob{
		client: ai.NewClient(cfg.BaseURL, key),
		tools:  !req.Plain && s.toolsAllowed() && s.tools.Active(),
		parts:  parts,
		req: ai.Request{
			System:      system,
			Model:       model,
			Temperature: cmd.Temperature,
			// Polishing and continuing are rewriting, not problem
			// solving; a thinking pass only adds latency.
			NoThinking: true,
		},
	})
	writeJSON(w, http.StatusAccepted, map[string]string{"jobId": id})
}

// handleAIStream streams a prepared job to the browser over SSE.
func (s *Server) handleAIStream(w http.ResponseWriter, r *http.Request) {
	job, ok := s.jobs.take(chi.URLParam(r, "id"))
	if !ok {
		s.fail(w, http.StatusNotFound, "job not found or already run", nil)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	// Stop any reverse proxy from buffering the stream into one blob.
	h.Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)

	// Closing the page cancels the request context, which cancels the
	// upstream call: no tokens are spent on output nobody will read.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Everything goes out from this goroutine; the one running the model
	// and its tools passes events here.
	events := make(chan toolEvent)
	notify := func(e toolEvent) bool {
		select {
		case events <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	type started struct {
		deltas <-chan ai.Delta
		err    error
	}
	start := make(chan started, 1)
	go func() {
		if job.tools {
			s.addTools(ctx, &job.req, notify)
		}
		if job.page {
			s.callPage(&job.req, notify)
		}
		deltas, err := job.client.StreamParts(ctx, job.req, job.parts)
		start <- started{deltas, err}
	}()

	var deltas <-chan ai.Delta
	for {
		var d ai.Delta
		var ok bool
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			payload, _ := json.Marshal(e.data)
			writeSSE(w, rc, e.name, string(payload))
			continue
		case st := <-start:
			if st.err != nil {
				writeSSE(w, rc, "error", st.err.Error())
				return
			}
			deltas = st.deltas
			continue
		case d, ok = <-deltas:
			if !ok {
				return
			}
		}
		switch {
		case d.Err != nil:
			msg := d.Err.Error()
			var cut ai.Incomplete
			if job.page && !errors.As(d.Err, &cut) {
				msg += "\n如果提示不支持 tools，要在设置里换一个支持工具调用的模型，才能用语音操作。"
			} else if len(job.req.Tools) > 0 && !errors.As(d.Err, &cut) {
				msg += "\n如果提示不支持 tools，换一个支持工具调用的模型，或在设置里停用 MCP 服务器。"
			}
			writeSSE(w, rc, "error", msg)
			return
		case d.Reset:
			writeSSE(w, rc, "reset", "")
		case d.Part > 0:
			payload, _ := json.Marshal(fmt.Sprintf("文字较长，正在处理第 %d / %d 部分…", d.Part, len(job.parts)))
			writeSSE(w, rc, "status", string(payload))
		case d.Done:
			writeSSE(w, rc, "done", "")
			return
		default:
			payload, _ := json.Marshal(d.Text)
			writeSSE(w, rc, "delta", string(payload))
		}
	}
}

func (s *Server) handleAICancel(w http.ResponseWriter, r *http.Request) {
	s.jobs.cancel(chi.URLParam(r, "id"))
	w.WriteHeader(http.StatusNoContent)
}

// writeSSE emits one event and flushes it so the browser sees it now
// rather than whenever a buffer happens to fill.
func writeSSE(w http.ResponseWriter, rc *http.ResponseController, event, data string) {
	fmt.Fprintf(w, "event: %s\n", event)
	for _, line := range strings.Split(data, "\n") {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
	_ = rc.Flush()
}
