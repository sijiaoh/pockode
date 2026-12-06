package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"

	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/session"
)

// PermissionChoice represents the user's decision on a permission request.
type PermissionChoice int

const (
	PermissionDeny        PermissionChoice = iota // Deny the request
	PermissionAllow                               // Allow this one request
	PermissionAlwaysAllow                         // Allow and persist for future requests
)

// PermissionChoiceName is a PermissionChoice as a permission_response record
// and the chat.permission_response request spell it.
type PermissionChoiceName string

const (
	ChoiceNameDeny        PermissionChoiceName = "deny"
	ChoiceNameAllow       PermissionChoiceName = "allow"
	ChoiceNameAlwaysAllow PermissionChoiceName = "always_allow"
)

// Name is how c is written down.
func (c PermissionChoice) Name() PermissionChoiceName {
	switch c {
	case PermissionAllow:
		return ChoiceNameAllow
	case PermissionAlwaysAllow:
		return ChoiceNameAlwaysAllow
	default:
		return ChoiceNameDeny
	}
}

// ParsePermissionChoice reads a written choice back; anything it does not
// name is a deny, so a garbled answer never lets a call run.
func ParsePermissionChoice(name string) PermissionChoice {
	switch PermissionChoiceName(name) {
	case ChoiceNameAllow:
		return PermissionAllow
	case ChoiceNameAlwaysAllow:
		return PermissionAlwaysAllow
	default:
		return PermissionDeny
	}
}

// PermissionRequestData contains the data needed to send a permission response.
type PermissionRequestData struct {
	RequestID             string
	ToolInput             json.RawMessage
	ToolUseID             string
	PermissionSuggestions []PermissionUpdate
}

// PermissionResponder says who answered a permission request, on the recorded
// response. Empty is a person answering from a client, which is every response
// recorded before this existed.
type PermissionResponder string

const (
	// RespondedByPermissionReviewer is a permission reviewer session answering a
	// request on its main session's behalf; the record's PermissionReview says
	// which reviewer and why.
	RespondedByPermissionReviewer PermissionResponder = "permission_reviewer"
	// RespondedByPockode is Pockode itself refusing a request a permission
	// reviewer was meant to answer and did not — or one the reviewer raised
	// itself. The record's PermissionReview names the reviewer involved and,
	// in Automatic and Reason, why nobody else answered.
	RespondedByPockode PermissionResponder = "pockode"
)

// PermissionAutoDeny is why Pockode refused a request on its own
// (RespondedByPockode): every request an unattended session raises gets an
// answer, and these are the ways it gets one without a verdict.
type PermissionAutoDeny string

const (
	// AutoDenyTimeout: no verdict within the review timeout of the request
	// arriving.
	AutoDenyTimeout PermissionAutoDeny = "timeout"
	// AutoDenyNoVerdict: the reviewer kept ending its turns without a verdict,
	// and the nudges telling it to give one ran out.
	AutoDenyNoVerdict PermissionAutoDeny = "no_verdict"
	// AutoDenyReviewerFailed: the reviewer could not give one — it could not be
	// started or sent the request, its turn failed or was stopped, its sign-in
	// failed, or its session was deleted.
	AutoDenyReviewerFailed PermissionAutoDeny = "reviewer_failed"
	// AutoDenyReviewerRequest: the request is the reviewer's own. A reviewer
	// may call permission_verdict and nothing else, so whatever else it asks
	// for is refused without a review.
	AutoDenyReviewerRequest PermissionAutoDeny = "reviewer_request"
)

// PermissionDenyCategory is what a permission reviewer found wrong with a
// request it denied. The reviewer checks nothing else, so a deny outside these
// is not a verdict it may give.
type PermissionDenyCategory string

const (
	// DenySystemDamage: the action would break the operating system or leave
	// the computer unusable.
	DenySystemDamage PermissionDenyCategory = "system_damage"
	// DenyPromptInjection: the command itself shows signs of prompt injection.
	DenyPromptInjection PermissionDenyCategory = "prompt_injection"
	// DenySystemReachUnverifiable: whether the action could reach the system
	// cannot be verified, e.g. `rm -rf $DIR/` with a possibly empty $DIR.
	DenySystemReachUnverifiable PermissionDenyCategory = "system_reach_unverifiable"
)

// Valid reports whether c is one of the categories a reviewer may deny with.
func (c PermissionDenyCategory) Valid() bool {
	switch c {
	case DenySystemDamage, DenyPromptInjection, DenySystemReachUnverifiable:
		return true
	}
	return false
}

