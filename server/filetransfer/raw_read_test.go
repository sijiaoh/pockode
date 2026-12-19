package filetransfer

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pockode/server/internal/symlinktest"
)

// ReadRootScoped is a page drawn from a project file (html_render's path), so
// it refuses exactly what a root capability refuses to serve, and says the
// refusal is the caller's.
func TestReadRootScoped(t *testing.T) {
	f := newRawFixture(t)
	mainDir := f.workDir
	nested := filepath.Join(mainDir, "worktrees", "other")
	f.h.files.resolver = resolver{dirs: map[string]string{"": mainDir, "other": nested}}
	f.h.files.dataDir = filepath.Join(mainDir, ".pockode")
	writeFile(t, mainDir, "out/report.html", []byte("<p>report</p>"))
	writeFile(t, mainDir, "big.html", []byte(strings.Repeat("a", 11)))
	writeFile(t, mainDir, ".env", []byte("SECRET=1"))
	writeFile(t, mainDir, "site/.git/config", []byte("config"))
	writeFile(t, mainDir, ".pockode/sessions.json", []byte("{}"))
	writeFile(t, nested, "index.html", []byte("other"))

	read := func(worktree, rel string) ([]byte, error) {
		return f.h.ReadRootScoped(worktree, rel, 10)
	}
	refused := func(t *testing.T, worktree, rel, code string) {
		t.Helper()
		data, err := read(worktree, rel)
		var refusal *Refusal
		if !errors.As(err, &refusal) || refusal.Code != code {
			t.Errorf("ReadRootScoped(%q, %q) = %q, %v; want a %s refusal", worktree, rel, data, err, code)
		}
	}

	t.Run("reads a file in the worktree", func(t *testing.T) {
		if data, err := f.h.ReadRootScoped("", "out/report.html", 100); err != nil || string(data) != "<p>report</p>" {
			t.Errorf("got %q, %v", data, err)
		}
		if data, err := f.h.ReadRootScoped("other", "index.html", 100); err != nil || string(data) != "other" {
			t.Errorf("nested worktree: got %q, %v", data, err)
		}
	})

	t.Run("refuses what a page could not load", func(t *testing.T) {
		refused(t, "", "../outside.html", CodeInvalidPath)
		refused(t, "", "", CodeInvalidPath)
		refused(t, "", ".env", CodeOutsideScope)
		refused(t, "", "site/.git/config", CodeOutsideScope)
		refused(t, "", ".pockode/sessions.json", CodeOutsideScope)
		refused(t, "", "worktrees/other/index.html", CodeOutsideScope)
	})

	t.Run("refuses what is no file to read", func(t *testing.T) {
		refused(t, "", "missing.html", CodeNotFound)
		refused(t, "", "out", CodeNotAFile)
		refused(t, "", "big.html", CodeTooLarge)
	})

	t.Run("refuses a symlink to what it withholds", func(t *testing.T) {
		symlinktest.Make(t, filepath.Join("..", ".env"), filepath.Join(mainDir, "out", "env.html"))
		refused(t, "", "out/env.html", CodeOutsideScope)
	})

	t.Run("an unknown worktree is no refusal", func(t *testing.T) {
		_, err := read("gone", "index.html")
		var refusal *Refusal
		if err == nil || errors.As(err, &refusal) {
			t.Errorf("got %v, want a fault that is not a refusal", err)
		}
	})
}
