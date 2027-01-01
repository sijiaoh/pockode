package agent

import (
	"encoding/json"
	"time"

	"github.com/pockode/server/htmlpage"
	"github.com/pockode/server/session"
)

// EventType defines the type of agent event.
type EventType string

const (
	EventTypeText              EventType = "text"
	EventTypeToolCall          EventType = "tool_call"
	EventTypeToolResult        EventType = "tool_result"
	EventTypeWarning           EventType = "warning"
	EventTypeError             EventType = "error"
	EventTypeDone              EventType = "done"
	EventTypeInterrupted       EventType = "interrupted"
	EventTypePermissionRequest EventType = "permission_request"
	EventTypeRequestCancelled  EventType = "request_cancelled"
	// EventTypeAskUserQuestion is read, never written: it is the CLI's own
	// blocking question, which Pockode no longer lets a CLI ask (see
	// agent.CLIQuestionRefusal). Transcripts written before that still hold
	// these, and fork truncation still has to recognise one left unanswered.
	EventTypeAskUserQuestion    EventType = "ask_user_question"
	EventTypeSystem             EventType = "system"
	EventTypeProcessEnded       EventType = "process_ended"
	EventTypeMessage            EventType = "message"             // User message
	EventTypePermissionResponse EventType = "permission_response" // User permission response
	// EventTypeQuestionResponse is read, never written: the answer to an
	// EventTypeAskUserQuestion, from the same transcripts. Go only reads its
	// request id — fork truncation needs to know such a record settles a
	// request — and the answers it carries are the client's to draw
	// (QuestionResponseRecord). The shape is written down in docs/agent-event.md.
	EventTypeQuestionResponse EventType = "question_response"
	EventTypeRaw              EventType = "raw"            // Unprocessed CLI output
	EventTypeCommandOutput    EventType = "command_output" // Local command output (e.g., /context)
	// EventTypeToolActivity reports what a tool call that has not returned is
	// doing right now. Broadcast and never recorded, like thinking_delta; see
	// LiveEvent.
	EventTypeToolActivity EventType = "tool_activity"
	// EventTypeBackgroundWait says the turn has been parked on work that
	// outlives the tool call that started it. See BackgroundWaitEvent.
	EventTypeBackgroundWait EventType = "background_wait"
	// EventTypeQuestionPosted is a question an agent handed to Pockode to ask on
	// its behalf. See QuestionPostedEvent.
	EventTypeQuestionPosted EventType = "question_posted"
	// EventTypeMessageIngested says the agent has taken in a message that
	// reached it while it was already working. See MessageIngestedEvent.
	EventTypeMessageIngested EventType = "message_ingested"
	// EventTypeMessageDiscarded says a Stop threw away a message the agent had
	// not read yet. See MessageDiscardedEvent.
	EventTypeMessageDiscarded EventType = "message_discarded"
	// EventTypeThinking is a finished stretch of the agent's thinking. See
	// ThinkingEvent.
	EventTypeThinking EventType = "thinking"
	// EventTypeThinkingDelta says the main agent is thinking right now, with the
	// next piece of the text when the engine streams one. Broadcast, never
	// recorded; see ThinkingDeltaEvent.
	EventTypeThinkingDelta EventType = "thinking_delta"
	// EventTypeTurnStarted is Pockode's record of a turn opening. Written by
	// Pockode, never by an agent; see TurnStartedRecord.
	EventTypeTurnStarted EventType = "turn_started"
)

// AwaitsUserInput returns true for the events after which the agent produces
// nothing until someone acts: the three that end a turn and the one that blocks
// it on a person.
//
// - done: AI completed its response
// - error: fatal error occurred (e.g., CLI crash)
// - interrupted: user interrupted the AI
// - permission_request: AI is asking for permission (user action required)
//
// A question is deliberately not here. The only question an agent can ask now is
// one it posts through question_post, and nothing waits for that answer — the
// turn carries on, and the session's unanswered list holds the question after
// the turn is over.
//
// It no longer decides what the turn becomes — session.ReduceTurn does, and it
// tells these four apart because they do not all mean the same thing there. What
// is left of this predicate is the question they do share: the two callers ask
// it to refresh the session's timestamp, and to disarm a background wait that
// an ending has overtaken.
func (e EventType) AwaitsUserInput() bool {
	switch e {
	case EventTypeDone, EventTypeError, EventTypeInterrupted,
		EventTypePermissionRequest:
		return true
	default:
		return false
	}
}

// IndicatesAgentActivity returns true for the events that only arrive while a
// turn is under way. They say the turn is alive; they do not say the agent has
// contributed anything to it.
//
// It is a whitelist for what it keeps *out*, not for what it lets in. A type
// wrongly listed here is inert: it becomes session.SignalNoise, which moves no
// turn at all, so the claim "this only arrives mid-turn" is one the reducer no
// longer has to take on trust. That was not always so — noise used to open a
// turn, and the startup warning Codex emits for a session it cannot resume
// stranded one as `running` with nothing running — and the fix was to stop the
// signal from being able to do that rather than to keep this list perfect.
//
// What the list still decides is the boundary with ActivatesSession below, where
// being wrong is expensive in both directions, and that is where the care
// belongs.
//
// Excluded, and why they are not oversights: AwaitsUserInput events end or block
// the turn, so they drive those transitions instead (the two predicates never
// overlap); request_cancelled and process_ended likewise have signals of their
// own, named in TurnInputOf before this predicate is ever asked; and a
// warning is how a session-level problem is reported, which can happen before
// the first message ever goes out. The remaining types are only ever replayed
// from history, never streamed.
//
// System, tool_activity, thinking_delta and plan events belong here but not in
// ActivatesSession, and the gap between the two predicates is the set that
// must *not* end a background wait: the background task list changing is a
// `system` frame, so counting it would make a task finishing look like the turn
// coming back (see TurnInputOf). That gap is this predicate's whole
// remaining job. It is not the whole of what must not end a wait: a tool result
// that settles background work is inside ActivatesSession and still is not the
// CLI resuming (ToolResultEvent.SettlesBackgroundWork), which the translation
// handles on its own because no predicate on the type can see a subtype.
//
// A plan is in that gap for the same reason: a Claude plan follows the tool
// result that already said the turn reached the model, and a Codex one arrives
// inside a turn that has started, so neither is the CLI coming back.
//
// A workflow_phase record is in neither predicate: a run goes on in the
// background whether or not a turn is open, so it says nothing about one.
func (e EventType) IndicatesAgentActivity() bool {
	switch e {
	case EventTypeSystem, EventTypeToolActivity, EventTypeThinkingDelta, EventTypePlan:
		return true
	}
	return e.ActivatesSession()
}

// ActivatesSession returns true for the events that put something on the agent's
// side of the conversation, which is what makes a session "started": there is now
// context that switching backends would throw away.
//
// Narrower than IndicatesAgentActivity on purpose. That predicate answers "is a
// turn under way", and a turn can be under way from start to finish without the
// agent ever contributing to it: a first message sent through an expired login or
// a dead endpoint gets an init, a stream of system/api_retry, the CLI's own
// account of the failure, and a result flagged as an error — every one of them
// produced without the model being reached (measured on claude 2.1.259 against a
// refused port and against a local endpoint answering 401). Note the result frame
// carries subtype "success" and reports the failure through is_error, so look at
// the flag rather than the subtype when reproducing this. Treating the turn as a
// started session would lock it to the agent that just failed, which is the one
// situation where being able to switch agents is the only way out.
//
// That the CLI's account of the failure lands outside this set is not automatic.
// Claude delivers it as an assistant message, and only claude.syntheticNotice
// keeping those off the text path stops it from starting the session here.
//
// The bias here is the opposite of IndicatesAgentActivity's: counting an event
// too eagerly costs the user their escape hatch, while missing one only leaves a
// session switchable slightly longer than it should be, until the agent's next
// output. The borderline cases (a local command's output, output we could not
// parse) are in anyway, despite that bias: neither can come from a turn that
// failed to start, so including them cannot cost anyone the escape hatch.
//
// A thinking record is in for the same reason text is: only the model writes
// one, so the turn reached it. Its live signal (thinking_delta) is not — the
// Claude one is a CLI token estimate, and a level signal of that kind is
// IndicatesAgentActivity's.
//
// Starting a session is all this decides; it is not what decides that a turn
// has resumed. A tool result that settles background work is in here — it
// only ever follows a call the agent made, so it cannot cost anyone the escape
// hatch — but it records work ending, not the agent saying anything, so
// TurnInputOf keeps it from opening a turn or ending a wait
// (ToolResultEvent.SettlesBackgroundWork).
//
// A peer message is in because it is in the agent's conversation the moment
// the CLI reports it, and because the CLI starts a turn for one sent to an idle
// session by itself: being content is what lets it open that turn (an `output`
// one) and end a background wait, which a subagent messaging its parent does.
func (e EventType) ActivatesSession() bool {
	switch e {
	case EventTypeText, EventTypeToolCall, EventTypeToolResult, EventTypeThinking,
		EventTypeCommandOutput, EventTypeRaw, EventTypePeerMessage:
		return true
	default:
		return false
	}
}

