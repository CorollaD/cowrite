// Package server exposes the local HTTP API and the embedded web UI.
package server

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/corollad/cowrite/internal/config"
	"github.com/corollad/cowrite/internal/history"
	"github.com/corollad/cowrite/internal/index"
	"github.com/corollad/cowrite/internal/publish/bridge"
	"github.com/corollad/cowrite/internal/publish/browser"
	"github.com/corollad/cowrite/internal/render"
	"github.com/corollad/cowrite/internal/secret"
	"github.com/corollad/cowrite/internal/skill"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/toolset"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

//go:embed all:assets
var assetsFS embed.FS

type Server struct {
	cfg config.Config
	ws  *workspace.Workspace
	db  *store.DB
	ix  *index.Index
	log *slog.Logger

	renderer *render.Renderer
	secrets  *secret.Store
	jobs     *jobRegistry
	history  *history.History
	events   *eventBus
	bridge   *bridge.Bridge
	browser  filler

	tools     *toolset.Manager
	approvals approvals
	skills    *skill.Store
	github    skill.GitHub
	skillMu   sync.Mutex        // guards the list of enabled skills
	fileMu    sync.Mutex        // held while an article's file is written or moved
	oldTitles map[string]string // what links may still show, by article; under fileMu
	releases  releaseCache
}

func New(cfg config.Config, ws *workspace.Workspace, db *store.DB, ix *index.Index, log *slog.Logger) *Server {
	s := NewForMCP(cfg, ws, db, ix, log)
	s.bridge = bridge.NewWithToken(pairingToken(s.secrets, log))
	return s
}

// NewForMCP returns a server for ServeMCP only. It has no extension bridge,
// so starting it does not touch the keyring, which may ask for permission
// where nobody would see it.
func NewForMCP(cfg config.Config, ws *workspace.Workspace, db *store.DB, ix *index.Index, log *slog.Logger) *Server {
	return newServer(cfg, ws, db, ix, log,
		secret.New(filepath.Join(cfg.Workspace, ".cowrite")), toolsPath(cfg.Workspace))
}

// toolsPath is where the MCP servers are configured: with the user's other
// app settings, not in the workspace.
func toolsPath(workspace string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(workspace, ".cowrite", "mcp.json")
	}
	return filepath.Join(dir, "cowrite", "mcp.json")
}

// newServer takes the secret store and the MCP configuration explicitly so
// tests can keep off the user's own.
func newServer(cfg config.Config, ws *workspace.Workspace, db *store.DB, ix *index.Index, log *slog.Logger, secrets *secret.Store, toolsPath string) *Server {
	return &Server{
		cfg: cfg, ws: ws, db: db, ix: ix, log: log,
		renderer: render.New(),
		secrets:  secrets,
		jobs:     newJobRegistry(),
		history:  history.New(filepath.Join(cfg.Workspace, ".cowrite"), db),
		events:   newEventBus(),
		tools:    toolset.New(toolsPath),
		skills:   skill.New(filepath.Join(cfg.Workspace, ".cowrite", "skills")),
		github:   skill.NewGitHub(),
		// Beside the user's settings and not in the workspace, which may be
		// synced or shared: it stays signed in to the platforms.
		browser: browser.New(filepath.Join(filepath.Dir(toolsPath), "browser")),
	}
}

// secretBridgeToken names the stored pairing token.
const secretBridgeToken = "bridge-pairing"

