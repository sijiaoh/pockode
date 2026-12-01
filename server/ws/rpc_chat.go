package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/pockode/server/agent"
	"github.com/pockode/server/chat"
	"github.com/pockode/server/command"
	"github.com/pockode/server/htmlpage"
	"github.com/pockode/server/process"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

func (h *rpcMethodHandler) handleChatMessagesSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ChatMessagesSubscribeParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	log := h.log.With("sessionId", params.SessionID)

	// The session's turn is read here; its settings are not, because those belong
	// to session.detail.subscribe, which the client runs alongside this one.
	meta, found, err := wt.SessionStore.Get(params.SessionID)
	if err != nil {
		h.replyInternalError(ctx, conn, req.ID, "failed to get session", err, "sessionId", params.SessionID)
		return
	}
	if !found {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "session not found")
		return
	}

	// The instance is this handler's to check, the gap the watcher's: a seq
	// from another process names nothing here, whatever it happens to equal.
	resumeAfter := session.NoHistorySeq
	if r := params.Resume; r != nil {
		if r.ServerInstance == h.instance {
			resumeAfter = r.AfterSeq
		} else {
			log.Info("chat subscription asked to resume from another server instance; sending a fresh page")
		}
	}

	notifier := h.state.getNotifier()
	start, err := wt.ChatMessagesWatcher.Subscribe(ctx, params.ID, notifier, params.SessionID, params.Limit, resumeAfter)
	if err != nil {
		// An unusable subscription id or a limit the client cannot ask for are its
		// mistakes; anything else Subscribe fails on is a history the server could
		// not read.
		if h.replySubscriptionIDError(ctx, conn, req.ID, err) {
			return
		}
		if errors.Is(err, projection.ErrInvalidLimit) {
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			return
		}
		h.replyInternalError(ctx, conn, req.ID, "failed to read session history", err, "sessionId", params.SessionID)
		return
	}
	h.state.subscriptions.Track(params.ID, wt.ChatMessagesWatcher)

	wt.SessionListWatcher.MarkRead(params.SessionID)

	now := time.Now()
	result := rpc.ChatMessagesSubscribeResult{
		Delivery: rpc.ChatDeliverySnapshot,
		Page:     start.Page,
		Update:   start.Resumed,
		// From the store, not from the process manager: the turn is what the
		// session is doing, and it is recorded whether or not a process is still
		// there to be asked.
		Turn:       rpc.NewTurn(meta.Turn, now),
		Streams:    start.Streams,
		ServerTime: now,
	}
	if start.Resumed != nil {
		result.Delivery = rpc.ChatDeliveryResume
	}
	if err := conn.Reply(ctx, req.ID, result); err != nil {
		log.Error("failed to send subscribe response", "error", err)
		return
	}

	if start.Resumed != nil {
		log.Info("resumed chat messages subscription",
			"subscriptionId", params.ID, "phase", result.Turn.Phase,
			"afterSeq", resumeAfter, "throughSeq", start.Resumed.ThroughSeq,
			"turns", len(start.Resumed.Turns), "items", len(start.Resumed.Items))
		return
	}
	log.Info("subscribed to chat messages",
		"subscriptionId", params.ID, "phase", result.Turn.Phase,
		"turns", len(start.Page.Turns), "hasMore", start.Page.HasMore)
}

// handleChatMessagesHistory serves the page of the transcript older than a
// cursor the client already holds — how a chat scrolled back past the page it
// subscribed with reaches the rest of the conversation. A subscribed session's
// is cut from the projection the subscription holds, so paging back does not
// read the history file.
func (h *rpcMethodHandler) handleChatMessagesHistory(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.ChatMessagesHistoryParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	log := h.log.With("sessionId", params.SessionID)

	page, ok := h.transcriptPage(ctx, conn, req, wt.Projections, params.SessionID, params.BeforeSeq, params.Limit)
	if !ok {
		return
	}

	result := rpc.ChatMessagesHistoryResult{Page: page, ServerTime: time.Now()}
	if err := conn.Reply(ctx, req.ID, result); err != nil {
		log.Error("failed to send history response", "error", err)
		return
	}

	log.Debug("served chat history page",
		"beforeSeq", params.BeforeSeq, "turns", len(page.Turns), "hasMore", page.HasMore)
}

