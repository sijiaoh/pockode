// Package rpc defines JSON-RPC 2.0 wire format types for WebSocket communication.
// These types are the params and results that have a shape of their own.
//
// Where a wire type is a deliberate narrowing of a domain type rather than a
// copy of it, the narrowing lives here too (NewSessionListItem), so that what a
// client is told is decided in one place instead of at each handler. The same
// goes the other way: a type here may also add a field the domain type derives
// rather than stores (NewWorkDetailItem's `type`), which is how a derived value
// reaches the wire without reaching the domain type's own storage.
//
// The converse is why several methods have params here and no result: a handler
// that replies with a domain value as it stands (git.show, git.branches) defines
// no result type. An alias for one would not be a type — it narrows nothing and
// checks nothing — and aliasing some such methods but not others would read as
// a distinction between them that does not exist. The domain package the
// handler returns from is the definition of those results; the namespace's own
// document describes them (docs/git.md, docs/file.md, docs/projects/api.md).
//
// Subscribe results carry no subscription id: the client named the subscription
// in the request, and echoing it back would invite code that trusts the echo
// over the id it chose itself. A result left with nothing else to say is absent
// too — the handler replies with an empty object.
//
// Unsubscribe params are deliberately absent: every unsubscribe carries the
// same lone subscription id, so the ws package unmarshals them all with one
// internal type instead of one wire type per watcher.
package rpc

import (
	"encoding/json"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/cliauth"
	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/cliupdate"
	"github.com/pockode/server/cloudlogin"
	"github.com/pockode/server/command"
	"github.com/pockode/server/contents"
	"github.com/pockode/server/git"
	"github.com/pockode/server/htmlpage"
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/schedule"
	"github.com/pockode/server/session"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/shell"
	"github.com/pockode/server/work"
)

// Client → Server

// SubscribeParams is the whole of a *.subscribe request for a watcher that
// needs nothing but the subscription id, and the documentation of that id for
// the requests that carry more: it is chosen by the client, so that its
// notification callback is in place before the request goes out. See
// watch.BaseWatcher.AddSubscription for why it is not the server's to pick.
type SubscribeParams struct {
	ID string `json:"id"`
}

// AuthParams carries the credential a connection authenticates with: the
// password the user typed, the session token a previous auth issued in
// exchange for it, or a login ticket. A password with either of the others is
// refused rather than resolved by precedence, so that a client cannot end up
// authenticated by a credential it did not think it was using.
//
// A session token and a login ticket together are allowed, because they are
// not alternatives: a browser opened from the cluster panel carries a ticket
// and may already hold a session from an earlier visit. The session wins when
// it is live, and the ticket is spent either way (see LoginTicket).
type AuthParams struct {
	Password string `json:"password"`
	// Token is the pre-rename name of Password, accepted for one deprecation
	// period because a PWA cached on a phone may still be sending it.
	Token        string `json:"token"`
	SessionToken string `json:"session_token"`
	// LoginTicket is a one-time ticket the node hands out on its local login
	// endpoint (localapi.LoginTicketPath), which the cluster puts in the URL
	// of the node it opens. It is redeemed whenever it is sent — even when a
	// live session token makes it unnecessary, or the request is refused — so
	// that the copy left behind in browser history is already spent. It
	// issues a session only when no live session token came with it.
	LoginTicket string `json:"login_ticket"`
	Worktree    string `json:"worktree,omitempty"` // empty = main worktree
}

type AuthResult struct {
	Version      string `json:"version"`
	Title        string `json:"title"`
	WorkDir      string `json:"work_dir"`
	WorktreeName string `json:"worktree_name"`
	// RemoteURL is the address this server is reachable at through the relay,
	// such as "https://abc123.cloud.pockode.com"; empty when the relay is
	// disabled or has stopped for good. It is current as of this reply:
	// renewing the relay credentials can change it mid-run, which a client
	// follows with remote_url.subscribe. Sent so the client does not have to
	// infer it from the page it was loaded from, which is localhost on a local
	// connection.
	RemoteURL string `json:"remote_url"`
	// MaxUploadSize is the ceiling on one HTTP upload request, in bytes, sent so
	// a client can refuse an oversized file before spending a slow link on it
	// instead of keeping its own copy of the number (see docs/file.md#transfer).
	// It is the same on every route: the relay tunnel streams a request body and
	// imposes no ceiling of its own.
	MaxUploadSize int64 `json:"max_upload_size"`
	// MaxAttachmentSize is the same thing for chat attachments
	// (POST /api/chat/attachments), which have a ceiling of their own.
	MaxAttachmentSize int64 `json:"max_attachment_size"`
	// MaxImagePreviewSize is the largest raster image the server serves for a
	// client to draw (contents.MaxImageSize); past it the server describes one
	// as too_large. Sent for what never reaches the server to be asked — a file
	// picked in the composer, previewed locally — so the client decodes no
	// image the transcript would not draw either.
	MaxImagePreviewSize int64 `json:"max_image_preview_size"`
	// SessionToken is what the client stores in place of the password. It is a
	// freshly issued token when the client authenticated with a password or a
	// login ticket alone, and the very same token it sent when it
	// authenticated with one — never a rotation, because two concurrent
	// connections from one tab would then invalidate each other's credential.
	// So a client can store it unconditionally without tracking how it logged
	// in.
	SessionToken string `json:"session_token"`
	// ServerInstance names the server process that answered, and is new every
	// time the server starts. History seqs (session.HistorySeq) are not promised
	// durable: a power loss can drop a tail of history a client already saw,
	// and the server that starts again then hands the same seqs to different
	// records. A power loss always comes with a restart, so a client that holds
	// seqs from a connection whose ServerInstance differs from the current one
	// must take a fresh snapshot rather than continue from them; an equal one
	// means no restart came between. It is here rather than on each history
	// reply because a connection never outlives the process that accepted it,
	// so every seq a connection carries belongs to the instance its auth named.
	// An opaque string; compare it, never parse it.
	ServerInstance string `json:"server_instance"`
}

// The reasons an auth request is refused. Clients branch on these rather than
// on the message, which is prose and free to change.
const (
	// AuthReasonInvalidPassword: the password is wrong. The user stays on the
	// password screen and is told so.
	AuthReasonInvalidPassword = "invalid_password"
	// AuthReasonSessionExpired: the stored session token is unknown or past its
	// idle window. The client drops it and asks for the password again — with
	// no error shown, because nothing the user did was wrong.
	AuthReasonSessionExpired = "session_expired"
	// AuthReasonNotAuthenticated: some other method arrived before auth.
	AuthReasonNotAuthenticated = "not_authenticated"
	// AuthReasonWorktreeNotFound: the credential was accepted but the worktree
	// the request asked to bind to is gone — a client holding a stale name, for
	// instance. The client retries against the main worktree. Stated rather than
	// left as "a refusal with no reason", so that the retry is triggered by this
	// case being present and not by the credential cases being absent.
	AuthReasonWorktreeNotFound = "worktree_not_found"
	// AuthReasonRateLimited: too many wrong passwords in a row, so passwords
	// are refused unchecked for a while (see package authguard). RetryAfterMS
	// says how long. Only a password is ever refused this way; a session token
	// still works.
	AuthReasonRateLimited = "rate_limited"
	// AuthReasonInvalidTicket: the login ticket is unknown, already spent or
	// past authsession.TicketTTL, and no live session token came with it. The
	// client falls back to asking for the password. Never counted by authguard:
	// a ticket is 256 random bits, not something a person can guess at.
	AuthReasonInvalidTicket = "invalid_ticket"
)

// AuthErrorData is the `data` member of the JSON-RPC error an auth refusal
// replies with.
type AuthErrorData struct {
	Reason string `json:"reason"`
	// RetryAfterMS is set with AuthReasonRateLimited only: how many
	// milliseconds until a password is checked again.
	RetryAfterMS int64 `json:"retry_after_ms,omitempty"`
}

// RateLimitedAuthErrorData is the refusal for a password attempt the guard
// turned away. The wait is rounded up, so that a lockout with less than a
// millisecond left is still reported as a wait rather than as none.
func RateLimitedAuthErrorData(retryAfter time.Duration) AuthErrorData {
	return AuthErrorData{
		Reason:       AuthReasonRateLimited,
		RetryAfterMS: (retryAfter + time.Millisecond - 1).Milliseconds(),
	}
}

// OrLegacy picks the current spelling of a renamed request field, falling back
// to the deprecated one. Three fields were renamed together — `auth`'s
// credential in both the server and the cluster, and `node.start`'s — and all
// three honour the old name for the same deprecation period, so the rule lives
// in one place rather than once per call site.
func OrLegacy(current, deprecated string) string {
	if current != "" {
		return current
	}
	return deprecated
}

type MessageParams struct {
	SessionID string `json:"session_id"`
	// MessageID is the id the client minted for the message: a UUID in its
	// canonical form (lowercase, hyphenated), which its record carries
	// (agent.MessageRecord.MessageID). The client knows its own message by it
	// when the record arrives on its subscription, as every record does. It is
	// also what makes a retry safe: a message under an id the session's history
	// already holds is not sent again, and the send is answered as if it had
	// gone through (chat.Client.SendMessage). Absent has the server mint one,
	// for a client too old to.
	MessageID string `json:"message_id,omitempty"`
	// Content is the message. Empty when Answering is set — the server writes
	// that message itself, from the answers, so the wording the agent reads
	// lives in one place whoever answered — and refused when it is not.
	Content string `json:"content"`
	// Answering are the posted questions this message answers. Absent for an
	// ordinary message.
	//
	// The whole message is refused if any entry names a question that is no
	// longer waiting for an answer (chat.ErrQuestionNotPending, reported as
	// CodeInvalidParams with every such request id named). The message is one
	// string written for all of them together, so there is no half of it to
	// deliver — see chat.Client.SendAnswers.
	Answering []QuestionAnswerParams `json:"answering,omitempty"`
	// Attachments are files sent with the message, uploaded beforehand to the
	// session's attachment store (POST /api/chat/attachments). Content may be
	// empty when there are any. Refused beside Answering, and refused whole when
	// any id names nothing the session has, when a file cannot be read
	// (chat.ErrAttachmentUnreadable), or when the session's agent cannot
	// receive files (chat.ErrAttachmentsUnsupported).
	Attachments []MessageAttachmentParams `json:"attachments,omitempty"`
}

// MessageAttachmentParams names one uploaded file. Name is what the user calls
// it, for display and for the agent: the id is a hash and keeps none of it.
type MessageAttachmentParams struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// QuestionAnswerParams is one question answered by the message carrying it.
// Either Declined, or something in Answers or Text: a question is answered, or
// deliberately not answered, and "answered with nothing" is neither.
type QuestionAnswerParams struct {
	RequestID string `json:"request_id"`
	// Answers are option labels the question offered, and only those. Each one
	// is checked against the question.
	Answers []string `json:"answers,omitempty"`
	// Text is what the user wrote themselves: the whole answer to a question
	// that offered no options, or the "Other" beside ones it did. It is
	// recorded apart from Answers so the agent can tell its own options from
	// the user's own words.
	Text string `json:"text,omitempty"`
	// Declined says the user will not answer this one. The agent is told.
	Declined bool `json:"declined,omitempty"`
	// Note is the user's optional line beside what they answered: the reason
	// beside a decline, or a remark beside the options picked (a multi-select's
	// Other among them). It is refused where it would read as a second answer
	// — on a question with no options, and on a single-select question
	// answered with Text — see chat.validateNote.
	Note string `json:"note,omitempty"`
}

// HTMLActionParams is what a page in the chat sent on the reader's press
// (docs/tool-call-ui.md § The action message). Page is the card's id, which
// the client fills in from the card, never from the page.
type HTMLActionParams struct {
	SessionID string `json:"session_id"`
	// MessageID is MessageParams.MessageID: the action is sent as a message.
	MessageID string `json:"message_id,omitempty"`
	Page      string `json:"page"`
	Action    string `json:"action"`
	// Data is any JSON value; absent means {}.
	Data json.RawMessage `json:"data,omitempty"`
}

// ChatErrorData is the data member of a chat send refused for a reason a
// client acts on rather than only shows.
type ChatErrorData struct {
	Reason string `json:"reason"`
}

// ChatReasonAwaitingPermission: the turn is blocked on a permission request,
// so no message can be delivered until it is answered
// (chat.ErrTurnAwaitingAnswer).
const ChatReasonAwaitingPermission = "awaiting_permission"

// ChatReasonPermissionReviewer: the session is a permission reviewer, which
// takes no input from a person — no message, page action or permission answer,
// and no change of agent, mode, model, effort or html_first. Reading it,
// renaming it, stopping its turn and deleting it are allowed.
const ChatReasonPermissionReviewer = "permission_reviewer"

// ChatReasonHelper: the session is a helper session, the record of one call a
// feature made to an AI CLI, which takes no input from anyone — the reviewer's
// refusals, plus stopping its turn (the feature owns that) and forking it (no
// CLI conversation is kept to fork). Reading it, renaming it and deleting it
// are allowed.
const ChatReasonHelper = "helper"

type InterruptParams struct {
	SessionID string `json:"session_id"`
}

type PermissionResponseParams struct {
	SessionID             string                   `json:"session_id"`
	RequestID             string                   `json:"request_id"`
	Choice                string                   `json:"choice"` // "deny", "allow", "always_allow"
	ToolInput             json.RawMessage          `json:"tool_input,omitempty"`
	ToolUseID             string                   `json:"tool_use_id,omitempty"`
	PermissionSuggestions []agent.PermissionUpdate `json:"permission_suggestions,omitempty"`
}

// Session management

type SessionDeleteParams struct {
	SessionID string `json:"session_id"`
}

type SessionUpdateTitleParams struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
}

type SessionSetAgentTypeParams struct {
	SessionID string            `json:"session_id"`
	AgentType session.AgentType `json:"agent_type"`
}

type SessionSetHTMLFirstParams struct {
	SessionID string `json:"session_id"`
	HTMLFirst bool   `json:"html_first"`
}

// Reasons a session.set_html_first is refused, carried as
// SessionSetHTMLFirstErrorData. The message says the same thing in prose; the
// reason is what a client branches on.
const (
	// SessionHTMLFirstStarted: the first message has been delivered, and the
	// agent was started with the guidance the session already has.
	SessionHTMLFirstStarted = "session_started"
	// SessionHTMLFirstWorkSession: the session runs a work item, whose sessions
	// are always ordinary chats.
	SessionHTMLFirstWorkSession = "work_session"
)

// SessionSetHTMLFirstErrorData is the data member of a refused
// session.set_html_first.
type SessionSetHTMLFirstErrorData struct {
	Reason string `json:"reason"`
}

type SessionSetModeParams struct {
	SessionID string       `json:"session_id"`
	Mode      session.Mode `json:"mode"`
}

