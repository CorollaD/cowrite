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
// Once is enough, but a shell that was too slow is asked again next time.
func useShellPath() {
	shellPath.Lock()
	defer shellPath.Unlock()
	shellPath.added = shellPath.added || addShellPath()
}

var shellPath struct {
	sync.Mutex
	added bool
}

func addShellPath() bool {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
		return false
	}
	return os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+parts[1]) == nil
}

func hideWindow(*exec.Cmd) {}
