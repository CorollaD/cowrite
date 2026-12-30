//go:build !windows

package browser

import (
	"os/exec"
	"syscall"
)

// detach keeps the browser running when cowrite is stopped with Ctrl-C.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
