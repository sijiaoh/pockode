package ws

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/pockode/server/contents"
	"github.com/pockode/server/rpc"
)

func TestHandler_FileGet_ImagePath(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	workDir := env.getMainWorktree().WorkDir
	if err := os.MkdirAll(filepath.Join(workDir, "img"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "img", "shot.png"), pngPixel, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("text"), 0644); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *contents.FileContent {
		t.Helper()
		resp := env.call("file.get", rpc.FileGetParams{Path: path})
		if resp.Error != nil {
			t.Fatalf("file.get %s: %s", path, resp.Error.Message)
		}
		var result rpc.FileGetResult
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			t.Fatal(err)
		}
		return result.File
	}

	image := get("img/shot.png")
	if image.Version == "" {
		t.Fatal("an image described without a version")
	}
	want := rawImageIssue{"workdir", env.authResult.SessionToken, []string{"", "img/shot.png", image.Version}}
	issues := env.raw.imageIssues()
	if len(issues) != 1 || !reflect.DeepEqual(issues[0], want) {
		t.Fatalf("issued %+v, want %+v: the file at its version, for this connection's session", issues, want)
	}
	if image.RawPath != "/api/raw/workdir/|img/shot.png|"+image.Version {
		t.Errorf("raw_path = %q, want what was issued", image.RawPath)
	}

	text := get("notes.txt")
	if text.RawPath != "" {
		t.Errorf("text file raw_path = %q, want none", text.RawPath)
	}
	if text.Version == "" {
		t.Error("a work-directory file described without a version")
	}
	if n := len(env.raw.imageIssues()); n != 1 {
		t.Errorf("%d image capabilities issued, want only the image's", n)
	}
}

func TestHandler_GitShowFile_ImagePath(t *testing.T) {
	dir := setupGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), pngPixel, 0644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, dir, "add", ".")
	runGitIn(t, dir, "commit", "-m", "add shot")
	full := gitOutputIn(t, dir, "rev-parse", "HEAD")
	env := newWorkDirTestEnv(t, dir)

	resp := env.call("git.show.file", rpc.GitShowFileParams{Hash: full[:7], Path: "shot.png"})
	if resp.Error != nil {
		t.Fatalf("git.show.file: %s", resp.Error.Message)
	}
	var file contents.FileContent
	if err := json.Unmarshal(resp.Result, &file); err != nil {
		t.Fatal(err)
	}

	// The capability outlives the request, so the commit is the full hash.
	want := rawImageIssue{"commit", env.authResult.SessionToken, []string{"", full, "shot.png"}}
	if issues := env.raw.imageIssues(); len(issues) != 1 || !reflect.DeepEqual(issues[0], want) {
		t.Fatalf("issued %+v, want %+v", issues, want)
	}
	if file.RawPath == "" || file.Version != "" {
		t.Errorf("raw_path = %q, version = %q; want a path and no version", file.RawPath, file.Version)
	}
}

func TestHandler_AttachmentGet_ImagePath(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	_, created := env.createSession()
	id := storeAttachment(t, env, created.ID, pngPixel)

	resp := env.call("attachment.get", rpc.AttachmentGetParams{SessionID: created.ID, ID: id})
	if resp.Error != nil {
		t.Fatalf("attachment.get: %s", resp.Error.Message)
	}
	var result rpc.AttachmentGetResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}

	want := rawImageIssue{"attachment", env.authResult.SessionToken, []string{"", created.ID, id}}
	if issues := env.raw.imageIssues(); len(issues) != 1 || !reflect.DeepEqual(issues[0], want) {
		t.Fatalf("issued %+v, want %+v", issues, want)
	}
	if result.File.RawPath == "" || result.File.Version != "" {
		t.Errorf("raw_path = %q, version = %q; want a path and no version: an attachment never changes", result.File.RawPath, result.File.Version)
	}
}
