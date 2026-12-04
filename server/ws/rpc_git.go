package ws

import (
	"context"
	"errors"
	"strings"

	"github.com/pockode/server/contents"
	"github.com/pockode/server/git"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

// replyGitError answers a git operation that did not run, as distinct from one
// that ran and failed: a worktree already running an operation this one would
// collide with, an abort of an operation that is no longer in progress, a
// write paused by an operation in progress, a stage, unstage or discard of
// conflicted paths, a hunk no longer in the file's diff, a branch delete whose
// branch moved, went or is checked out, or an argument refused before git was
// run. Nothing was attempted, so none is an internal error, and the client is
// told what is going on rather than being left to read it out of a sentence.
func (h *rpcMethodHandler) replyGitError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, err error) {
	var busy *git.BusyError
	if errors.As(err, &busy) {
		h.replyErrorData(ctx, conn, id, rpc.CodeGitBusy, err.Error(), rpc.GitBusyData{Operation: busy.Running})
		return
	}
	var changed *git.OperationChangedError
	if errors.As(err, &changed) {
		h.replyErrorData(ctx, conn, id, rpc.CodeGitOperationChanged, err.Error(), rpc.GitOperationChangedData{Current: changed.Current})
		return
	}
	var inProgress *git.OperationInProgressError
	if errors.As(err, &inProgress) {
		h.replyErrorData(ctx, conn, id, rpc.CodeGitOperationInProgress, err.Error(), rpc.GitOperationInProgressData{Kind: inProgress.Kind})
		return
	}
	var conflicted *git.ConflictedPathsError
	if errors.As(err, &conflicted) {
		h.replyErrorData(ctx, conn, id, rpc.CodeGitConflicted, err.Error(), rpc.GitConflictedData{Action: conflicted.Action, Paths: conflicted.Paths})
		return
	}
	if errors.Is(err, git.ErrHunkStale) {
		h.replyError(ctx, conn, id, rpc.CodeGitHunkStale, err.Error())
		return
	}
	if errors.Is(err, git.ErrBranchChanged) || errors.Is(err, git.ErrBranchNotFound) {
		h.replyErrorData(ctx, conn, id, rpc.CodeGitBranchChanged, err.Error(), rpc.GitBranchChangedData{Gone: errors.Is(err, git.ErrBranchNotFound)})
		return
	}
	var checkedOut *git.BranchCheckedOutError
	if errors.As(err, &checkedOut) {
		h.replyErrorData(ctx, conn, id, rpc.CodeGitBranchCheckedOut, err.Error(), rpc.GitBranchCheckedOutData{Worktree: checkedOut.Worktree})
		return
	}
	if errors.Is(err, git.ErrInvalidArgument) {
		h.replyError(ctx, conn, id, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}
	if errors.Is(err, git.ErrHunkUnsupported) {
		h.replyError(ctx, conn, id, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}
	h.replyError(ctx, conn, id, jsonrpc2.CodeInternalError, err.Error())
}

// requiresGitRepo reports whether method runs git and so cannot answer anything
// but git's own "not a git repository" in a project that is not one.
// Subscribing and unsubscribing are exempt: they run no git themselves, so a
// panel may stay subscribed across `git init`. That the repository appeared is
// announced by worktree.changed, not by git.changed — an empty directory reads
// the same to the git watcher before and after.
func requiresGitRepo(method string) bool {
	if !strings.HasPrefix(method, "git.") {
		return false
	}
	switch method {
	case "git.subscribe", "git.unsubscribe", "git.diff.unsubscribe":
		return false
	}
	return true
}

// replyNotGitRepo refuses a request that needs a git repository, with a code
// of its own so the client can tell it from a git command that ran and failed.
func (h *rpcMethodHandler) replyNotGitRepo(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID) {
	h.replyError(ctx, conn, id, rpc.CodeNotGitRepo, "not a git repository: "+h.worktreeManager.Registry().MainDir())
}

// validateGitPaths checks every path of a request before any of it runs,
// replying and returning false on the first one that fails.
func (h *rpcMethodHandler) validateGitPaths(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, workDir string, paths []string) bool {
	for _, path := range paths {
		if err := contents.ValidatePath(workDir, path); err != nil {
			if errors.Is(err, contents.ErrInvalidPath) {
				h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid path: "+path)
				return false
			}
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
			return false
		}
	}
	return true
}

func (h *rpcMethodHandler) handleGitStatus(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	status, err := git.Status(wt.WorkDir)
	if err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}

	if err := conn.Reply(ctx, req.ID, status); err != nil {
		h.log.Error("failed to send git status response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitDiffSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitDiffSubscribeParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Path == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "path required")
		return
	}

	if err := contents.ValidatePath(wt.WorkDir, params.Path); err != nil {
		if errors.Is(err, contents.ErrInvalidPath) {
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid path")
			return
		}
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}

	notifier := h.state.getNotifier()
	result, err := wt.GitDiffWatcher.Subscribe(params.ID, params.Path, params.Staged, params.HideWhitespace, notifier)
	if err != nil {
		if h.replySubscriptionIDError(ctx, conn, req.ID, err) {
			return
		}
		if strings.Contains(err.Error(), "file not found") {
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			return
		}
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}
	h.state.subscriptions.Track(params.ID, wt.GitDiffWatcher)

	h.log.Debug("subscribed", "watcher", "git-diff", "watchId", params.ID, "path", params.Path, "staged", params.Staged)

	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send git diff subscribe response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	id, ok := h.subscriptionID(ctx, conn, req)
	if !ok {
		return
	}

	notifier := h.state.getNotifier()
	if err := wt.GitWatcher.Subscribe(id, notifier); err != nil {
		h.replySubscriptionError(ctx, conn, req.ID, err, "failed to subscribe to git")
		return
	}
	h.state.subscriptions.Track(id, wt.GitWatcher)
	h.log.Debug("subscribed", "watcher", "git", "watchId", id)

	if err := conn.Reply(ctx, req.ID, struct{}{}); err != nil {
		h.log.Error("failed to send git subscribe response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitAdd(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitAddParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if len(params.Paths) == 0 {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "paths required")
		return
	}

	workDir := wt.WorkDir
	if !h.validateGitPaths(ctx, conn, req, workDir, params.Paths) {
		return
	}

	add := git.Add
	if params.Resolve {
		add = git.Resolve
	}
	if err := add(workDir, params.Paths...); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git add response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitReset(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitPathsParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if len(params.Paths) == 0 {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "paths required")
		return
	}

	workDir := wt.WorkDir
	if !h.validateGitPaths(ctx, conn, req, workDir, params.Paths) {
		return
	}

	if err := git.Reset(workDir, params.Paths...); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git reset response", "error", err)
	}
}

// handleGitHunk is git.hunk.stage (staged false) and git.hunk.unstage (staged
// true).
func (h *rpcMethodHandler) handleGitHunk(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, staged bool) {
	var params rpc.GitHunkParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}
	if params.Path == "" || params.HunkID == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "path and hunk_id required")
		return
	}
	if !h.validateGitPaths(ctx, conn, req, wt.WorkDir, []string{params.Path}) {
		return
	}

	apply := git.StageHunk
	if staged {
		apply = git.UnstageHunk
	}
	if err := apply(wt.WorkDir, params.Path, params.HunkID); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git hunk response", "error", err, "staged", staged)
	}
}