// SessionForkParams asks for a new session holding this session's conversation
// up to the moment before one record of its history happened.
type SessionForkParams struct {
	SessionID string `json:"session_id"` // the session to fork
	// AnchorSeq is the seq of the message the user picked — the number the server
	// put on that record, in the replayed history or in the live notification that
	// delivered it, sent back unchanged.
	//
	// What the fork keeps is the server's to decide: an agent message is kept,
	// a message the user sent is not, because the fork returns to before they
	// sent it (see chat.Client.Fork). A client must not do that arithmetic
	// itself — the seq is an address the server handed out, not an index.
	// The cut need not be the end of a turn.
	AnchorSeq session.HistorySeq `json:"anchor_seq"`
	// Title names the new session. Empty copies the source's title.
	Title string `json:"title,omitempty"`
}

type SessionSetModelParams struct {
	SessionID string `json:"session_id"`
	// Model must be one of session.ModelsForAgent for the session's current
	// agent type, or "" to let the CLI pick.
	Model string `json:"model"`
}

// SessionModelsResult carries the selectable models of every agent type, keyed
// by agent type: switching a session's agent switches which list applies, so
// the UI needs them all.
type SessionModelsResult struct {
	Models map[session.AgentType][]session.AgentOption `json:"models"`
}

type SessionSetEffortParams struct {
	SessionID string `json:"session_id"`
	// Effort must be one of session.EffortsForAgent for the session's current
	// agent type, or "" to let the CLI keep its default.
	Effort string `json:"effort"`
}

// SessionEffortsResult carries the selectable effort levels of every agent
// type. An agent with no effort concept is absent from the map, which the UI
// reads as "nothing to offer" — the same as an empty list.
type SessionEffortsResult struct {
	Efforts map[session.AgentType][]session.AgentOption `json:"efforts"`
}

type SessionMarkReadParams struct {
	SessionID string `json:"session_id"`
}

// File namespace

type FileGetParams struct {
	Path string `json:"path"`
}

type FileGetResult struct {
	Type    string                `json:"type"` // "directory", "file" or "link"
	Entries []contents.Entry      `json:"entries,omitempty"`
	File    *contents.FileContent `json:"file,omitempty"`
	// Link is a symlink that cannot be followed (docs/symlinks.md#wire-format):
	// an answer, with no content, rather than an error.
	Link *contents.Entry `json:"link,omitempty"`
}

// AttachmentGetParams reads content a chat event references by id. See
// package attachments.
type AttachmentGetParams struct {
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
}

// AttachmentGetResult describes the content the same way file.get describes a
// file, so a client renders both with one code path.
type AttachmentGetResult struct {
	File *contents.FileContent `json:"file"`
}

// HTMLPageGetParams reads one page an agent drew in a session, by the id the
// page's tool_result record carries (html_page). See package htmlpage.
type HTMLPageGetParams struct {
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
}

// HTMLPageGetResult is the page whole. A page never changes once drawn, so
// there is nothing to subscribe to: a client may keep what it read.
type HTMLPageGetResult struct {
	Page htmlpage.Page `json:"page"`
}

type FileWriteParams struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// FileCreateParams creates an empty file or directory. Kept apart from
// FileWrite because creation must fail on an existing path where a write must
// not.
type FileCreateParams struct {
	Path string             `json:"path"`
	Type contents.EntryType `json:"type"`
}

type FileDeleteParams struct {
	Path string `json:"path"`
}

// FileRenameParams renames the entry at Path to NewName within the directory it
// already sits in. NewName is a bare name rather than a destination path
// because renaming is not moving; see contents.Rename.
type FileRenameParams struct {
	Path    string `json:"path"`
	NewName string `json:"new_name"`
}

// FileMoveParams moves the entry at Path into the existing directory
// Destination ("" for the work directory), keeping its name. The counterpart
// of FileRenameParams, which keeps the directory and changes the name; see
// contents.Move.
//
// Destination is a pointer so that leaving it out is refused rather than read
// as "": a client that forgot it would otherwise move the entry to the root.
type FileMoveParams struct {
	Path        string  `json:"path"`
	Destination *string `json:"destination"`
}

// FileMoveResult is the path the entry has after the move.
type FileMoveResult struct {
	Path string `json:"path"`
}

// Reasons a file.move is refused, carried as FileMoveErrorData. The message
// says the same thing in prose; the reason is what a client branches on.
const (
	FileMoveReasonInvalidPath         = "invalid_path"
	FileMoveReasonNotFound            = "not_found"
	FileMoveReasonDestinationNotFound = "destination_not_found"
	FileMoveReasonNotADirectory       = "not_a_directory"
	FileMoveReasonIntoItself          = "into_itself"
	FileMoveReasonExists              = "exists"
)

// FileMoveErrorData is the data member of every InvalidParams error file.move
// replies with.
type FileMoveErrorData struct {
	Reason string `json:"reason"`
}

type FileSearchParams struct {
	Query string `json:"query"`
	// Mode is "name" (default) or "content".
	Mode string `json:"mode"`
	// Path limits the search to a subdirectory of the work directory.
	Path string `json:"path"`
	// RespectGitignore defaults to true when omitted, so clients opt in to
	// searching ignored files rather than accidentally scanning build output.
	RespectGitignore *bool `json:"respect_gitignore"`
	MaxResults       int   `json:"max_results"`
}

// CodeFileSearchSuperseded answers a file.search that a later file.search on
// the same connection and worktree replaced: the newest search wins, and the
// ones still running when it arrives are stopped, their git and scanning work
// with them. Nothing failed — the client asked a newer question — so a client
// drops this reply rather than reporting it.
const CodeFileSearchSuperseded = -32015

// Git namespace

// Git diff watch (subscription for file-specific diff changes)

type GitDiffSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID             string `json:"id"`
	Path           string `json:"path"`
	Staged         bool   `json:"staged"`
	HideWhitespace bool   `json:"hide_whitespace"`
}

// GitDiffChangedParams is a git.diff.changed notification: the
// git.diff.subscribe result again, with the subscription it belongs to.
type GitDiffChangedParams struct {
	ID string `json:"id"`
	*git.DiffResult
}

// GitPathsParams is used for git.reset and git.discard operations.
type GitPathsParams struct {
	Paths []string `json:"paths"`
}

// GitAddParams is the params for git.add.
type GitAddParams struct {
	Paths []string `json:"paths"`
	// Resolve marks conflicted paths resolved by staging them (git.Resolve).
	// Without it a conflicted path is refused with CodeGitConflicted: a stage
	// chosen from a status older than the conflict would record its markers.
	Resolve bool `json:"resolve,omitempty"`
}

// GitCommitParams is the params for git.commit request.
type GitCommitParams struct {
	Message string `json:"message"`
	// Amend replaces the previous commit rather than adding one.
	Amend bool `json:"amend"`
}

// GitCommitDraftParams is the params for git.commit.draft.
type GitCommitDraftParams struct {
	// DraftID is the client's name for this draft, which
	// git.commit.draft.cancel names it by. Never reused on a connection: a
	// cancel that arrives after its draft ended is kept (see commitDrafts), and
	// would stop a later draft under the same id.
	DraftID string `json:"draft_id"`
	// AgentType, Model and Effort are the engine that writes the draft. The
	// server does not pick one: the client knows which CLI the user is working
	// with. They are validated as a session's are (session.ValidateEngine);
	// empty Model and Effort let the CLI decide.
	AgentType session.AgentType `json:"agent_type"`
	Model     string            `json:"model,omitempty"`
	Effort    string            `json:"effort,omitempty"`
	// Amend drafts the message of the commit that would replace HEAD, so the
	// change described is HEAD's own plus whatever is staged.
	Amend bool `json:"amend"`
}

// GitCommitDraftResult is the result of git.commit.draft.
type GitCommitDraftResult struct {
	Message string `json:"message"`
}

// GitCommitDraftCancelParams is the params for git.commit.draft.cancel.
type GitCommitDraftCancelParams struct {
	DraftID string `json:"draft_id"`
}

// CodeCommitDraftFailed answers a git.commit.draft that produced no message;
// CommitDraftFailedData says why. The message says it in English, with the
// CLI's own words where there are any; the reason is what a client picks its
// own copy by.
const CodeCommitDraftFailed = -32004

// Reasons of a CodeCommitDraftFailed error.
const (
	// CommitDraftNothingStaged: the index matches HEAD and this is no amend.
	CommitDraftNothingStaged = "nothing_staged"
	// CommitDraftCLINotFound: the CLI is not installed where the server can
	// see it.
	CommitDraftCLINotFound = "cli_not_found"
	// CommitDraftAuthFailed: the CLI is not signed in, or its sign-in expired.
	CommitDraftAuthFailed = "auth_failed"
	// CommitDraftTimeout: no answer within commitdraft.Timeout.
	CommitDraftTimeout = "timeout"
	// CommitDraftCancelled: git.commit.draft.cancel stopped it, or the
	// connection closed.
	CommitDraftCancelled = "cancelled"
	// CommitDraftToolUse: the model called a tool, so the run was stopped and
	// its answer discarded.
	CommitDraftToolUse = "tool_use"
	// CommitDraftEmpty: the CLI finished with an empty message.
	CommitDraftEmpty = "empty"
	// CommitDraftFailed: the CLI ran and ended without a message; the error
	// message carries what it said.
	CommitDraftFailed = "failed"
)

// CommitDraftFailedData is the data member of a CodeCommitDraftFailed error.
type CommitDraftFailedData struct {
	Reason string `json:"reason"`
}

// GitHunkParams is the params for git.hunk.stage and git.hunk.unstage. The
// hunk is one of the hunk_ids of the path's diff on the side the method takes
// it from: the unstaged diff for stage, the staged one for unstage.
type GitHunkParams struct {
	Path   string `json:"path"`
	HunkID string `json:"hunk_id"`
}

// GitLogParams is the params for git.log request; the result is a
// git.HistoryPage.
type GitLogParams struct {
	// Scope is "current" (the default), "all", "mainline" or "branch"
	// (git.HistoryScope). A later page is asked with the same Scope, Branch,
	// Query and Path as the first: the cursor holds where the scope started,
	// not how it walks.
	Scope string `json:"scope,omitempty"`
	// Branch is what scope "branch" lists against the default branch, as the
	// branch list names it: BranchInfo.Name or RemoteBranch.Ref
	// (git.HistoryQuery.Branch). Required with that scope, refused with any
	// other.
	Branch string `json:"branch,omitempty"`
	Query  string `json:"query,omitempty"` // in the commit message
	Path   string `json:"path,omitempty"`  // touched by the commit
	Limit  int    `json:"limit,omitempty"` // default 50, at most 200
	// Cursor is the previous page's next, sent back as received.
	Cursor *git.HistoryCursor `json:"cursor,omitempty"`
}

// GitShowParams is the params for git.show request.
type GitShowParams struct {
	Hash string `json:"hash"`
}

// GitShowDiffParams is the params for git.show.diff request.
type GitShowDiffParams struct {
	Hash           string `json:"hash"`
	Path           string `json:"path"`
	HideWhitespace bool   `json:"hide_whitespace"`
}

// GitShowFileParams is the params for git.show.file request.
type GitShowFileParams struct {
	Hash string `json:"hash"`
	Path string `json:"path"`
}

// GitCheckoutParams is the params for git.checkout request.
type GitCheckoutParams struct {
	Branch string `json:"branch"`
}

// GitBranchCreateParams is the params for git.branch.create request.
type GitBranchCreateParams struct {
	Name string `json:"name"`
	// Start is the commit to branch from, the current HEAD when empty.
	Start string `json:"start,omitempty"`
}

// GitBranchInspectParams is the params for git.branch.inspect; the result is
// a git.BranchInspection.
type GitBranchInspectParams struct {
	Name string `json:"name"`
}

// GitBranchDeleteParams is the params for git.branch.delete.
type GitBranchDeleteParams struct {
	Name string `json:"name"`
	// Tip is git.branch.inspect's full hash: the delete is refused with
	// CodeGitBranchChanged if the branch points anywhere else.
	Tip string `json:"tip"`
}

// CodeGitBranchChanged answers a git.branch.delete whose branch no longer
// points at the tip the user confirmed (git.ErrBranchChanged) — something
// committed to it or reset it since the inspect — and a git.branch.inspect or
// git.branch.delete whose branch no longer exists (git.ErrBranchNotFound).
// Nothing was deleted. A moved branch is inspected again rather than retried;
// a gone one leaves nothing to inspect.
const CodeGitBranchChanged = -32009

// GitBranchChangedData is the data member of a CodeGitBranchChanged error.
type GitBranchChangedData struct {
	// Gone is true when the branch no longer exists, rather than having moved.
	Gone bool `json:"gone"`
}

// CodeGitBranchCheckedOut answers a git.branch.delete of the current branch
// or of a branch another worktree has checked out (git.BranchCheckedOutError).
// Nothing was deleted.
const CodeGitBranchCheckedOut = -32010

// GitBranchCheckedOutData is the data member of a CodeGitBranchCheckedOut
// error.
type GitBranchCheckedOutData struct {
	// Worktree labels the worktree holding the branch, as git.branches does;
	// empty when it is this worktree's current branch.
	Worktree string `json:"worktree"`
}

// GitPullResult is the result of git.pull request.
type GitPullResult struct {
	// Commits is how many the fast-forward brought in, measured by the server:
	// pull fetches first, so the panel's behind count can be out of date.
	Commits int `json:"commits"`
}

// GitPushParams is the params for git.push request.
type GitPushParams struct {
	// Force pushes with --force-with-lease. The UI offers it only where a plain
	// push cannot succeed, behind a confirmation.
	Force bool `json:"force"`
}

// CodeGitBusy answers a git request refused because another git operation is
// already running in the same worktree (git.BusyError). It is not an internal
// error: nothing failed, the request was never started, and repeating it once
// the named operation ends will work.
//
// The value is in JSON-RPC's implementation-defined range (-32000 to -32099),
// avoiding -32000 itself because that is where libraries put their own
// unspecified "server error". A code of its own, rather than a message a client
// would have to pattern-match, is what lets the panel say which operation to
// wait for in the user's language.
const CodeGitBusy = -32001

// CodeNotGitRepo answers a request that needs git in a project that is not a
// git repository. Like CodeGitBusy nothing was attempted; unlike it, repeating
// the request only helps once the repository exists, which the client learns
// from worktree.changed.
const CodeNotGitRepo = -32002

// CodeGitHunkStale answers git.hunk.stage or git.hunk.unstage when the hunk it
// names is no longer in the file's current diff (git.ErrHunkStale): the file
// changed after the client read the diff. Nothing was written; the client
// rereads the diff and lets the user pick again, rather than retrying.
const CodeGitHunkStale = -32005

// GitBusyData is the data member of a CodeGitBusy error.
type GitBusyData struct {
	// Operation is what holds the worktree, in git.BusyError's vocabulary:
	// "stage", "unstage", "discard", "commit", "checkout", "branch-create",
	// "branch-delete", "fetch", "pull", "push", "abort".
	Operation string `json:"operation"`
}

// GitAbortParams is the params for git.abort.
type GitAbortParams struct {
	// Kind is the operation the user confirmed abandoning, as git.status
	// reported it: "merge", "rebase", "cherry-pick" or "revert".
	Kind string `json:"kind"`
}

