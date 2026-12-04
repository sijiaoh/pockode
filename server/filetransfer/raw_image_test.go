package filetransfer

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/attachments"
	"github.com/pockode/server/contents"
)

// imageCapability is the capability segment of an image path.
func imageCapability(t *testing.T, imagePath string) string {
	t.Helper()
	capability, _, ok := strings.Cut(strings.TrimPrefix(imagePath, RawPathPrefix), "/")
	if !ok || !strings.HasPrefix(imagePath, RawPathPrefix) {
		t.Fatalf("image path %q is not under %s", imagePath, RawPathPrefix)
	}
	return capability
}

func TestRawWorkDirImagePath(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nrest")

	t.Run("names the file at its version and stays the same while it does", func(t *testing.T) {
		f := newRawFixture(t)
		writeFile(t, f.workDir, "img/shot.png", png)
		info, err := os.Stat(filepath.Join(f.workDir, "img", "shot.png"))
		if err != nil {
			t.Fatal(err)
		}
		version := contents.Version(info)

		first, err := f.h.WorkDirImagePath(f.session, "", "img/shot.png", version)
		if err != nil {
			t.Fatalf("WorkDirImagePath: %v", err)
		}
		again, err := f.h.WorkDirImagePath(f.session, "", "img/shot.png", version)
		if err != nil {
			t.Fatalf("WorkDirImagePath again: %v", err)
		}
		if again != first {
			t.Errorf("asked again = %q, want the same %q: a new URL is the same picture downloaded again", again, first)
		}
		u, err := url.Parse(first)
		if err != nil {
			t.Fatal(err)
		}
		if got := u.Query().Get(RawVersionParam); got != version {
			t.Errorf("version in %q = %q, want %q", first, got, version)
		}

		rec := f.get(t, first, nil)
		assertBody(t, rec, http.StatusOK, string(png))
		if got, want := rec.Header().Get("ETag"), `"`+version+`"`; got != want {
			t.Errorf("ETag = %q, want the description's version %q", got, want)
		}
		if got := rec.Header().Get("Content-Type"); got != "image/png" {
			t.Errorf("Content-Type = %q, want image/png", got)
		}
	})

	t.Run("answers a revalidation of an unchanged file with 304, and a changed one with the file", func(t *testing.T) {
		f := newRawFixture(t)
		writeFile(t, f.workDir, "shot.png", png)
		imagePath, err := f.h.WorkDirImagePath(f.session, "", "shot.png", "v")
		if err != nil {
			t.Fatal(err)
		}
		etag := f.get(t, imagePath, nil).Header().Get("ETag")

		if rec := f.get(t, imagePath, http.Header{"If-None-Match": {etag}}); rec.Code != http.StatusNotModified {
			t.Errorf("unchanged: status %d, want 304", rec.Code)
		}

		// Same size, a later mtime: Last-Modified's whole seconds could miss
		// this, the version does not.
		edited := append([]byte(nil), png...)
		edited[len(edited)-1] = 'X'
		writeFile(t, f.workDir, "shot.png", edited)
		later := time.Now().Add(time.Second)
		if err := os.Chtimes(filepath.Join(f.workDir, "shot.png"), later, later); err != nil {
			t.Fatal(err)
		}
		rec := f.get(t, imagePath, http.Header{"If-None-Match": {etag}})
		assertBody(t, rec, http.StatusOK, string(edited))
		if got := rec.Header().Get("ETag"); got == etag {
			t.Errorf("ETag after an edit = %q, unchanged", got)
		}
	})

	t.Run("reaches that file alone", func(t *testing.T) {
		f := newRawFixture(t)
		writeFile(t, f.workDir, "img/shot.png", png)
		writeFile(t, f.workDir, "img/other.png", png)
		capability := imageCapability(t, mustImagePath(t)(f.h.WorkDirImagePath(f.session, "", "img/shot.png", "v")))

		assertError(t, f.get(t, RawPath(capability, "other.png"), nil), http.StatusForbidden, CodeOutsideScope)
		assertError(t, f.get(t, RawPath(capability, "img/other.png"), nil), http.StatusForbidden, CodeOutsideScope)
	})

	t.Run("a different file is a different capability", func(t *testing.T) {
		f := newRawFixture(t)
		a := imageCapability(t, mustImagePath(t)(f.h.WorkDirImagePath(f.session, "", "a.png", "v")))
		b := imageCapability(t, mustImagePath(t)(f.h.WorkDirImagePath(f.session, "", "b.png", "v")))
		if a == b {
			t.Error("two files share one capability")
		}
	})

	t.Run("refuses a path out of the work directory", func(t *testing.T) {
		f := newRawFixture(t)
		if _, err := f.h.WorkDirImagePath(f.session, "", "../shot.png", "v"); err == nil {
			t.Error("issued for ../shot.png")
		}
	})
}

