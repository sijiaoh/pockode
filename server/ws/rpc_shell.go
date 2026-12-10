package ws

import (
	"context"
	"errors"
	"time"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/shell"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

// How many records a snapshot or a page holds (docs/shell.md, "Methods").
const (
	defaultShellRecordLimit = 50
	maxShellRecordLimit     = 200
)

// shellRefusals are the errors that are nobody's failure, by the reason the
// client is told (docs/shell.md, "Errors").
var shellRefusals = []struct {
	err    error
	reason string
}{
	{shell.ErrUnsupportedPlatform, rpc.ShellRefusedUnsupportedPlatform},
	{shell.ErrNoSupportedShell, rpc.ShellRefusedNoSupportedShell},
	{shell.ErrBusy, rpc.ShellRefusedBusy},
	{shell.ErrQueueFull, rpc.ShellRefusedQueueFull},
	{shell.ErrNotRunning, rpc.ShellRefusedNotRunning},
	{shell.ErrWorktreeDeleting, rpc.ShellRefusedWorktreeDeleting},
}

// replyShellError answers a failed shell.* request: a refusal with its
// reason, the client's mistake (an unknown Shell, an unusable command or
// input) as invalid params, and anything else as the server's failure.
func (h *rpcMethodHandler) replyShellError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, err error, message, shellID string) {
	for _, r := range shellRefusals {
		if errors.Is(err, r.err) {
			h.replyErrorData(ctx, conn, id, rpc.CodeShellRefused, err.Error(), rpc.ShellRefusedData{Reason: r.reason})
			return
		}
	}
	if errors.Is(err, shell.ErrInvalid) {
		h.replyError(ctx, conn, id, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}
	h.replyInternalError(ctx, conn, id, message, err, "shellId", shellID)
}

// shellParams reads a shell.* request's params, refusing every method on a
// platform without Shells first. ok=false means the request is answered.
func (h *rpcMethodHandler) shellParams(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, v any) bool {
	if !shell.Supported {
		h.replyShellError(ctx, conn, req.ID, shell.ErrUnsupportedPlatform, "", "")
		return false
	}
	if err := unmarshalParams(req, v); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return false
	}
	return true
}

// getShell finds the Shell a request names. ok=false means the request is
// answered.
func (h *rpcMethodHandler) getShell(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, shellID string) (*shell.Shell, bool) {
	s, err := wt.Shells.Get(shellID)
	if err != nil {
		h.replyShellError(ctx, conn, req.ID, err, "failed to find shell", shellID)
		return nil, false
	}
	return s, true
}

// shellRecordLimit is the page size a request asked for: zero takes the
// default, above the cap is clamped, and below zero is refused.
func shellRecordLimit(limit int) (int, bool) {
	switch {
	case limit < 0:
		return 0, false
	case limit == 0:
		return defaultShellRecordLimit, true
	default:
		return min(limit, maxShellRecordLimit), true
	}
}

func (h *rpcMethodHandler) replyShell(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, result any) {
	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send response", "method", req.Method, "error", err)
	}
}

// handleShellListSubscribe is the one shell.* method a platform without
// Shells answers: with supported false and no Shells, so the client says so
// without a failed call.
func (h *rpcMethodHandler) handleShellListSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	id, ok := h.subscriptionID(ctx, conn, req)
	if !ok {
		return
	}
	if shell.Supported {
		if err := wt.Shells.Unavailable(); err != nil {
			h.replyInternalError(ctx, conn, req.ID, "failed to read the shells", err)
			return
		}
	}
	items, err := wt.ShellListWatcher.Subscribe(id, h.state.getNotifier())
	if err != nil {
		h.replySubscriptionError(ctx, conn, req.ID, err, "failed to subscribe to shell list")
		return
	}
	if !shell.Supported {
		// A shells.json carried over from another OS lists nothing here.
		items = nil
	}
	h.state.subscriptions.Track(id, wt.ShellListWatcher)
	h.log.Debug("subscribed", "watcher", "shell list", "watchId", id)
	h.replyShell(ctx, conn, req, rpc.ShellListSubscribeResult{
		Supported: shell.Supported,
		Shells:    rpc.NewShellListItems(items),
	})
}

func (h *rpcMethodHandler) handleShellCreate(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	if !shell.Supported {
		h.replyShellError(ctx, conn, req.ID, shell.ErrUnsupportedPlatform, "", "")
		return
	}
	s, err := wt.Shells.Create()
	if err != nil {
		h.replyShellError(ctx, conn, req.ID, err, "failed to create shell", "")
		return
	}
	h.log.Info("shell created", "shellId", s.ID())
	h.replyShell(ctx, conn, req, rpc.NewShellListItem(s.Item()))
}