// GitAbortResult is the result of git.abort.
type GitAbortResult struct {
	// HeadKept is true when git ended the operation but left the branch where
	// it was rather than moving it back: commits were made on it during a
	// sequence of picks or reverts (git.Abort). The client has to say so — the
	// user confirmed losing that work, and it is still there.
	HeadKept bool `json:"head_kept"`
}

// CodeGitOperationChanged answers a git.abort whose operation is no longer the
// one in progress (git.OperationChangedError): it was finished or aborted
// elsewhere, or another one started, since the user confirmed. Nothing ran —
// whatever is in progress now is not what the user agreed to lose.
const CodeGitOperationChanged = -32008

// GitOperationChangedData is the data member of a CodeGitOperationChanged
// error.
type GitOperationChangedData struct {
	// Current is the operation in progress now, empty when there is none.
	Current string `json:"current"`
}

// CodeGitOperationInProgress answers a write refused because the repository is
// in the middle of a merge, rebase, cherry-pick or revert that the write would
// finish or derail (git.OperationInProgressError): commit, checkout, branch
// create, branch delete, pull. Nothing ran; it works again once the operation
// is finished or aborted.
const CodeGitOperationInProgress = -32006

// GitOperationInProgressData is the data member of a
// CodeGitOperationInProgress error.
type GitOperationInProgressData struct {
	// Kind is the operation in the way: "merge", "rebase", "cherry-pick" or
	// "revert".
	Kind string `json:"kind"`
}

// CodeGitConflicted answers a git.add (without resolve), git.reset,
// git.hunk.stage, git.hunk.unstage or git.discard naming paths with unresolved
// conflicts (git.ConflictedPathsError). Nothing ran, the other paths included.
const CodeGitConflicted = -32007

// GitConflictedData is the data member of a CodeGitConflicted error.
type GitConflictedData struct {
	// Action is the refused write: "stage", "unstage" or "discard".
	Action string `json:"action"`
	// Paths are the refused paths, as the request named them.
	Paths []string `json:"paths"`
}

// Command namespace

type CommandListResult struct {
	Commands []command.Command `json:"commands"`
}

// FS namespace

type FSSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID   string `json:"id"`
	Path string `json:"path"`
}

// Session list watch (subscription for session list changes)

// SessionListItem is one row of the session list: what drawing a row needs, and
// nothing more.
//
// The rest of a session's metadata — mode, agent type, model, effort, activated,
// CreatedAt — is reported by session.detail.subscribe, for the one session a
// client has open. It is not here because the list goes to every subscriber on
// every change, and a model chosen in one session is not news to a client
// reading another.
//
// Three fields appear on both sides, and none of them can drift: Turn and
// ForkedFrom are both read straight off the stored SessionMeta, so the list and
// the detail are two narrowings of one record rather than two accounts of it,
// and WorkID is resolved on both sides from work.Work.SessionID, which is the
// relation itself.
type SessionListItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// WorkID names the work item this session runs, absent for a plain chat
	// session. It is the row's link to the work page, and the only thing that
	// tells a client the session belongs to work at all.
	//
	// Derived, never stored: work.Work.SessionID is the relation, and a copy of
	// it on the session would be a second one — left behind by every rollback
	// and every deletion that missed it.
	//
	// SessionDetail carries the same field, for the session a client has open,
	// which under the "hide task sessions" filter has no row here to read.
	WorkID string `json:"work_id,omitempty"`
	// Watching is how many active stories this session watches and would be
	// woken by (work.WatchedBySession). Zero is absent. Derived from the
	// stories' own Watcher for the reason WorkID is, and counted here rather
	// than by the client because a client holding a paged work list cannot
	// count what it was never sent (docs/lifecycle-ui.md §1.2). It is the third
	// input of the session's activity, beside the turn and its work's wait.
	Watching int `json:"watching,omitempty"`
	// UpdatedAt is the row's subtitle, and what the list is ordered by.
	UpdatedAt time.Time `json:"updated_at"`
	// Turn is what the session is doing, whole: the client derives everything a
	// row draws from it (web/src/lib/activity.ts). It replaced a process state
	// and a needs_input flag, which were two lossy views of this one value —
	// and, being volatile process state, arrived on their own schedule. This one
	// is persisted with the session, so a row is drawn the same whether or not a
	// process exists.
	Turn Turn `json:"turn"`
	// UnansweredQuestions is how many questions this session is waiting on
	// answers to. It is `len(turn.unanswered)` and nothing else — derived here,
	// at the one place a row is built, so it cannot drift from the list it
	// counts.
	//
	// It is spelled out rather than left to the client because a row only ever
	// needs the number: it draws a glyph and a count beside the activity
	// indicator, and every surface that does that should be reading one field
	// rather than measuring an array it otherwise ignores. Work rows, which
	// carry no turn at all, have the same field for the same reason
	// (WorkListItem.UnansweredQuestions).
	UnansweredQuestions int                 `json:"unanswered_questions,omitempty"`
	Unread              bool                `json:"unread"`
	ForkedFrom          *session.ForkOrigin `json:"forked_from,omitempty"`
	// HTMLFirst is session.SessionMeta.HTMLFirst, on the row because the row
	// draws it (docs/html-first-session-ui.md §3).
	HTMLFirst bool `json:"html_first,omitempty"`
	// PermissionReviewerOf is session.SessionMeta.PermissionReviewerOf: the main
	// session this row reviews permission requests for, absent on every other
	// row. Unlike WorkID it is stored on the session, because it is fixed at the
	// reviewer's birth and has no other record to be derived from.
	PermissionReviewerOf string `json:"permission_reviewer_of,omitempty"`
	// HelperFor is session.SessionMeta.HelperFor: the feature whose call to an
	// AI CLI this row records, absent on every other row. Stored on the
	// session for the reviewer's reason.
	HelperFor string `json:"helper_for,omitempty"`
}

// Turn is session.TurnState as a client receives it: the instant the open turn
// began swapped for how long it has been open as of sending. A reading rather
// than a timestamp because the client counts on from when it received it, so
// the tail line's clock (docs/turn-progress-ui.md §2.3) never depends on the
// phone's clock agreeing with the server's.
//
// Every wire type that carries a turn carries this one, which is what makes
// "derived at send time" hold on every path rather than on the ones that
// remembered to.
type Turn struct {
	session.TurnState
	// OpenElapsedMs is absent while no turn is open.
	OpenElapsedMs *int64 `json:"open_elapsed_ms,omitempty"`
}

// NewTurn takes the reading. now is the server's clock at the moment the value
// is built, which is the moment it is sent: every caller builds one for a
// message it is about to write.
func NewTurn(state session.TurnState, now time.Time) Turn {
	t := Turn{TurnState: state}
	if state.Open && !state.OpenedAt.IsZero() {
		elapsed := max(now.Sub(state.OpenedAt).Milliseconds(), 0)
		t.OpenElapsedMs = &elapsed
	}
	return t
}

// SessionWork is everything a session's wire forms take from the work layer:
// the work item it runs, and the stories it watches. Neither is stored on the
// session — each is a field of the work records, inverted — so it is resolved
// beside the session and handed to the constructors below. See
// watch.SessionListWatcher.
type SessionWork struct {
	// WorkID is the work item the session runs, empty for a plain chat session.
	WorkID string
	// Watched are the active stories the session watches and would be woken
	// by (work.WatchedBySession), in listing order.
	Watched []WatchedStory
}

// WatchedStory is one story a session watches, as much of it as a list of them
// draws and links to. The rest is on work.detail.
type WatchedStory struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// NewSessionWork builds a session's relation to the work layer from the work
// item it runs and the stories it watches (work.WatchedBySession).
func NewSessionWork(workID string, watched []work.Work) SessionWork {
	sw := SessionWork{WorkID: workID}
	for _, story := range watched {
		sw.Watched = append(sw.Watched, WatchedStory{ID: story.ID, Title: story.Title})
	}
	return sw
}

// SessionWorkBySession inverts a whole work list into each session's relation
// to it, for the readers that build a whole list of rows and would otherwise
// read the work store once per row. A session missing from the map belongs to
// no work and watches nothing.
func SessionWorkBySession(works []work.Work) map[string]SessionWork {
	workIDs := work.IDsBySession(works)
	watched := work.WatchedBySession(works)
	index := make(map[string]SessionWork, len(workIDs)+len(watched))
	for sessionID, workID := range workIDs {
		index[sessionID] = NewSessionWork(workID, watched[sessionID])
	}
	for sessionID, stories := range watched {
		if _, done := index[sessionID]; !done {
			index[sessionID] = NewSessionWork("", stories)
		}
	}
	return index
}

// NewSessionListItem builds the row for a session. Every producer of a row goes
// through here so that narrowing SessionMeta down to a row is decided in one
// place.
//
// The relation to the work layer is passed in rather than looked up here
// because resolving it reads the work store — see watch.SessionListWatcher.
func NewSessionListItem(meta session.SessionMeta, sw SessionWork) SessionListItem {
	return SessionListItem{
		ID:                   meta.ID,
		WorkID:               sw.WorkID,
		Watching:             len(sw.Watched),
		Title:                meta.Title,
		UpdatedAt:            meta.UpdatedAt,
		Turn:                 NewTurn(meta.Turn, time.Now()),
		UnansweredQuestions:  len(meta.Turn.Unanswered),
		Unread:               meta.Unread,
		ForkedFrom:           meta.ForkedFrom,
		HTMLFirst:            meta.HTMLFirst,
		PermissionReviewerOf: meta.PermissionReviewerOf,
		HelperFor:            meta.HelperFor,
	}
}

// Cursor is this row's position in the list's sort order, and what a client
// hands back to ask for the rows after it. The row and the session it was built
// from produce the same cursor, because both read the same two fields.
func (i SessionListItem) Cursor() session.ListCursor {
	return session.ListCursor{UpdatedAt: i.UpdatedAt, ID: i.ID}
}

// SessionListSubscribeParams is a session list subscription, plus the narrowing
// that holds for as long as it lives: the snapshot it returns and every
// notification it is sent afterwards obey the same filter.
type SessionListSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID string `json:"id"`
	// ExcludeWorkSessions drops every session that belongs to a work item.
	//
	// The filter is the server's because a client cannot do it: deciding it
	// client-side means holding the whole work list, which makes the session
	// list wrong for as long as that list is incomplete — and a paged work list
	// is never complete.
	//
	// Absent means "send everything", which is what this list always was.
	ExcludeWorkSessions bool `json:"exclude_work_sessions,omitempty"`
	// ExcludePermissionReviewerSessions drops every permission reviewer session
	// (SessionListItem.PermissionReviewerOf). It is the server's for the same
	// reason as ExcludeWorkSessions: the unread badge rides on every
	// notification and is over the whole list, which only the server holds.
	ExcludePermissionReviewerSessions bool `json:"exclude_permission_reviewer_sessions,omitempty"`
	// ExcludeHelperSessions drops every helper session
	// (SessionListItem.HelperFor), for the same reason.
	ExcludeHelperSessions bool `json:"exclude_helper_sessions,omitempty"`
}

// SessionListSubscribeResult is the first page of the list, plus the two facts
// a page cannot be asked for: where it ends, and whether anything outside it is
// unread.
type SessionListSubscribeResult struct {
	Sessions []SessionListItem `json:"sessions"`
	// NextCursor is the position to ask for the next page from, and is empty
	// when there is no next page. Opaque: hand it back unread
	// (session.ListCursor).
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more,omitempty"`
	// HasUnread is over the whole list, narrowed by the same filter, and never
	// over the page. The sidebar's tab badge is an "is there any", so deriving
	// it from a page is not a smaller answer but a wrong one — a list that has
	// simply not been read that far telling the user there is nothing waiting
	// (docs/list-paging-ui.md §2.1).
	HasUnread bool `json:"has_unread"`
}

// SessionListPageParams asks for the rows after the one the client can see at
// the bottom of what it has.
//
// It names a subscription rather than repeating its narrowing: a page fetched
// under a different filter from the snapshot is a page of a different list, and
// the filter is already held for the life of the subscription
// (SessionListSubscribeParams.ExcludeWorkSessions).
type SessionListPageParams struct {
	// ID is the subscription to page, as returned to the client by its own
	// subscribe call.
	ID string `json:"id"`
	// Cursor is what the previous page reported as NextCursor. Empty asks for
	// the first page again.
	Cursor string `json:"cursor,omitempty"`
	// Limit is the page size; zero takes the server's default and anything
	// above its cap is clamped (session.ClampListLimit).
	Limit int `json:"limit,omitempty"`
}

type SessionListPageResult struct {
	Sessions   []SessionListItem `json:"sessions"`
	NextCursor string            `json:"next_cursor,omitempty"`
	HasMore    bool              `json:"has_more,omitempty"`
}

// Session detail watch (subscription for a single session's metadata)

type SessionDetailSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
}

// SessionDetail is the whole of one session's stored metadata plus the one
// thing that is not stored on it: the work item it runs.
//
// Embedded rather than copied field by field, so that a field added to
// SessionMeta reaches the client without being listed again here — the detail
// is deliberately everything the list narrows away, and a narrowing here would
// leave a session's own settings with no subscription that carries them.
type SessionDetail struct {
	session.SessionMeta
	// Turn shadows SessionMeta.Turn with its wire form; see Turn.
	Turn Turn `json:"turn"`
	// WorkID names the work item this session runs, absent for a plain chat
	// session. Same field, same source and same rule as SessionListItem.WorkID:
	// derived from work.Work.SessionID, never stored on the session.
	//
	// It is on both because the list and the detail answer for different
	// sessions: the sidebar's filter hides exactly the work sessions, so the one
	// session whose work id a client most needs — the open one — is the one with
	// no row to read it off.
	WorkID string `json:"work_id,omitempty"`
	// Watching is SessionListItem.Watching, on the detail for the reason WorkID
	// is on both.
	Watching int `json:"watching,omitempty"`
	// WatchedStories are the stories Watching counts, for the one session a
	// client has open: the chat that says it is watching is the surface that
	// lists what. A row has no room to list them and is sent the count alone.
	WatchedStories []WatchedStory `json:"watched_stories,omitempty"`
}

func NewSessionDetail(meta session.SessionMeta, sw SessionWork) SessionDetail {
	return SessionDetail{
		SessionMeta:    meta,
		Turn:           NewTurn(meta.Turn, time.Now()),
		WorkID:         sw.WorkID,
		Watching:       len(sw.Watched),
		WatchedStories: sw.Watched,
	}
}

type SessionDetailSubscribeResult struct {
	Session SessionDetail `json:"session"`
}

// Chat messages watch (subscription for chat messages)

type ChatMessagesSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	// Limit is the page's budget, in history records: the newest items come
	// back until the records that went into them reach it, and an item is
	// never split (projection.Projection.Page). Zero asks for
	// projection.DefaultPageSize; anything above projection.MaxPageSize is
	// clamped to it.
	Limit int `json:"limit,omitempty"`
	// Resume asks to continue a copy of the transcript the client already
	// holds instead of starting over from the newest page. Absent asks for
	// the page.
	Resume *ChatResume `json:"resume,omitempty"`
}

