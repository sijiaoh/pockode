package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pockode/server/filetransfer"
	"github.com/pockode/server/htmlpage"
)

// fixedPageDirs answers every session with one data directory.
type fixedPageDirs string

func (d fixedPageDirs) PageDataDir(string, string) (string, error) { return string(d), nil }

// oneWorkDir is a project with only its main worktree.
type oneWorkDir string

func (d oneWorkDir) Resolve(name string) (string, error) {
	if name != "" {
		return "", errors.New("worktree not found")
	}
	return string(d), nil
}

func (d oneWorkDir) WorkDirs() []string { return []string{string(d)} }

func pageExecutor(t *testing.T) (*Executor, string) {
	t.Helper()
	e, dataDir, _ := pathPageExecutor(t)
	return e, dataDir
}

// pathPageExecutor is pageExecutor with the project html_render's path reads
// from, which keeps Pockode's data directory where it is by default: inside.
func pathPageExecutor(t *testing.T) (e *Executor, dataDir, workDir string) {
	t.Helper()
	workDir = t.TempDir()
	dataDir = filepath.Join(workDir, ".pockode")
	if err := os.MkdirAll(filepath.Join(dataDir, "sessions", "s1"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := filetransfer.NewHandler(oneWorkDir(workDir), dataDir, slog.New(slog.DiscardHandler))
	e = &Executor{}
	e.SetPages(htmlpage.NewStore(), fixedPageDirs(dataDir), filetransfer.NewRawHandler(nil, files, nil))
	return e, dataDir, workDir
}

func writeProjectFile(t *testing.T, workDir, rel, content string) {
	t.Helper()
	full := filepath.Join(workDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

var pageCaller = Caller{SessionID: "s1"}

// The result is where the agent learns the page's id, and where the server
// reads it back to stamp the record (process.pageCalls), so both the wording and
// the stored page are the contract.
func TestHTMLRenderStoresThePageAndNamesIt(t *testing.T) {
	e, dataDir := pageExecutor(t)

	for i, title := range []string{"Plans", "Chart"} {
		reply, err := e.Execute(context.Background(), pageCaller, "html_render", json.RawMessage(renderArgs(title, "<p>"+title+"</p>")))
		if err != nil {
			t.Fatalf("html_render: %v", err)
		}
		want := htmlpage.FormatID(i + 1)
		if id, ok := htmlpage.IDFromResult(reply); !ok || id != want {
			t.Errorf("reply %q names page %q, want %s", reply, id, want)
		}
		if !strings.Contains(reply, `"`+title+`"`) {
			t.Errorf("reply %q does not name the title", reply)
		}
		page, err := htmlpage.Get(dataDir, "s1", want)
		if err != nil {
			t.Fatalf("Get(%s): %v", want, err)
		}
		if page.Title != title || page.HTML != "<p>"+title+"</p>" {
			t.Errorf("stored %+v", page)
		}
	}
}

func TestHTMLRenderRefuses(t *testing.T) {
	tests := []struct {
		name      string
		noSession bool
		args      string
		wantErr   string
	}{
		{name: "over the limit", args: renderArgs("Big", strings.Repeat("a", htmlpage.MaxHTMLBytes+1)), wantErr: "256KB"},
		{name: "empty html", args: `{"title":"T","html":""}`, wantErr: "html or path is required"},
		{name: "whitespace-only html", args: `{"title":"T","html":" \n\t"}`, wantErr: "html or path is required"},
		{name: "missing html", args: `{"title":"T"}`, wantErr: "html or path is required"},
		{name: "missing title", args: `{"html":"<p>x</p>"}`, wantErr: "title is required"},
		{name: "html not a string", args: `{"title":"T","html":42}`, wantErr: "invalid arguments"},
		{name: "no session", noSession: true, args: renderArgs("T", "<p>x</p>"), wantErr: "Pockode session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, dataDir := pageExecutor(t)
			caller := pageCaller
			if tt.noSession {
				caller = Caller{}
			}
			_, err := e.Execute(context.Background(), caller, "html_render", json.RawMessage(tt.args))
			if err == nil || !isUserError(err) {
				t.Fatalf("err = %v, want a user error", err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %q, want it to mention %q", err, tt.wantErr)
			}
			if list, _ := htmlpage.List(dataDir, "s1"); len(list) != 0 {
				t.Errorf("a refused call stored %+v", list)
			}
		})
	}
}

func renderArgs(title, html string) string {
	b, _ := json.Marshal(map[string]string{"title": title, "html": html})
	return string(b)
}

func pathArgs(title, path string) string {
	b, _ := json.Marshal(map[string]string{"title": title, "path": path})
	return string(b)
}

// A path page is the file as it stood at the call, remembering the directory
// its relative URLs resolve from; html_get and html_edit treat it as any page.
func TestHTMLRenderPathSnapshotsTheFile(t *testing.T) {
	e, dataDir, workDir := pathPageExecutor(t)
	writeProjectFile(t, workDir, "out/run 1/report.html", `<img src="chart.png">`)
	writeProjectFile(t, workDir, "top.html", "\uFEFF<p>top</p>")

	reply, err := e.Execute(context.Background(), pageCaller, "html_render", json.RawMessage(pathArgs("Report", "./out/run 1/report.html")))
	if err != nil {
		t.Fatalf("html_render: %v", err)
	}
	if id, ok := htmlpage.IDFromResult(reply); !ok || id != "p1" {
		t.Errorf("reply %q names page %q, want p1", reply, id)
	}
	// Regenerated after the call: the page stays what was shown.
	writeProjectFile(t, workDir, "out/run 1/report.html", "<p>regenerated</p>")
	page, err := htmlpage.Get(dataDir, "s1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "Report" || page.HTML != `<img src="chart.png">` || page.Dir != "out/run 1" {
		t.Errorf("stored %+v", page)
	}

	got, err := e.Execute(context.Background(), pageCaller, "html_get", json.RawMessage(`{"id":"p1"}`))
	if err != nil {
		t.Fatalf("html_get: %v", err)
	}
	if !strings.Contains(got, "out/run 1/") || !strings.HasSuffix(got, htmlSourceMarker+"\n"+`<img src="chart.png">`) {
		t.Errorf("html_get = %q, want the directory and the snapshot", got)
	}

	// Derived from it, the page still names the same files.
	if _, err := e.Execute(context.Background(), pageCaller, "html_edit", editArgs(t, "p1", "", htmlpage.Edit{Old: "chart", New: "chart2"})); err != nil {
		t.Fatalf("html_edit: %v", err)
	}
	if derived, err := htmlpage.Get(dataDir, "s1", "p2"); err != nil || derived.Dir != "out/run 1" {
		t.Errorf("derived page = %+v, %v; want dir out/run 1", derived, err)
	}

	// A file at the worktree root resolves from the root, as an inline page does.
	if _, err := e.Execute(context.Background(), pageCaller, "html_render", json.RawMessage(pathArgs("Top", "top.html"))); err != nil {
		t.Fatalf("html_render: %v", err)
	}
	if top, err := htmlpage.Get(dataDir, "s1", "p3"); err != nil || top.Dir != "" || top.HTML != "<p>top</p>" {
		t.Errorf("root page = %+v, %v", top, err)
	}
}

func TestHTMLRenderPathRefuses(t *testing.T) {
	tests := []struct {
		name    string
		args    string
		wantErr string
	}{
		{name: "both html and path", args: `{"title":"T","html":"<p>x</p>","path":"ok.html"}`, wantErr: "either html or path"},
		{name: "neither", args: `{"title":"T"}`, wantErr: "html or path is required"},
		{name: "missing file", args: pathArgs("T", "nope.html"), wantErr: "no such file"},
		{name: "directory", args: pathArgs("T", "out"), wantErr: "not a regular file"},
		{name: "escapes the worktree", args: pathArgs("T", "../x.html"), wantErr: "not a path inside the worktree"},
		{name: "absolute", args: pathArgs("T", "/etc/hosts"), wantErr: "relative to the worktree root"},
		{name: "env file", args: pathArgs("T", ".env.html"), wantErr: "not served"},
		{name: "inside .git", args: pathArgs("T", "sub/.git/page.html"), wantErr: "not served"},
		{name: "data directory", args: pathArgs("T", ".pockode/page.html"), wantErr: "not served"},
		{name: "empty file", args: pathArgs("T", "empty.html"), wantErr: "empty file"},
		{name: "byte order mark alone", args: pathArgs("T", "bom.html"), wantErr: "empty file"},
		{name: "not UTF-8", args: pathArgs("T", "latin1.html"), wantErr: "not UTF-8"},
		{name: "over the limit", args: pathArgs("T", "big.html"), wantErr: "256KB"},
		{name: "missing title", args: `{"path":"ok.html"}`, wantErr: "title is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, dataDir, workDir := pathPageExecutor(t)
			writeProjectFile(t, workDir, "ok.html", "<p>ok</p>")
			writeProjectFile(t, workDir, "out/x.html", "<p>x</p>")
			writeProjectFile(t, workDir, ".env.html", "<p>secret</p>")
			writeProjectFile(t, workDir, "sub/.git/page.html", "<p>git</p>")
			writeProjectFile(t, workDir, ".pockode/page.html", "<p>data</p>")
			writeProjectFile(t, workDir, "empty.html", " \n")
			writeProjectFile(t, workDir, "bom.html", "\uFEFF\n")
			writeProjectFile(t, workDir, "latin1.html", "<p>caf\xe9</p>")
			writeProjectFile(t, workDir, "big.html", strings.Repeat("a", htmlpage.MaxHTMLBytes+1))

			_, err := e.Execute(context.Background(), pageCaller, "html_render", json.RawMessage(tt.args))
			if err == nil || !isUserError(err) {
				t.Fatalf("err = %v, want a user error", err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %q, want it to mention %q", err, tt.wantErr)
			}
			if list, _ := htmlpage.List(dataDir, "s1"); len(list) != 0 {
				t.Errorf("a refused call stored %+v", list)
			}
		})
	}
}
