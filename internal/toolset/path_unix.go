//go:build !windows

package toolset

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// useShellPath adds the PATH of the user's login shell to this process's.
var useShellPath = sync.OnceFunc(addShellPath)

func addShellPath() {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Marked, because a shell's startup files may print things of their own.
	const mark = "__cowrite_path__"
	cmd := exec.CommandContext(ctx, shell, "-ilc", `printf '%s' "`+mark+`${PATH}`+mark+`"`)
	// Its own session: an interactive shell would otherwise fight over the
	// terminal cowrite was started from.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	parts := strings.Split(string(out), mark)
	if len(parts) < 3 || parts[1] == "" {
		return
	}
	os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+parts[1])
}

func hideWindow(*exec.Cmd) {}