// PermissionBehavior represents the permission action.
type PermissionBehavior string

const (
	PermissionBehaviorAllow PermissionBehavior = "allow"
	PermissionBehaviorDeny  PermissionBehavior = "deny"
	PermissionBehaviorAsk   PermissionBehavior = "ask"
)

// PermissionUpdateDestination represents where the permission update is stored.
type PermissionUpdateDestination string

const (
	PermissionDestinationUserSettings    PermissionUpdateDestination = "userSettings"
	PermissionDestinationProjectSettings PermissionUpdateDestination = "projectSettings"
	PermissionDestinationLocalSettings   PermissionUpdateDestination = "localSettings"
	PermissionDestinationSession         PermissionUpdateDestination = "session"
)

// PermissionUpdateType represents the type of permission update.
type PermissionUpdateType string

const (
	PermissionUpdateAddRules          PermissionUpdateType = "addRules"
	PermissionUpdateReplaceRules      PermissionUpdateType = "replaceRules"
	PermissionUpdateRemoveRules       PermissionUpdateType = "removeRules"
	PermissionUpdateSetMode           PermissionUpdateType = "setMode"
	PermissionUpdateAddDirectories    PermissionUpdateType = "addDirectories"
	PermissionUpdateRemoveDirectories PermissionUpdateType = "removeDirectories"
)

// PermissionMode represents the permission mode for setMode updates.
type PermissionMode string

const (
	PermissionModeDefault           PermissionMode = "default"
	PermissionModeAcceptEdits       PermissionMode = "acceptEdits"
	PermissionModeBypassPermissions PermissionMode = "bypassPermissions"
	PermissionModePlan              PermissionMode = "plan"
)

// PermissionRuleValue represents a single permission rule.
type PermissionRuleValue struct {
	ToolName    string `json:"toolName"`
	RuleContent string `json:"ruleContent,omitempty"`
}

// PermissionUpdate represents a permission update operation.
type PermissionUpdate struct {
	Type        PermissionUpdateType        `json:"type"`
	Behavior    PermissionBehavior          `json:"behavior,omitempty"`
	Destination PermissionUpdateDestination `json:"destination"`
	Rules       []PermissionRuleValue       `json:"rules,omitempty"`
	Mode        PermissionMode              `json:"mode,omitempty"`
	Directories []string                    `json:"directories,omitempty"`
}

// QuestionOption represents a single option for a user question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Recommended bool   `json:"recommended,omitempty"`
}

// AskUserQuestion represents a question to ask the user.
type AskUserQuestion struct {
	Question    string           `json:"question"`
	Header      string           `json:"header"`
	Options     []QuestionOption `json:"options"`
	MultiSelect bool             `json:"multiSelect"`
}

// AgentEvent represents an event from an AI agent.
// Each event type has its own struct with only the relevant fields.
//
// When adding a new event type, implement all interface methods.
// The compiler will enforce completeness - no need to update switch statements elsewhere.
type AgentEvent interface {
	EventType() EventType

	// Encode is the event as it is serialized: a Record for an event that
	// belongs in history, a LiveEvent for one that is only broadcast. An event
	// that belongs in history also has a ToRecord returning its concrete
	// record type, for callers that write one directly.
	Encode() Wire

	isAgentEvent() // unexported marker method to restrict implementations to this package
}

type TextEvent struct {
	Content string
	// ParentToolUseID names the subagent call this text was written inside; see
	// TextRecord.ParentToolUseID.
	ParentToolUseID string
	// ProviderMessageID names the part of the agent's own conversation this text
	// came out of, when the agent puts ids on them. See
	// TextRecord.ProviderMessageID.
	ProviderMessageID string
	// AfterTurn says this arrived after the turn it belongs to had ended; see
	// MarkAfterTurn. Not a field of the record: its turn tag says the same,
	// naming the turn that ended (session.TurnInput.AfterTurn).
	AfterTurn bool
}

func (TextEvent) EventType() EventType { return EventTypeText }
func (TextEvent) isAgentEvent()        {}

func (e TextEvent) ToRecord() TextRecord {
	return TextRecord{
		Content:           e.Content,
		ParentToolUseID:   e.ParentToolUseID,
		ProviderMessageID: e.ProviderMessageID,
	}
}

func (e TextEvent) Encode() Wire { return e.ToRecord() }

type ToolCallEvent struct {
	ToolName  string
	ToolInput json.RawMessage
	ToolUseID string
	// OriginToolUseID names an earlier call this one is about, when the input
	// only identifies it by something Pockode's join key cannot be recovered
	// from. See ToolCallRecord.OriginToolUseID.
	OriginToolUseID string
	// ParentToolUseID names the subagent call this call was made inside; see
	// TextRecord.ParentToolUseID.
	ParentToolUseID string
	// ProviderMessageID names the part of the agent's own conversation this call
	// came out of, when the agent puts ids on them. See
	// TextRecord.ProviderMessageID.
	ProviderMessageID string
	// Subtype marks a tool_call that is not a call starting; see
	// ToolCallResumed. Empty for every ordinary call.
	Subtype ToolCallSubtype
	// ObservedAt is when Pockode saw the call; see ObserveAt.
	ObservedAt time.Time
	// AfterTurn says this arrived after the turn it belongs to had ended; see
	// MarkAfterTurn. Not a field of the record: its turn tag says the same,
	// naming the turn that ended (session.TurnInput.AfterTurn).
	AfterTurn bool
}

// ToolCallSubtype is a kind of tool_call record that is not a call starting.
// Its own type rather than a plain string because tool_result and message
// records carry a subtype too, from sets of their own: each set is named where
// its record is, so neither the server nor the generated client can put one
// record's kind on another.
type ToolCallSubtype string

// ToolCallResumed marks a tool_call record that announces an earlier call
// again because its work has started running again after the call had
// settled: a subagent given more work under the call that spawned it (Codex's
// sendInput or followupTask runs another turn on the child's thread). It says
// what happened at that moment and nothing more. The call's next tool_result
// settles it again.
//
// A subtype rather than a type of its own, so that a client that predates it
// reads it as what it is on the wire, a resend of the call, and changes
// nothing. Claude has no counterpart: a resumed Claude subagent runs under a
// SendMessage call of its own, whose record already says it.
const ToolCallResumed ToolCallSubtype = "resumed"

func (ToolCallEvent) EventType() EventType { return EventTypeToolCall }
func (ToolCallEvent) isAgentEvent()        {}

func (e ToolCallEvent) ToRecord() ToolCallRecord {
	return ToolCallRecord{
		ToolName:          e.ToolName,
		ToolInput:         e.ToolInput,
		ToolUseID:         e.ToolUseID,
		OriginToolUseID:   e.OriginToolUseID,
		ParentToolUseID:   e.ParentToolUseID,
		ProviderMessageID: e.ProviderMessageID,
		Subtype:           e.Subtype,
		ObservedAt:        optionalTime(e.ObservedAt),
	}
}

func (e ToolCallEvent) Encode() Wire { return e.ToRecord() }