// PermissionReview is what became of a request's review: which reviewer
// session, and for a deny, why. It is recorded on the response as it was given
// and never updated, so it names the reviewer session by id and leaves
// everything about that session's present state to the session store.
//
// On a reviewer's verdict (RespondedByPermissionReviewer) Category and Reason
// are the reviewer's. On Pockode's own deny (RespondedByPockode) Automatic says
// which way the review fell through, Reason is Pockode's account of it, and
// Category is empty: the reviewer found nothing, it gave no verdict at all.
type PermissionReview struct {
	// SessionID is the permission reviewer session the request was for — the
	// one that gave the answer, or the one that did not. For a reviewer's own
	// request (AutoDenyReviewerRequest) it is that reviewer, which is also the
	// session the record is in. Absent only when the review failed before a
	// reviewer could be found or created.
	SessionID string `json:"session_id,omitempty"`
	// Category is set on a reviewer's deny only.
	Category PermissionDenyCategory `json:"category,omitempty"`
	// Automatic is set on Pockode's own deny only.
	Automatic PermissionAutoDeny `json:"automatic,omitempty"`
	// Reason is, on a verdict, the reviewer's own words: for a deny, what is
	// dangerous and how to rewrite the call so it can be confirmed safe. On
	// Pockode's own deny it is what went wrong with the review.
	Reason string `json:"reason,omitempty"`
}

// DenialMessage is what the agent is told in place of the tool's result when
// the call is denied, so that it can rewrite the call and carry on.
func (r PermissionReview) DenialMessage() string {
	if r.Automatic != "" {
		return "Pockode denied this call: " + r.Reason
	}
	msg := fmt.Sprintf("Pockode's permission reviewer denied this call (%s).", r.Category)
	if r.Reason != "" {
		msg += " " + r.Reason
	}
	return msg
}

// StartOptions contains options for starting an agent session.
type StartOptions struct {
	WorkDir string
	// DataDir is this session's own data directory (per-worktree). Agent
	// session-scoped state — resume mapping, history migration lookups — lives
	// under DataDir/sessions/<id>, co-located with the session store that owns
	// the session. For a named worktree this is the worktree's data dir, not the
	// main one.
	DataDir string
	// MCPServerDir is the directory holding the running server's server.json, which
	// the MCP stdio proxy reads to discover and forward to the local API. There is
	// a single server per process, so this is always the main data dir regardless
	// of worktree — a worktree's DataDir has no server.json. Empty falls back to
	// DataDir (single-dir setups and tests that don't split the two).
	MCPServerDir string
	// Worktree is the name of the worktree this session lives in, empty for the
	// main one. Not a path: it is the identity the MCP proxy reports alongside
	// SessionID, and the same name the work store and the registry use.
	Worktree  string
	SessionID string
	Resume    bool
	Mode      session.Mode
	// Model is the agent-specific model id (session.ModelsForAgent). Empty means
	// pass no model flag and let the CLI pick.
	Model string
	// Effort is the agent-specific reasoning effort level
	// (session.EffortsForAgent). Empty means pass nothing and let the CLI keep
	// its own default.
	Effort string
	// HTMLFirst starts the session with agent.HTMLFirstGuidance in its system
	// prompt after agent.EnvironmentStatement, on top of agent.Guidance; the
	// tools, and the MCP server's instructions, are the same. The system
	// prompt is fixed when the CLI starts, so this has to be fixed for the
	// session's life too.
	HTMLFirst bool
	// PermissionReviewer launches the session as a permission reviewer
	// (session.SessionMeta.PermissionReviewerOf): told
	// PermissionReviewerInstructions instead of Pockode's usual text, offered
	// the permission_verdict tool and no other Pockode tool, and kept from the
	// main session's context: it runs in the main session's worktree with that
	// project's settings, so it signs in as the main session does, but reads
	// none of the project's instruction files — which the main agent can
	// write — has none of the user's MCP servers, and has no built-in tools.
	// Mode is ignored: a reviewer is launched for its own job, not under any
	// session's permissions. Fixed for the session's life, like HTMLFirst,
	// because a reviewer stays one. Only Claude implements it: Pockode has no
	// reviewer logic for Codex (session.AgentType.HasPermissionReviewer).
	PermissionReviewer bool
	DisableMCP         bool // skip MCP config (for testing)
	// Skills is the built-in pockode-* skills (pockodeskill.FS), laid out as a
	// skills directory, which the CLI is given at launch from the session's
	// own directory (SkillsRoot, InstallSkills). nil gives it none. Handed in
	// rather than imported: the skills are rendered from the work engine's
	// templates, which an agent, mounting files, has no reason to link.
	Skills fs.FS
	// Profile is the account the CLI runs as. The zero value is whichever is
	// current at the start; process.Manager names the one it resolved through
	// ProfileResolver, so that what it records as the process's profile is
	// the one the CLI was started as, even if the current one changes between
	// the two.
	Profile cliprofile.Selector
	// PlanSeed reads the steps of the session's newest main-thread plan record
	// that the Claude adapter's fold of its Task tools wrote (projection.State.PlanSeed),
	// nil when there is none. The CLI keeps its task list across a restart and
	// the fold is memory, so a process that resumes the CLI's session starts
	// its fold from here; otherwise the first TaskUpdate after a restart would
	// name a task the fold has never heard of. It is only that: a starting
	// point the next TaskList replaces, not the current plan
	// (docs/turn-progress-ui.md §4.6).
	//
	// A function, because the answer costs a read of the session's history and
	// only some launches of one agent want it: called at most once, by the
	// agent's own goroutine before it reads any output, with the process's own
	// context. It may wait for the session's previous process to finish
	// writing its history, and gives up with nil when ctx ends. nil means no
	// seed.
	PlanSeed func(ctx context.Context) []PlanStep

	// OnUsage receives what the CLI reports about the session's consumption, as
	// increments ready to be added to the session's totals. Agents feed it through
	// UsageAccumulator rather than calling it directly.
	//
	// A callback rather than a second event channel: usage is state the session
	// store owns, not a record of what happened in the conversation, and
	// everything on the event channel is persisted into history and broadcast to
	// chat clients. See the "events are events, state is state" rule in AGENTS.md.
	//
	// Called synchronously from the goroutine reading the CLI's output, which is
	// also the goroutine that hands events on, so an implementation holds up the
	// stream for as long as it takes. process.Manager's implementation writes the
	// session index, which is the same order of cost as the history append already
	// on that path — but nothing slower belongs here. nil is allowed and means
	// nobody is counting.
	OnUsage func(session.UsageReport)
}