func mustImagePath(t *testing.T) func(string, error) string {
	return func(p string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("image path: %v", err)
		}
		return p
	}
}

func TestRawCommitImagePath(t *testing.T) {
	f := newRawFixture(t)
	png := "\x89PNG\r\n\x1a\ncommitted"
	commitFile(t, f.workDir, "img/other.png", []byte(png))
	hash := commitFile(t, f.workDir, "img/shot.png", []byte(png))
	writeFile(t, f.workDir, "img/shot.png", []byte("edited"))

	imagePath := mustImagePath(t)(f.h.CommitImagePath(f.session, "", hash, "img/shot.png"))
	if again := mustImagePath(t)(f.h.CommitImagePath(f.session, "", hash, "img/shot.png")); again != imagePath {
		t.Errorf("asked again = %q, want the same %q", again, imagePath)
	}
	if strings.Contains(imagePath, "?") {
		t.Errorf("image path %q has a query: a commit's file never changes", imagePath)
	}

	assertBody(t, f.get(t, imagePath, nil), http.StatusOK, png)
	capability := imageCapability(t, imagePath)
	assertError(t, f.get(t, RawPath(capability, "other.png"), nil), http.StatusForbidden, CodeOutsideScope)
	assertError(t, f.get(t, RawPath(capability, "img/other.png"), nil), http.StatusForbidden, CodeOutsideScope)
}

func TestRawAttachmentImagePath(t *testing.T) {
	f := newRawFixture(t)
	store := attachments.NewStore(f.dataDir, "sess")
	first, err := store.Put([]byte("\x89PNG\r\n\x1a\none"), "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Put([]byte("\x89PNG\r\n\x1a\ntwo"), "")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := attachments.NewStore(f.dataDir, "other").Put([]byte("\x89PNG\r\n\x1a\nforeign"), "")
	if err != nil {
		t.Fatal(err)
	}

	firstPath := mustImagePath(t)(f.h.AttachmentImagePath(f.session, "", "sess", first))
	secondPath := mustImagePath(t)(f.h.AttachmentImagePath(f.session, "", "sess", second))

	t.Run("one capability serves the whole store", func(t *testing.T) {
		if a, b := imageCapability(t, firstPath), imageCapability(t, secondPath); a != b {
			t.Errorf("capabilities %q and %q: a transcript would spend one per image", a, b)
		}
		if strings.Contains(firstPath, "?") {
			t.Errorf("image path %q has a query: an attachment never changes", firstPath)
		}
		assertBody(t, f.get(t, firstPath, nil), http.StatusOK, "\x89PNG\r\n\x1a\none")
		assertBody(t, f.get(t, secondPath, nil), http.StatusOK, "\x89PNG\r\n\x1a\ntwo")
	})

	t.Run("and nothing of another session's", func(t *testing.T) {
		capability := imageCapability(t, firstPath)
		assertError(t, f.get(t, RawPath(capability, foreign), nil), http.StatusNotFound, CodeNotFound)
		assertError(t, f.get(t, RawPathPrefix+capability+"/../other/"+foreign, nil), http.StatusBadRequest, CodeInvalidPath)
	})

	// The id is the URL's, so nothing it spells may reach past what the store
	// hands out — not its lock files, not a directory inside it.
	t.Run("and nothing in the store that is not an attachment", func(t *testing.T) {
		writeFile(t, attachments.Dir(f.dataDir, "sess"), "abc.lock", []byte("lock"))
		if err := os.MkdirAll(filepath.Join(attachments.Dir(f.dataDir, "sess"), "sub"), 0755); err != nil {
			t.Fatal(err)
		}
		capability := imageCapability(t, firstPath)
		for _, id := range []string{"abc.lock", "sub", "no-such-id"} {
			assertError(t, f.get(t, RawPath(capability, id), nil), http.StatusNotFound, CodeNotFound)
		}
	})

	t.Run("and the store of a session whose worktree was deleted", func(t *testing.T) {
		imagePath := mustImagePath(t)(f.h.AttachmentImagePath(f.session, "gone", "sess", first))
		assertBody(t, f.get(t, imagePath, nil), http.StatusOK, "\x89PNG\r\n\x1a\none")
	})
}

func TestRawImageCapabilitiesNeverEvictOthers(t *testing.T) {
	f := newRawFixture(t)
	writeFile(t, f.workDir, "clip.mp4", []byte("video"))
	player := f.issue(t, RawGrant{Origin: RawOriginFile, Scope: RawScopeFile, Path: "clip.mp4"})

	for i := range maxImageCapabilities + 1 {
		mustImagePath(t)(f.h.WorkDirImagePath(f.session, "", "img/"+strconv.Itoa(i)+".png", "v"))
	}

	assertBody(t, f.get(t, RawPath(player, "clip.mp4"), nil), http.StatusOK, "video")
}