// ToolResultSubtype is a kind of tool_result record that is not simply what the
// call produced. An absent subtype is the ordinary case: the result is the
// whole of what the call produced, and it is what the agent read.
type ToolResultSubtype string

const (
	// ToolResultBackgroundStarted marks a result that is only a placeholder —
	// the call handed work to something that outlives it, and the real outcome
	// arrives later as ToolResultBackgroundResult. Recorded rather than tracked
	// live because "this call handed back a placeholder" stays true forever, and
	// without it a replayed transcript shows unfinished background work as
	// successfully completed.
	ToolResultBackgroundStarted ToolResultSubtype = "background_started"
	// ToolResultBackgroundResult marks the real outcome of that work. The
	// subtype is what keeps the record honest: the agent never read this, it
	// read the placeholder.
	ToolResultBackgroundResult ToolResultSubtype = "background_result"
	// ToolResultBackgroundLost marks an outcome Pockode wrote itself: the CLI
	// process ended while the work was still running, so no outcome was ever
	// reported and none is coming. Kept apart from ToolResultBackgroundResult
	// because the two have different authors — that one is what the CLI said,
	// this one is what Pockode observed of a process it killed or watched die.
	// Wearing the same subtype would claim the agent's own tooling reported an
	// ending it never did.
	ToolResultBackgroundLost ToolResultSubtype = "background_lost"
)

type ToolResultEvent struct {
	ToolUseID  string
	ToolResult string
	// Subtype marks a result that is not simply "what the call produced"; see
	// the ToolResultBackground* constants. Empty for every ordinary result.
	Subtype ToolResultSubtype
	// DurationMs is how long the call took, when the agent CLI reports it as a
	// figure. Zero when it does not — Claude reports one only for a few tools;
	// see reportedDurationMs in the claude package — and never inferred from
	// arrival times, which ObservedAt records as what they are.
	DurationMs int64
	// Subagent is what the agent CLI reported about the subagent a call ran, as
	// of this result: who it was and what it did. Nil for every call that is not
	// a subagent's, and for one whose CLI reported nothing about it.
	Subagent *SubagentReport
	// Workflow is which workflow run a call launched; see WorkflowReport. Nil
	// for every other call, and for a launch that started no run.
	Workflow *WorkflowReport
	// ExitCode is the process exit status of a command the agent ran: as a
	// figure from Codex, and from Claude parsed off a failed Bash result's
	// first line (see reportedExitCode in the claude package). Nil for every
	// tool that is not a command, for a command that never ran, and for a
	// Claude command that succeeded, whose status the CLI does not report.
	ExitCode *int
	// Contents is the result cut into blocks, set only when the agent returned
	// something that is not prose — an image, a file. A result that is all text
	// leaves it nil and travels in ToolResult alone, which is every result
	// recorded before this field existed and still the overwhelming majority.
	//
	// When it is set it holds the whole result, text blocks included, in the
	// agent's own order, and ToolResult is empty: splitting the prose off into
	// the other field would lose where it sat relative to the files.
	Contents []ContentBlock
	// IsError reports that the tool call failed. Best-effort: only set when the
	// agent CLI says so, never inferred from the result text.
	IsError bool
	// ParentToolUseID names the subagent call this result came back inside; see
	// TextRecord.ParentToolUseID.
	ParentToolUseID string
	// ProviderMessageID names the part of the agent's own conversation this
	// result came out of, when the agent puts ids on them. See
	// TextRecord.ProviderMessageID.
	ProviderMessageID string
	// HTMLPage is the page the call stored; see ToolResultRecord.HTMLPage.
	HTMLPage string
	// WorkRef is the work item the call acted on; see ToolResultRecord.WorkRef.
	WorkRef *WorkRef
	// ObservedAt is when Pockode saw the result; see ObserveAt.
	// Never set on a ToolResultBackgroundLost result (see ObserveAt).
	ObservedAt time.Time
	// AfterTurn says this arrived after the turn it belongs to had ended; see
	// MarkAfterTurn. Not a field of the record: its turn tag says the same,
	// naming the turn that ended (session.TurnInput.AfterTurn).
	AfterTurn bool
}

func (ToolResultEvent) EventType() EventType { return EventTypeToolResult }
func (ToolResultEvent) isAgentEvent()        {}

// SettlesBackgroundWork reports a result that records how background work
// ended — as the CLI reported it (ToolResultBackgroundResult) or as Pockode
// observed it (ToolResultBackgroundLost) — rather than something the agent
// read. It is still a record of the call and is stored and shown like any other
// result, but it is not the agent saying anything: work finishing, or dying
// with its process, can happen after a turn is over and does not mean the model
// has resumed.
func (e ToolResultEvent) SettlesBackgroundWork() bool {
	return e.Subtype.SettlesBackgroundWork()
}

// SettlesBackgroundWork is ToolResultEvent.SettlesBackgroundWork, for a result
// read back out of history.
func (s ToolResultSubtype) SettlesBackgroundWork() bool {
	return s == ToolResultBackgroundResult || s == ToolResultBackgroundLost
}

func (e ToolResultEvent) ToRecord() ToolResultRecord {
	return ToolResultRecord{
		ToolUseID:         e.ToolUseID,
		ToolResult:        e.ToolResult,
		Subtype:           e.Subtype,
		DurationMs:        e.DurationMs,
		Subagent:          e.Subagent,
		Workflow:          e.Workflow,
		ExitCode:          e.ExitCode,
		Contents:          e.Contents,
		IsError:           e.IsError,
		ParentToolUseID:   e.ParentToolUseID,
		ProviderMessageID: e.ProviderMessageID,
		HTMLPage:          e.HTMLPage,
		WorkRef:           e.WorkRef,
		ObservedAt:        optionalTime(e.ObservedAt),
	}
}

func (e ToolResultEvent) Encode() Wire { return e.ToRecord() }

// ToolActivityEvent reports what a tool call that has not returned yet is
// doing. It is broadcast and never recorded (see LiveEvent), so a client
// that was not listening at the time has missed it — which is why a process
// also keeps the newest Activity of every call still in flight, to hand to a
// client that subscribes mid-run.
type ToolActivityEvent struct {
	// ToolUseID is the call this is about. An activity that cannot be joined to
	// one is dropped by the adapter rather than sent: a progress line with no
	// call behind it says something is happening without saying what asked for
	// it, which is worse than silence.
	ToolUseID string
	// Activity is the CLI's own one-line description of what the call is doing
	// now. A latest value, not an increment: each one replaces the last.
	Activity string
	// OutputDelta is the next chunk of output the call has produced, for the
	// engines that stream one. Unlike Activity it accumulates, and it is safe to
	// lose: the whole output arrives again with the result.
	OutputDelta string
	// Subagent is how far the subagent this call runs has come, for the engines
	// that count it while it runs. A latest value, like Activity: each replaces
	// the last whole. Nil for every call that is not a subagent's.
	Subagent *SubagentProgress
	// Workflow is how the agents of the workflow run this call launched stand:
	// those that changed since the last event, each whole. Nil for every other
	// call.
	Workflow *WorkflowProgress
}

func (ToolActivityEvent) EventType() EventType { return EventTypeToolActivity }
func (ToolActivityEvent) isAgentEvent()        {}

func (e ToolActivityEvent) ToLive() ToolActivityLiveEvent {
	return ToolActivityLiveEvent{
		ToolUseID:        e.ToolUseID,
		Activity:         e.Activity,
		OutputDelta:      e.OutputDelta,
		SubagentProgress: e.Subagent,
		WorkflowProgress: e.Workflow,
	}
}

func (e ToolActivityEvent) Encode() Wire { return e.ToLive() }