// ChatResume is the copy of a transcript a re-subscribing client holds: how
// a reconnect keeps the pages the user had scrolled back through.
type ChatResume struct {
	// ServerInstance is AuthResult.ServerInstance of the connection the copy
	// was read over. A seq is an address only within one server instance
	// (see there), so one from another is answered with a page.
	ServerInstance string `json:"server_instance"`
	// AfterSeq is the through_seq of the last page or update the client
	// applied: the copy holds everything up to it.
	AfterSeq session.HistorySeq `json:"after_seq"`
}

// ChatDelivery is which of its two starts a chat subscription was given.
type ChatDelivery string

const (
	// ChatDeliverySnapshot: the reply is the newest page. Whatever the
	// client held is replaced by it, older pages included — they are fetched
	// again with chat.messages.history.
	ChatDeliverySnapshot ChatDelivery = "snapshot"
	// ChatDeliveryResume: the reply is an update (Update) to the copy the
	// client named in ChatResume, which it keeps.
	ChatDeliveryResume ChatDelivery = "resume"
)

type ChatMessagesSubscribeResult struct {
	// Delivery says which of Page and Update the reply carries. A client that
	// asked to resume is given a snapshot when the server instance is not
	// the one it named, or when what it missed cannot be answered as an
	// update (projection.ErrResumeUnavailable); it is never refused for it.
	Delivery ChatDelivery `json:"delivery"`
	// Page, for a snapshot, is the newest page of the session's transcript —
	// its turns and items, each complete as it stands now — with the cursor
	// for the page before it and the session's current plan. Earlier pages
	// are fetched with chat.messages.history. Its through_seq is the newest
	// record the page holds: a notification for a record at or before it is
	// already in the page. Its fields are the reply's own, as they were
	// before resuming existed.
	*projection.Page
	// Update, for a resume, is everything the records after
	// ChatResume.AfterSeq changed (projection.Projection.Since), applied as a
	// chat.update is. Its through_seq plays the page's part for the
	// notifications that follow. Items it names that the client never paged
	// in are dropped like an update's are: the page that holds them will
	// bring them as they stand.
	Update *projection.Update `json:"update,omitempty"`
	// Turn is what the session is doing at the moment of subscribing. The
	// transcript's own subscription reports it because the transcript is what it
	// governs: a turn that is not running is what tells the client that every
	// message still streaming has stopped, which is the only thing that closes
	// out a transcript whose server died mid-stream (docs/lifecycle-ui.md §2.4).
	Turn Turn `json:"turn"`
	// Streams is what is still being generated as of the subscription, and
	// replaces whatever the client held of it on a resume too: text
	// that will become an item once it is over, and what calls still in
	// flight have said about themselves. Live state, never recorded
	// (agent.LiveEvent), so a client that subscribes mid-run — on a phone the
	// normal case — would otherwise have missed it. The subscription's
	// chat.delta notifications continue exactly from here: none of what is in
	// Streams is sent again, and nothing sent after is in it.
	Streams ChatStreams `json:"streams"`
	// ServerTime is the server's clock as the reply was built, so a client can
	// count a call still running in the page from its started_at (see
	// agent.ObserveAt) without trusting its own clock to agree
	// with the server's: elapsed is ServerTime minus observed_at, plus however
	// long ago the client received this reply. The same rule as Turn's reading.
	ServerTime time.Time `json:"server_time"`
}

// ChatStreams is a session's live streams (watch.ChatMessagesWatcher): what
// chat.delta notifications have said since each stream began.
type ChatStreams struct {
	// Thinking is the main agent's thinking while it is under way, before the
	// thinking item that records it; nil when it is not thinking. Never a
	// subagent's, whose run is where its work is described.
	Thinking *ThinkingStream `json:"thinking,omitempty"`
	// Tools are the calls still in flight that have said something about
	// themselves, by tool_use_id: the tool item each extends.
	Tools map[string]ToolStream `json:"tools,omitempty"`
}

// ThinkingStream is thinking so far; see agent.ThinkingDeltaEvent. Both empty
// is the agent thinking with no text to show (Claude, or Codex before its
// first words).
type ThinkingStream struct {
	Content       string `json:"content,omitempty"`
	FullReasoning string `json:"full_reasoning,omitempty"`
}

// ToolStream is what a call in flight has said so far; see
// agent.ToolActivityEvent.
type ToolStream struct {
	// Activity is the call's newest one-line account of what it is doing.
	Activity string `json:"activity,omitempty"`
	// Output is what it has printed so far, for the engines that stream it.
	Output string `json:"output,omitempty"`
	// OutputTruncated says Output is only the tail of what it printed: a
	// stream is kept up to a bound, and the whole output arrives with the
	// call's result.
	OutputTruncated bool `json:"output_truncated,omitempty"`
	// SubagentProgress is how far the subagent the call runs has come.
	SubagentProgress *agent.SubagentProgress `json:"subagent_progress,omitempty"`
	// WorkflowProgress is how every agent of the workflow run the call launched
	// stands. The agents' phases are items of their own
	// (projection.WorkflowPhaseItem).
	WorkflowProgress *agent.WorkflowProgress `json:"workflow_progress,omitempty"`
}

// ChatMessagesHistoryParams asks for the page of the transcript older than one
// the client already holds. It needs no subscription. Its items are complete
// as they stand when it is cut, which for an item still changing — a
// backgrounded call, a question still open — is newer than what the client was
// told when it subscribed: the subscription's notifications say what changed
// after that.
type ChatMessagesHistoryParams struct {
	SessionID string `json:"session_id"`
	// BeforeSeq is exclusive: the reply holds the items immediately older than
	// the item it names. It must be a cursor the server handed out
	// (next_before_seq) — a client cannot derive one, because an item's place
	// is its first record's, and one in no file carries no seq at all. Zero
	// asks for the newest page.
	BeforeSeq session.HistorySeq `json:"before_seq,omitempty"`
	// Limit follows ChatMessagesSubscribeParams.Limit.
	Limit int `json:"limit,omitempty"`
}

type ChatMessagesHistoryResult struct {
	// Page is the page, oldest item first. Its turns are empty when BeforeSeq
	// already named the first item of the session.
	projection.Page
	// ServerTime follows ChatMessagesSubscribeResult.ServerTime: a call can
	// still be running when its item has fallen onto an older page — a long
	// subagent run pushes it there.
	ServerTime time.Time `json:"server_time"`
}

// WorkflowAgentReadParams asks for one part of the record the CLI keeps of a
// workflow agent's work: with neither cursor the newest, with one of them what
// comes before or after it. The agent is named by what the client has of it, and
// which file that is is the server's to say.
type WorkflowAgentReadParams struct {
	SessionID string `json:"session_id"`
	// ToolUseID is the call that launched the run, and Index the agent in it
	// (agent.WorkflowAgent.Index).
	ToolUseID string `json:"tool_use_id"`
	Index     int    `json:"index"`
	// RecordID is the record the cursor is from, and goes with every cursor: an
	// agent tried again may go on in another record, where it means nothing.
	RecordID string `json:"record_id,omitempty"`
	// Before and After are cursors the server handed out. At most one is set.
	Before *int64 `json:"before,omitempty"`
	After  *int64 `json:"after,omitempty"`
	// Limit is in messages of the record; zero is 50, and more than 200 is 200.
	// It is a guide: a part can hold more, so as not to part a call from its
	// result, or fewer.
	Limit int `json:"limit,omitempty"`
}

// WorkflowAgentRecordStatus says whether there was something to read, and why
// not.
type WorkflowAgentRecordStatus string

const (
	WorkflowAgentRecordOK WorkflowAgentRecordStatus = "ok"
	// WorkflowAgentRecordPending is an agent at work with nothing written yet.
	WorkflowAgentRecordPending WorkflowAgentRecordStatus = "pending"
	// WorkflowAgentRecordEmpty is an agent that ended with nothing written.
	WorkflowAgentRecordEmpty WorkflowAgentRecordStatus = "empty"
	// WorkflowAgentRecordNone is an agent no record can be named for: it has not
	// started, it was recorded before Pockode kept agents' ids, or the receipt
	// that says where its run keeps them was never recorded.
	WorkflowAgentRecordNone WorkflowAgentRecordStatus = "none"
	// WorkflowAgentRecordGone is a record that is not on this machine any more,
	// also when it went away while the agent runs and the client follows it.
	WorkflowAgentRecordGone WorkflowAgentRecordStatus = "gone"
	// WorkflowAgentRecordUnknownFormat is a record with lines, none of which
	// this version can read.
	WorkflowAgentRecordUnknownFormat WorkflowAgentRecordStatus = "unknown_format"
	// WorkflowAgentRecordUnreadable is a file that could not be read, or that
	// was refused; Reason says which.
	WorkflowAgentRecordUnreadable WorkflowAgentRecordStatus = "unreadable"
	// WorkflowAgentRecordSuperseded is a cursor from another record than the one
	// the agent has now, which RecordID names.
	WorkflowAgentRecordSuperseded WorkflowAgentRecordStatus = "superseded"
	// WorkflowAgentRecordNotImage is what was asked for as an image and holds
	// something else. Only workflow_agent.image answers it.
	WorkflowAgentRecordNotImage WorkflowAgentRecordStatus = "not_image"
)

// WorkflowAgentReadResult is one part of a workflow agent's record.
type WorkflowAgentReadResult struct {
	Status WorkflowAgentRecordStatus `json:"status"`
	// Reason is why, for an unreadable record.
	Reason string `json:"reason,omitempty"`
	// RecordID is the record this is from (agent.WorkflowAgent.AgentID).
	RecordID string `json:"record_id,omitempty"`
	// Ended says the agent had been reported ended before the record was read.
	// Nothing more is to come once HasNewer is false, but for the agent's last
	// line: the CLI writes that a moment after its report, so a client that saw
	// the agent at work reads once more half a second later.
	Ended bool `json:"ended,omitempty"`
	// Items are oldest first, with ids that are the record's own: they grow along
	// it, and an item that comes again replaces the one of its id. None has a
	// seq. Never null.
	Items []projection.PageItem `json:"items"`
	// Prompt is what the agent was asked, sent with the part that has the
	// record's beginning.
	Prompt string `json:"prompt,omitempty"`
	// HasMore says there is something older, and Before is the cursor for it.
	// Not set in the answer to After, which says nothing about older parts.
	HasMore bool   `json:"has_more,omitempty"`
	Before  *int64 `json:"before,omitempty"`
	// After is the cursor for what comes next, and HasNewer says some of it is
	// there already. Not set in the answer to Before.
	After    *int64 `json:"after,omitempty"`
	HasNewer bool   `json:"has_newer,omitempty"`
	// ServerTime follows ChatMessagesSubscribeResult.ServerTime.
	ServerTime time.Time `json:"server_time"`
}

// WorkflowAgentImageParams asks for one image of a workflow agent's record,
// which workflow_agent.read describes and does not send.
type WorkflowAgentImageParams struct {
	SessionID string `json:"session_id"`
	// ToolUseID and Index name the agent as in WorkflowAgentReadParams.
	ToolUseID string `json:"tool_use_id"`
	Index     int    `json:"index"`
	// RecordID is the record the image was described in, and Image its name
	// there (agent.FileBlock.RecordImage).
	RecordID string `json:"record_id"`
	Image    string `json:"image"`
}

// WorkflowAgentImageResult is one image, by now an attachment of the session:
// File is what attachment.get answers for AttachmentID. Both are set only with
// WorkflowAgentRecordOK.
type WorkflowAgentImageResult struct {
	Status WorkflowAgentRecordStatus `json:"status"`
	// Reason is why, for an unreadable record.
	Reason       string                `json:"reason,omitempty"`
	AttachmentID string                `json:"attachment_id,omitempty"`
	File         *contents.FileContent `json:"file,omitempty"`
}

// Worktree namespace

type WorktreeInfo struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	IsMain bool   `json:"is_main"`
}

// SetupHookSkip tells the client that the worktree setup hook does not run on
// this machine, and why. Absent means it runs.
type SetupHookSkip struct {
	Reason string `json:"reason"`
	Hint   string `json:"hint"`
}

type WorktreeListResult struct {
	// IsGitRepo is false when the project directory is not inside a git
	// repository (or git cannot be run there). Worktrees then holds only main,
	// and every git.* request and worktree create/delete is refused with
	// CodeNotGitRepo.
	IsGitRepo bool           `json:"is_git_repo"`
	Worktrees []WorktreeInfo `json:"worktrees"`
	// SetupHookSkip is set when creating a worktree *would* skip the hook, so
	// the client can say so before the user creates one.
	SetupHookSkip *SetupHookSkip `json:"setup_hook_skip,omitempty"`
}

// WorktreeSubscribeResult is the state worktree.changed later reports changes
// to.
type WorktreeSubscribeResult struct {
	IsGitRepo bool `json:"is_git_repo"`
}

type WorktreeCreateParams struct {
	Name       string `json:"name"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch,omitempty"`
}

type WorktreeCreateResult struct {
	Worktree WorktreeInfo `json:"worktree"`
	// SetupHookSkip is set when this worktree was created but its setup hook
	// did not run. Creation still succeeded, so this cannot be an RPC error.
	SetupHookSkip *SetupHookSkip `json:"setup_hook_skip,omitempty"`
}

type WorktreeDeleteParams struct {
	Name string `json:"name"`
}

// WorktreeDeletedParams is sent to clients when a worktree they are connected to is deleted.
type WorktreeDeletedParams struct {
	Name string `json:"name"`
}

// WorktreeSwitchParams is the params for the worktree.switch request.
type WorktreeSwitchParams struct {
	Name string `json:"name"` // empty = main worktree
}

// WorktreeSwitchResult is the result of the worktree.switch request.
type WorktreeSwitchResult struct {
	WorkDir      string `json:"work_dir"`
	WorktreeName string `json:"worktree_name"`
}

// Server → Client (used in tests for notification parsing)

type PermissionRequestParams struct {
	SessionID             string                   `json:"session_id"`
	RequestID             string                   `json:"request_id"`
	ToolName              string                   `json:"tool_name"`
	ToolInput             json.RawMessage          `json:"tool_input"`
	ToolUseID             string                   `json:"tool_use_id"`
	PermissionSuggestions []agent.PermissionUpdate `json:"permission_suggestions,omitempty"`
}

// Agent namespace

// AgentInfo describes one registered agent type: what the server knows about it
// that a client cannot work out from its name.
type AgentInfo struct {
	Type session.AgentType `json:"type"`
	// ForkSupport is the agent's own declaration of whether it can follow a fork
	// of a conversation, and from where, sent so that the frontend asks what an
	// agent can do instead of keeping a second copy of the answer per agent name.
	ForkSupport agent.ForkSupport `json:"fork_support"`
}

type AgentListResult struct {
	Agents []AgentInfo `json:"agents"`
}

// CLI auth namespace: whether each AI CLI is signed in on this machine (see
// package cliauth).