// pairingToken returns the extension pairing token kept from an earlier
// run, minting and storing one the first time. Keeping it means the
// extension stays paired across restarts instead of asking for a new code
// every time the app starts.
func pairingToken(secrets *secret.Store, log *slog.Logger) string {
	if t, err := secrets.Get(secretBridgeToken); err == nil && bridge.ValidToken(t) {
		return t
	}
	t := bridge.NewToken()
	if err := secrets.Set(secretBridgeToken, t); err != nil {
		// Still usable for this run; the user re-pairs after a restart.
		log.Warn("could not store extension pairing token", "err", err)
	}
	return t
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.guard)

	r.Route("/api", func(r chi.Router) {
		r.Get("/posts", s.handleListPosts)
		r.Get("/search", s.handleSearch)
		r.Post("/posts", s.handleCreatePost)
		r.Get("/posts/{id}", s.handleGetPost)
		r.Get("/posts/{id}/export", s.handleExport)
		r.Post("/posts/{id}/images", s.handleUploadImage)
		r.Post("/posts/{id}/images/material", s.handleUseMaterialImage)
		r.Post("/posts/{id}/cover/material", s.handleUseMaterialCover)
		r.Post("/posts/{id}/reveal", s.handleRevealPost)
		r.Get("/posts/{id}/files/*", s.handleGetPostFile)
		r.Get("/posts/{id}/versions", s.handleListVersions)
		r.Post("/posts/{id}/versions", s.handleSnapshot)
		r.Get("/posts/{id}/publish", s.handlePublishInfo)
		r.Get("/posts/{id}/publishes", s.handleListPublishRecords)
		r.Post("/posts/{id}/publishes/{record}/confirm", s.handleConfirmPublish)
		r.Post("/posts/{id}/publish/wechat", s.handlePublishWeChat)
		r.Post("/posts/{id}/publish/extension", s.handlePublishExtension)
		r.Post("/posts/{id}/publish/browser", s.handlePublishBrowser)
		r.Get("/posts/{id}/versions/{versionId}", s.handleGetVersion)
		r.Post("/posts/{id}/versions/{versionId}/restore", s.handleRestoreVersion)
		r.Put("/posts/{id}", s.handleUpdatePost)
		r.Delete("/posts/{id}", s.handleDeletePost)
		r.Put("/posts/{id}/mark", s.handleMarkPost)
		r.Get("/posts/{id}/meta", s.handleGetMeta)
		r.Put("/posts/{id}/meta", s.handleSaveMeta)
		r.Post("/posts/{id}/move", s.handleMovePost)
		r.Put("/posts/{id}/title", s.handleRenamePost)
		r.Get("/folders", s.handleListFolders)
		r.Post("/folders", s.handleMakeFolder)
		r.Delete("/folders", s.handleRemoveFolder)
		r.Post("/folders/move", s.handleMoveFolder)
		r.Get("/sections", s.handleListSections)
		r.Put("/sections", s.handleSetSections)
		r.Get("/order", s.handleGetOrder)
		r.Put("/order", s.handleSetOrder)
		r.Get("/trash", s.handleListTrash)
		r.Get("/trash/{id}", s.handleReadTrashed)
		r.Post("/trash/{id}/restore", s.handleRestoreTrashed)
		r.Delete("/trash/{id}", s.handlePurgeTrashed)
		r.Get("/templates", s.handleListTemplates)
		r.Get("/templates/preview", s.handlePreviewTemplate)
		r.Post("/templates", s.handleSaveTemplate)
		r.Delete("/templates", s.handleDeleteTemplate)
		r.Post("/import", s.handleImport)
		r.Get("/opened", s.handleListOpened)
		r.Post("/opened", s.handleOpen)
		r.Delete("/opened", s.handleCloseOpened)
		r.Get("/events", s.handleEvents)
		r.Post("/render", s.handleRender)
		r.Post("/to-markdown", s.handleToMarkdown)
		r.Post("/stats", s.handleStats)
		r.Route("/ai", func(r chi.Router) {
			r.Get("/config", s.handleGetAIConfig)
			r.Put("/config", s.handleSaveAIConfig)
			r.Get("/detect", s.handleDetectAI)
			r.Get("/saved", s.handleSavedAI)
			r.Post("/models", s.handleListModels)
			r.Post("/test", s.handleTestAI)
			r.Post("/run", s.handleAIRun)
			r.Get("/stream/{id}", s.handleAIStream)
			r.Delete("/stream/{id}", s.handleAICancel)
			r.Post("/approve/{id}", s.handleApproveTool)
		})
		r.Get("/mcp", s.handleGetTools)
		r.Put("/mcp", s.handleSaveTools)
		r.Post("/mcp/check", s.handleCheckTools)
		r.Get("/skills", s.handleListSkills)
		r.Put("/skills", s.handleSaveSkill)
		r.Delete("/skills", s.handleDeleteSkill)
		r.Put("/skills/enabled", s.handleEnableSkill)
		r.Get("/skills/hub", s.handleSkillHub)
		r.Post("/skills/find", s.handleFindSkill)
		r.Get("/skills/search", s.handleSearchSkills)
		r.Route("/publish", func(r chi.Router) {
			r.Get("/config", s.handleGetPublishConfig)
			r.Put("/config", s.handleSavePublishConfig)
			r.Post("/wechat/validate", s.handleValidateWeChat)
			r.Get("/bridge", s.handleBridgeStatus)
		})
		r.Route("/voice", func(r chi.Router) {
			r.Get("/config", s.handleGetVoiceConfig)
			r.Put("/config", s.handleSaveVoiceConfig)
			r.Post("/transcribe", s.handleTranscribe)
			r.Post("/partial", s.handlePartial)
		})
		r.Get("/themes", s.handleListThemes)
		r.Get("/sounds", s.handleListSounds)
		r.Post("/sounds", s.handleUploadSound)
		r.Get("/sounds/{name}", s.handleGetSound)
		r.Delete("/sounds/{name}", s.handleDeleteSound)
		r.Get("/materials", s.handleListMaterials)
		r.Post("/materials", s.handleUploadMaterial)
		r.Get("/materials/{id}", s.handleGetMaterial)
		r.Delete("/materials/{id}", s.handleDeleteMaterial)
		r.Get("/version", s.handleVersion)
		r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		})
	})

	// The extension connects here; the handler checks its origin and a
	// pairing token before accepting anything.
	r.Get("/api/bridge", s.bridge.Handler())

	r.Handle("/*", s.staticHandler())
	return r
}