// SubagentCounts are an agent CLI's own counters of a subagent's work, as the
// CLI reported them: live on SubagentProgress, final on SubagentReport. Both
// carry the same counters, so a live figure ends on its final one rather than
// jumping to it. They are the engine's account, kept as it gave it; which
// number a row draws — its own children, where it has them — is the client's
// call (docs/tool-call-ui.md).
//
// Pointers because zero is a figure — a subagent that answered without a single
// tool call made 0 tool uses — and absent means the CLI did not say.
type SubagentCounts struct {
	// ToolUses is how many tool calls the subagent made in this call. A
	// resumed subagent's call counts its own calls only.
	ToolUses *int64 `json:"tool_uses,omitempty"`
	// TotalTokens is the size of the subagent's context at its latest request:
	// that request's input, cache and output tokens together — not what the
	// whole run spent, which is several times more. Measured on claude 2.1.330:
	// totalTokens equals the sum of the hand-back's own usage, which is the
	// last request's. An engine filling it reports the same quantity (for
	// Codex, the child thread's last usage, not its running total).
	TotalTokens *int64 `json:"total_tokens,omitempty"`
}

// SubagentReport is what was true of a subagent when its call's result was
// written: a fact of that moment, stored on the tool_result record. How long it
// ran is not here but in the record's DurationMs, where every call's duration
// is.
type SubagentReport struct {
	// AgentID is the CLI's own id for the subagent, which is what resuming it
	// takes (Claude's agentId, Codex's child thread id).
	AgentID string `json:"agent_id,omitempty"`
	// AgentType is which agent it was, as the CLI named it: Claude's subagent
	// type, Codex's agent path (whose last segment is the spawn's task name).
	AgentType string `json:"agent_type,omitempty"`
	SubagentCounts
}

// WorkflowReport is which run a workflow call launched (Claude's Workflow tool:
// a script that orchestrates subagents in the background), as the CLI's launch
// receipt named it. All of it is settled at launch, and the call's input cannot be
// relied on for any of it: that may be a script, a saved workflow's name or a
// path. How the run is going or ended is not here: that is the call's
// background_result or background_lost record.
type WorkflowReport struct {
	// Name and Description are the ones the script declares.
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// RunID is the CLI's id for the run. Resuming a run keeps it, so two calls
	// can carry the same one.
	RunID string `json:"run_id,omitempty"`
	// TranscriptDir is where the CLI writes the transcripts of the run's agents,
	// and ScriptPath the script it runs: paths on the machine the CLI runs on.
	TranscriptDir string `json:"transcript_dir,omitempty"`
	ScriptPath    string `json:"script_path,omitempty"`
}

// SubagentProgress is how far a running subagent has come. Live state: it
// travels on tool_activity, which is never recorded, and the chat watcher keeps
// the newest for a client that subscribes mid-run (rpc.ChatStreams).
type SubagentProgress struct {
	SubagentCounts
	// LastToolName is the tool the subagent called most recently.
	LastToolName string `json:"last_tool_name,omitempty"`
}

// ThinkingEvent is a stretch of the agent's thinking, recorded once it is over:
// what was thought, and how long it took.
//
// That the agent is thinking *now* is not in here and must never be: it lasts
// seconds and only changes what the tail line says, so it travels as
// ThinkingDeltaEvent, which is never recorded. This record is the history half,
// and a replayed transcript draws the same row a live one does.
type ThinkingEvent struct {
	// Content is the thinking as written for a reader: Claude's thinking text,
	// or the parts of Codex's reasoning summary joined as paragraphs. Empty when
	// the engine shared nothing, which is ordinary — Claude sends none unless
	// asked for summaries, and Codex none unless a summary is configured.
	Content string
	// FullReasoning is Codex's raw reasoning, its `content` parts joined as
	// paragraphs, kept apart from Content because it is not written for a
	// reader and the client labels it. Usually empty for OpenAI models; always
	// empty for Claude.
	FullReasoning string
	// Redacted says the model provider encrypted the thinking (Claude's
	// redacted_thinking). Content is then empty because it was withheld, not
	// because there was nothing.
	Redacted bool
	// DurationMs is how long the thinking took, measured by the server while it
	// happened; zero when nothing was there to measure. Never estimated from
	// when records reached a client — a replayed record has no honest clock,
	// which is why it is measured live and stored. How each engine is measured
	// is in docs/agent-event.md.
	DurationMs int64
	// ParentToolUseID names the subagent call this thinking happened inside;
	// see TextRecord.ParentToolUseID.
	ParentToolUseID string
	// ProviderMessageID names the part of the agent's own conversation this
	// thinking came out of; see TextRecord.ProviderMessageID.
	ProviderMessageID string
	// AfterTurn says this arrived after the turn it belongs to had ended; see
	// MarkAfterTurn. Not a field of the record: its turn tag says the same,
	// naming the turn that ended (session.TurnInput.AfterTurn).
	AfterTurn bool
}

func (ThinkingEvent) EventType() EventType { return EventTypeThinking }
func (ThinkingEvent) isAgentEvent()        {}

func (e ThinkingEvent) ToRecord() ThinkingRecord {
	return ThinkingRecord{
		Content:           e.Content,
		FullReasoning:     e.FullReasoning,
		Redacted:          e.Redacted,
		DurationMs:        e.DurationMs,
		ParentToolUseID:   e.ParentToolUseID,
		ProviderMessageID: e.ProviderMessageID,
	}
}

func (e ThinkingEvent) Encode() Wire { return e.ToRecord() }

// ThinkingDeltaEvent says the main agent is thinking right now — never a
// subagent, whose own row is where its work is described. It ends with the
// ThinkingEvent that settles it, or with the turn.
//
// Broadcast and never recorded (see LiveEvent), like ToolActivityEvent and
// for the same reason: "is thinking" is a latest value. Unlike tool activity,
// nothing keeps a snapshot for a client that subscribes mid-thinking — it loses
// one word until the next signal, and the full text arrives with the record.
type ThinkingDeltaEvent struct {
	// ContentDelta and FullReasoningDelta are the next pieces of the text that
	// will become ThinkingEvent.Content and FullReasoning. They accumulate, and
	// a new part already carries the blank line that separates it from the
	// last, so all of them concatenate into exactly the recorded text — a
	// best-effort copy, since a delta can be dropped under load or missed by a
	// client that subscribed late; the record is what holds. Both empty is the
	// signal alone: the engine is thinking and has no text to stream (Claude,
	// or Codex before its first words).
	ContentDelta       string
	FullReasoningDelta string
}

func (ThinkingDeltaEvent) EventType() EventType { return EventTypeThinkingDelta }
func (ThinkingDeltaEvent) isAgentEvent()        {}

func (e ThinkingDeltaEvent) ToLive() ThinkingDeltaLiveEvent {
	return ThinkingDeltaLiveEvent{
		ContentDelta:       e.ContentDelta,
		FullReasoningDelta: e.FullReasoningDelta,
	}
}

func (e ThinkingDeltaEvent) Encode() Wire { return e.ToLive() }

// WarningEvent represents a non-fatal warning (e.g., unsupported content type).
// Unlike ErrorEvent which represents a fatal error, this is displayed inline and the conversation continues.
type WarningEvent struct {
	Message string
	Code    string
	// AuthFailure is set on a warning that says the CLI was refused for its
	// credentials while the turn carries on (a retry), so the client can offer a
	// way to sign in before the turn gives up. See AuthFailure.
	AuthFailure *AuthFailure
	// UsageLimit is set on the CLI's own notice that the account hit its usage
	// limit. See UsageLimit.
	UsageLimit *UsageLimit
}

func (WarningEvent) EventType() EventType { return EventTypeWarning }
func (WarningEvent) isAgentEvent()        {}

func (e WarningEvent) ToRecord() WarningRecord {
	return WarningRecord{
		Message:     e.Message,
		Code:        e.Code,
		AuthFailure: e.AuthFailure,
		UsageLimit:  e.UsageLimit,
	}
}

func (e WarningEvent) Encode() Wire { return e.ToRecord() }

// AuthFailure marks a record as the CLI being refused for its credentials — not
// signed in, a login that expired, a key the provider rejected — and names the
// CLI, which is what a client needs to offer the right sign-in from the record.
//
// It says what happened on this turn and nothing more. Whether the CLI is signed
// in now, or whether its credentials are Pockode's to fix at all (a key in the
// environment is not), is live state the client reads from cli_auth.status —
// see docs/cli-login-ui.md#from-the-chat.
//
// Set by the adapter from the CLI's structured signal, never from its text.
type AuthFailure struct {
	Agent session.AgentType `json:"agent"`
	// ProfileID is the account the refused CLI was running as; see
	// UsageLimit.ProfileID, which it shares the meaning and the stamping of.
	ProfileID string `json:"profile_id"`
}

