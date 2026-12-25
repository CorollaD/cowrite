package toolset

import (
	"os/exec"
	"syscall"
)

// Windows apps already get the user's PATH.
func useShellPath() {}

// hideWindow keeps a console window from popping up for each server.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