// devAssetsDir is where the UI lives in the source tree, relative to the
// repository root that `cowrite --dev` is run from.
const devAssetsDir = "internal/server/assets"

// staticHandler serves the UI from disk in dev mode so edits to the
// frontend show up on reload without rebuilding, and from the embedded
// copy otherwise.
func (s *Server) staticHandler() http.Handler {
	if s.cfg.Dev {
		s.log.Info("serving web UI from disk", "dir", devAssetsDir)
		return http.FileServer(http.Dir(devAssetsDir))
	}
	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		s.log.Error("embedded assets unavailable", "err", err)
		return http.NotFoundHandler()
	}
	return http.FileServer(http.FS(sub))
}

// ListenAndServe serves until ctx is cancelled, then shuts down gracefully:
// in-flight requests (a save, a publish) get a few seconds to finish.
func (s *Server) ListenAndServe(ctx context.Context) error {
	if s.cfg.IsExposed() {
		s.log.Warn("cowrite is bound beyond loopback and has NO authentication; "+
			"anyone who can reach this address can read and publish your posts",
			"addr", s.cfg.Addr())
	}
	srv := &http.Server{
		Addr:              s.cfg.Addr(),
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv.RegisterOnShutdown(s.events.close)
	s.log.Info("cowrite listening", "url", "http://"+s.cfg.Addr(),
		"workspace", s.cfg.Workspace)

	stopSweep := s.jobs.startSweeper(time.Minute)
	defer stopSweep()
	defer s.tools.Close()

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()

	select {
	case err := <-errc:
		if err != http.ErrServerClosed {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	s.log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Anything still running after the grace period, such as a long AI
	// stream, is cut off rather than waited for.
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	s.updateLinkTitles("")
	return nil
}