// UsageLimit marks a record as the CLI saying the account it runs as has hit its
// usage limit (Claude's five-hour or weekly limit, Codex's), and names the CLI.
// Each adapter goes by the CLI's own label, and Claude's is coarser than that:
// it covers every rate-limit refusal the CLI gave up on (claude.rateLimitError).
// What a user does about one is sign in to another account and carry on, so the
// record keeps which account it was.
//
// Like AuthFailure it says what happened on this turn: whether the limit has
// lifted is not something a record can know.
//
// Set by the adapter from the CLI's structured signal, never from its text.
type UsageLimit struct {
	Agent session.AgentType `json:"agent"`
	// ProfileID is the account the CLI that produced the record was running as
	// — cliprofile's id, "" for the default account — which is a fact about the
	// moment and stays one when the current account changes later. Only the id:
	// a profile's name can change, and a client looks it up by id when it draws
	// the record.
	//
	// Stamped by process, which launched the CLI as it (process.Process.ProfileID);
	// the adapter leaves it empty. Not omitempty, so "" — the default account —
	// is written out and a record without the key is one kept before accounts
	// were recorded, whose account is unknown.
	ProfileID string `json:"profile_id"`
}

type ErrorEvent struct {
	Error string
	// AuthFailure is set when the turn failed because the CLI was refused for
	// its credentials. It also changes what the turn ended as
	// (session.OutcomeAuthFailed).
	AuthFailure *AuthFailure
	// UsageLimit is set when the turn failed because the account hit its usage
	// limit. The turn ends as any other failure.
	UsageLimit *UsageLimit
	// ProcessDied says the error is the agent's process having died unasked
	// (WaitForProcess) rather than one the CLI reported and lived through. It
	// changes what the turn ended as (session.OutcomeProcessDied).
	ProcessDied bool
	// ObservedAt is when Pockode saw the turn fail; see ObserveAt.
	ObservedAt time.Time
	// NextMessageID is DoneEvent.NextMessageID: a failed turn hands over the
	// same way.
	NextMessageID string
	// OnlyTurnID is set on an ending Pockode writes for one turn of its own
	// accord — the lapse of a handover nothing took up — which must end that
	// turn and no other (session.TurnInput.OnlyTurnID). Not in the record.
	OnlyTurnID string
}

func (ErrorEvent) EventType() EventType { return EventTypeError }
func (ErrorEvent) isAgentEvent()        {}

func (e ErrorEvent) ToRecord() ErrorRecord {
	return ErrorRecord{Error: e.Error, AuthFailure: e.AuthFailure, UsageLimit: e.UsageLimit, ProcessDied: e.ProcessDied, ObservedAt: optionalTime(e.ObservedAt)}
}

func (e ErrorEvent) Encode() Wire { return e.ToRecord() }

type DoneEvent struct {
	// ObservedAt is when Pockode saw the turn end; see ObserveAt.
	ObservedAt time.Time
	// NextMessageID names a message the agent was handed and has not read yet,
	// which it goes straight on to answer in a turn of its own: the ending
	// hands over to that turn (session.TurnInput.NextMessageID). Naming the
	// message that opened the turn still running, it says that turn has not
	// begun yet, and ends nothing (process.Process.holdsTurn). Only Claude
	// sets it (claude.unreadMessages.handOver).
	//
	// Not in the record. It is about what the agent does next, and the
	// turn_started the handover writes says that.
	NextMessageID string
}

func (DoneEvent) EventType() EventType { return EventTypeDone }
func (DoneEvent) isAgentEvent()        {}

func (e DoneEvent) ToRecord() DoneRecord {
	return DoneRecord{ObservedAt: optionalTime(e.ObservedAt)}
}

func (e DoneEvent) Encode() Wire { return e.ToRecord() }

type InterruptedEvent struct {
	// ObservedAt is when Pockode saw the turn stop; see ObserveAt.
	ObservedAt time.Time
}

func (InterruptedEvent) EventType() EventType { return EventTypeInterrupted }
func (InterruptedEvent) isAgentEvent()        {}

func (e InterruptedEvent) ToRecord() InterruptedRecord {
	return InterruptedRecord{ObservedAt: optionalTime(e.ObservedAt)}
}

func (e InterruptedEvent) Encode() Wire { return e.ToRecord() }

type PermissionRequestEvent struct {
	RequestID             string
	ToolName              string
	ToolInput             json.RawMessage
	ToolUseID             string
	PermissionSuggestions []PermissionUpdate
	// DecisionReason is the agent's own human-readable account of why this
	// call needs a decision (Claude's decision_reason: a safety check's
	// warning, the rule that asked, ...). It may carry ANSI escapes, which a
	// renderer has to strip. Empty when the agent gives none — always, for
	// Codex.
	DecisionReason string
	// BlockedPath is the path the request is about when the agent names one
	// (Claude's blocked_path). Empty otherwise, and always for Codex.
	BlockedPath string
}

func (PermissionRequestEvent) EventType() EventType { return EventTypePermissionRequest }
func (PermissionRequestEvent) isAgentEvent()        {}

func (e PermissionRequestEvent) ToRecord() PermissionRequestRecord {
	return PermissionRequestRecord{
		RequestID:             e.RequestID,
		ToolName:              e.ToolName,
		ToolInput:             e.ToolInput,
		ToolUseID:             e.ToolUseID,
		PermissionSuggestions: e.PermissionSuggestions,
		DecisionReason:        e.DecisionReason,
		BlockedPath:           e.BlockedPath,
	}
}

func (e PermissionRequestEvent) Encode() Wire { return e.ToRecord() }

// CancelReason says why a prompt stopped waiting for its answer, for the two
// records that can report it — a request cancelled, and a request that expired
// with the process that raised it. One field for both, because "why did this
// stop waiting for me" is one question.
//
// Two of the four belong to a permission request and two to a posted question,
// and nothing produces both kinds for one record: a permission request is the
// only thing a process holds open, so it is the only thing that can run out of
// time or die with one, while a posted question belongs to the session and can
// only be withdrawn deliberately.
type CancelReason string

const (
	// ReasonProcessEnded is the process that raised a permission request going
	// away — reaped, crashed, or killed with the server.
	ReasonProcessEnded CancelReason = "process_ended"
	// ReasonTimeout is a permission request's answer lease running out (see
	// session.LeaseAnswer).
	ReasonTimeout CancelReason = "timeout"
	// ReasonWorkClosed is the work above the session having been closed. Nobody
	// is coming back to answer, so the prompt is withdrawn rather than left
	// pending forever — and unlike the first two this one is a fact about the
	// work layer, which is why the work layer is what produces it.
	ReasonWorkClosed CancelReason = "work_closed"
	// ReasonStepDone is the step the question was asked during having been
	// completed. The work carries on, so this is the softer of the two work-layer
	// reasons: the agent has moved past what it was asking about, and an answer
	// to it would arrive for a step that is over.
	ReasonStepDone CancelReason = "step_done"
)

type RequestCancelledEvent struct {
	RequestID string
	// Reason is empty when the agent itself withdrew the request: the CLI said
	// it no longer needs an answer and did not say why, and inventing one would
	// be worse than saying nothing.
	Reason CancelReason
	// At is when the withdrawal happened, and is only set for the posted
	// questions Pockode withdraws itself (the question_cancel tool, a work
	// closing). A cancellation forwarded from a CLI leaves it zero: the CLI does
	// not timestamp them, and the record would then be claiming the moment
	// Pockode happened to parse the frame. Same job as
	// QuestionAnswer.AnsweredAt — it is what a later attempt to act on the
	// question is refused with.
	At time.Time
}

func (RequestCancelledEvent) EventType() EventType { return EventTypeRequestCancelled }
func (RequestCancelledEvent) isAgentEvent()        {}

func (e RequestCancelledEvent) ToRecord() RequestCancelledRecord {
	return RequestCancelledRecord{RequestID: e.RequestID, Reason: e.Reason, ResolvedAt: optionalTime(e.At)}
}