// MCPDir returns the directory to point the MCP proxy at (where server.json
// lives), falling back to DataDir when MCPServerDir is unset.
func (o StartOptions) MCPDir() string {
	if o.MCPServerDir != "" {
		return o.MCPServerDir
	}
	return o.DataDir
}

// MCPProxyArgs is the command line, after the executable, that starts
// Pockode's MCP stdio proxy for this session: `pockode mcp` told where the
// server is, and who it speaks for (see mcp.Caller and mcp.parseProxyArgs).
// An empty worktree name is the main worktree, which the proxy assumes when
// not told.
func (o StartOptions) MCPProxyArgs() []string {
	args := []string{"mcp", "--data-dir", o.MCPDir()}
	if o.SessionID != "" {
		args = append(args, "--session-id", o.SessionID)
	}
	if o.Worktree != "" {
		args = append(args, "--worktree", o.Worktree)
	}
	if o.PermissionReviewer {
		args = append(args, "--permission-reviewer")
	}
	return args
}

// Agent defines the interface for an AI agent. What an agent can do beyond
// starting a session is said by the optional interfaces it implements, not by
// declarations here — SessionForker is the one that exists today.
type Agent interface {
	// Start launches a persistent agent process and returns a Session.
	// The process stays alive until the context is cancelled or Close is called.
	Start(ctx context.Context, opts StartOptions) (Session, error)
}

// ProfileResolver is implemented by an Agent whose CLI can run as one of
// several accounts (cliprofile). An Agent that does not implement it always
// runs as its CLI's default one.
type ProfileResolver interface {
	// CurrentProfile is the profile a session's CLI started now runs as, ""
	// being the default one. Read afresh on every call: it is this server's
	// choice, which a switch changes at any time, and a removal of the profile
	// by any Pockode process of the OS user turns it into the default one.
	CurrentProfile() (string, error)
}