// transcriptPage cuts a page of a session's transcript, answering the client
// when it cannot.
func (h *rpcMethodHandler) transcriptPage(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, source projection.Source, sessionID string, beforeSeq session.HistorySeq, limit int) (projection.Page, bool) {
	page, err := source.Page(ctx, sessionID, beforeSeq, limit)
	switch {
	case err == nil:
		return page, true
	case errors.Is(err, session.ErrSessionNotFound):
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "session not found")
	case errors.Is(err, projection.ErrInvalidCursor), errors.Is(err, projection.ErrInvalidLimit):
		// Both name what the client asked for and what the history can answer,
		// so the cause is the reply.
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
	default:
		h.replyInternalError(ctx, conn, req.ID, "failed to read session history", err, "sessionId", sessionID)
	}
	return projection.Page{}, false
}

func (h *rpcMethodHandler) handleMessage(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.MessageParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if h.refuseReadOnly(ctx, conn, req, wt, params.SessionID) {
		return
	}

	log := h.log.With("sessionId", params.SessionID)

	// A message answering questions is written by the server from the answers
	// (chat.Client.SendAnswers), so content beside them has nowhere to go.
	// Refused rather than dropped: it is something the user typed — a command,
	// or a word to the agent — and which of the two messages they meant is not
	// the server's to guess.
	if len(params.Answering) > 0 && params.Content != "" {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams,
			"Answers are sent on their own: the message the agent reads is written from them. Send the answers first, then the rest as a message of its own. If you did not type anything beside them, reload the page — this client is out of date.")
		return
	}

	if len(params.Answering) > 0 && len(params.Attachments) > 0 {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams,
			"Answers are sent on their own: send the answers first, then the files as a message of their own.")
		return
	}

	if params.Content == "" && len(params.Answering) == 0 && len(params.Attachments) == 0 {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "the message is empty")
		return
	}

	if err := checkMessageID(params.MessageID); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}

	// Resolved before anything is sent, like a command below, so a message
	// naming a file the session does not have leaves no trace.
	var attached []agent.Attachment
	if len(params.Attachments) > 0 {
		// The session id picks the directory the ids are resolved in, so one this
		// worktree does not have must not become a path at all — the rule
		// attachment.get keeps for the same reason.
		_, found, err := wt.SessionStore.Get(params.SessionID)
		if err != nil {
			h.replyInternalError(ctx, conn, req.ID, "failed to get session", err, "sessionId", params.SessionID)
			return
		}
		if !found {
			h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "session not found")
			return
		}
		refs := make([]chat.AttachmentRef, len(params.Attachments))
		for i, a := range params.Attachments {
			refs[i] = chat.AttachmentRef{ID: a.ID, Name: a.Name}
		}
		attached, err = chat.ResolveAttachments(log, wt.DataDir, params.SessionID, refs)
		if err != nil {
			if errors.Is(err, chat.ErrAttachmentNotFound) {
				h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			} else {
				h.replyInternalError(ctx, conn, req.ID, "failed to read attachments", err, "sessionId", params.SessionID)
			}
			return
		}
	}

	// Expanded before anything is sent, so a command that cannot be expanded
	// leaves no trace: it is refused, and never reaches the agent as the text the
	// user typed.
	content := params.Content
	cmd, isCommand := command.ParsePockode(params.Content)
	if isCommand {
		expanded, err := command.ExpandPockode(cmd, command.PockodeEnv{
			WorkDir:   wt.WorkDir,
			IsGitRepo: h.worktreeManager.Registry().IsGitRepo(),
		})
		if err != nil {
			if command.IsRefusal(err) {
				h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
			} else {
				h.replyInternalError(ctx, conn, req.ID, "failed to expand /"+cmd.Name, err, "sessionId", params.SessionID)
			}
			return
		}
		content = expanded
	}

	if isCommand {
		log.Info("received Pockode command", "command", cmd.Name, "length", len(content))
	} else {
		log.Info("received prompt", "length", len(content), "attachments", len(attached))
	}

	var sent chat.Sent
	var err error
	if isCommand {
		sent, err = wt.ChatClient.SendCommand(ctx, params.SessionID, content, cmd, attached, params.MessageID)
	} else if len(params.Answering) > 0 {
		sent, err = wt.ChatClient.SendAnswers(ctx, params.SessionID, chatAnswers(params.Answering), params.MessageID)
	} else {
		sent, err = wt.ChatClient.SendMessage(ctx, params.SessionID, content, attached, params.MessageID)
	}
	if err != nil {
		h.replyErrorForChat(ctx, conn, req, params.SessionID, err)
		return
	}
	// A retry of a send already recorded and delivered: the attempt that did
	// so set off everything below, and the reply is all that is left to give.
	if sent.Retried {
		h.replyMessageSent(ctx, conn, req, log)
		return
	}

	// Only once the message is with the agent: the palette offers what was
	// used, and a command that was refused or never delivered was not.
	h.recordCommandIfSlash(params.Content)

	// After the send, and so in all three of these handlers: what resumes a work
	// is the agent having been handed something to go on. A send that failed —
	// no session, a CLI that would not start, an answer to a prompt nobody is
	// waiting on any more — handed it nothing, and a work resumed for it would
	// be left active with no turn coming to end it.
	//
	// A message that answers posted questions is the narrower of the two inputs:
	// it gives the work its nudge allowance back but leaves a wait on subtasks
	// alone, because answering what the agent asked is not a subtask closing.
	// Which one this is depends on what the *client sent*, not on what the send
	// resolved: an empty `answering` is a person typing, and that redirects the
	// work as any message does (see Engine.HandleAnswer).
	if len(params.Answering) > 0 {
		h.workEngine.HandleAnswer(params.SessionID)
	} else {
		h.workEngine.HandleUserMessage(params.SessionID)
	}

	h.replyMessageSent(ctx, conn, req, log)
}