func (e RequestCancelledEvent) Encode() Wire { return e.ToRecord() }

// QuestionPostedEvent is one question an agent asked through the question_post
// tool, recorded at the moment it was asked.
//
// One question per record, and therefore one request id per question: an answer
// names a question, and so does a refusal to answer one, so a record covering
// three questions leaves "I will not answer the second" with no subject. Older
// transcripts hold ask_user_question records carrying several at once — those came
// from the CLI's own blocking prompt, and the client draws each of their questions
// as a card of this shape, sharing the one request id they were asked under.
//
// It is the immutable half of a posted question. That it is still unanswered is
// not in here and must never be: that is state, it changes, and it lives on the
// session's turn (session.PendingQuestion).
//
// Written by the server rather than parsed out of a CLI's stream, so it never
// reaches session.ReduceTurn through process.turnInputFor — the turn signal is
// applied by whoever wrote the record.
type QuestionPostedEvent struct {
	RequestID string
	Question  AskUserQuestion
	AskedAt   time.Time
}

func (QuestionPostedEvent) EventType() EventType { return EventTypeQuestionPosted }
func (QuestionPostedEvent) isAgentEvent()        {}

func (e QuestionPostedEvent) ToRecord() QuestionPostedRecord {
	return QuestionPostedRecord{
		RequestID: e.RequestID,
		// A one-element list rather than a field of its own, so that a client
		// draws a posted question with the same code it draws the CLI's own.
		Questions: []AskUserQuestion{e.Question},
		AskedAt:   optionalTime(e.AskedAt),
	}
}

func (e QuestionPostedEvent) Encode() Wire { return e.ToRecord() }

// QuestionAnswer is one question answered — or deliberately not answered — by
// the message that carries it (MessageEvent.Answering).
//
// The message *is* the answer record: there is no second record per question,
// because a second one would be a second account of the same act, and the two
// could disagree about a question answered while the transcript was being
// written.
//
// Header and Question are copied in rather than resolved from the question's
// own record. A client renders the bubble from this alone, and the record that
// asked may be thousands of messages back — outside every page it will ever
// load — so a bubble that had to find it would be a bubble that sometimes says
// nothing.
type QuestionAnswer struct {
	RequestID string `json:"request_id"`
	Header    string `json:"header,omitempty"`
	Question  string `json:"question,omitempty"`
	// Answers are option labels the question itself offered, and only ever
	// those. Empty when the user answered in their own words, and when
	// Declined.
	Answers []string `json:"answers,omitempty"`
	// Text is what the user wrote themselves — the whole answer to a question
	// that offered no options, or the "Other" beside ones it did.
	//
	// Kept apart from Answers rather than appended to it so that the agent can
	// tell the two apart. An option label is the agent's own word handed back;
	// this is the user's. Putting them in one list would let a string the agent
	// never offered read as one it did, which is the one thing the label check
	// in chat.validateAnswer exists to prevent.
	Text string `json:"text,omitempty"`
	// Declined says the user chose not to answer this question. It is an answer
	// in the sense that matters — the agent is told, and stops waiting — which
	// is why it travels with the ones that are.
	Declined bool `json:"declined,omitempty"`
	// Note is the answerer's optional line beside the answer: the reason beside
	// a decline, or a remark beside the options picked. Free text, and kept
	// apart from Text for the reason Text is kept apart from Answers — it is a
	// remark on the answer, not part of it.
	Note string `json:"note,omitempty"`
	// ResolvedBy says who gave this answer.
	//
	// It used to be derivable and no longer is. While the only answer was a
	// person's, the record type *was* the answer — an entry like this one meant
	// the user, and a request_cancelled record meant the agent that asked — and
	// that inference is what the question_answer tool broke: an agent can now
	// answer another agent's question, and the record it writes is this one.
	//
	// Absent on records written before the tool existed, which were all the
	// user's; every record written now sets it, including the user's own. The
	// legacy reading is a rule about old transcripts, not a default worth
	// leaning on twice.
	ResolvedBy *QuestionResolver `json:"resolved_by,omitempty"`
	// AnsweredAt is when this was sent. Recorded per entry rather than read off
	// the message because an entry is what a question's fate is looked up by:
	// "answered by the user at 14:02" is what a later attempt to answer the
	// same question is refused with.
	//
	// Always set, so a plain time.Time: the zero value never reaches a record.
	// Every moment that can be absent is a pointer instead (see ObserveAt).
	AnsweredAt time.Time `json:"answered_at"`
}

// ResolverKind says which kind of answerer a QuestionResolver names.
type ResolverKind string

const (
	// ResolverUser is a person answering in the chat.
	ResolverUser ResolverKind = "user"
	// ResolverAgent is another agent answering through the question_answer
	// tool. It is never the agent that asked: answering your own question would
	// record an answer nobody gave, and the tool refuses it.
	ResolverAgent ResolverKind = "agent"
)

// QuestionResolver names who answered a question (QuestionAnswer.ResolvedBy).
//
// WorkID and Title are the *answering* work, and they are copied in for the
// same reason QuestionAnswer copies the header and the question: the reader is
// a bubble in someone else's transcript, and the work that answered is not one
// it can look up. They are empty for a user, and also for an agent running in a
// session no work owns — a plain chat can answer too, and has no title to give.
//
// SessionID is the answering session, for an agent. It is what names a plain
// chat that answered, which no work id can: the session watching a story is
// not told of an answer it gave itself (work.Engine.HandleQuestionsSettled).
type QuestionResolver struct {
	Kind      ResolverKind `json:"kind"`
	WorkID    string       `json:"work_id,omitempty"`
	Title     string       `json:"title,omitempty"`
	SessionID string       `json:"session_id,omitempty"`
}

// UserResolver is who a question answered in the chat was answered by.
func UserResolver() QuestionResolver { return QuestionResolver{Kind: ResolverUser} }

// ObserveAt stamps the events whose records carry `observed_at` with the moment
// Pockode saw them, and returns every other event unchanged. It is called once
// per event, where it enters a session — process.Process for everything an
// agent sends, chat.Client for a permission answer — so the record that is
// stored and the one that is broadcast carry the same moment, and no adapter
// has to remember to do it.
//
// A ToolResultBackgroundLost result is left unstamped: it is written when the
// next process starts, which can be any time after the work actually died, so
// the moment Pockode wrote it says nothing about when the call ended.
//
// What the moment means: when the Pockode server saw the event arrive — from
// the agent CLI, or for a permission_response from whoever answered — or, for
// one Pockode synthesized (an interrupt, a turn its lease ended), when it wrote
// it. It is Pockode's clock, not the CLI's: the CLI reports no start or end
// times, and a duration it does report stays in DurationMs. It exists so a
// client can measure a tool call from when it could start (its tool_call, or
// the permission_response that let it run) to the tool_result that settled it,
// and give a call replayed while still running a clock (see
// rpc.ChatMessagesSubscribeResult.ServerTime). On done, interrupted and
// process_ended it says when the turn or process ended, which is not when any
// call still open in it finished.
//
// On message it is when the message reached Pockode, the instant a turn it
// opened began (stamped by chat.Client.sendEvent, not here); on
// message_ingested, when the agent reported reading the message; on
// peer_message, when the CLI reported another agent's message; on error, when
// the turn failed. Message, message_ingested and error, with done, interrupted
// and process_ended, are what a client measures a reply's span between.
//
// Absent on every record written before the field existed, and where no
// honest moment exists: a background_lost result, and the process_ended a
// restarted server writes for a run nobody saw end. A record copied into a
// fork keeps its moment — it is when that event happened, which copying does
// not change.
//
// Every moment on a record is a pointer, and that is not a style choice:
// `omitempty` does nothing for a struct, so a plain time.Time would put
// `"observed_at":"0001-01-01T00:00:00Z"` on every record that has none.
//
// Generic so that a caller holding a concrete event gets that event back, and
// can still call its ToRecord.
func ObserveAt[E AgentEvent](event E, at time.Time) E {
	var stamped any = event
	switch e := any(event).(type) {
	case ToolCallEvent:
		e.ObservedAt = at
		stamped = e
	case ToolResultEvent:
		if e.Subtype != ToolResultBackgroundLost {
			e.ObservedAt = at
			stamped = e
		}
	case DoneEvent:
		e.ObservedAt = at
		stamped = e
	case InterruptedEvent:
		e.ObservedAt = at
		stamped = e
	case ProcessEndedEvent:
		e.ObservedAt = at
		stamped = e
	case PermissionResponseEvent:
		e.ObservedAt = at
		stamped = e
	case ErrorEvent:
		e.ObservedAt = at
		stamped = e
	case MessageIngestedEvent:
		e.ObservedAt = at
		stamped = e
	case PeerMessageEvent:
		e.ObservedAt = at
		stamped = e
	}
	return stamped.(E)
}

