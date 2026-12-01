package ws

import (
	"context"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

// permissionReviewerReadOnly is what a person is told when they try to drive a
// permission reviewer session. The reviewer is Pockode's: what it is sent is the
// main session's permission requests, and how it runs comes from the server's
// permission_reviewer settings, so input from anyone else would only muddle
// the one job it has.
const permissionReviewerReadOnly = "This is a permission reviewer session: Pockode sends it the main session's permission requests and it takes no input from you. " +
	"Answer or follow up in the main session; the reviewer's model and effort are set in the server settings."

// helperReadOnly is what a person is told when they try to drive, stop or fork
// a helper session: it is the record of one call a Pockode feature made, and
// there is no conversation behind it to continue (docs/helper-sessions.md).
const helperReadOnly = "This is a helper session: the record of one call a Pockode feature made to an AI CLI on your behalf. " +
	"It cannot be continued, stopped or forked; use the feature again to make a new call."

// refuseReadOnly replies with an error and returns true when the session takes
// no input from a person — a permission reviewer or a helper session — for
// every RPC through which a person would send a session input or change how it
// runs. A session that is not found is left to the caller, which already has
// its own answer for that.
//
// Checked here, at the edge where a person's input arrives, rather than in
// chat.Client: the reviewer is fed through that client by Pockode itself.
func (h *rpcMethodHandler) refuseReadOnly(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, sessionID string) bool {
	return h.refuseSession(ctx, conn, req, wt, sessionID, func(meta session.SessionMeta) (string, string, bool) {
		switch {
		case meta.IsPermissionReviewer():
			return permissionReviewerReadOnly, rpc.ChatReasonPermissionReviewer, true
		case meta.IsHelper():
			return helperReadOnly, rpc.ChatReasonHelper, true
		}
		return "", "", false
	})
}

// refuseHelper replies with an error and returns true when the session is a
// helper session, for what a helper refuses beyond refuseReadOnly: stopping
// its turn, which belongs to the feature running the call, and forking it,
// which has no CLI conversation to resume.
func (h *rpcMethodHandler) refuseHelper(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, sessionID string) bool {
	return h.refuseSession(ctx, conn, req, wt, sessionID, func(meta session.SessionMeta) (string, string, bool) {
		return helperReadOnly, rpc.ChatReasonHelper, meta.IsHelper()
	})
}

func (h *rpcMethodHandler) refuseSession(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, sessionID string, refusal func(session.SessionMeta) (message, reason string, refused bool)) bool {
	meta, found, err := wt.SessionStore.Get(sessionID)
	if err != nil {
		h.replyInternalError(ctx, conn, req.ID, "failed to get session", err, "sessionId", sessionID)
		return true
	}
	if !found {
		return false
	}
	message, reason, refused := refusal(meta)
	if !refused {
		return false
	}
	h.replyErrorData(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, message, rpc.ChatErrorData{Reason: reason})
	return true
}