func (h *rpcMethodHandler) handleGitDiscard(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitPathsParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if len(params.Paths) == 0 {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "paths required")
		return
	}

	workDir := wt.WorkDir
	// Every path is checked before any of them is discarded: this call deletes
	// files, so a bad path must stop the request rather than be reached halfway
	// through it.
	if !h.validateGitPaths(ctx, conn, req, workDir, params.Paths) {
		return
	}

	// git names the file it could not write or remove, which is the only thing
	// that makes a failed discard actionable, so its message is the response.
	if err := git.Discard(workDir, params.Paths); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git discard response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitCommit(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitCommitParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if strings.TrimSpace(params.Message) == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "message required")
		return
	}

	// git's own output is the response body: a rejected commit-msg hook, an
	// unconfigured user.email and an empty index are only actionable from what
	// git said about them.
	if err := git.CreateCommit(wt.WorkDir, params.Message, params.Amend); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git commit response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitLog(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitLogParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if !git.IsHistoryScope(params.Scope) {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "unknown scope: "+params.Scope)
		return
	}
	if params.Path != "" && !h.validateGitPaths(ctx, conn, req, wt.WorkDir, []string{params.Path}) {
		return
	}

	page, err := git.History(wt.WorkDir, git.HistoryQuery{
		Scope:  git.HistoryScope(params.Scope),
		Branch: params.Branch,
		Grep:   params.Query,
		Path:   params.Path,
		Limit:  params.Limit,
		Cursor: params.Cursor,
	})
	if err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, page); err != nil {
		h.log.Error("failed to send git log response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitShow(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitShowParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Hash == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "hash required")
		return
	}

	result, err := git.Show(wt.WorkDir, params.Hash)
	if err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}

	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send git show response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitShowDiff(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitShowDiffParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Hash == "" || params.Path == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "hash and path required")
		return
	}

	result, err := git.ShowFileDiff(wt.WorkDir, params.Hash, params.Path, params.HideWhitespace)
	if err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}

	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send git show diff response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitShowFile(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitShowFileParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Hash == "" || params.Path == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "hash and path required")
		return
	}

	file, err := git.ShowFile(wt.WorkDir, params.Hash, params.Path)
	if err != nil {
		// Asking for a path the commit never had is the caller's mistake, not a
		// server fault, and file.get answers it the same way.
		if errors.Is(err, contents.ErrNotFound) || errors.Is(err, contents.ErrInvalidPath) || errors.Is(err, git.ErrInvalidArgument) {
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			return
		}
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}

	if !h.withImagePath(ctx, conn, req, file, func(sessionToken string) (string, error) {
		// Resolved for the capability alone, which outlives this request; the
		// client names a commit by its hash, so this is the commit just read.
		hash, err := git.ResolveCommit(wt.WorkDir, params.Hash)
		if err != nil {
			return "", err
		}
		return h.rawCapabilities.CommitImagePath(sessionToken, wt.Name, hash, params.Path)
	}) {
		return
	}

	if err := conn.Reply(ctx, req.ID, file); err != nil {
		h.log.Error("failed to send git show file response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitBranches(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	branches, err := git.Branches(wt.WorkDir)
	if err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
		return
	}

	if err := conn.Reply(ctx, req.ID, branches); err != nil {
		h.log.Error("failed to send git branches response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitCheckout(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitCheckoutParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Branch == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "branch required")
		return
	}

	// git's refusal message (which files would be overwritten, why the ref is
	// ambiguous) is the response body the panel shows, so it is forwarded as-is.
	if err := git.Checkout(wt.WorkDir, params.Branch); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git checkout response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitBranchCreate(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitBranchCreateParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Name == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "name required")
		return
	}

	if err := git.CreateBranch(wt.WorkDir, params.Name, params.Start); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git branch create response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitBranchInspect(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitBranchInspectParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Name == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "name required")
		return
	}

	inspection, err := git.InspectBranch(wt.WorkDir, params.Name)
	if err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, inspection); err != nil {
		h.log.Error("failed to send git branch inspect response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitBranchDelete(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitBranchDeleteParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if params.Name == "" || params.Tip == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "name and tip required")
		return
	}

	if err := git.DeleteBranch(wt.WorkDir, params.Name, params.Tip); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git branch delete response", "error", err)
	}
}