// CLIAuthStatusParams narrows cli_auth.status to one CLI. Params may be omitted
// altogether to read every CLI, each as its current profile.
//
// ProfileID reads one profile, and needs Agent; AllProfiles reads every
// profile of Agent, or of every CLI without it, concurrently. The two do not
// go together.
type CLIAuthStatusParams struct {
	Agent session.AgentType `json:"agent,omitempty"`
	CLIProfileParam
	AllProfiles bool `json:"all_profiles,omitempty"`
}

// CLIProfileParam names the profile (account) of the CLI a cli_auth.* call is
// for. Absent (or null) is the current profile, resolved when the call is made;
// "" is the default one; anything else must be one of the CLI's stored
// profiles, or the call is refused as invalid params. Every result names the
// profile it was for in profile_id, absent for the default one.
type CLIProfileParam struct {
	ProfileID *string `json:"profile_id,omitempty"`
}

// Selector is the profile the param names, for cliauth.
func (p CLIProfileParam) Selector() cliprofile.Selector {
	if p.ProfileID == nil {
		return cliprofile.SelectCurrent()
	}
	return cliprofile.Select(*p.ProfileID)
}

// CLIAuthStatusResult lists the CLIs in display order — with AllProfiles, each
// CLI's default profile first and then its stored ones in their order. A CLI
// whose status could not be read is in the list as "unavailable"; the request
// itself only fails for an agent the server does not know or a profile the CLI
// does not have.
type CLIAuthStatusResult struct {
	Statuses []cliauth.Status `json:"statuses"`
}

type CLIAuthLogoutParams struct {
	Agent session.AgentType `json:"agent"`
	CLIProfileParam
}

// CLIAuthLogoutResult is the CLI's status read after signing out, which is not
// necessarily "signed_out": credentials from the environment outlive a sign-out.
type CLIAuthLogoutResult struct {
	Status cliauth.Status `json:"status"`
}

// CLIAuthLoginStartParams starts a sign-in. AccountKind picks the kind of
// account for a CLI that offers more than one (Claude: claude_ai, the default,
// or console); it is refused for one that does not.
//
// A CLI signs in one profile at a time: starting one for the profile already
// signing in returns that sign-in, and for another is refused.
type CLIAuthLoginStartParams struct {
	Agent       session.AgentType   `json:"agent"`
	AccountKind cliauth.AccountKind `json:"account_kind,omitempty"`
	CLIProfileParam
}

// CLIAuthLoginResult is the sign-in a command acted on, as it is afterwards.
type CLIAuthLoginResult struct {
	Login cliauth.Login `json:"login"`
}

type CLIAuthLoginSubmitCodeParams struct {
	LoginID string `json:"login_id"`
	Code    string `json:"code"`
}

type CLIAuthLoginCancelParams struct {
	LoginID string `json:"login_id"`
}

type CLIAuthLoginSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID    string            `json:"id"`
	Agent session.AgentType `json:"agent"`
}

// CLIAuthLoginSubscribeResult is the CLI's latest sign-in — running, or the
// last to end since the server started — or null when it has had none.
// Changes arrive as cli_auth.login.changed notifications of the same shape.
type CLIAuthLoginSubscribeResult struct {
	Login *cliauth.Login `json:"login"`
}

// CLI quota namespace: each account's plan usage limits, read afresh on every
// call (see docs/cli-quota-ui.md).

// CLIQuotaReadParams names the account whose limits are read, as cli_auth.*
// names it.
type CLIQuotaReadParams struct {
	Agent session.AgentType `json:"agent"`
	CLIProfileParam
}

// CLIQuotaReadResult is the account's limits. A read that went wrong is
// "unavailable" with the reason; the request itself only fails for an agent
// the server does not know or a profile the CLI does not have.
type CLIQuotaReadResult struct {
	Quota cliauth.Quota `json:"quota"`
}

// CLI profile namespace: the accounts each AI CLI can run as, and which one is
// current (see package cliprofile). Sign-in states stay with cli_auth.*.

// CLIProfileSubscribeResult is every CLI's profiles, in display order, and
// whether this machine can use them. Changes this server makes arrive as
// cli_profile.changed notifications of the same shape; changes made by another
// Pockode process of the OS user (another cluster node) are not pushed.
type CLIProfileSubscribeResult struct {
	Profiles cliprofile.Overview `json:"profiles"`
}

// CLIProfileInspectParams narrows cli_profile.inspect to one CLI. Params may
// be omitted to read every CLI.
//
// ProfileID reads that one profile of Agent ("" being the default one), and
// needs Agent: a client reading each profile with a request of its own gets
// each answer as soon as that profile is read, rather than all of them once
// the slowest is. Absent reads every profile — never "the current one", which
// is what it would mean on cli_auth.*.
type CLIProfileInspectParams struct {
	Agent     session.AgentType `json:"agent,omitempty"`
	ProfileID *string           `json:"profile_id,omitempty"`
}

// CLIProfileInspectResult is every profile of the CLIs read, read afresh: CLIs
// in display order, each with its default profile first and then its stored
// ones in their order, as cli_auth.status with all_profiles.
type CLIProfileInspectResult struct {
	Profiles []CLIProfileInspection `json:"profiles"`
}

// CLIProfileInspection is one profile as its directory has it now. Status names
// the profile (agent, profile_id). Conflicts are the entries the profile should
// share with the default directory but has its own copy of, so it does not
// share them; the default profile has none. ConflictsError is why they could
// not be read, which says nothing about the sign-in.
type CLIProfileInspection struct {
	Status         cliauth.Status        `json:"status"`
	Conflicts      []cliprofile.Conflict `json:"conflicts,omitempty"`
	ConflictsError string                `json:"conflicts_error,omitempty"`
}

// CLIProfileAddParams adds a profile named Name, which is trimmed and must be
// 1 to cliprofile.MaxNameLength characters with no control characters, and
// unlike every other name of the CLI's profiles, case aside. It does not
// become current.
type CLIProfileAddParams struct {
	Agent session.AgentType `json:"agent"`
	Name  string            `json:"name"`
}

type CLIProfileAddResult struct {
	Profile cliprofile.Profile `json:"profile"`
}

// CLIProfileRenameParams renames a stored profile, Name as for
// cli_profile.add. The default profile has no name to change.
type CLIProfileRenameParams struct {
	Agent     session.AgentType `json:"agent"`
	ProfileID string            `json:"profile_id"`
	Name      string            `json:"name"`
}

// CLIProfileSwitchParams makes ProfileID the CLI's current profile; "" is the
// default one, and the key is required either way. Sessions move to it on
// their next message; a turn in progress is not interrupted.
type CLIProfileSwitchParams struct {
	Agent     session.AgentType `json:"agent"`
	ProfileID *string           `json:"profile_id"`
}

// CLIProfileRemoveParams removes a stored profile: it is signed out first,
// then taken off the list and its directory deleted. The default profile
// cannot be removed. Removing the current one is allowed: every Pockode server
// that had it current — this one included — is on the default profile from
// then on, and its sessions move over on their next message.
type CLIProfileRemoveParams struct {
	Agent     session.AgentType `json:"agent"`
	ProfileID string            `json:"profile_id"`
}

// CodeCLIProfileRemoveRefused answers a cli_profile.remove refused for a
// state the user can change; CLIProfileRemoveRefusedData says which. The
// profile is still listed and signed in as it was. The message says the whole
// thing in English; the reason is what a client picks its own copy by.
const CodeCLIProfileRemoveRefused = -32014

// Reasons of a CodeCLIProfileRemoveRefused error.
const (
	// CLIProfileRemoveRefusedInUse is a profile some sessions of this server
	// are mid-turn on — running, parked on background work, or waiting on a
	// permission answer. Sessions names them; trying again once their turns
	// are over works. Idle sessions on it have already been stopped, and move
	// to the current profile on their next message — if the profile was this
	// server's current one, the default one while the removal runs, and after
	// it if it succeeds.
	CLIProfileRemoveRefusedInUse = "in_use"
	// CLIProfileRemoveRefusedSigningIn is a sign-in running on the CLI — to
	// this profile or another one; the message says which. It holds the CLI
	// until it ends or is cancelled.
	CLIProfileRemoveRefusedSigningIn = "signing_in"
	// CLIProfileRemoveRefusedUpdating is a CLI being updated.
	CLIProfileRemoveRefusedUpdating = "updating"
	// CLIProfileRemoveRefusedRemoving is a profile another request is
	// removing right now.
	CLIProfileRemoveRefusedRemoving = "removing"
	// CLIProfileRemoveRefusedSignOutFailed is a sign-out that failed; the
	// message carries the CLI's error. Removing the directory without it
	// would leave credentials the CLI keeps elsewhere (Claude Code's Keychain
	// item on macOS) beyond anyone's reach.
	CLIProfileRemoveRefusedSignOutFailed = "sign_out_failed"
	// CLIProfileRemoveRefusedStillExiting is CLIs of this server running as
	// the profile — sessions told to stop, or one-shot runs (a commit message
	// draft) — that had not exited within the removal's budget. Trying again
	// waits out what is left of them.
	CLIProfileRemoveRefusedStillExiting = "still_exiting"
)

// CLIProfileRemoveRefusedData is the data member of a
// CodeCLIProfileRemoveRefused error.
type CLIProfileRemoveRefusedData struct {
	Reason string `json:"reason"`
	// Sessions are the sessions still mid-turn on the profile, with
	// CLIProfileRemoveRefusedInUse.
	Sessions []CLIProfileUser `json:"sessions,omitempty"`
}

// CLIProfileUser is a session of this server whose CLI runs as a profile.
type CLIProfileUser struct {
	Worktree  string `json:"worktree,omitempty"` // empty = main worktree
	SessionID string `json:"session_id"`
}

// CLI update namespace: whether each AI CLI has a newer release, and updating
// it (see package cliupdate).

// CLIUpdateCheckParams narrows cli_update.check to one CLI. Params may be
// omitted altogether to check every CLI.
type CLIUpdateCheckParams struct {
	Agent session.AgentType `json:"agent,omitempty"`
}

// CLIUpdateCheckResult lists the CLIs in display order. A CLI whose versions
// could not be read is in the list as "unavailable" — the request itself only
// fails for an agent the server does not know.
type CLIUpdateCheckResult struct {
	Checks []cliupdate.Check `json:"checks"`
}

type CLIUpdateStartParams struct {
	Agent session.AgentType `json:"agent"`
}

// CLIUpdateStartResult is the update started, or the one already running for
// the CLI.
type CLIUpdateStartResult struct {
	Update cliupdate.Update `json:"update"`
}

type CLIUpdateInstallParams struct {
	Agent session.AgentType `json:"agent"`
}

// CLIUpdateInstallResult is the install started — an update of kind
// "install" — or the one already running for the CLI. It is followed with
// cli_update.subscribe, as an update is.
type CLIUpdateInstallResult struct {
	Update cliupdate.Update `json:"update"`
}

// CodeCLIInstallRefused answers a cli_update.install the server refused before
// starting anything; CLIInstallRefusedData says why. Nothing was attempted and
// no record is left. The message says the whole thing in English; the reason is
// what a client picks its own copy by.
const CodeCLIInstallRefused = -32003

// Reasons of a CodeCLIInstallRefused error.
const (
	// CLIInstallRefusedAlreadyInstalled is a CLI the server finds already;
	// reading cli_update.check again shows it.
	CLIInstallRefusedAlreadyInstalled = "already_installed"
	// CLIInstallRefusedInstallerToolNotFound is a server without a command
	// the CLI's official install script needs on its PATH: its shell (bash,
	// sh, PowerShell) or a downloader (curl or wget). The message names which;
	// it needs installing and the server restarting.
	CLIInstallRefusedInstallerToolNotFound = "installer_tool_not_found"
	// CLIInstallRefusedBusy is a CLI being updated, being updated or installed
	// by another Pockode on the machine, or signed in to. Trying again once
	// that has ended works.
	CLIInstallRefusedBusy = "busy"
)

// CLIInstallRefusedData is the data member of a CodeCLIInstallRefused error.
type CLIInstallRefusedData struct {
	Reason string `json:"reason"`
}

// CLIUpdateDismissParams names an update that has ended, to drop it for every
// client.
type CLIUpdateDismissParams struct {
	UpdateID string `json:"update_id"`
}

type CLIUpdateSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID    string            `json:"id"`
	Agent session.AgentType `json:"agent"`
}

// CLIUpdateSubscribeResult is the CLI's latest update — running, or the last
// to end since the server started — or null when it has had none. Changes
// arrive as cli_update.changed notifications of the same shape.
type CLIUpdateSubscribeResult struct {
	Update *cliupdate.Update `json:"update"`
}

// Settings namespace

type SettingsSubscribeResult struct {
	Settings settings.Settings `json:"settings"`
}

type SettingsUpdateParams struct {
	Settings settings.Settings `json:"settings"`
}

// Work namespace

// WorkCreateParams creates a story — the only kind a person creates. A task is
// created by its story's agent with MCP task_create, so work.create refuses a
// StoryID: the field is here to be refused, because dropping it would let
// unknown-field decoding turn a request for a task into a new story
// (docs/projects/api.md).
type WorkCreateParams struct {
	StoryID     string `json:"story_id,omitempty"`
	AgentRoleID string `json:"agent_role_id"`
	Title       string `json:"title"`
	Body        string `json:"body,omitempty"`
}

type WorkUpdateParams struct {
	ID          string  `json:"id"`
	Title       *string `json:"title,omitempty"`
	Body        *string `json:"body,omitempty"`
	AgentRoleID *string `json:"agent_role_id,omitempty"`
	// Notify says whether the agent running the work is told of a title or
	// body change. Required when Title or Body is set, so the choice is never
	// made by a silent default; ignored otherwise.
	Notify *bool `json:"notify,omitempty"`
}

type WorkDeleteParams struct {
	ID string `json:"id"`
}

type WorkStartParams struct {
	ID string `json:"id"`
}

type WorkStopParams struct {
	ID string `json:"id"`
}

type WorkReopenParams struct {
	ID string `json:"id"`
}

