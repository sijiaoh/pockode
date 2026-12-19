package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/pockode/server/filetransfer"
	"github.com/pockode/server/htmlpage"
	"github.com/pockode/server/internal/pathutil"
)

// PageDirs resolves where a session's pages are written: the data directory
// of the worktree the session lives in, once both are known to exist.
// Satisfied by *worktree.Manager.
type PageDirs interface {
	PageDataDir(worktree, sessionID string) (string, error)
}

// PageFiles reads the project file html_render's path names, held to the
// rules a page's own project files are served by (a *filetransfer.RawHandler),
// returning a *filetransfer.Refusal when the reason lies with the path.
type PageFiles interface {
	ReadRootScoped(worktree, rel string, limit int64) ([]byte, error)
}

// SetPages installs where the page tools store their pages, and what
// html_render reads a path from. The server always sets it; left unset, a page
// tool called from a session fails as a server fault rather than drawing a
// page nothing could read back.
func (e *Executor) SetPages(store *htmlpage.Store, dirs PageDirs, files PageFiles) {
	e.pages = store
	e.pageDirs = dirs
	e.pageFiles = files
}

// pageDataDir is the data directory the calling session's pages are under.
// The caller's session is checked by the tool first, since each tool says in
// its own words what a call without one cannot do.
func (e *Executor) pageDataDir(caller Caller) (string, error) {
	if e.pages == nil || e.pageDirs == nil {
		return "", errors.New("page store not configured")
	}
	dataDir, err := e.pageDirs.PageDataDir(caller.Worktree, caller.SessionID)
	if err != nil {
		return "", fmt.Errorf("resolve the session's data directory: %w", err)
	}
	return dataDir, nil
}

// appendPage stores a page for the calling session and returns it with its id.
// A draft the store refuses is the agent's to fix, so it comes back as a user
// error.
func (e *Executor) appendPage(tool string, caller Caller, draft htmlpage.Draft) (htmlpage.Page, error) {
	if caller.SessionID == "" {
		return htmlpage.Page{}, errNoCallerSession(tool, "there is no chat to show the page in")
	}
	if err := draft.Validate(); err != nil {
		return htmlpage.Page{}, &userError{err: err}
	}
	dataDir, err := e.pageDataDir(caller)
	if err != nil {
		return htmlpage.Page{}, err
	}
	page, err := e.pages.Append(dataDir, caller.SessionID, draft)
	if err != nil {
		return htmlpage.Page{}, fmt.Errorf("store page: %w", err)
	}
	return page, nil
}

func (e *Executor) htmlRender(caller Caller, args json.RawMessage) (string, error) {
	var params struct {
		Title string `json:"title"`
		HTML  string `json:"html"`
		Path  string `json:"path"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return "", userErrorf("invalid arguments: %w", err)
	}
	draft := htmlpage.Draft{Title: params.Title, HTML: params.HTML}
	if strings.TrimSpace(params.HTML) == "" && params.Path == "" {
		return "", userErrorf("html or path is required: pass the page to render as html, or an existing project HTML file as path")
	}
	if params.Path != "" {
		if params.HTML != "" {
			return "", userErrorf("pass either html or path, not both: html is a page to render, path an existing project HTML file to render as it is")
		}
		if caller.SessionID == "" {
			return "", errNoCallerSession("html_render", "there is no chat to show the page in")
		}
		html, dir, err := e.readPageFile(caller, params.Path)
		if err != nil {
			return "", err
		}
		draft.HTML, draft.Dir = html, dir
	}
	page, err := e.appendPage("html_render", caller, draft)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %q is shown to the user; do not repeat its content in your reply.", htmlpage.ResultLead(page.ID), page.Title), nil
}

// readPageFile reads the project file p names for html_render, returning its
// HTML and the directory its relative URLs resolve from. Read once, now: the
// page is a snapshot, and the file regenerated later leaves it as it was.
func (e *Executor) readPageFile(caller Caller, p string) (html, dir string, err error) {
	if e.pageFiles == nil {
		return "", "", errors.New("page files not configured")
	}
	native := filepath.FromSlash(p)
	if pathutil.IsAnchored(native) {
		return "", "", userErrorf("path %q is absolute: pass it relative to the worktree root, such as out/report.html", p)
	}
	rel := filepath.ToSlash(filepath.Clean(native))
	data, err := e.pageFiles.ReadRootScoped(caller.Worktree, rel, htmlpage.MaxHTMLBytes)
	var refusal *filetransfer.Refusal
	if errors.As(err, &refusal) {
		return "", "", userErrorf("path %q: %s", p, pageFileRefusal(refusal))
	}
	if err != nil {
		return "", "", fmt.Errorf("read %s: %w", rel, err)
	}
	// Stored as a JSON string, where bytes that are not UTF-8 would silently
	// turn into U+FFFD: a page in another encoding is refused rather than
	// garbled.
	if !utf8.Valid(data) {
		return "", "", userErrorf("path %q is not UTF-8 text: save the file as UTF-8 to render it", p)
	}
	// A byte order mark is the encoding's, not the page's: left in, it is text
	// before the doctype, which puts the frame into quirks mode.
	html = strings.TrimPrefix(string(data), "\uFEFF")
	if strings.TrimSpace(html) == "" {
		return "", "", userErrorf("path %q is an empty file: there is nothing to render", p)
	}
	dir = path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	return html, dir, nil
}

// pageFileRefusal is why html_render will not draw a file, and what to do
// instead, in the agent's terms.
func pageFileRefusal(r *filetransfer.Refusal) string {
	switch r.Code {
	case filetransfer.CodeInvalidPath:
		return "not a path inside the worktree: pass a file's path relative to the worktree root, such as out/report.html"
	case filetransfer.CodeOutsideScope:
		return "not served to pages: .git, .env, .env.*, .envrc, .envrc.*, Pockode's data directory and other worktrees are withheld, as is anything a symlink leads to outside the worktree or into them; render a file elsewhere in the worktree (" + r.Message + ")"
	case filetransfer.CodeNotFound:
		return "no such file in the worktree: the path is relative to the worktree root"
	case filetransfer.CodeNotAFile:
		return "not a regular file: pass the HTML file itself"
	case filetransfer.CodeTooLarge:
		return fmt.Sprintf("the file is over the %d-byte (256KB) limit: move large data or libraries out of it into project files it references by relative path", htmlpage.MaxHTMLBytes)
	default:
		return r.Message
	}
}