// replyMessageSent answers a send that went through. The reply says nothing
// else: the message's record reaches the sender on its subscription like any
// other, under the id it minted.
func (h *rpcMethodHandler) replyMessageSent(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, log *slog.Logger) {
	if err := conn.Reply(ctx, req.ID, struct{}{}); err != nil {
		log.Error("failed to send response", "error", err)
	}
}

// checkMessageID refuses a message id that is not one a client mints: a UUID
// in its canonical form. Canonical, so that the one message has one spelling
// in every record that names it. Empty is allowed — the server mints one.
func checkMessageID(id string) error {
	if id == "" {
		return nil
	}
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return fmt.Errorf("message_id must be a UUID in canonical form (lowercase and hyphenated), not %q", id)
	}
	return nil
}

// The bounds of chat.html_action (docs/tool-call-ui.md § The action message),
// the canvas's own.
const (
	maxHTMLActionRunes = 128
	maxHTMLActionData  = 64 * 1024
)

// checkHTMLAction turns chat.html_action's params into the action its record
// will carry, or refuses them with the words of the contract. Whether the page
// exists is the caller's to check.
func checkHTMLAction(params rpc.HTMLActionParams) (htmlpage.Action, error) {
	if _, ok := htmlpage.ParseID(params.Page); !ok {
		return htmlpage.Action{}, fmt.Errorf("page must be a page id such as p1, not %q", params.Page)
	}

	n := utf8.RuneCountInString(params.Action)
	if n < 1 || n > maxHTMLActionRunes || strings.IndexFunc(params.Action, unicode.IsControl) >= 0 {
		return htmlpage.Action{}, errors.New("action must be 1–128 characters with no control characters")
	}

	// Compacted, so that the agent reads and the record holds one line of it
	// whatever whitespace the page's JSON.stringify left in. Omitted is `{}`;
	// an explicit null is a value the page sent, and is kept.
	data := json.RawMessage("{}")
	if len(params.Data) > 0 {
		var buf bytes.Buffer
		// Unreachable for a request that unmarshalled, which already parsed
		// the data; checked because Compact says it can fail.
		if err := json.Compact(&buf, params.Data); err != nil {
			return htmlpage.Action{}, fmt.Errorf("data is not JSON: %w", err)
		}
		data = buf.Bytes()
	}
	if len(data) > maxHTMLActionData {
		return htmlpage.Action{}, fmt.Errorf("data is %d bytes, over the 64KB limit", len(data))
	}
	return htmlpage.Action{Page: params.Page, Action: params.Action, Data: data}, nil
}