// WorkListItem is one row of the work list: what drawing a row needs, and
// nothing more.
//
// The rest of a work item — Body above all, but also CurrentStep and CreatedAt —
// is reported by work.detail.subscribe, for the one item a client has open. Every
// subscriber holds the whole project's list, and a change to any one work item
// pushes that item's row to all of them, so a field here is paid for by clients
// that are not looking at that work item at all. Body is the one that makes this
// expensive rather than merely untidy:
// it is unbounded user-authored prose, it is the field most often edited, and no
// row renders it.
//
// Several fields that stayed are not drawn on the row they arrive on. StoryID
// and Status build the story/task tree and answer whether a work's worktree is
// still free to change, which is what decides if its badge may be shown at all.
// That rule needs the *whole* list to resolve one item, so it can only be
// answered here (web/src/lib/workStore.ts, docs/projects/api.md#work-list-rows-vs-work-detail).
// SessionID is the row's Chat shortcut and nothing else now: the session list
// carries its own work id (SessionListItem.WorkID), so it no longer reads this
// list to find out which of its sessions belong to work.
type WorkListItem struct {
	ID string `json:"id"`
	// Type is derived rather than stored (work.Work.Type), and is
	// sent because a row draws it: the server derives it once per row instead
	// of every client doing it per row. Clients read it and never send it.
	Type        work.WorkType   `json:"type"`
	StoryID     string          `json:"story_id,omitempty"`
	AgentRoleID string          `json:"agent_role_id,omitempty"`
	Title       string          `json:"title"`
	Status      work.WorkStatus `json:"status"`
	// Activity is what the work is doing, derived on the server from this item
	// and the turn of the session it runs in. It is the one thing a row draws
	// that the row cannot compute: a work list spans worktrees while a session
	// list is scoped to one, so a client does not hold the turn state of a
	// session in a worktree it has not opened (docs/lifecycle-ui.md §1.3).
	Activity work.Activity `json:"activity"`
	// UnansweredQuestions is how many questions this work's session is waiting
	// on answers to — the second dimension of "needs you", beside Activity.
	// Zero is absent.
	//
	// A count, not the questions: see work.RowState. The list itself is on
	// work.detail.
	UnansweredQuestions int `json:"unanswered_questions,omitempty"`
	// Wait is what an active work is waiting for; the reason the agent gave for
	// it belongs to the detail, where there is room to show it.
	Wait      work.WorkWait `json:"wait,omitempty"`
	SessionID string        `json:"session_id,omitempty"`
	Worktree  string        `json:"worktree,omitempty"`
	// UpdatedAt is what every list of work is ordered by, newest first — both
	// segments and every group of `Current` — and what each row prints so that
	// the order can be read off the screen (docs/project-ui.md §2.3, §3).
	UpdatedAt time.Time `json:"updated_at"`
}

// NewWorkListItem builds the row for a work item. Every producer of a row goes
// through here so that narrowing work.Work down to a row is decided in one
// place. The activity is passed in rather than derived here, because deriving
// it reads the session layer — see watch.WorkListWatcher.
func NewWorkListItem(w work.Work, state work.RowState) WorkListItem {
	return WorkListItem{
		ID:                  w.ID,
		Type:                w.Type(),
		StoryID:             w.StoryID,
		AgentRoleID:         w.AgentRoleID,
		Title:               w.Title,
		Status:              w.Status,
		Activity:            state.Activity,
		UnansweredQuestions: state.UnansweredQuestions,
		Wait:                w.Wait,
		SessionID:           w.SessionID,
		Worktree:            w.Worktree,
		UpdatedAt:           w.UpdatedAt,
	}
}

// Cursor is this row's position in the list's sort order, and what a client
// hands back to ask for the page after it.
//
// Only the archive *pages*, so only the archive hands one back. The order it
// names is every list's, though: `Current` is drawn in it too, and its cap is
// cut along it (currentSegment), which is why both sides of that cut agree on
// a tie.
func (i WorkListItem) Cursor() session.ListCursor {
	return session.ListCursor{UpdatedAt: i.UpdatedAt, ID: i.ID}
}

// WorkListSubscribeResult is the `Current` segment of the project list: every
// row it draws plus everything those rows make claims about, and nothing
// closed. The archive is fetched a page at a time (WorkListArchiveParams).
//
// `Current` itself is not paged, and must not be: its group counts and the
// Project tab's attention dot are read off it, and an "is there any" asked of a
// page answers no for a list nobody has read that far
// (docs/list-paging-ui.md §2.1, §4.1).
type WorkListSubscribeResult struct {
	Items []WorkListItem `json:"items"`
	// StoppedHidden and OpenHidden are how many rows of the *Stopped* and *Not
	// running* groups were held back by their caps. Each group's heading adds
	// its own to the rows it received, so the count it shows is the whole
	// group's; zero means that group arrived whole. One number per group
	// because one number spanning two headings would make at least one of them
	// wrong. Fetch the rest — of both groups at once — with work.list.earlier.
	StoppedHidden int `json:"stopped_hidden,omitempty"`
	OpenHidden    int `json:"open_hidden,omitempty"`
}

// WorkListArchiveParams asks for one page of closed work.
//
// It names a subscription for the same reason SessionListPageParams does: a
// page is served against the list the subscription is following, and an id the
// server no longer holds is the client's signal to subscribe afresh rather than
// to retry.
type WorkListArchiveParams struct {
	// ID is the work list subscription, as returned to the client by its own
	// subscribe call.
	ID string `json:"id"`
	// Cursor is what a previous page reported as NextCursor. Empty asks for the
	// first page. Opaque: hand it back unread (session.ListCursor).
	//
	// There is no cursor for the page *before* this one, and none is needed:
	// walking back is the client handing back a cursor it already used. That is
	// also why the pager can say `Page 2` and never `Page 2 of 7`.
	Cursor string `json:"cursor,omitempty"`
	// Limit is the page size; zero takes the server's default (20) and anything
	// above its cap is clamped.
	Limit int `json:"limit,omitempty"`
}

// WorkListArchiveResult is one page of the archive: the closed stories on it,
// followed by the tasks those rows speak for, which get no rows of their own.
type WorkListArchiveResult struct {
	Items      []WorkListItem `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
	HasMore    bool           `json:"has_more,omitempty"`
}

// WorkListEarlierParams asks for the `Current` segment with nothing held back,
// which is what "Show earlier work" presses. A cap is not a page: there is no
// cursor and no second request.
type WorkListEarlierParams struct {
	ID string `json:"id"`
}

// WorkListEarlierResult is the whole `Current` segment, replacing what the
// subscription's snapshot sent rather than extending it.
type WorkListEarlierResult struct {
	Items []WorkListItem `json:"items"`
}

type WorkDetailSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID     string `json:"id"`
	WorkID string `json:"work_id"`
}

// WorkDetailItem is the whole of one work item as the detail reports it: every
// stored field, plus the `type` the server derives from `story_id` so that the
// row and the detail name a work item's kind the same way.
//
// It exists so that `type` can be on the wire without being on disk. work.Work
// is marshalled straight into index.json (work.FileStore.persistIndex), so a
// MarshalJSON on the domain type — the other way to put a derived key on the
// wire — would write the kind back beside the story_id it is derived from,
// which is the second copy of the fact the two-level shape exists to remove.
//
// The fields are listed out rather than embedding work.Work with a Type beside
// it. An embedded record with a same-named field compiles while shadowing the
// method it is meant to call, so the wire could report a kind nobody derived,
// and an embedded record also hands out whatever work.Work grows next. The cost
// is that a new stored field has to be added here too, which
// TestWorkDetailItemCarriesEveryStoredField fails until it is.
//
// NudgeCount rides along because this type narrows nothing: it is the stored
// record plus a derived kind, and dropping a key a client may be reading is a
// separate decision from adding one. The one field of work.Work with no
// counterpart here is LegacyParentID, which exists to read an old file and is
// empty in everything the store hands out.
type WorkDetailItem struct {
	ID string `json:"id"`
	// Type is derived, never stored: work.Work.Type reads it off ScheduleID and
	// StoryID. All three keys are sent because a reader that groups, labels or
	// routes by kind should not have to know which field encodes it.
	Type        work.WorkType   `json:"type"`
	StoryID     string          `json:"story_id,omitempty"`
	ScheduleID  string          `json:"schedule_id,omitempty"`
	AgentRoleID string          `json:"agent_role_id,omitempty"`
	Title       string          `json:"title"`
	Body        string          `json:"body,omitempty"`
	Status      work.WorkStatus `json:"status"`
	Wait        work.WorkWait   `json:"wait,omitempty"`
	NudgeCount  int             `json:"nudge_count,omitempty"`
	SessionID   string          `json:"session_id,omitempty"`
	CurrentStep int             `json:"current_step,omitempty"`
	Worktree    string          `json:"worktree,omitempty"`
	Watcher     *work.Watcher   `json:"watcher,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// NewWorkDetailItem builds the detail's view of a work item. Every producer of
// one goes through here, so the derivation of `type` happens in a single place
// — as it does for a row, in NewWorkListItem.
func NewWorkDetailItem(w work.Work) WorkDetailItem {
	return WorkDetailItem{
		ID:          w.ID,
		Type:        w.Type(),
		StoryID:     w.StoryID,
		ScheduleID:  w.ScheduleID,
		AgentRoleID: w.AgentRoleID,
		Title:       w.Title,
		Body:        w.Body,
		Status:      w.Status,
		Wait:        w.Wait,
		NudgeCount:  w.NudgeCount,
		SessionID:   w.SessionID,
		CurrentStep: w.CurrentStep,
		Worktree:    w.Worktree,
		Watcher:     w.Watcher,
		CreatedAt:   w.CreatedAt,
		UpdatedAt:   w.UpdatedAt,
	}
}

// WorkDetailSubscribeResult reports the whole of one work item: every stored
// field of it, `story_id` and the derived `type` alike (WorkDetailItem).
//
// Usage and Activity ride *beside* Work rather than in it because they are
// derived from something the work record knows nothing about — the sessions
// under it, the turn of its own — and because a reader of a work item should not
// pay for them. `type` is derived too, but from a field of the record itself, so
// it costs a comparison and belongs where every other field of the item is: a
// client reads one key for a kind here and on a row, and never has to know which
// field encodes it.
type WorkDetailSubscribeResult struct {
	Work     WorkDetailItem `json:"work"`
	Comments []work.Comment `json:"comments"`
	// Usage is the detail's alone, never Work's — see work.Usage.
	Usage work.Usage `json:"usage"`
	// Activity rides here for the same reason Usage does: it is derived from
	// something the work record knows nothing about — the turn of its session.
	Activity work.Activity `json:"activity"`
	// PendingQuestions are the questions this work's session has asked and
	// nobody has answered, oldest first. The list itself and not a count,
	// because the detail is the one surface with room to show what is being
	// asked — a row gets WorkListItem.UnansweredQuestions instead.
	PendingQuestions []session.PendingQuestion `json:"pending_questions,omitempty"`
	// Children is every task under this item, and Parent the story above it.
	//
	// They are here rather than read out of the work list because that list is
	// the `Current` segment and holds no closed work: a closed story opened from
	// the archive, or reloaded on, would otherwise look childless — while its
	// own row states `{closed}/{total} tasks` over exactly these
	// (docs/list-paging-ui.md §2.2). The detail is the one place a story's tasks
	// are listed, so it answers for them itself.
	Children []WorkListItem `json:"children"`
	Parent   *WorkListItem  `json:"parent,omitempty"`
	// Schedule is what a job is a run of, beside Parent and for the same
	// reason: the page names what the work belongs to without a second
	// subscription. Absent for every other work, and for a job whose schedule
	// has been deleted. A rename reaches an open page with the job's next
	// change; the title is a label, and that staleness is accepted.
	Schedule *WorkSchedule `json:"schedule,omitempty"`
}

// WorkSchedule names the schedule a job is a run of.
type WorkSchedule struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// AgentRole namespace

type AgentRoleCreateParams struct {
	Name       string   `json:"name"`
	RolePrompt string   `json:"role_prompt"`
	Steps      []string `json:"steps,omitempty"`
	// WorkType is "story", "task", "job", or empty for a role that takes any.
	WorkType work.WorkType `json:"work_type,omitempty"`
}

type AgentRoleUpdateParams struct {
	ID         string    `json:"id"`
	Name       *string   `json:"name,omitempty"`
	RolePrompt *string   `json:"role_prompt,omitempty"`
	Steps      *[]string `json:"steps,omitempty"`
	// Changing agent_type clears model and effort, which are only valid next to
	// the agent they were chosen for — so a client switching agents sends this
	// field alone rather than three. Re-sending the agent a role already has
	// changes nothing and leaves both in place.
	AgentType *session.AgentType `json:"agent_type,omitempty"`
	Model     *string            `json:"model,omitempty"`
	Effort    *string            `json:"effort,omitempty"`
	// An empty work_type clears the restriction; omitting it leaves it alone.
	WorkType *work.WorkType `json:"work_type,omitempty"`
}

type AgentRoleDeleteParams struct {
	ID string `json:"id"`
}

type AgentRoleListSubscribeResult struct {
	Items []agentrole.AgentRole `json:"items"`
	// WorkRefCounts maps a role id to how many work items name it. Derived from
	// the work store rather than held on the role, and kept fresh by its own
	// `ref_counts` notification — see watch.AgentRoleListWatcher. A role absent
	// from the map is referenced by nothing.
	WorkRefCounts map[string]int `json:"work_ref_counts"`
}

// Schedule namespace

type ScheduleCreateParams struct {
	Title       string          `json:"title"`
	Prompt      string          `json:"prompt"`
	AgentRoleID string          `json:"agent_role_id"`
	Period      schedule.Period `json:"period"`
	// TimeZone is the IANA zone the period is read in, required: the client
	// sends the zone of the device the schedule is made on.
	TimeZone string `json:"time_zone"`
	// Enabled defaults to true: a schedule is made to run, and one that has to
	// be switched on after it is created is a second step nobody asked for.
	Enabled  *bool  `json:"enabled,omitempty"`
	Worktree string `json:"worktree,omitempty"`
}

// ScheduleUpdateParams follows "absent = unchanged" for every field. An empty
// worktree moves the runs back to the main one. A period is replaced whole,
// never merged; a new one keeps the schedule's time zone, which moves only
// when TimeZone is sent.
type ScheduleUpdateParams struct {
	ID          string           `json:"id"`
	Title       *string          `json:"title,omitempty"`
	Prompt      *string          `json:"prompt,omitempty"`
	AgentRoleID *string          `json:"agent_role_id,omitempty"`
	Period      *schedule.Period `json:"period,omitempty"`
	TimeZone    *string          `json:"time_zone,omitempty"`
	Enabled     *bool            `json:"enabled,omitempty"`
	Worktree    *string          `json:"worktree,omitempty"`
}

type ScheduleDeleteParams struct {
	ID string `json:"id"`
}

type ScheduleRunParams struct {
	ID string `json:"id"`
}

// ScheduleListItem is a schedule as its list row draws it: the stored record,
// and beside it the row of its latest run. LastRun is derived — the run
// LastRunWorkID names, as it is now — and absent when there is none or that
// work has been deleted. The row draws the run's activity, status and
// questions, and nothing else on a client holds a job's row: the work list
// leaves jobs out.
type ScheduleListItem struct {
	schedule.Schedule
	LastRun *WorkListItem `json:"last_run,omitempty"`
}

type ScheduleListSubscribeResult struct {
	Items []ScheduleListItem `json:"items"`
}

type ScheduleDetailSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID         string `json:"id"`
	ScheduleID string `json:"schedule_id"`
}

// ScheduleRunItem is one run of a schedule as its run list draws it: the row
// every work list draws, plus when the run was made. A run list is ordered and
// labelled by when each run was made, not by its last change as a work list is:
// paged by the last change, the list would reorder under the pager every time a
// run moved (watch.ScheduleDetailWatcher pages it).
type ScheduleRunItem struct {
	WorkListItem
	CreatedAt time.Time `json:"created_at"`
}

func NewScheduleRunItem(w work.Work, state work.RowState) ScheduleRunItem {
	return ScheduleRunItem{
		WorkListItem: NewWorkListItem(w, state),
		CreatedAt:    w.CreatedAt,
	}
}

