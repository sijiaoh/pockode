package shell

import (
	"os"
	"os/exec"
	"path/filepath"
)

// findShell picks the shell a process runs (docs/shell.md, "Which shell"):
// $SHELL when it is bash or zsh and executable, else zsh, else bash, from
// PATH. Only those two are supported because each needs its own integration.
func findShell() (Kind, string, error) {
	if sh := os.Getenv("SHELL"); sh != "" {
		if kind := Kind(filepath.Base(sh)); kind == Bash || kind == Zsh {
			if path, err := exec.LookPath(sh); err == nil {
				return kind, path, nil
			}
		}
	}
	for _, kind := range []Kind{Zsh, Bash} {
		if path, err := exec.LookPath(string(kind)); err == nil {
			return kind, path, nil
		}
	}
	return "", "", ErrNoSupportedShell
}