// handleHTMLAction delivers what a page in the chat sent on the reader's press
// to the agent, as a message of its own. Any card with a page id may send, an
// old one as much as the latest: the message names the page, so it is never
// ambiguous. No token and no rate limit (docs/tool-call-ui.md § The action
// message).
func (h *rpcMethodHandler) handleHTMLAction(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.HTMLActionParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if h.refuseReadOnly(ctx, conn, req, wt, params.SessionID) {
		return
	}

	log := h.log.With("sessionId", params.SessionID)

	// Before the page is read: the session id picks the directory it is read
	// from, as for html_page.get.
	_, found, err := wt.SessionStore.Get(params.SessionID)
	if err != nil {
		h.replyInternalError(ctx, conn, req.ID, "failed to get session", err, "sessionId", params.SessionID)
		return
	}
	if !found {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "session not found")
		return
	}

	action, err := checkHTMLAction(params)
	if err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}
	if err := checkMessageID(params.MessageID); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}

	if _, err := htmlpage.Get(wt.DataDir, params.SessionID, action.Page); errors.Is(err, htmlpage.ErrNotFound) {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams,
			fmt.Sprintf("page %s does not exist in this session", action.Page))
		return
	} else if err != nil {
		h.replyInternalError(ctx, conn, req.ID, "failed to read html page", err, "sessionId", params.SessionID, "pageId", action.Page)
		return
	}

	log.Info("received page action", "page", action.Page, "dataBytes", len(action.Data))

	sent, err := wt.ChatClient.SendHTMLAction(ctx, params.SessionID, action, params.MessageID)
	if err != nil {
		h.replyErrorForChat(ctx, conn, req, params.SessionID, err)
		return
	}

	// After the send; see handleMessage. A press is the reader speaking to the
	// work as much as typing is.
	if !sent.Retried {
		h.workEngine.HandleUserMessage(params.SessionID)
	}
	h.replyMessageSent(ctx, conn, req, log)
}

// chatAnswers narrows the wire shape of an answer to the one the chat client
// takes. The two are separate types for the reason rpc.MessageParams is not
// chat's own: what a client may send is decided at the boundary, not by
// whatever the domain type happens to hold.
func chatAnswers(answering []rpc.QuestionAnswerParams) []chat.Answer {
	if len(answering) == 0 {
		return nil
	}
	out := make([]chat.Answer, len(answering))
	for i, a := range answering {
		out[i] = chat.Answer{
			RequestID: a.RequestID,
			Answers:   a.Answers,
			Text:      a.Text,
			Declined:  a.Declined,
			Note:      a.Note,
		}
	}
	return out
}

func (h *rpcMethodHandler) handleInterrupt(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.InterruptParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if h.refuseHelper(ctx, conn, req, wt, params.SessionID) {
		return
	}

	log := h.log.With("sessionId", params.SessionID)

	// No HandleUserMessage here, and that is the answer to "was interrupt
	// forgotten?" — it was not. Interrupt takes the turn away instead of handing
	// the session something to go on, and the aborted turn it produces stops the
	// work, so resuming a waiting work first would only walk it into stopped. The
	// session's own side needs nothing: the InterruptedEvent ends the turn
	// through the reducer, and every blocker it was holding expires with it.
	if err := wt.ChatClient.Interrupt(ctx, params.SessionID); err != nil {
		h.replyErrorForChat(ctx, conn, req, params.SessionID, err)
		return
	}

	log.Info("sent interrupt")

	if err := conn.Reply(ctx, req.ID, struct{}{}); err != nil {
		log.Error("failed to send response", "error", err)
	}
}