func (h *rpcMethodHandler) handleShellDelete(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	if err := wt.Shells.Delete(params.ShellID); err != nil {
		h.replyShellError(ctx, conn, req.ID, err, "failed to delete shell", params.ShellID)
		return
	}
	h.log.Info("shell deleted", "shellId", params.ShellID)
	h.replyShell(ctx, conn, req, struct{}{})
}

func (h *rpcMethodHandler) handleShellSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellSubscribeParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	limit, ok := shellRecordLimit(params.Limit)
	if !ok {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "limit must not be negative")
		return
	}
	s, ok := h.getShell(ctx, conn, req, wt, params.ShellID)
	if !ok {
		return
	}
	snap, err := wt.ShellWatcher.Subscribe(params.ID, s, limit, h.state.getNotifier())
	if err != nil {
		if h.replySubscriptionIDError(ctx, conn, req.ID, err) {
			return
		}
		h.replyShellError(ctx, conn, req.ID, err, "failed to subscribe to shell", params.ShellID)
		return
	}
	h.state.subscriptions.Track(params.ID, wt.ShellWatcher)
	h.log.Debug("subscribed", "watcher", "shell", "watchId", params.ID, "shellId", params.ShellID)

	result := rpc.ShellSubscribeResult{
		Shell:      rpc.NewShellListItem(snap.Item),
		Live:       rpc.NewShellLive(snap.Live),
		Records:    snap.Records,
		HasMore:    snap.HasMore,
		ServerTime: time.Now(),
	}
	if out := snap.Output; out != nil {
		result.Output = &rpc.ShellRunningOutput{
			RunID:     out.RunID,
			HeadEnd:   out.HeadEnd,
			TailStart: out.TailStart,
			Total:     out.Total,
			Lines:     out.Lines,
		}
		if result.Output.Lines == nil {
			result.Output.Lines = []string{}
		}
	}
	h.replyShell(ctx, conn, req, result)
}

func (h *rpcMethodHandler) handleShellUnsubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	if !shell.Supported {
		h.replyShellError(ctx, conn, req.ID, shell.ErrUnsupportedPlatform, "", "")
		return
	}
	h.handleWatcherUnsubscribe(ctx, conn, req, wt.ShellWatcher, "shell")
}

func (h *rpcMethodHandler) handleShellRecordsPage(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellRecordsPageParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	limit, ok := shellRecordLimit(params.Limit)
	if !ok {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "limit must not be negative")
		return
	}
	if params.BeforeSeq <= 0 {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "before_seq must be positive")
		return
	}
	s, ok := h.getShell(ctx, conn, req, wt, params.ShellID)
	if !ok {
		return
	}
	records, more, err := s.Records(params.BeforeSeq, limit)
	if err != nil {
		h.replyShellError(ctx, conn, req.ID, err, "failed to read shell records", params.ShellID)
		return
	}
	h.replyShell(ctx, conn, req, rpc.ShellRecordsPageResult{Records: records, HasMore: more})
}

func (h *rpcMethodHandler) handleShellRun(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellRunParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	s, ok := h.getShell(ctx, conn, req, wt, params.ShellID)
	if !ok {
		return
	}
	runID, queued, err := s.Run(params.Command)
	if err != nil {
		h.replyShellError(ctx, conn, req.ID, err, "failed to run shell command", params.ShellID)
		return
	}
	h.replyShell(ctx, conn, req, rpc.ShellRunResult{RunID: runID, Queued: queued})
}

// handleShellInput writes to the running command. What was typed is never
// logged.
func (h *rpcMethodHandler) handleShellInput(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellInputParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	h.shellAction(ctx, conn, req, wt, params.ShellID, "failed to write shell input", func(s *shell.Shell) error {
		return s.Input(params.Text)
	})
}

func (h *rpcMethodHandler) handleShellControl(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellControlParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	h.shellAction(ctx, conn, req, wt, params.ShellID, "failed to send shell control key", func(s *shell.Shell) error {
		return s.Control(params.Key)
	})
}

func (h *rpcMethodHandler) handleShellKill(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	h.shellAction(ctx, conn, req, wt, params.ShellID, "failed to kill shell command", (*shell.Shell).Kill)
}

func (h *rpcMethodHandler) handleShellClear(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ShellParams
	if !h.shellParams(ctx, conn, req, &params) {
		return
	}
	h.shellAction(ctx, conn, req, wt, params.ShellID, "failed to clear shell history", (*shell.Shell).Clear)
}

// shellAction runs act on the Shell a request names and answers {}.
func (h *rpcMethodHandler) shellAction(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, shellID, message string, act func(*shell.Shell) error) {
	s, ok := h.getShell(ctx, conn, req, wt, shellID)
	if !ok {
		return
	}
	if err := act(s); err != nil {
		h.replyShellError(ctx, conn, req.ID, err, message, shellID)
		return
	}
	h.replyShell(ctx, conn, req, struct{}{})
}
