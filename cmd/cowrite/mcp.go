package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/corollad/cowrite/internal/config"
	"github.com/corollad/cowrite/internal/index"
	"github.com/corollad/cowrite/internal/server"
	"github.com/corollad/cowrite/internal/store"
	"github.com/corollad/cowrite/internal/workspace"
	"github.com/corollad/cowrite/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runMCP serves the workspace to an MCP client over stdin and stdout. The
// client starts it; the app itself need not be running.
func runMCP(args []string) error {
	cfg, err := config.Default()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("cowrite mcp", flag.ExitOnError)
	fs.StringVar(&cfg.Workspace, "workspace", cfg.Workspace, "directory holding your markdown posts")
	_ = fs.Parse(args)

	// stdout belongs to the protocol. The log file belongs to the app,
	// which may be running and rotating it.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	ws, err := workspace.New(cfg.Workspace)
	if err != nil {
		return err
	}
	db, err := store.Open(cfg.IndexPath())
	if err != nil {
		return err
	}
	defer db.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = server.NewForMCP(cfg, ws, db, index.New(ws, db, log), log).
		ServeMCP(ctx, version, &mcp.StdioTransport{})
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// installSkill copies the bundled skill to where Claude Code looks for it.
func installSkill(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("cowrite install-skill", flag.ExitOnError)
	dir := fs.String("dir", filepath.Join(home, ".claude", "skills"), "skills directory to install into")
	force := fs.Bool("force", false, "overwrite a skill that differs")
	_ = fs.Parse(args)

	path := filepath.Join(*dir, "cowrite", "SKILL.md")
	old, err := os.ReadFile(path)
	if err == nil && string(old) != skills.Cowrite && !*force {
		return fmt.Errorf("%s already exists and differs; pass --force to overwrite it", path)
	}
	if err := workspace.WriteAtomic(path, []byte(skills.Cowrite), 0o644); err != nil {
		return err
	}
	fmt.Println("installed", path)
	return nil
}