func (h *rpcMethodHandler) handlePermissionResponse(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, wt *worktree.Worktree) {
	var params rpc.PermissionResponseParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return
	}

	if h.refuseReadOnly(ctx, conn, req, wt, params.SessionID) {
		return
	}

	log := h.log.With("sessionId", params.SessionID)

	data := agent.PermissionRequestData{
		RequestID:             params.RequestID,
		ToolInput:             params.ToolInput,
		ToolUseID:             params.ToolUseID,
		PermissionSuggestions: params.PermissionSuggestions,
	}
	choice := agent.ParsePermissionChoice(params.Choice)

	if err := wt.ChatClient.SendPermissionResponse(ctx, params.SessionID, data, choice); err != nil {
		h.replyErrorForChat(ctx, conn, req, params.SessionID, err)
		return
	}

	// After the send; see handleMessage.
	h.workEngine.HandleUserMessage(params.SessionID)

	log.Info("sent permission response", "choice", params.Choice)

	if err := conn.Reply(ctx, req.ID, struct{}{}); err != nil {
		log.Error("failed to send response", "error", err)
	}
}

// replyErrorForChat maps the errors chat.Client returns to RPC codes. Used by the
// chat methods and by session.fork, which goes through the same client.
func (h *rpcMethodHandler) replyErrorForChat(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, sessionID string, err error) {
	if errors.Is(err, chat.ErrSessionNotFound) {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "session not found")
	} else if errors.Is(err, chat.ErrTurnAwaitingAnswer) {
		// The words are for the user; the reason is what lets a sender that
		// cannot show them — a page's send — tell this refusal from the rest.
		h.replyErrorData(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error(),
			rpc.ChatErrorData{Reason: rpc.ChatReasonAwaitingPermission})
	} else if errors.Is(err, chat.ErrSessionNotRunning) ||
		errors.Is(err, chat.ErrQuestionNotPending) ||
		errors.Is(err, chat.ErrAnswerShape) ||
		errors.Is(err, process.ErrRequestNotPending) ||
		errors.Is(err, chat.ErrForkAnchorOutOfRange) ||
		errors.Is(err, chat.ErrForkAnchorNoHistory) ||
		errors.Is(err, chat.ErrForkUnsupported) ||
		errors.Is(err, chat.ErrAttachmentsUnsupported) ||
		errors.Is(err, chat.ErrRecordedNotDelivered) {
		// The request does not fit the session's history, state or agent — a prompt
		// whose process is gone or which is no longer being waited on, a message
		// answering a question somebody already resolved (the text names every
		// such request id and what became of it, which is what lets a client grey
		// those answers out and keep the rest of the draft), a fork anchored past
		// the end of the history or at the very first message, a fork of a
		// session whose agent cannot be forked, files for an agent that cannot
		// receive them, a retry of a message recorded but never delivered.
		// The message names what was wrong, and none of them is a server fault.
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, err.Error())
	} else {
		// The reply carries the cause, but this is the branch a failing agent
		// startup takes and the client may give up on its own clock first. The
		// log is the trace that does not depend on that; it names the method
		// because the dispatcher only logs that at Debug.
		h.log.With("sessionId", sessionID).Error("chat request failed", "method", req.Method, "error", err)
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInternalError, err.Error())
	}
}

func (h *rpcMethodHandler) recordCommandIfSlash(content string) {
	if len(content) == 0 || content[0] != '/' {
		return
	}

	// Extract command name: "/help arg1 arg2" -> "help"
	name := content[1:]
	for i, r := range name {
		if isWhitespace(r) {
			name = name[:i]
			break
		}
	}

	if _, err := h.commandStore.Use(name); err != nil {
		h.log.Error("failed to record command usage", "command", name, "error", err)
	}
}

func isWhitespace(r rune) bool {
	return unicode.IsSpace(r)
}