// The three remote operations are the only ones in the panel that wait on a
// machine other than this one, which is why networkTimeout bounds them and
// nothing else. Unbounded they are not alone in being — commit runs whatever a
// pre-commit hook feels like doing, for as long as it likes.
//
// They run on the request's own goroutine (the connection uses
// jsonrpc2.AsyncHandler), and git's stderr is forwarded verbatim: an
// authentication failure or a rejected push is only actionable if the user can
// read what git said.

func (h *rpcMethodHandler) handleGitFetch(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	if err := git.Fetch(wt.WorkDir); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git fetch response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitPull(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	commits, err := git.Pull(wt.WorkDir)
	if err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, rpc.GitPullResult{Commits: commits}); err != nil {
		h.log.Error("failed to send git pull response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitPush(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitPushParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if err := git.Push(wt.WorkDir, params.Force); err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, nil); err != nil {
		h.log.Error("failed to send git push response", "error", err)
	}
}

func (h *rpcMethodHandler) handleGitAbort(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.GitAbortParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}
	if !git.IsOperationKind(params.Kind) {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "unknown operation: "+params.Kind)
		return
	}

	headKept, err := git.Abort(wt.WorkDir, params.Kind)
	if err != nil {
		h.replyGitError(ctx, conn, req.ID, err)
		return
	}

	if err := conn.Reply(ctx, req.ID, rpc.GitAbortResult{HeadKept: headKept}); err != nil {
		h.log.Error("failed to send git abort response", "error", err)
	}
}