// ScheduleRunPage is a page of a schedule's runs, newest first: the first page
// on schedule.detail, every later one from schedule.detail.runs.
type ScheduleRunPage struct {
	Items      []ScheduleRunItem `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
	HasMore    bool              `json:"has_more,omitempty"`
}

type ScheduleDetailSubscribeResult struct {
	Schedule schedule.Schedule `json:"schedule"`
	// Runs is the newest page of the schedule's runs. Every schedule.detail.changed
	// replaces it whole; older pages are read with schedule.detail.runs.
	Runs ScheduleRunPage `json:"runs"`
}

// ScheduleDetailRunsParams asks for a page of runs older than Cursor, against
// an open schedule.detail subscription — which names the schedule, so that a
// page and the detail it extends cannot come apart.
type ScheduleDetailRunsParams struct {
	ID string `json:"id"`
	// Cursor is a NextCursor this server handed out. Opaque (session.ListCursor).
	Cursor string `json:"cursor,omitempty"`
	// Limit is the page size; zero takes the default, oversized is clamped.
	Limit int `json:"limit,omitempty"`
}

// SessionView namespace
//
// A worktree's sessions outlive the worktree: deleting one leaves its
// conversations, attachments and all, exactly where they were. This namespace
// is how they are read afterwards — and, more generally, how a client sitting
// in one worktree reads the sessions stored under another.
//
// Every method here names the worktree it reads from, and all but one of them
// only read. Nothing here changes a conversation, and that is the whole of how
// "these sessions are read-only" is enforced: writing goes through the
// worktree-scoped namespaces, which act on the worktree the connection is bound
// to and refuse a session id they do not own. Continuing a conversation in a
// worktree that no longer exists is not a thing the wire can express.
//
// The exception is session_view.delete, and it is not a hole in that rule.
// Read-only describes what can be said to a session, not whether the record has
// to be kept: a deleted worktree's sessions are kept on purpose, so there has to
// be a way to throw them away, and the delete every other session reaches
// through (session.delete) acts only on the bound worktree.
//
// App scope: the methods are about a worktree the connection is not in, so
// binding one says nothing about which of them may be called.

// SessionViewWorktreesResult lists every worktree that still has session data.
type SessionViewWorktreesResult struct {
	Worktrees []SessionViewWorktree `json:"worktrees"`
}

// SessionViewWorktree is one worktree a client may read sessions from.
type SessionViewWorktree struct {
	// Worktree is the name; "" is the main worktree. It is what every other
	// session_view method's Worktree field takes.
	Worktree string `json:"worktree"`
	// Exists reports whether the worktree itself is still there. It is what
	// tells a client which of the two things to do with a row: a worktree that
	// exists is switched to and used normally, one that does not can only be
	// read. A worktree recreated under a deleted one's name exists again and
	// carries the old sessions with it — the data is keyed by name.
	Exists bool `json:"exists"`
	// SessionCount is how many sessions are stored. A worktree with none is not
	// listed at all, so deleting the last session of a deleted worktree takes it
	// out of the list.
	SessionCount int `json:"session_count"`
}

// SessionViewListParams asks for a page of one worktree's session list.
//
// Unlike session.list.subscribe there is no subscription behind it: what is
// read here belongs to another worktree, and a client watching it from outside
// would be watching a conversation it cannot take part in. So the narrowing
// travels with each request rather than being held for a subscription's life.
type SessionViewListParams struct {
	// Worktree names the worktree to read from; "" is the main worktree.
	Worktree string `json:"worktree"`
	// ExcludeWorkSessions drops every session that belongs to a work item, the
	// same narrowing SessionListSubscribeParams carries and for the same reason.
	ExcludeWorkSessions bool `json:"exclude_work_sessions,omitempty"`
	// ExcludePermissionReviewerSessions is
	// SessionListSubscribeParams.ExcludePermissionReviewerSessions.
	ExcludePermissionReviewerSessions bool `json:"exclude_permission_reviewer_sessions,omitempty"`
	// ExcludeHelperSessions is SessionListSubscribeParams.ExcludeHelperSessions.
	ExcludeHelperSessions bool `json:"exclude_helper_sessions,omitempty"`
	// Cursor is what the previous page reported as NextCursor; empty asks for
	// the first page. Opaque (session.ListCursor).
	Cursor string `json:"cursor,omitempty"`
	// Limit is the page size; zero takes the server's default and anything above
	// its cap is clamped (session.ClampListLimit).
	Limit int `json:"limit,omitempty"`
}

type SessionViewListResult struct {
	Sessions   []SessionListItem `json:"sessions"`
	NextCursor string            `json:"next_cursor,omitempty"`
	HasMore    bool              `json:"has_more,omitempty"`
}

// SessionViewGetParams reads one session's metadata out of another worktree.
type SessionViewGetParams struct {
	Worktree  string `json:"worktree"`
	SessionID string `json:"session_id"`
}

type SessionViewGetResult struct {
	Session SessionDetail `json:"session"`
}

// SessionViewHistoryParams asks for a page of one session's transcript out of
// another worktree. It pages exactly as ChatMessagesHistoryParams does, so a
// client scrolls a read-only transcript with the code it already has.
type SessionViewHistoryParams struct {
	Worktree  string `json:"worktree"`
	SessionID string `json:"session_id"`
	// BeforeSeq is exclusive; zero asks for the newest page. See
	// ChatMessagesHistoryParams.BeforeSeq.
	BeforeSeq session.HistorySeq `json:"before_seq,omitempty"`
	// Limit follows ChatMessagesSubscribeParams.Limit.
	Limit int `json:"limit,omitempty"`
}

type SessionViewHistoryResult struct {
	projection.Page
	// ServerTime follows ChatMessagesSubscribeResult.ServerTime: the viewed
	// session may be running in its own worktree.
	ServerTime time.Time `json:"server_time"`
}

// SessionViewAttachmentParams reads content a chat event references by id, out
// of another worktree's session. Same content, same result shape and the same
// confinement as AttachmentGetParams — only the directory it resolves in is
// named by the request rather than by the bound worktree.
type SessionViewAttachmentParams struct {
	Worktree  string `json:"worktree"`
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
}

type SessionViewAttachmentResult struct {
	File *contents.FileContent `json:"file"`
}

// SessionViewHTMLPageParams is HTMLPageGetParams for a session of another
// worktree, named by the request rather than by the bound one.
type SessionViewHTMLPageParams struct {
	Worktree  string `json:"worktree"`
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
}

type SessionViewHTMLPageResult struct {
	Page htmlpage.Page `json:"page"`
}

// SessionViewDeleteParams discards one session stored under another worktree,
// including one whose worktree no longer exists.
//
// It removes what session.delete removes — the record, its transcript and its
// attachments — and differs only in that the worktree travels with the request,
// because the connection cannot be bound to one that is gone.
//
// There is no notification: what is read through this namespace is read without
// a subscription, so a client that deletes a session asks again for what it is
// showing.
type SessionViewDeleteParams struct {
	Worktree  string `json:"worktree"`
	SessionID string `json:"session_id"`
}

// PortPreviewTicketResult carries a one-time ticket that logs a port preview
// tab in without the password. It is redeemable once, within
// authsession.TicketTTL, on any preview host of this server.
type PortPreviewTicketResult struct {
	Ticket string `json:"ticket"`
}

// RawCapabilityParams asks for a capability URL that a browser element — a
// <video>, an <audio>, an <iframe> — loads by itself, without the session
// token. It names content the way the client already reads it, by origin:
//
//   - "file": Path in the work directory of the connection's worktree.
//   - "commit": Path as commit Hash left it, in the connection's repository.
//     An abbreviated hash is resolved once, now.
//   - "attachment": attachment ID of session SessionID in Worktree, which is
//     the worktree it was described from ("" is the main one), not
//     necessarily the connection's — as for session_view.attachment.
//
// Scope is "file" for Path alone, or "root" for the whole work directory or
// commit, Path empty, less what it withholds (filetransfer.RawScopeRoot): a
// page is opened at its own path beneath the root, so that its relative URLs
// load. An
// attachment is always a file. "folder" is a file origin's folder at Path (the
// work directory for none), served as one zip archive of everything in it —
// unlike a root scope, it withholds nothing.
//
// For a page, Hosts are the hosts beyond this server it may reach, as the
// reader allowed them, and BaseURL is what the app puts the capability's path
// under to load it — where the page's own requests go. Every response under
// the capability carries a Content-Security-Policy refusing everything else.
type RawCapabilityParams struct {
	Origin    string   `json:"origin"`
	Scope     string   `json:"scope"`
	Path      string   `json:"path,omitempty"`
	Hash      string   `json:"hash,omitempty"`
	SessionID string   `json:"session_id,omitempty"`
	ID        string   `json:"id,omitempty"`
	Worktree  string   `json:"worktree,omitempty"`
	Hosts     []string `json:"hosts,omitempty"`
	BaseURL   string   `json:"base_url,omitempty"`
}

// RawCapabilityResult is where the granted content is read.
//
// Path is a URL path on this server: for a file scope the file itself, for a
// root scope the root with a trailing slash, against which a path beneath it
// resolves as a relative URL — each segment percent-encoded; for a folder
// scope, the capability with a trailing slash, which answers the archive. A
// request after ExpiresAt, or after the session that asked has ended, answers
// 404 capability_not_found; the remedy is to ask again.
//
// Worktree is the one the capability reads from (empty for the main one). For
// a file or a commit that is whichever the connection was bound to when the
// request was handled, which a client that has just asked to switch cannot
// know otherwise: requests are handled concurrently, so one sent after the
// switch may still be answered under the worktree being left.
type RawCapabilityResult struct {
	Path      string    `json:"path"`
	ExpiresAt time.Time `json:"expires_at"`
	Worktree  string    `json:"worktree"`
}

// RemoteURLSubscribeResult carries the remote URL as of the subscription; see
// AuthResult.RemoteURL for what it holds. Later values arrive as
// remote_url.changed notifications.
type RemoteURLSubscribeResult struct {
	RemoteURL string `json:"remote_url"`
}

// LANAddresses is what lan_addresses.subscribe answers with and every
// lan_addresses.changed carries beside its id: the addresses another device on
// the network can open this server at, best first (see package lanaddr for
// which are offered, and in what order), and the port it listens on there. A
// client builds each URL as http://<ip>:<port>; a cluster's node is the
// cluster's addresses with the node's own port, since both run on one machine.
//
// Addresses is never null: an empty list is a message of its own ("not on any
// network"), not a missing field.
type LANAddresses struct {
	Addresses []lanaddr.Address `json:"addresses"`
	Port      int               `json:"port"`
}

func NewLANAddresses(addrs []lanaddr.Address, port int) LANAddresses {
	if addrs == nil {
		addrs = []lanaddr.Address{}
	}
	return LANAddresses{Addresses: addrs, Port: port}
}

// Server namespace: the pockode process itself — the version installed on disk
// and restarting into it (see package restart). A cluster serves the same two
// methods for itself, without the turns.

// InstalledVersion is what running the executable on disk with --version
// reported, read afresh for every request: an upgrade can replace the file at
// any time without this process hearing of it.
type InstalledVersion struct {
	// Version is the installed version, as `pockode --version` prints it
	// ("0.21.0", "dev"); empty when it could not be read.
	Version string `json:"version,omitempty"`
	// Error is why it could not be read, in English; empty when Version is set.
	// A restart is refused for the same reason.
	Error string `json:"error,omitempty"`
	// Path is the executable a restart runs: the one this process was started
	// from, resolved at startup.
	Path string `json:"path"`
}

// ServerVersionResult answers server.version on a pockode server.
type ServerVersionResult struct {
	Installed InstalledVersion `json:"installed"`
	// RunningTurns is how many sessions have a turn a restart would stop,
	// across every worktree — running, or blocked on a permission request or
	// on background work. A question an agent posted is not one: it belongs
	// to the session and survives a restart.
	RunningTurns int `json:"running_turns"`
	// RunningShellCommands is how many Shells have a command running, started
	// or not: what a restart interrupts (docs/shell.md, "Outside the
	// namespace: server.version"). Commands queued behind one are not counted.
	RunningShellCommands int `json:"running_shell_commands"`
}

// ClusterVersionResult answers server.version on a cluster.
type ClusterVersionResult struct {
	Installed InstalledVersion `json:"installed"`
}

// CodeRestartRefused answers a server.restart, or a cluster's node.restart,
// that changed nothing; RestartRefusedData says why. The message is written to
// be shown as it is.
const CodeRestartRefused = -32011

// Reasons of a CodeRestartRefused error.
const (
	// RestartRefusedNotRunnable is an installed executable that does not run
	// (server.version reports the same error), or a working directory the
	// process started in that has since been removed. The process carries on.
	// For node.restart, the cluster's own check of the executable it starts
	// nodes from.
	RestartRefusedNotRunnable = "not_runnable"
	// RestartRefusedAlreadyRestarting is a restart already under way, asked
	// for elsewhere: another client, or SIGUSR1. The connection is about to
	// drop for it.
	RestartRefusedAlreadyRestarting = "already_restarting"
	// RestartRefusedShuttingDown is a process already shutting down to exit.
	RestartRefusedShuttingDown = "shutting_down"
	// RestartRefusedOlderNode is a node.restart of a node that cannot be
	// asked: started by a build that predates restarts (no version in its
	// server.json), or on Windows one without a restart event. Only stopping
	// and starting it again brings it up to date.
	RestartRefusedOlderNode = "older_node"
	// RestartRefusedNotRunning is a node.restart of a node that is not
	// running: stopped, or stale.
	RestartRefusedNotRunning = "not_running"
)

// RestartRefusedData is the data member of a CodeRestartRefused error.
type RestartRefusedData struct {
	Reason string `json:"reason"`
}

// NodeLoginTicketResult answers a cluster's node.login_ticket: a one-time
// login to a running node's web app, so the browser the panel opens on it
// needs no node password. It carries the ticket the node issued. It is redeemable
// once, within authsession.TicketTTL, by that node's WebSocket auth — and by
// no other node, nor as a port preview ticket.
type NodeLoginTicketResult struct {
	Ticket string `json:"ticket"`
}

// CodeNodeLoginTicketRefused answers a node.login_ticket that got no ticket
// for a reason the panel acts on rather than reports; NodeLoginTicketRefusedData
// says which. The message is written to be shown as it is. Any other failure —
// a node that could not be reached or answered with an error — is a plain
// internal error whose message says what happened.
const CodeNodeLoginTicketRefused = -32016

// Reasons of a CodeNodeLoginTicketRefused error.
const (
	// NodeLoginTicketRefusedUnsupported is a running node that cannot issue
	// app login tickets: started by a build that predates them. Its
	// server.json has no local token, or it answers 404 (no such route) or 401
	// (its password middleware guarding a route it does not know). The panel
	// opens the node's plain URL instead, where the node asks for its password.
	NodeLoginTicketRefusedUnsupported = "unsupported"
	// NodeLoginTicketRefusedNotRunning is a node that is not running: stopped,
	// or stale.
	NodeLoginTicketRefusedNotRunning = "not_running"
	// NodeLoginTicketRefusedRestarting is a node this cluster asked to restart
	// that is not back yet. Its server.json may still name the old start, whose
	// ticket would die with it.
	NodeLoginTicketRefusedRestarting = "restarting"
)

// NodeLoginTicketRefusedData is the data member of a
// CodeNodeLoginTicketRefused error.
type NodeLoginTicketRefusedData struct {
	Reason string `json:"reason"`
}

// ServerUpdateCheckParams asks server.update_check for the releases this
// process could be updated to. Without Force the answer is what the process
// already knows, and the release feed is not contacted; Force asks the feed,
// which the server does at most once a minute, answering from its cache
// within that minute (see package release).
type ServerUpdateCheckParams struct {
	Force bool `json:"force,omitempty"`
}

// ServerUpdateCheckResult answers server.update_check, on a pockode server and
// on a cluster alike. Every part is independent of the others: candidates can
// be listed beside a reason nothing can be installed, and beside the error of
// a later check that failed.
type ServerUpdateCheckResult struct {
	// CheckedAt is when Candidates was last confirmed against the release
	// feed; nil until a check has answered. Nil with no CheckError means this
	// process has not checked yet — not that nothing is newer.
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// Candidates is latest, then alpha, each only when newer than both the
	// running and the installed version. Never null.
	Candidates []UpdateCandidate `json:"candidates"`
	// LatestVersion is the newest final release, a candidate or not — the
	// release an alpha candidate is a pre-release beside, when latest is not
	// offered because the running or installed version is past it. Omitted
	// when there is none.
	LatestVersion string `json:"latest_version,omitempty"`
	// CheckError is why the most recent check did not answer.
	CheckError *UpdateCheckError `json:"check_error,omitempty"`
	// CannotInstall is why this process cannot install any release; Restart
	// is unaffected.
	CannotInstall *UpdateCannotInstall `json:"cannot_install,omitempty"`
	// Installing is set while an install of this OS user runs.
	Installing *UpdateInstalling `json:"installing,omitempty"`
	// Platform ("linux/amd64") and Asset ("pockode-linux-amd64") are what
	// this process would download, for the copy of a release without it.
	Platform string `json:"platform"`
	Asset    string `json:"asset"`
}

// UpdateCandidate is one release this process could be updated to.
type UpdateCandidate struct {
	// Channel is "latest" or "alpha".
	Channel string `json:"channel"`
	// Version is without the tag's "v", as the binary reports it.
	Version string `json:"version"`
	// NotesURL is the release's GitHub page.
	NotesURL string `json:"notes_url"`
	// Unavailable is why this release cannot be installed here.
	Unavailable *UpdateUnavailable `json:"unavailable,omitempty"`
}

// Reasons of an UpdateUnavailable.
const (
	UpdateUnavailableNoAsset     = "no_asset"
	UpdateUnavailableNoChecksums = "no_checksums"
)

// UpdateUnavailable is why one release has nothing this platform can install.
type UpdateUnavailable struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Reasons of an UpdateCheckError.
const (
	// UpdateCheckDevBuild is a development build, which is never checked.
	UpdateCheckDevBuild = "dev_build"
	// UpdateCheckUnavailable is a check that failed: the GitHub API and the
	// releases.atom fallback both.
	UpdateCheckUnavailable = "unavailable"
)

// UpdateCheckError is why there is no fresh answer.
type UpdateCheckError struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Reasons of an UpdateCannotInstall. A reason not listed here is an error
// finding out, shown by its message.
const (
	CannotInstallDevBuild    = "dev_build"
	CannotInstallContainer   = "container"
	CannotInstallNotWritable = "not_writable"
)

// UpdateCannotInstall is why this process cannot replace its own executable.
type UpdateCannotInstall struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Dir, for not_writable, is the directory of the real executable — the
	// one a symlink points into — which would have to be writable.
	Dir string `json:"dir,omitempty"`
	// Hint, for not_writable, is what to do instead on this OS, in prose with
	// commands in backticks.
	Hint string `json:"hint,omitempty"`
}

// UpdateInstalling is an install under way. Version, Channel and StartedAt
// are set for one this process runs (asked for from any client); one run by
// another Pockode of the same OS user — a cluster node, another project —
// holds the lock and is reported without them.
type UpdateInstalling struct {
	Version   string     `json:"version,omitempty"`
	Channel   string     `json:"channel,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// ServerUpdateParams asks server.update to install Version, which has to be a
// current candidate. A success is the empty object once the executable has
// been replaced; restarting into it is a separate server.restart.
type ServerUpdateParams struct {
	Version string `json:"version"`
}

// CodeUpdateFailed answers a server.update that did not replace the
// executable; UpdateFailedData says why. The message can be shown as it is.
const CodeUpdateFailed = -32012

// Reasons of a CodeUpdateFailed error. Every one leaves the executable as it
// was, but restore_failed.
const (
	// Refused before anything was downloaded.
	UpdateFailedReleaseGone       = "release_gone"
	UpdateFailedNotInstallable    = "not_installable"
	UpdateFailedAlreadyInstalling = "already_installing"
	UpdateFailedNoChecksums       = "no_checksums"
	// Failed on the way (selfinstall.Failure).
	UpdateFailedNoAsset          = "no_asset"
	UpdateFailedDownload         = "download_failed"
	UpdateFailedChecksumMismatch = "checksum_mismatch"
	UpdateFailedNotRunnable      = "not_runnable"
	UpdateFailedReplace          = "replace_failed"
	UpdateFailedRestore          = "restore_failed"
	UpdateFailedTimeout          = "timeout"
)

// UpdateFailedData is the data member of a CodeUpdateFailed error. Reason is
// empty for a failure none of the reasons describes.
type UpdateFailedData struct {
	Reason string `json:"reason"`
}

// Cloud link namespace: linking this machine to a cloud account from the UI,
// with the process running the device flow (see package cloudlogin). A server,
// a node and a cluster each serve it for themselves.

// CodeCloudLinkUnavailable answers every cloud_link request on a process that
// cannot keep a cloud credential — the OS user has no configuration directory
// to keep cloud.json in. Nothing changes that short of a restart, so a client
// shows linking as unavailable rather than retrying.
const CodeCloudLinkUnavailable = -32013

// CloudLinkSubscribeResult is the link's status now. Changes arrive as
// cloud_link.changed notifications carrying the whole status again, with the
// subscription id beside it: a flow's progress, a link or unlink made here,
// and the relay's account result changing — which is also how a link or unlink
// of this cloud's token made by another process or the CLI shows up. Any other
// outside change to cloud.json, and every one with the relay disabled, shows
// only once the status is read again — for a later notification or a new
// subscribe. A notification follows the reply, so one that overtook the reply
// does not leave the client on the older status.
type CloudLinkSubscribeResult struct {
	Status cloudlogin.Status `json:"status"`
}

// CloudLinkFlowResult is the flow a command acted on, as it is afterwards.
type CloudLinkFlowResult struct {
	Flow cloudlogin.Flow `json:"flow"`
}

type CloudLinkCancelParams struct {
	FlowID string `json:"flow_id"`
}

type CloudLinkUnlinkResult struct {
	Unlinked cloudlogin.Unlinked `json:"unlinked"`
}

// Shell namespace: the Shells of the bound worktree (docs/shell.md, "RPC
// contract"). Records go out as shell.Record, the same shape as on disk.

// CodeShellRefused answers a shell.* request refused for a reason that is
// nobody's failure; ShellRefusedData says which.
const CodeShellRefused = -32017

// Reasons of a CodeShellRefused error.
const (
	ShellRefusedUnsupportedPlatform = "unsupported_platform"
	ShellRefusedNoSupportedShell    = "no_supported_shell"
	ShellRefusedBusy                = "busy"
	ShellRefusedQueueFull           = "queue_full"
	ShellRefusedNotRunning          = "not_running"
	ShellRefusedWorktreeDeleting    = "worktree_deleting"
)

// ShellRefusedData is the data member of a CodeShellRefused error.
type ShellRefusedData struct {
	Reason string `json:"reason"`
}

// ShellListItem has no name: the client names a Shell by Command while busy,
// and otherwise by Cwd's last element.
type ShellListItem struct {
	ID        string      `json:"id"`
	CreatedAt time.Time   `json:"created_at"`
	Process   shell.State `json:"process"`
	// Ended follows ShellLive.Ended.
	Ended   bool   `json:"ended"`
	Command string `json:"command,omitempty"`
	Cwd     string `json:"cwd"`
}

func NewShellListItem(item shell.ListItem) ShellListItem {
	return ShellListItem{
		ID:        item.ID,
		CreatedAt: item.CreatedAt,
		Process:   item.Process,
		Ended:     item.Ended,
		Command:   item.Command,
		Cwd:       item.Cwd,
	}
}

func NewShellListItems(items []shell.ListItem) []ShellListItem {
	out := make([]ShellListItem, len(items))
	for i, item := range items {
		out[i] = NewShellListItem(item)
	}
	return out
}

// ShellLive is what a Shell is doing now. Never in a record.
type ShellLive struct {
	Process shell.State `json:"process"`
	// Ended: Process is none because the Shell's process ended — exit, Kill
	// reaching the shell, a Pockode stop, a failed start — rather than because
	// it never had one. The next command starts a new shell.
	Ended       bool                 `json:"ended"`
	Shell       shell.Kind           `json:"shell,omitempty"`
	Cwd         string               `json:"cwd"`
	Queued      []ShellQueuedCommand `json:"queued"`
	Running     *ShellRunningHead    `json:"running,omitempty"`
	MaskedInput bool                 `json:"masked_input"`
	FullScreen  bool                 `json:"full_screen"`
}

type ShellQueuedCommand struct {
	RunID       string    `json:"run_id"`
	Command     string    `json:"command"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// ShellRunningHead is the running block: Command and SubmittedAt are absent
// for a line Pockode did not write, StartedAt until the block's S.
type ShellRunningHead struct {
	RunID       string    `json:"run_id"`
	Command     string    `json:"command,omitempty"`
	Cwd         string    `json:"cwd"`
	SubmittedAt time.Time `json:"submitted_at,omitzero"`
	StartedAt   time.Time `json:"started_at,omitzero"`
}

func NewShellLive(live shell.ShellLive) ShellLive {
	out := ShellLive{
		Process:     live.State,
		Ended:       live.Ended,
		Shell:       live.Shell,
		Cwd:         live.Cwd,
		Queued:      make([]ShellQueuedCommand, len(live.Queued)),
		MaskedInput: live.MaskedInput,
		FullScreen:  live.FullScreen,
	}
	for i, q := range live.Queued {
		out.Queued[i] = ShellQueuedCommand{RunID: q.RunID, Command: q.Command, SubmittedAt: q.SubmittedAt}
	}
	if r := live.Running; r != nil {
		out.Running = &ShellRunningHead{
			RunID:       r.RunID,
			Command:     r.Command,
			Cwd:         r.Cwd,
			SubmittedAt: r.SubmittedAt,
			StartedAt:   r.StartedAt,
		}
	}
	return out
}

// ShellRunningOutput is the running block's kept lines: [0, HeadEnd) then
// [TailStart, Total).
type ShellRunningOutput struct {
	RunID     string   `json:"run_id"`
	HeadEnd   int      `json:"head_end"`
	TailStart int      `json:"tail_start"`
	Total     int      `json:"total"`
	Lines     []string `json:"lines"`
}

type ShellListSubscribeResult struct {
	// Supported is false on a platform without Shells (Windows), with no
	// Shells: the client says so from it rather than from a failed call.
	Supported bool            `json:"supported"`
	Shells    []ShellListItem `json:"shells"`
}

// ShellParams is the params of a request that names one Shell and nothing
// else: shell.delete, shell.kill, shell.clear.
type ShellParams struct {
	ShellID string `json:"shell_id"`
}

type ShellSubscribeParams struct {
	// ID is the subscription id; see SubscribeParams.
	ID      string `json:"id"`
	ShellID string `json:"shell_id"`
	// Limit is how many of the newest records come with the snapshot; zero
	// takes the default (50), above the cap (200) is clamped.
	Limit int `json:"limit,omitempty"`
}

type ShellSubscribeResult struct {
	Shell ShellListItem `json:"shell"`
	Live  ShellLive     `json:"live"`
	// Output is the running block's, while one runs.
	Output  *ShellRunningOutput `json:"output,omitempty"`
	Records []shell.Record      `json:"records"`
	HasMore bool                `json:"has_more"`
	// ServerTime follows ChatMessagesSubscribeResult.ServerTime: a running
	// block's started_at is counted against it, not the client's clock.
	ServerTime time.Time `json:"server_time"`
}

type ShellRecordsPageParams struct {
	ShellID string `json:"shell_id"`
	// BeforeSeq: the page is the records with a smaller seq.
	BeforeSeq int64 `json:"before_seq"`
	// Limit follows ShellSubscribeParams.Limit.
	Limit int `json:"limit,omitempty"`
}

type ShellRecordsPageResult struct {
	Records []shell.Record `json:"records"`
	HasMore bool           `json:"has_more"`
}

type ShellRunParams struct {
	ShellID string `json:"shell_id"`
	Command string `json:"command"`
}

type ShellRunResult struct {
	RunID  string `json:"run_id"`
	Queued bool   `json:"queued"`
}

type ShellInputParams struct {
	ShellID string `json:"shell_id"`
	// Text may be empty: a bare Enter.
	Text string `json:"text"`
}

type ShellControlParams struct {
	ShellID string        `json:"shell_id"`
	Key     shell.Control `json:"key"`
}

// Operations of a shell.list.changed notification. Sync carries the whole
// list, after the watcher dropped events it could not keep up with.
const (
	ShellListCreate = "create"
	ShellListUpdate = "update"
	ShellListDelete = "delete"
	ShellListSync   = "sync"
)

type ShellListChangedParams struct {
	ID        string `json:"id"`
	Operation string `json:"operation"`
	// Shell: create and update.
	Shell *ShellListItem `json:"shell,omitempty"`
	// ShellID: delete.
	ShellID string `json:"shell_id,omitempty"`
	// Shells: sync.
	Shells []ShellListItem `json:"shells,omitzero"`
}

type ShellRecordParams struct {
	ID     string       `json:"id"`
	Record shell.Record `json:"record"`
}

type ShellLiveParams struct {
	ID   string    `json:"id"`
	Live ShellLive `json:"live"`
}

// ShellOutputParams: Lines are the kept lines numbered From and up — those in
// [From, HeadEnd), then those in [max(From, TailStart), Total).
type ShellOutputParams struct {
	ID        string   `json:"id"`
	RunID     string   `json:"run_id"`
	HeadEnd   int      `json:"head_end"`
	TailStart int      `json:"tail_start"`
	Total     int      `json:"total"`
	From      int      `json:"from"`
	Lines     []string `json:"lines"`
}

type ShellDeletedParams struct {
	ID      string `json:"id"`
	ShellID string `json:"shell_id"`
}
