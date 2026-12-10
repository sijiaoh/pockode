package shell

import (
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/pockode/server/filestore"
	"github.com/pockode/server/internal/fsperm"
)

// The scripts a shell loads to report its markers (docs/shell.md, "Shell
// integration"). "all:" because the zsh shim's files are dotfiles.
//
//go:embed all:integration
var integrationFS embed.FS

const (
	bashIntegrationFile = "bash-integration.bash"
	zshShimDir          = "zsh"
)

// WriteIntegration writes the integration scripts to
// <dataDir>/shell-integration/, replacing what an earlier binary wrote, and
// returns that directory for Options.Integration. It is called when the first
// Shell of this process starts, and again after a failure
// (worktree.Manager.shellIntegration), so the scripts a shell loads always
// match the running binary.
func WriteIntegration(dataDir string) (string, error) {
	dir := filepath.Join(dataDir, "shell-integration")
	if err := fsperm.RestrictDir(dir); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	err := fs.WalkDir(integrationFS, "integration", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := integrationFS.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("integration", filepath.FromSlash(path))
		if err != nil {
			return err
		}
		return filestore.WriteFileAtomic(filepath.Join(dir, rel), data, 0600)
	})
	if err != nil {
		return "", fmt.Errorf("write shell integration: %w", err)
	}
	return dir, nil
}