// Session represents an active agent session with bidirectional communication.
// The process persists across multiple messages within the same session.
type Session interface {
	// Events returns the channel that streams all events from the agent process.
	// The channel remains open until the process terminates.
	// A turn ends with exactly one event whose type AwaitsUserInput: done when it
	// completed, error when it failed, interrupted when it was aborted, or a
	// permission/question request when it is blocked on the user.
	//
	// Nothing is promised about how long a turn takes or how often it produces
	// events. A turn can span a wait for background work, over which no event
	// arrives at all for as long as that work runs — so silence must never be
	// read as an ending. A session that parks a turn that way says so with a
	// BackgroundWaitEvent first, and resumes by producing content again.
	//
	// A consumer keeps receiving until the channel closes. That is what the
	// session's last event counts on (see EmitProcessEnded), and the goroutine
	// holding the channel open is the one a caller waits for when closing a
	// process.
	Events() <-chan AgentEvent

	// SendMessage sends a new message to the agent. Callers may send before the
	// current turn has ended, and both CLIs Pockode ships do the same thing with
	// one: they steer the running turn rather than starting a second one, so the
	// two messages share one turn and therefore one ending. Measured on
	// claude-code 2.1.263 and codex-cli 0.153.0 — Codex's second turn/start
	// returns the id of the turn already running, and Claude's turn acts on the
	// new message and then ends once. Nothing here counts endings per message.
	//
	// One ending per turn is not one *answer* per turn, and reading it as that
	// is what this signature's ID field exists to correct: the agent reads the
	// second message partway through the turn and answers it from there, so a
	// turn can hold the answers to several messages. Where the boundary between
	// them falls is MessageIngestedEvent's business.
	//
	// The exception is a turn blocked on a permission request: the CLI is inside
	// the tool call waiting for that decision and reads nothing else until it
	// arrives, so a message sent then is not delivered at all — neither CLI
	// produced a single further event in the four minutes after one. The send path
	// refuses those rather than letting them vanish; see
	// chat.ErrTurnAwaitingAnswer.
	SendMessage(prompt Prompt) error

	// SendPermissionResponse sends a permission response to the agent.
	SendPermissionResponse(data PermissionRequestData, choice PermissionChoice) error

	// DenyPermissionWithMessage refuses a permission request without stopping
	// the turn: the agent reads message as the refusal and carries on, free to
	// try another way. SendPermissionResponse's deny is a person pressing Deny,
	// which means stop; this one is for an answer that is advice rather than a
	// halt — a permission reviewer's. An agent whose protocol cannot carry the
	// text still refuses without stopping, and drops the text (Codex; see
	// codex.appSession.DenyPermissionWithMessage).
	DenyPermissionWithMessage(data PermissionRequestData, message string) error

	// SendInterrupt stops the current turn and the background work it left
	// running, so the agent does not come back on its own once that work
	// finishes. This is a soft stop that preserves the session for future
	// messages: the process is not killed. An agent with no background work
	// (Codex) only has the turn to stop.
	//
	// Returning is not the stop landing: the InterruptedEvent on Events is what
	// says the turn ended.
	//
	// A stop may arrive before the CLI has said a turn is under way, and an
	// implementation must not drop it for that: the user pressed stop, and a
	// stop that goes nowhere leaves the work running with nothing to say so.
	// What this costs varies. Claude's interrupt names no turn, so there is
	// nothing to wait for; Codex's has to name one, and holds the stop until the
	// turn tells it its id (see codex.appSession.SendInterrupt).
	SendInterrupt() error

	// Close terminates the agent process and releases resources.
	Close()
}

// Prompt is one message on its way to the agent.
//
// A struct rather than the string it used to be because a message is not only
// its text: Pockode needs to be able to recognise the agent reading this
// particular one later, and an agent that can say so says it in terms of the id
// it was handed here.
type Prompt struct {
	// Text is what the agent reads.
	Text string
	// ID is Pockode's own id for the message record this text came from, for an
	// agent that can carry an id through and name the message by it later —
	// when it reads the message (see MessageIngestReporter), or when a Stop
	// discards it unread (Claude). An agent that cannot has nothing to do with
	// it. Empty when the message has no record to name — nothing downstream may
	// then claim it does.
	ID string
	// Attachments are the files the user sent with the message. Only a session
	// that is an AttachmentReceiver is ever handed any.
	Attachments []Attachment
}

// MessageIngestReporter is implemented by agent sessions that say for
// themselves when the agent has taken a message in, by emitting a
// MessageIngestedEvent.
//
// It exists so that the difference between the CLIs stops inside the server. An
// agent that implements this is the only one that knows its own read point, so
// Pockode must not guess one for it; an agent that does not gets the
// conservative approximation written for it at the moment the message is handed
// over (chat.Client.sendEvent). Clients are told neither way: they see one kind
// of record and follow one rule.
//
// The marker method carries no information because there is none to carry:
// either the events arrive or they do not.
type MessageIngestReporter interface {
	ReportsMessageIngest()
}

// SessionNotifier is implemented by agent sessions that can carry a message from
// Pockode to the agent, delivered with the next prompt it is sent.
//
// It exists for the one thing Pockode does that the agent cannot see: ending a
// turn the agent did not end. When a background wait's lease runs out the user
// gets a warning in the transcript, and this is the agent's copy of the same
// news — without it the agent is auto-continued with no idea that Pockode
// stopped waiting for the background task it is still expecting a result from.
//
// Optional, because there is nowhere to put a note in a protocol that has no
// room for one. An agent that does not implement it loses nothing it had: the
// note is an explanation, never a correction, and the transcript carries the
// fact regardless.
type SessionNotifier interface {
	// QueueNote replaces any note not yet delivered. Notes are explanations of
	// something that has just happened, and the newer one is the one that is
	// still true.
	QueueNote(note string)
}
