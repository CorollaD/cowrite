//go:build !windows

package toolset

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFindsCommandsOnTheShellPath(t *testing.T) {
	dir := t.TempDir()
	// Stands in for a login shell whose startup files print and set PATH.
	shell := filepath.Join(dir, "shell")
	script := "#!/bin/sh\necho welcome\nPATH=\"" + dir + ":$PATH\"\nexec /bin/sh -c \"$2\"\n"
	tool := filepath.Join(dir, "cowrite-test-tool")
	for _, f := range []string{shell, tool} {
		if err := os.WriteFile(f, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", os.Getenv("PATH")) // restored afterwards
	t.Setenv("SHELL", shell)
	addShellPath()
	if got, err := exec.LookPath("cowrite-test-tool"); err != nil || got != tool {
		t.Errorf("LookPath = %q, %v", got, err)
	}
}
