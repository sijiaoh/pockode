package ws

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agent/claude"
	"github.com/pockode/server/attachments"
	"github.com/pockode/server/contents"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

// handleWorkflowAgentRead reads one part of what the CLI recorded of a workflow
// agent.
//
// The client names a session of this worktree, a call in it and an agent of that
// call's run. The file is worked out from what the server itself holds of them,
// so nothing a client sends becomes part of a path.
func (h *rpcMethodHandler) handleWorkflowAgentRead(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.WorkflowAgentReadParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}
	hasCursor := params.Before != nil || params.After != nil
	switch {
	case params.Before != nil && params.After != nil:
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "before and after exclude each other")
		return
	case hasCursor && params.RecordID == "":
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "record_id is required with a cursor")
		return
	case params.Limit < 0:
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "limit is negative")
		return
	}

	who, run, ok := h.findWorkflowAgent(ctx, conn, req, wt, params.SessionID, params.ToolUseID, params.Index)
	if !ok {
		return
	}

	result := rpc.WorkflowAgentReadResult{RecordID: who.AgentID, Ended: who.State.Ended(), Items: []projection.PageItem{}}
	switch {
	case who.AgentID != "" && run == nil && !result.Ended:
		// The launch's receipt, which says where the run keeps its records, can
		// come after its first agent.
		result.Status = rpc.WorkflowAgentRecordPending
	case who.AgentID == "" || run == nil || run.TranscriptDir == "":
		result.Status, result.RecordID = rpc.WorkflowAgentRecordNone, ""
	case hasCursor && params.RecordID != who.AgentID:
		result.Status = rpc.WorkflowAgentRecordSuperseded
	default:
		part, err := claude.ReadAgentRecord(ctx, h.cliProfiles,
			claude.AgentRecord{Run: *run, AgentID: who.AgentID},
			claude.RecordRead{Before: params.Before, After: params.After, Limit: params.Limit, Running: who.State == agent.WorkflowAgentRunning})
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, claude.ErrRecordCursor):
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			return
		case err != nil:
			result.Status, result.Reason = recordFailure(err, !result.Ended && !hasCursor)
			if result.Reason != "" {
				h.log.Warn("could not read a workflow agent's record", "error", err, "sessionId", params.SessionID, "agentId", who.AgentID)
			}
		default:
			result.Status, result.Prompt = rpc.WorkflowAgentRecordOK, part.Prompt
			if part.Items != nil {
				result.Items = part.Items
			}
			if params.After == nil {
				result.HasMore, result.Before = part.HasMore, &part.Before
			}
			if params.Before == nil {
				result.HasNewer, result.After = part.HasNewer, &part.After
			}
		}
	}
	result.ServerTime = time.Now()
	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send workflow agent record", "error", err)
	}
}

// handleWorkflowAgentImage reads one image out of what the CLI recorded of a
// workflow agent, and keeps it as an attachment of the session: from there on it
// is served as every other image of the transcript is.
func (h *rpcMethodHandler) handleWorkflowAgentImage(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.WorkflowAgentImageParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}
	if params.RecordID == "" || params.Image == "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "record_id and image are required")
		return
	}
	who, run, ok := h.findWorkflowAgent(ctx, conn, req, wt, params.SessionID, params.ToolUseID, params.Index)
	if !ok {
		return
	}

	var result rpc.WorkflowAgentImageResult
	switch {
	case who.AgentID == "" || run == nil || run.TranscriptDir == "":
		result.Status = rpc.WorkflowAgentRecordNone
	case params.RecordID != who.AgentID:
		result.Status = rpc.WorkflowAgentRecordSuperseded
	default:
		data, err := claude.ReadAgentRecordImage(ctx, h.cliProfiles,
			claude.AgentRecord{Run: *run, AgentID: who.AgentID}, params.Image)
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, claude.ErrRecordImage):
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			return
		case err != nil:
			result.Status, result.Reason = recordFailure(err, false)
			if result.Reason != "" {
				h.log.Warn("could not read an image of a workflow agent's record", "error", err, "sessionId", params.SessionID, "agentId", who.AgentID)
			}
		case !contents.IsRasterImageMIME(contents.DetectMIME("", data)):
			// Not kept: what the store holds can be fetched as a file.
			result.Status = rpc.WorkflowAgentRecordNotImage
		default:
			id, err := attachments.NewStore(wt.DataDir, params.SessionID).Put(data, "")
			if err != nil {
				h.replyInternalError(ctx, conn, req.ID, "failed to store the image", err, "sessionId", params.SessionID)
				return
			}
			file, ok := h.describeAttachment(ctx, conn, req, wt, params.SessionID, id)
			if !ok {
				return
			}
			result.Status, result.AttachmentID, result.File = rpc.WorkflowAgentRecordOK, id, file
		}
	}
	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send workflow agent image", "error", err)
	}
}

// findWorkflowAgent is agent index of the run toolUseID launched as it stands
// now, and what the launch reported of the run, if it has. ok=false means the
// request has already been answered.
func (h *rpcMethodHandler) findWorkflowAgent(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree, sessionID, toolUseID string, index int) (who agent.WorkflowAgent, run *agent.WorkflowReport, ok bool) {
	// The live state is asked for first: a run that ends in between has its
	// agents in the history by the time it is not live.
	live, isLive := wt.ChatMessagesWatcher.WorkflowAgent(sessionID, toolUseID, index)
	who, run, found, err := wt.Projections.WorkflowAgent(ctx, sessionID, toolUseID, index)
	if errors.Is(err, session.ErrSessionNotFound) {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "session not found")
		return who, nil, false
	}
	if err != nil {
		h.replyInternalError(ctx, conn, req.ID, "failed to read session history", err, "sessionId", sessionID)
		return who, nil, false
	}
	if isLive {
		who = live
	}
	if !found && !isLive {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "workflow agent not found")
		return who, nil, false
	}
	return who, run, true
}

// recordFailure is what a client is told of a record that was not read. early is
// an agent still at work of whose record nothing has been read: nothing there is
// nothing there yet.
func recordFailure(err error, early bool) (status rpc.WorkflowAgentRecordStatus, reason string) {
	switch {
	case errors.Is(err, claude.ErrRecordFormat):
		return rpc.WorkflowAgentRecordUnknownFormat, ""
	case errors.Is(err, claude.ErrRecordGone), errors.Is(err, claude.ErrRecordEmpty):
		switch {
		case early:
			return rpc.WorkflowAgentRecordPending, ""
		case errors.Is(err, claude.ErrRecordEmpty):
			return rpc.WorkflowAgentRecordEmpty, ""
		}
		return rpc.WorkflowAgentRecordGone, ""
	}
	// The path is no part of the reason: it says nothing the user can act on.
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return rpc.WorkflowAgentRecordUnreadable, pathErr.Err.Error()
	}
	return rpc.WorkflowAgentRecordUnreadable, err.Error()
}