// MarkAfterTurn flags content that arrived after the turn it belongs to had
// already ended, and returns every other event unchanged.
//
// For an agent whose turns are only ever opened by the CLI announcing them
// (Codex's turn/started), content with no turn running cannot be the CLI
// resuming: it is a straggler of a turn that is over — a command the interrupt
// did not kill finishing, a subagent still running when its parent's turn
// ended. It is stored and shown like any other content, tagged in history with
// the turn that ended last, but it must not open a turn, because no ending is
// coming for one (process.turnInputFor).
//
// Claude does not use it: Claude announces no turn start, and content after an
// ending — a background subagent waking the session — is how its turns open.
func MarkAfterTurn(event AgentEvent) AgentEvent {
	switch e := event.(type) {
	case TextEvent:
		e.AfterTurn = true
		return e
	case ToolCallEvent:
		e.AfterTurn = true
		return e
	case ToolResultEvent:
		e.AfterTurn = true
		return e
	case ThinkingEvent:
		e.AfterTurn = true
		return e
	}
	return event
}

// ArrivedAfterTurn reports content MarkAfterTurn flagged.
func ArrivedAfterTurn(event AgentEvent) bool {
	switch e := event.(type) {
	case TextEvent:
		return e.AfterTurn
	case ToolCallEvent:
		return e.AfterTurn
	case ToolResultEvent:
		return e.AfterTurn
	case ThinkingEvent:
		return e.AfterTurn
	}
	return false
}

// optionalTime is how a moment reaches a record: the zero time means the
// event carried none, and an absent field is the honest way to record that.
func optionalTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

type SystemEvent struct {
	Content string
	// OnRequest says the agent writes this frame only while it works on a
	// request to the model — retrying it, compacting the conversation for it —
	// and never while idle, so it shows a turn under way before the model has
	// said anything (process.Process.watchHandover). Not in the record: it is
	// read as the frame arrives.
	OnRequest bool
}

func (SystemEvent) EventType() EventType { return EventTypeSystem }
func (SystemEvent) isAgentEvent()        {}

func (e SystemEvent) ToRecord() SystemRecord {
	return SystemRecord{Content: e.Content}
}

func (e SystemEvent) Encode() Wire { return e.ToRecord() }

// BackgroundWaitEvent says the turn is parked: the CLI ended it with an
// ordinary result frame, but work it started outlives that frame and it will
// resume output by itself when that work finishes.
//
// It exists because the alternative was tried. The adapter used to swallow the
// CLI's pseudo-ending so the wait read as one long thought, and the cost was
// that every surface drew a running turn — spinner, Stop button, a work item
// reported as in progress — for up to two hours of nothing. Saying it outright
// is what lets session.ReduceTurn park the turn on a blocker instead, and what
// lets the transcript show the wait where it happened.
//
// Recorded, like any other event: that the turn was parked at this point stays
// true afterwards. Nothing about the tasks themselves is carried, because that
// is live state — see backgroundTaskTracker, which is deliberately never
// written into a record.
type BackgroundWaitEvent struct{}

func (BackgroundWaitEvent) EventType() EventType { return EventTypeBackgroundWait }
func (BackgroundWaitEvent) isAgentEvent()        {}

func (e BackgroundWaitEvent) ToRecord() BackgroundWaitRecord {
	return BackgroundWaitRecord{}
}

func (e BackgroundWaitEvent) Encode() Wire { return e.ToRecord() }

type ProcessEndedEvent struct {
	// ProcessDied says nobody asked the process to end; see EmitProcessEnded.
	ProcessDied bool
	// ObservedAt is when Pockode saw the process end; see ObserveAt.
	// The process_ended a restarted server writes for a run that died with the
	// last one (session.FileStore) carries none: nobody saw that run end.
	ObservedAt time.Time
}

func (ProcessEndedEvent) EventType() EventType { return EventTypeProcessEnded }
func (ProcessEndedEvent) isAgentEvent()        {}

func (e ProcessEndedEvent) ToRecord() ProcessEndedRecord {
	return ProcessEndedRecord{ProcessDied: e.ProcessDied, ObservedAt: optionalTime(e.ObservedAt)}
}

func (e ProcessEndedEvent) Encode() Wire { return e.ToRecord() }

// MessageOrigin distinguishes who produced a message event.
// An empty value (default) means a user-typed message, kept empty for
// backward compatibility with history recorded before this field existed.
type MessageOrigin string

const (
	MessageOriginUser MessageOrigin = "user"
	// MessageOriginSystem marks a message produced by Pockode itself rather
	// than typed by the user. The work engine is the current producer; other
	// system sources may emit these in the future.
	MessageOriginSystem MessageOrigin = "system"
	// MessageOriginAgent marks a message another agent put into this session:
	// today, an answer to a posted question given through question_answer.
	//
	// It is its own origin rather than either of the other two because it is
	// neither. Drawn as a user bubble it would claim the person said something
	// they did not; folded into the system line it would read as Pockode's own
	// annotation, and the answer would lose the one fact that matters about it.
	// Who exactly answered is on the answer itself (QuestionAnswer.ResolvedBy),
	// which is where a reader of the *record* needs it.
	//
	// A message another agent sends through the CLI itself (SendMessage,
	// cross-session messaging) is not one of these but a PeerMessageEvent: it
	// never goes through Pockode's send path, so it has no turn to open as a
	// prompt, no read point to wait for and nothing to resend.
	MessageOriginAgent MessageOrigin = "agent"
)

// MessageSubtype is which prompt a system-origin message is: why Pockode sent
// it. Declared here, beside the record, and given its values by the packages
// that send such messages (the MessageSubtype* constants in package work, and
// package permreview's), because those are the ones that know what each
// prompt is for. Its own type so that it cannot be confused with a
// tool_call's or a tool_result's subtype, which are other sets entirely.
type MessageSubtype string

// StepInfo is a 1-indexed step position carried by a system message's summary.
type StepInfo struct {
	Current int `json:"current"`
	Total   int `json:"total"`
}

// ChildInfo identifies the child work a system message reports on: the one that
// closed (child_done), or the one whose leaving left its parent's wait with
// nothing that could end it (wait_stranded).
type ChildInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// MessageMeta carries summary data for a system-origin message so the frontend
// can render it without parsing the prompt body.
type MessageMeta struct {
	// WorkID is the work that owns the session this message was delivered to —
	// the receiver, never the subject. A message about a child is delivered to
	// the parent's session, so its WorkID is the parent's. The frontend opens this
	// work from the message; a subject id here would send the reader somewhere
	// the message was never delivered.
	WorkID string `json:"work_id,omitempty"`
	// WorkType is the receiving work's type ("story" or "task").
	WorkType string `json:"work_type,omitempty"`
	Title    string `json:"title,omitempty"`
	// Step is where the work stood when this message was sent — a historical
	// fact, not a live position. See docs/code/work-system.md.
	Step  *StepInfo  `json:"step,omitempty"`
	Child *ChildInfo `json:"child,omitempty"`
	// Story is the story a watched_story_* message reports on: one the
	// receiving session started with a watch. The receiver is often a plain
	// chat with no work of its own, so this may be the only work named here.
	Story *StoryInfo `json:"story,omitempty"`
}

// StoryInfo identifies the story a watched_story_* message reports on.
type StoryInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// MessageEvent represents a message sent to the agent. Used for:
// - History replay: reconstructing past messages
// - Broadcast: notifying other clients when a message is sent
//
// Origin distinguishes user-typed messages (empty/"user") from system-driven
// automatic messages ("system"); Subtype and Meta describe the latter.
type MessageEvent struct {
	Content string
	Origin  MessageOrigin
	Subtype MessageSubtype
	Meta    *MessageMeta
	// MessageID is Pockode's own id for this message, minted by the client that
	// sent it — or by chat.Client.sendEvent for a sender that named none — so
	// that a later message_ingested record can name the message the agent read.
	// See MessageRecord.MessageID.
	MessageID string
	// Answering are the posted questions this message answers, if any. The
	// content still carries the answers in prose — that is what the agent reads
	// — and this is the structured copy a client draws the bubble from, so a
	// bubble never has to parse the prose back apart.
	Answering []QuestionAnswer
	// HTMLAction is what a page in the chat sent on the reader's press, when
	// Content is the text the agent was written from it (htmlpage.ActionText)
	// rather than anything the reader typed. Still the user's message: it
	// opens or joins a turn and drives a work like any other.
	HTMLAction *htmlpage.Action
	// Attachments describe the files the user sent with the message, by their
	// ids in the session's attachment store. What the agent was handed for each
	// is not recorded: that is the agent's business, decided at delivery.
	Attachments []FileBlock
	// ObservedAt is when the message reached Pockode, minted once where it is
	// sent (chat.Client.sendEvent) and handed to the process as the prompt's
	// moment too, so a turn this message opens began at exactly this instant
	// (session.TurnState.OpenedAt). See ObserveAt.
	ObservedAt time.Time
}

func (MessageEvent) EventType() EventType { return EventTypeMessage }
func (MessageEvent) isAgentEvent()        {}

func (e MessageEvent) ToRecord() MessageRecord {
	return MessageRecord{
		Content:     e.Content,
		Origin:      e.Origin,
		Subtype:     e.Subtype,
		Meta:        e.Meta,
		Answering:   e.Answering,
		MessageID:   e.MessageID,
		HTMLAction:  e.HTMLAction,
		Attachments: e.Attachments,
		ObservedAt:  optionalTime(e.ObservedAt),
	}
}

func (e MessageEvent) Encode() Wire { return e.ToRecord() }

// MessageIngestedEvent says the agent has taken in a message that arrived while
// it was already working, and that everything it produces from here answers
// that message rather than the one before it.
//
// It is the one signal a client needs to know where to cut: a message sent
// mid-turn is steered into the running turn, so the turn's own ending says
// nothing about which message the output belongs to (agent.Session.SendMessage).
// One turn has one ending; it can have any number of these.
//
// Both agents report it themselves, from the CLI echoing the message back at
// the moment it folds it into the conversation: Codex's userMessage item,
// Claude's replay under --replay-user-messages. Either lands between what
// answers the message before and what answers this one, so the boundary is
// exact — a message steered in while a long foreground tool runs is read only
// once that tool is done, and everything up to then still answers the message
// before it.
//
// It is only recorded for a message that did not open its turn. One that
// started its turn has nothing above it to cut away, so a signal for it would
// only add a boundary where the message record already is; which message that
// was is process.Process's to know, and it drops the read point by id (Codex's
// adapter passes it over before that, by the turn its echo is stamped with).
type MessageIngestedEvent struct {
	// MessageID names the message record the agent took in. Empty when the id
	// could not be established — an echo that carries none (Codex, for a
	// message sent without one). Claude reports nothing for such a message: its
	// echo would name an id the CLI minted, which no record carries.
	//
	// It is what says *which* of several messages queued into one turn a read
	// point belongs to, which position cannot: a client draws the reply after
	// it under that message, and leaves the ones queued behind it waiting. Every
	// client knows each message by this id — the sender too, which minted it —
	// so every tab, and a reload, lays the turn out alike. A read point without
	// one is applied where it sits.
	MessageID string
	// ObservedAt is when the agent's report reached Pockode — the moment the
	// reply before it ended and the one answering this message began; see
	// ObserveAt.
	ObservedAt time.Time
}

func (MessageIngestedEvent) EventType() EventType { return EventTypeMessageIngested }
func (MessageIngestedEvent) isAgentEvent()        {}

func (e MessageIngestedEvent) ToRecord() MessageIngestedRecord {
	return MessageIngestedRecord{MessageID: e.MessageID, ObservedAt: optionalTime(e.ObservedAt)}
}

func (e MessageIngestedEvent) Encode() Wire { return e.ToRecord() }

// HandsOverTo is the message an ending event hands over to, if it does; see
// DoneEvent.NextMessageID.
func HandsOverTo(event AgentEvent) string {
	switch e := event.(type) {
	case DoneEvent:
		return e.NextMessageID
	case ErrorEvent:
		return e.NextMessageID
	default:
		return ""
	}
}

// MessageDiscardedEvent says a Stop threw away a message the agent had not read
// yet: it will never be answered. Only Claude produces it — its Stop carries
// cancel_queued, which drops what the CLI has taken in but not folded into the
// turn (see claude.unreadMessages).
//
// It is the message's ending, recorded as what it is: something that happened
// to the message after it was sent. The message record stays as it was
// written. A message discarded now has no read point — the CLI never echoes one
// it cancelled — but older history can hold both, from when Pockode wrote
// Claude's read point the moment a message was handed over, so a client derives
// what to show from the two together. It lands inside the turn the Stop ended,
// ahead of that turn's interrupted record.
type MessageDiscardedEvent struct {
	// MessageID names the message record that was discarded. Unlike a read
	// point's, it is what a client has to go by: the position of this record
	// says nothing about which message it is about. Never empty — a message
	// with no record has no id to send the CLI, so it cannot be named as
	// discarded either.
	MessageID string
}

func (MessageDiscardedEvent) EventType() EventType { return EventTypeMessageDiscarded }
func (MessageDiscardedEvent) isAgentEvent()        {}

func (e MessageDiscardedEvent) ToRecord() MessageDiscardedRecord {
	return MessageDiscardedRecord{MessageID: e.MessageID}
}

func (e MessageDiscardedEvent) Encode() Wire { return e.ToRecord() }

// PermissionResponseEvent is the answer a permission request got, whoever gave
// it. Every answer is broadcast as well as stored — a person's too: the client
// that sent it already shows it, but every other client watching the session
// does not.
type PermissionResponseEvent struct {
	RequestID string
	Choice    PermissionChoiceName
	// By is who answered; empty is a person. See PermissionResponder.
	By PermissionResponder
	// Review is set whenever By is.
	Review *PermissionReview
	// ObservedAt is when the answer reached Pockode — the moment the call it
	// lets run could start; see ObserveAt.
	ObservedAt time.Time
}

func (PermissionResponseEvent) EventType() EventType { return EventTypePermissionResponse }
func (PermissionResponseEvent) isAgentEvent()        {}

func (e PermissionResponseEvent) ToRecord() PermissionResponseRecord {
	return PermissionResponseRecord{
		RequestID:  e.RequestID,
		Choice:     e.Choice,
		By:         e.By,
		Review:     e.Review,
		ObservedAt: optionalTime(e.ObservedAt),
	}
}

func (e PermissionResponseEvent) Encode() Wire { return e.ToRecord() }

type RawEvent struct {
	Content string
}

func (RawEvent) EventType() EventType { return EventTypeRaw }
func (RawEvent) isAgentEvent()        {}

func (e RawEvent) ToRecord() RawRecord {
	return RawRecord{Content: e.Content}
}

func (e RawEvent) Encode() Wire { return e.ToRecord() }

type CommandOutputEvent struct {
	Content string
}

func (CommandOutputEvent) EventType() EventType { return EventTypeCommandOutput }
func (CommandOutputEvent) isAgentEvent()        {}

func (e CommandOutputEvent) ToRecord() CommandOutputRecord {
	return CommandOutputRecord{Content: e.Content}
}

func (e CommandOutputEvent) Encode() Wire { return e.ToRecord() }
