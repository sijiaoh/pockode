package session

import "time"

// TurnPhase is what a session is doing right now, in three values that cover
// everything: it is producing output, it is stuck on something only someone
// else can clear, or it is neither.
//
// A phase is never assigned by hand: it is derived from TurnState.Open and
// TurnState.Blockers, every time, by phaseFor.
type TurnPhase string

const (
	// PhaseIdle is a session with no turn under way. The state a session is born
	// in, and the state every ending lands in.
	PhaseIdle TurnPhase = "idle"
	// PhaseRunning is a turn that is being worked on. It says nothing about how
	// often output arrives: a turn can be silent for as long as a tool call
	// takes.
	PhaseRunning TurnPhase = "running"
	// PhaseBlocked is a turn that is open but not being worked on, because
	// something outside the agent has to happen first. What, exactly, is in
	// TurnState.Blockers.
	PhaseBlocked TurnPhase = "blocked"
)

// BlockerKind names the two things a turn can be stuck on. The list is closed
// on purpose: each kind has a different thing that clears it and a different
// thing to do when it expires, so a third would need both answers before it
// could be added.
//
// A question is not one of them, and that is the point of the design this
// replaced. A blocker belongs to the process that raised it and dies with it; a
// question an agent posts belongs to the session and outlives every process,
// every turn and every restart — see TurnState.Unanswered.
type BlockerKind string

const (
	// BlockerPermission is a permission request on screen with no answer yet.
	// Cleared by an answer, by the agent withdrawing it, or by the death of the
	// process that raised it.
	BlockerPermission BlockerKind = "permission"
	// BlockerBackground is a turn parked on work that outlives the tool call
	// that started it. Nobody is going to answer it: it is cleared by the agent
	// producing content again, which is what resuming looks like.
	//
	// It is a blocker rather than a kind of running because the alternative was
	// tried and is what this model replaces — the adapter used to swallow the
	// CLI's end-of-turn frame so a two-hour wait read as one long thought, which
	// left every surface drawing a spinner for work nobody was doing.
	BlockerBackground BlockerKind = "background"
)

// Blocker is one thing a turn is stuck on.
//
// It belongs to the process incarnation that raised it, and that is the whole
// of its lifetime: only the process that raised a prompt can take its answer,
// and background work dies with the CLI that started it. A blocker therefore
// never outlives its process — see ReduceTurn's handling of SignalProcessEnded
// and SignalProcessStarted.
type Blocker struct {
	Kind BlockerKind `json:"kind"`
	// RequestID is the agent's own id for the prompt, and is what an answer
	// names. Empty for BlockerBackground, which nobody answers; that is also
	// what keeps a session to a single background blocker, since two of them
	// would be indistinguishable.
	RequestID string `json:"request_id,omitempty"`
	// RaisedAt is when the blocker appeared, which is what a budget is measured
	// from once one exists.
	RaisedAt time.Time `json:"raised_at"`
	// Reviewing says a permission request has been taken by the session's
	// permission reviewer (docs/unattended-mode.md), so it is not waiting on a
	// person — though a person may still answer it, and the first answer wins.
	// Set as the request is raised (TurnInput.Reviewing), when routing commits
	// to the reviewer: from then on the request is answered by the reviewer or
	// by Pockode's own deny, or ends with its process. Deciding it at the raise
	// rather than after is what keeps the raise itself from calling anyone —
	// the session going unread, a row saying "Needs permission" for a moment.
	// A request routing gives back to the person is never marked. Always false
	// for BlockerBackground.
	Reviewing bool `json:"reviewing,omitempty"`
}

// TurnOutcome is how the last turn ended. Empty until one has.
type TurnOutcome string

const (
	// OutcomeCompleted is a turn the agent finished.
	OutcomeCompleted TurnOutcome = "completed"
	// OutcomeFailed is a turn that stopped on an error the agent reported.
	OutcomeFailed TurnOutcome = "failed"
	// OutcomeAuthFailed is a failed turn the CLI attributed to its credentials.
	// Kept apart from failed because carrying on from it is pointless: every
	// turn after it fails the same way until somebody signs in, which only a
	// person can do.
	OutcomeAuthFailed TurnOutcome = "auth_failed"
	// OutcomeAborted is a turn that was taken away rather than finished: a user
	// interrupt, or its process being ended on purpose or along with the
	// server. Kept apart from failed because the two mean opposite things to
	// whatever drives the work — a failure is worth carrying on from, an abort
	// is the instruction not to.
	OutcomeAborted TurnOutcome = "aborted"
	// OutcomeProcessDied is a turn aborted by its process dying with nobody
	// having asked it to: killed from outside, crashed, or exited mid-turn. It
	// is an abort to whatever drives the work (Aborted) and an error to
	// whatever shows the session (Failed); its own value because a person has to
	// be told why the work stopped, which a stop they asked for needs no word of.
	OutcomeProcessDied TurnOutcome = "process_died"
)

// Failed reports whether the turn ended on an error, whatever was to blame:
// the CLI's own account of one, its credentials, or its process dying. They
// are kept apart for whatever drives a work; for anything that only asks "did
// it go wrong", they are one.
func (o TurnOutcome) Failed() bool {
	return o == OutcomeFailed || o == OutcomeAuthFailed || o == OutcomeProcessDied
}

// Aborted reports whether the turn was taken away rather than finished, on
// purpose or not.
func (o TurnOutcome) Aborted() bool {
	return o == OutcomeAborted || o == OutcomeProcessDied
}

// TurnState is what a session is doing, and it is the only place that fact is
// kept. Persisted with the session (SessionMeta.Turn), because the question
// "what is this session waiting for" has to be answerable about a session whose
// process is long gone.
//
// Phase is stored rather than recomputed on read so that what a client sees and
// what was written are the same value, but it is never assigned by hand: only
// ReduceTurn produces a TurnState, and it derives the phase from Open and
// Blockers every time (see phaseFor). A state with blockers is blocked, which is
// the invariant everything drawing this relies on.
type TurnState struct {
	Phase TurnPhase `json:"phase"`
	// Open says a turn is under way behind whatever is in its way.
	//
	// It is the one thing a phase cannot say on its own, and the case that needs
	// it is real: a CLI can raise a prompt *after* the turn it belonged to has
	// already reported its end. That session is blocked — somebody has to answer
	// — but there is no turn behind the prompt, so withdrawing it must leave the
	// session idle rather than inventing one. The old model kept this as a
	// second flag on the process for the same reason; what has changed is that
	// it is now an input to one rule instead of a rule of its own.
	Open bool `json:"open"`
	// Blockers are in the order they were raised. More than one is ordinary:
	// Claude can raise a second permission request while the first is still on
	// screen.
	Blockers []Blocker `json:"blockers,omitempty"`
	// Since is when this phase was entered, and it does not move while the phase
	// holds — an event that leaves the phase alone leaves this alone too, but
	// for a handover (TurnInput.NextMessageID), which stays running into a new
	// turn. It is what a phase budget is measured against.
	Since time.Time `json:"since"`
	// OpenedAt is when the open turn began, on this server's clock; zero while
	// Open is false. Unlike Since it does not move when the turn blocks and
	// resumes, which is what lets a turn's clock run on underneath a wait.
	//
	// Not stored and not sent. No open turn survives a restart (NormalizeTurn),
	// so a stored instant would never be read back; and the wire carries a
	// reading taken from it instead (rpc.NewTurn), so no client ever compares it
	// with its own clock.
	OpenedAt time.Time `json:"-"`
	// TurnID is the open turn's id, the one its turn_started record carries and
	// every record written while it is open is tagged with; empty while Open is
	// false. Not stored, for OpenedAt's reason: no open turn survives a restart.
	TurnID string `json:"-"`
	// EndedTurnID is the id of the turn that ended last in this process
	// incarnation, kept after a new one opens: the turn a straggler that turn
	// left behind belongs to (TurnInput.AfterTurn). Empty before this process
	// has ended a turn — a turn the previous process ended left nothing that
	// can still arrive. Not stored, for TurnID's reason.
	//
	// Left out of equal: it is bookkeeping for tagging records, not something
	// the session is doing, so a process starting or ending on an idle session
	// clears it without that counting as a turn change — which would wake the
	// settler and every turn listener for nothing. The store keeps the cleared
	// value all the same, since it applies every reduction in place.
	EndedTurnID string `json:"-"`
	// LastOutcome is how the previous turn ended, and is cleared the moment a
	// new turn starts. Reading it while Open is true would therefore be reading
	// about nothing.
	LastOutcome TurnOutcome `json:"last_outcome,omitempty"`
	// Unanswered are the questions this session has asked and nobody has
	// answered yet, oldest first.
	//
	// It is on the turn state but it is not a blocker, and the difference is the
	// whole point of it. A blocker belongs to the process incarnation that
	// raised it and dies with it, because only that process can take the answer.
	// A posted question belongs to the *session*: Pockode holds it, the answer
	// arrives later as an ordinary message, and neither the CLI ending its turn
	// nor the process being reaped nor the server restarting makes it any less
	// unanswered. So every signal that clears Blockers leaves this alone, and
	// there is no `expired` state for a question to reach.
	//
	// It also does not affect Phase: a session with a question outstanding is
	// running, idle or blocked exactly as it would have been without one.
	// Nothing is stuck — the agent posted it and carried on.
	Unanswered []PendingQuestion `json:"unanswered,omitempty"`
	// Delivered are the questions answered by a message the open turn may not
	// have read yet: a Stop can still discard it, and SignalMessageDiscarded
	// moves its questions back to Unanswered. Every turn ending clears it — a
	// message the CLI took in before its turn ended has been read, and only a
	// Stop discards — so it never outlives the turn it was answered in. The
	// exception is a handover (TurnInput.NextMessageID), which leaves the
	// session open: the message the next turn opens on — maybe the one carrying
	// an answer — is the CLI's still, so it is kept until a turn ends for good.
	// Ignoring which of them were read only costs keeping a few entries a Stop
	// can no longer name.
	//
	// Not stored and not sent, like OpenedAt and for the same reason: no turn
	// survives a restart, so neither does a message waiting to be read. It is
	// Pockode's bookkeeping for a discard that may never come; to a client the
	// question is answered until the discard says otherwise.
	Delivered []DeliveredAnswer `json:"-"`
}

// TurnSignal is one thing that happened to a session, in the vocabulary the
// reducer reads.
//
// It is deliberately not agent.EventType. Two reasons: the session package sits
// below agent and cannot import it, and — the one that would matter anyway —
// several distinct event types mean the same thing here while one event type
// (a `system` frame) means something different depending on what raised it. The
// translation from records to signals is agent.TurnInputOf, shared by the
// process that streams them (process.turnInputFor) and the reading of old
// histories (agent.InferHistoryTurns).
type TurnSignal string

const (
	// SignalProcessStarted is a new process incarnation for this session. It
	// owns nothing yet, so anything the previous one left behind is over.
	SignalProcessStarted TurnSignal = "process_started"
	// SignalPrompt is a prompt handed to the agent — typed by the user or sent
	// by Pockode itself. Either way a turn begins.
	SignalPrompt TurnSignal = "prompt"
	// SignalOutput is the agent putting something into the conversation: text, a
	// tool call, its thinking — anything but a result (SignalToolResult). This
	// is the only signal that ends a background wait — with SignalToolResult,
	// inside a turn — because it is the only one that proves the CLI has
	// resumed. The record of background work ending is not output, though it is
	// shown as a result: it arrives as SignalNoise (see agent.TurnInputOf).
	SignalOutput TurnSignal = "output"
	// SignalToolResult is what a tool call came back with. Inside a turn it is
	// output like any other. With no turn open it opens none: a result answers a
	// call the model made, so it can only belong to the turn that call was made
	// in — one that has ended — and never be the CLI resuming, which is the
	// model writing something new. It is reported as happening in the turn that
	// ended last (TurnState.EndedTurnID), as a straggler is.
	//
	// The case this exists for is Claude's Stop: the CLI acknowledges the
	// interrupt (the turn's ending), then answers each call still in flight with
	// a refusal ("The user doesn't want to proceed with this tool use"), then
	// reports the aborted turn's result — a second ending. Read as output, the
	// refusals would open a turn only that second ending closes: a phantom turn
	// per Stop, with the refusals filed under it rather than under the turn
	// they were refused in.
	SignalToolResult TurnSignal = "tool_result"
	// SignalNoise is the agent's process saying something that is not content —
	// a `system` frame, a live progress line. It moves nothing at all, and the
	// two things it must not do are why it is named rather than dropped at the
	// translation.
	//
	// It does not clear a background blocker: the background task list changing
	// is itself a `system` frame, so treating it as resumption would make a task
	// *finishing* look like the turn coming back. And it does not open a turn:
	// noise keeps arriving after a turn is over, and a turn nothing started is a
	// turn nothing will end.
	SignalNoise TurnSignal = "noise"
	// SignalPermissionRaised carries the RequestID an answer will name.
	SignalPermissionRaised TurnSignal = "permission_raised"
	// SignalBackgroundParked is the turn being parked on background work.
	SignalBackgroundParked TurnSignal = "background_parked"
	// SignalRequestCancelled is the agent withdrawing a prompt it no longer
	// needs answered. The wait ends; the turn does not.
	SignalRequestCancelled TurnSignal = "request_cancelled"
	// SignalAnswered is the user answering a prompt. The turn resumes.
	SignalAnswered TurnSignal = "answered"
	// SignalDone, SignalFailed, SignalAuthFailed and SignalInterrupted are the
	// endings an agent's events report. What each ends the turn as is
	// TurnInput.Outcome's to say.
	SignalDone        TurnSignal = "done"
	SignalFailed      TurnSignal = "failed"
	SignalAuthFailed  TurnSignal = "auth_failed"
	SignalInterrupted TurnSignal = "interrupted"
	// SignalQuestionPosted is a question Pockode has taken charge of, carried on
	// TurnInput.Question. Unlike SignalPermissionRaised it blocks nothing: the
	// agent went on working, and the answer will reach it as a message.
	SignalQuestionPosted TurnSignal = "question_posted"
	// SignalQuestionResolved is a posted question leaving the unanswered list,
	// named by TurnInput.RequestID. One signal for all three ways out —
	// answered, declined, withdrawn by the agent — because the list only records
	// that a question is outstanding, and which of the three it was is a fact
	// about the past, kept in the transcript where facts about the past belong.
	//
	// TurnInput.MessageID says the answer went out in that message, and the
	// question is held in Delivered until the message is surely read. Without
	// one the question is let go entirely, Delivered included: a withdrawal
	// means nobody is waiting for its answer, read or not.
	SignalQuestionResolved TurnSignal = "question_resolved"
	// SignalMessageDiscarded is a Stop throwing away the message named by
	// TurnInput.MessageID before the agent read it. The questions it answered
	// are unanswered again. It moves nothing else: the turn ends on the
	// interrupt that follows it.
	SignalMessageDiscarded TurnSignal = "message_discarded"
	// SignalProcessEnded is the process going away — reaped, closed, crashed, or
	// killed with the server. Every blocker it raised expires with it, and a
	// turn still open when it arrives was aborted — by the process's own death if
	// nobody asked for it (TurnInput.ProcessDied).
	SignalProcessEnded TurnSignal = "process_ended"
)

// IsContent reports the signals that are the agent putting something into the
// conversation — the ones a straggler (TurnInput.AfterTurn) can be.
func (s TurnSignal) IsContent() bool {
	return s == SignalOutput || s == SignalToolResult
}

// EndsTurn reports the signals that end a turn open when they arrive: the four
// endings the agent reports, and the two ways the process carrying the turn
// stops carrying it. ReduceTurn is the rule; this is it stated for a reader of
// a history, which sees an ending as a record and cannot ask the reducer
// (projection.State.OpenTurn). TestEndsTurnIsWhatReduceTurnEndsOn holds the two
// together.
func (s TurnSignal) EndsTurn() bool {
	switch s {
	case SignalDone, SignalFailed, SignalAuthFailed, SignalInterrupted,
		SignalProcessEnded, SignalProcessStarted:
		return true
	default:
		return false
	}
}

// TurnInput is one signal plus what the reducer needs to act on it.
type TurnInput struct {
	Signal TurnSignal
	// RequestID names the prompt a raise, an answer or a cancellation is about.
	// Ignored by every other signal.
	RequestID string
	// Question is the question SignalQuestionPosted is about. Ignored by every
	// other signal, and required by that one — a posted signal without it moves
	// nothing.
	Question *PendingQuestion
	// NextMessageID says the agent goes straight on from the ending this input
	// carries into a turn opened by that message, one it already holds and has
	// not read yet: Claude starts on a message queued behind its turn the
	// moment the turn's result is out, but says nothing until the model's first
	// output, seconds later (claude.unreadMessages). Read on SignalDone,
	// SignalFailed and SignalAuthFailed only — the CLI dequeues after a failed
	// turn as after a finished one, while a Stop throws queued messages away —
	// and only when a turn is open for it to end.
	//
	// The turn ends and the next one opens in this one reduction, as sending a
	// prompt to an idle session opens one at once: whoever reads the state —
	// the settler, the unread mark, a client — never sees the session idle
	// between the two, which would read as the agent having stopped.
	NextMessageID string
	// OnlyTurnID makes the input apply only while that turn is the one open;
	// otherwise it is dropped whole (TurnTransition.Dropped). For an ending
	// decided off the stream — the lapse of a handover — which reaches the
	// reducer after the agent's own events may have moved the turn on: the
	// check has to be made here, where every reduction is serialized.
	OnlyTurnID string
	// MessageID names the message SignalQuestionResolved delivered an answer in,
	// or the one SignalMessageDiscarded says was thrown away. The reducer
	// ignores it for every other signal; on SignalPrompt it is the prompt's own
	// message, which the turn_started of a turn it opens names
	// (chatstream.Sequencer.Advance).
	MessageID string
	// ProcessDied says the agent's process is gone and nobody asked it to go.
	// Read on the two signals that can report it: SignalFailed, for the error
	// that says what killed it, which arrives first, and SignalProcessEnded.
	// Whichever finds the turn open ends it as OutcomeProcessDied.
	ProcessDied bool
	// Reviewing is SignalPermissionRaised's request going to the session's
	// permission reviewer (Blocker.Reviewing). Ignored by every other signal.
	Reviewing bool
	// TurnID is the id the turn this input opens is given, if it opens one.
	// Minted by the caller (chatstream.Sequencer), which is what keeps the
	// reducer a function of its arguments; ignored when no turn starts.
	TurnID string
	// AfterTurn says the input is content a turn that has already ended left
	// behind (agent.MarkAfterTurn): it happened in the turn that ended last
	// (TurnState.EndedTurnID), whatever is open now, and is reported as
	// happening there. Only an agent that announces every turn it opens can
	// know this, so for Claude it is never set: content after Claude's ending
	// opens a turn of its own — except a tool result, which the reducer files
	// under the ended turn by itself (SignalToolResult).
	AfterTurn bool
	// At is when this happened. Supplied by the caller rather than read from the
	// clock inside so that the reducer stays a function of its arguments.
	At time.Time
}

// TurnTransition is the result of one input: the state that follows, plus the
// two things about the step itself that cannot be read off the state afterwards.
type TurnTransition struct {
	State TurnState
	// Expired are the blockers this input ended without them being resolved —
	// nobody answered, and now nobody can. They are reported rather than merely
	// dropped because the record of a blocker's fate is Pockode's own: a CLI
	// killed with SIGKILL may not have written so much as the assistant message
	// that raised the question, so its transcript cannot be asked what happened.
	//
	// Empty for a blocker that was answered or withdrawn: those were resolved.
	Expired []Blocker
	// Ended is set when this input ended a turn. State.LastOutcome says how.
	// It is reported here rather than read off the state afterwards because the
	// state cannot tell a turn that just ended from one that ended earlier, and
	// a turn must be reported over exactly once.
	//
	// Ended and Started both set is a handover (TurnInput.NextMessageID): Turn
	// is the turn that ended, and State.TurnID the one that opened.
	Ended bool
	// Started is Ended's opposite number: this input opened a turn that was not
	// open. Reported for the same reason — the state afterwards cannot tell a
	// turn this input started from one that was already running — and read by
	// process.Process.SendMessage, where "did my prompt start this turn, or join
	// one?" decides whether the message has a read point at all
	// (agent.MessageIngestedEvent). Asking that of the state beforehand would be
	// a race: two sends reaching one idle session would both believe they
	// started it.
	Started bool
	// Turn is the id of the turn this input happened in: the one open after it,
	// or the one it ended; for a straggler (TurnInput.AfterTurn, or a
	// SignalToolResult with no turn open), the turn that ended last. Empty when
	// no turn was open on either side — an ending repeated after the turn was
	// over, output nobody's turn holds. The state cannot say it for an ending,
	// which clears State.TurnID.
	Turn string
	// Changed is false when the input left the state exactly as it was, which is
	// the common case — most of a turn's events are output, and the second one
	// says nothing the first did not. It is what keeps a persisted TurnState
	// from being rewritten once per event.
	Changed bool
	// Dropped says the input was not applied at all, its turn being over
	// (TurnInput.OnlyTurnID): nothing it carries is to be written either.
	Dropped bool
}

// HandedOver reports a turn ending into the next one in this transition
// (TurnInput.NextMessageID).
func (t TurnTransition) HandedOver() bool {
	return t.Ended && t.Started
}

// ReduceTurn is the single rule for how a session's turn state changes. Every
// caller goes through it, including the ones that want a turn to end: a reaper
// with an expired lease sends the signal for the ending it wants rather than
// writing the state itself, so there is exactly one place where the transitions
// are defined and exactly one place they can be wrong.
//
// Pure, and it is worth keeping that way. This is the function that decides
// whether a session is stuck, and the alternative to testing it by enumerating
// event sequences is testing it by running agents.
func ReduceTurn(state TurnState, in TurnInput) TurnTransition {
	// A session written before turn state existed reads back with an empty
	// phase. Filling it in here rather than at every call site is what lets the
	// index be read as it is, with no migration pass over the file.
	state = state.withPhaseDefaulted()
	if in.OnlyTurnID != "" && (!state.Open || state.TurnID != in.OnlyTurnID) {
		return TurnTransition{State: state, Dropped: true}
	}

	next := state
	next.Blockers = cloneBlockers(state.Blockers)
	next.Unanswered = cloneQuestions(state.Unanswered)
	next.Delivered = cloneDelivered(state.Delivered)

	var expired []Blocker
	ended, handover := false, false

	switch in.Signal {
	case SignalProcessStarted:
		// A new incarnation owns nothing. Anything still listed was raised by the
		// process before it and cannot be answered now, so it expires here rather
		// than surviving as a blocker no answer can reach. Normally there is
		// nothing to expire — SignalProcessEnded already cleared it — and this is
		// what covers the case where the server died before that arrived.
		expired = next.Blockers
		next.Blockers = nil
		next.Open = false
		ended = state.Open
		if ended {
			next.LastOutcome = OutcomeAborted
		}

	case SignalPrompt:
		// Sending instead of answering abandons whatever was on screen. The
		// process is still alive, but the prompt it was holding open has been
		// overtaken, and the turn that follows is a new one.
		//
		// The send path does not let a user reach this with a permission request
		// outstanding — the CLI would not read the message anyway
		// (chat.ErrTurnAwaitingAnswer) — so what this rule covers in practice is
		// a background wait being overtaken, and the race in which a request is
		// raised between that check and this input. The rule stays general
		// because the reducer is where a blocker's fate is decided, and a
		// blocker nobody can answer must not survive as one.
		expired = next.Blockers
		next.Blockers = nil
		next.Open = true

	case SignalOutput:
		// The only signal that ends a background wait, and it ends every one of
		// them: content is the CLI resuming, and it resumes once.
		next.Blockers = dropKind(next.Blockers, BlockerBackground)
		next.Open = true

	case SignalToolResult:
		// Output inside a turn; outside one, a straggler of the turn that ended
		// (see the attribution below), which moves nothing.
		if state.Open {
			next.Blockers = dropKind(next.Blockers, BlockerBackground)
		}

	case SignalNoise:
		// Empty on purpose, and the emptiness is the rule: noise moves nothing.
		//
		// It used to open a turn, and that was a bug with a long tail. Noise goes
		// on arriving after a turn is over — a background task that outlived its
		// budget keeps reporting progress, a CLI emits system frames on the way
		// up — so reading it as a turn left a session running with nothing to end
		// it, because nothing had started one. No ending was coming, and no lease
		// could collect the process. Content is what starts a turn nobody
		// prompted (SignalOutput): content is the agent actually saying
		// something.
		//
		// Listed rather than left to fall through so that the translation has
		// somewhere to send these events and this reasoning has somewhere to
		// live. Do not delete the case as dead code.

	case SignalAnswered:
		// Resolved, not expired: someone dealt with it. A signal naming a request
		// that is not listed is not an error — an answer can race the agent
		// withdrawing the same prompt — it simply removes nothing, and the answer
		// still hands the agent something to do.
		next.Blockers = dropRequest(next.Blockers, in.RequestID)
		next.Open = true

	case SignalPermissionRaised:
		next.Blockers = addBlocker(next.Blockers, Blocker{
			Kind: BlockerPermission, RequestID: in.RequestID, RaisedAt: in.At,
			Reviewing: in.Reviewing,
		})

	case SignalBackgroundParked:
		next.Blockers = addBlocker(next.Blockers, Blocker{
			Kind: BlockerBackground, RaisedAt: in.At,
		})

	case SignalRequestCancelled:
		// The agent withdrawing a prompt ends that wait and nothing else. Open is
		// deliberately untouched: a withdrawal during a turn leaves the turn
		// running, and a withdrawal of a prompt that outlived its turn leaves the
		// session idle. Reading it as either one outright gets the other wrong.
		next.Blockers = dropRequest(next.Blockers, in.RequestID)

	case SignalDone, SignalFailed, SignalAuthFailed, SignalInterrupted:
		expired = next.Blockers
		next.Blockers = nil
		next.Open = false
		// Reported once. Agents can announce the same ending twice — Codex
		// answers an aborted call itself while Pockode synthesizes a response for
		// the same call — and a second ending reads downstream as a second stop.
		ended = state.Open
		if ended {
			next.LastOutcome = in.Outcome()
		}
		// Never on a Stop: it discards what was queued (SignalMessageDiscarded),
		// and a stop has to settle as one.
		handover = ended && in.NextMessageID != "" && in.Signal != SignalInterrupted
		if handover {
			next.Open = true
		}

	case SignalQuestionPosted:
		// Appended, never replacing: a session can hold several questions at
		// once, and they are drawn oldest first.
		if in.Question != nil {
			next.Unanswered = addQuestion(next.Unanswered, *in.Question)
		}

	case SignalQuestionResolved:
		// Naming a question that is not listed removes nothing, which is what
		// makes withdrawing one idempotent — two callers can reach the same
		// question at once (a user answering as the agent withdraws it), and the
		// loser must not be an error.
		if in.MessageID == "" {
			next.Delivered = dropDelivered(next.Delivered, func(d DeliveredAnswer) bool {
				return d.Question.RequestID == in.RequestID
			})
		} else if q, listed := next.PendingQuestionFor(in.RequestID); listed {
			next.Delivered = append(next.Delivered, DeliveredAnswer{Question: q, MessageID: in.MessageID})
		}
		next.Unanswered = dropQuestion(next.Unanswered, in.RequestID)

	case SignalMessageDiscarded:
		// Appended like a newly posted question rather than put back where it
		// was: the list is the order questions reached the user, and this one
		// reaches them again now.
		for _, d := range next.Delivered {
			if in.MessageID != "" && d.MessageID == in.MessageID {
				next.Unanswered = addQuestion(next.Unanswered, d.Question)
			}
		}
		next.Delivered = dropDelivered(next.Delivered, func(d DeliveredAnswer) bool {
			return d.MessageID == in.MessageID
		})

	case SignalProcessEnded:
		expired = next.Blockers
		next.Blockers = nil
		next.Open = false
		ended = state.Open
		if ended {
			// Whatever the turn was doing, it did not finish it.
			next.LastOutcome = in.Outcome()
		}
	}

	// A turn that has just started says nothing about the one before it. Keyed
	// on the transition rather than on the signal so that every way a turn can
	// begin clears it the same way: a prompt, output the CLI resumed by itself,
	// an answer to a prompt that outlived its turn.
	started := (next.Open && !state.Open) || handover
	if started {
		next.LastOutcome = ""
		next.OpenedAt = in.At
		next.TurnID = in.TurnID
	}
	turn := next.TurnID
	if ended {
		// The turn that was open, which a handover has already replaced.
		turn = state.TurnID
		next.EndedTurnID = turn
	}
	switch in.Signal {
	case SignalProcessStarted, SignalProcessEnded:
		// Whatever ended in another incarnation, nothing of it can arrive
		// through this one.
		next.EndedTurnID = ""
	}
	afterTurn := in.AfterTurn || (in.Signal == SignalToolResult && !state.Open)
	if afterTurn && next.EndedTurnID != "" {
		turn = next.EndedTurnID
	}
	if !next.Open {
		next.OpenedAt = time.Time{}
		next.TurnID = ""
		// Read, all of them: a turn ends only once the CLI has taken in every
		// message written before it, and the one thing that discards a message
		// — a Stop — reports it ahead of the ending (SignalMessageDiscarded).
		next.Delivered = nil
	}

	next.Phase = phaseFor(next.Open, next.Blockers)
	// A handover stays running, but the turn is a new one, and a turn budget
	// (LeaseTurn) is measured from its start.
	if next.Phase != state.Phase || handover {
		next.Since = in.At
	}

	return TurnTransition{
		State:   next,
		Expired: expired,
		Ended:   ended,
		Started: started,
		Turn:    turn,
		Changed: !next.equal(state),
	}
}

// phaseFor is the only place a phase is decided, and it reads the blockers
// first: a turn with something in its way is blocked, whatever else is true, so
// that nothing drawing this has to look past the phase to find out. Open is what
// separates the other two — and it only ever becomes false by a turn being
// ended, which is what makes silence (a turn that has been quiet for an hour)
// read as running rather than as over.
func phaseFor(open bool, blockers []Blocker) TurnPhase {
	switch {
	case len(blockers) > 0:
		return PhaseBlocked
	case open:
		return PhaseRunning
	default:
		return PhaseIdle
	}
}

// Outcome is how a turn this input ends has ended; meaningful only for the
// signals that end one (EndsTurn).
func (in TurnInput) Outcome() TurnOutcome {
	switch {
	case in.ProcessDied && (in.Signal == SignalFailed || in.Signal == SignalProcessEnded):
		return OutcomeProcessDied
	case in.Signal == SignalDone:
		return OutcomeCompleted
	case in.Signal == SignalFailed:
		return OutcomeFailed
	case in.Signal == SignalAuthFailed:
		return OutcomeAuthFailed
	default:
		return OutcomeAborted
	}
}

// addBlocker appends unless the same prompt is already listed. A CLI can repeat
// a request id (Claude re-sends a control request it has not had an answer to),
// and two entries for one prompt would need two answers to clear.
func addBlocker(blockers []Blocker, b Blocker) []Blocker {
	for _, existing := range blockers {
		if existing.Kind == b.Kind && existing.RequestID == b.RequestID {
			return blockers
		}
	}
	return append(blockers, b)
}

func dropKind(blockers []Blocker, kind BlockerKind) []Blocker {
	kept := blockers[:0]
	for _, b := range blockers {
		if b.Kind != kind {
			kept = append(kept, b)
		}
	}
	return kept
}

// dropRequest removes the prompt an answer or a cancellation names. Background
// blockers have no request id and are never removed this way, which is why an
// empty RequestID matches nothing.
func dropRequest(blockers []Blocker, requestID string) []Blocker {
	if requestID == "" {
		return blockers
	}
	kept := blockers[:0]
	for _, b := range blockers {
		if b.RequestID != requestID {
			kept = append(kept, b)
		}
	}
	return kept
}

// addQuestion appends unless the same request is already listed. Posting is the
// only caller and ids are server-generated, so this cannot happen by accident —
// it is here because a list that could hold one question twice would need two
// answers to clear it, and that failure is silent.
func addQuestion(questions []PendingQuestion, q PendingQuestion) []PendingQuestion {
	for _, existing := range questions {
		if existing.RequestID == q.RequestID {
			return questions
		}
	}
	return append(questions, q)
}

func dropQuestion(questions []PendingQuestion, requestID string) []PendingQuestion {
	if requestID == "" {
		return questions
	}
	kept := questions[:0]
	for _, q := range questions {
		if q.RequestID != requestID {
			kept = append(kept, q)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func cloneQuestions(questions []PendingQuestion) []PendingQuestion {
	if len(questions) == 0 {
		return nil
	}
	out := make([]PendingQuestion, len(questions))
	copy(out, questions)
	return out
}

func cloneDelivered(delivered []DeliveredAnswer) []DeliveredAnswer {
	if len(delivered) == 0 {
		return nil
	}
	out := make([]DeliveredAnswer, len(delivered))
	copy(out, delivered)
	return out
}

func dropDelivered(delivered []DeliveredAnswer, drop func(DeliveredAnswer) bool) []DeliveredAnswer {
	kept := delivered[:0]
	for _, d := range delivered {
		if !drop(d) {
			kept = append(kept, d)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func cloneBlockers(blockers []Blocker) []Blocker {
	if len(blockers) == 0 {
		return nil
	}
	out := make([]Blocker, len(blockers))
	copy(out, blockers)
	return out
}

func (t TurnState) equal(other TurnState) bool {
	if t.Phase != other.Phase || t.Open != other.Open ||
		!t.Since.Equal(other.Since) || !t.OpenedAt.Equal(other.OpenedAt) ||
		t.TurnID != other.TurnID || t.LastOutcome != other.LastOutcome {
		return false
	}
	if len(t.Blockers) != len(other.Blockers) {
		return false
	}
	for i := range t.Blockers {
		if t.Blockers[i].Kind != other.Blockers[i].Kind ||
			t.Blockers[i].RequestID != other.Blockers[i].RequestID ||
			!t.Blockers[i].RaisedAt.Equal(other.Blockers[i].RaisedAt) ||
			t.Blockers[i].Reviewing != other.Blockers[i].Reviewing {
			return false
		}
	}
	if !sameQuestions(t.Unanswered, other.Unanswered) {
		return false
	}
	if len(t.Delivered) != len(other.Delivered) {
		return false
	}
	for i := range t.Delivered {
		if t.Delivered[i].Question.RequestID != other.Delivered[i].Question.RequestID ||
			t.Delivered[i].MessageID != other.Delivered[i].MessageID {
			return false
		}
	}
	return true
}

// sameQuestions compares the identities and the order only: a question's text
// never changes once posted, so two lists naming the same requests in the same
// order are the same list.
func sameQuestions(a, b []PendingQuestion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].RequestID != b[i].RequestID {
			return false
		}
	}
	return true
}

// NewTurnState is the state a session is born in: idle, with nothing behind it,
// as of now.
//
// Spelled out rather than left to the zero value, which withPhaseDefaulted also
// reads as idle. The phase goes on the wire now, and an empty string is not one
// of the three values a client knows — so a session gets a real one the moment
// it exists, and the default below is left to cover only what it was written
// for: index entries from builds before this field.
func NewTurnState(now time.Time) TurnState {
	return TurnState{Phase: PhaseIdle, Since: now}
}

// withUnanswered is NewTurnState's one accepted addition: the questions a fork
// inherits, which are part of the state it is born in rather than something
// that happens to it afterwards. A signal per question would be the same
// end state reached through four index writes and four notifications, each
// showing a half-built fork to every client watching (see ForkSpec).
func (t TurnState) withUnanswered(questions []PendingQuestion) TurnState {
	t.Unanswered = cloneQuestions(questions)
	return t
}

// withPhaseDefaulted reads an absent phase as idle, which is what it means: a
// session that has never had a turn, and every session stored by a build from
// before this field.
func (t TurnState) withPhaseDefaulted() TurnState {
	if t.Phase == "" {
		t.Phase = PhaseIdle
	}
	return t
}

// BlockedOn reports whether a blocker of this kind is in the way.
func (t TurnState) BlockedOn(kind BlockerKind) bool {
	for _, b := range t.Blockers {
		if b.Kind == kind {
			return true
		}
	}
	return false
}

// AwaitingAnswerTo reports whether this prompt is still waiting for its answer.
//
// It is what makes an answer refusable: only the process that raised a prompt
// can take its answer, so an answer naming a request this turn no longer lists
// has arrived too late — the prompt expired, the agent withdrew it, or another
// client answered first — and handing it to the CLI anyway would open a turn
// that nothing is going to end.
func (t TurnState) AwaitingAnswerTo(requestID string) bool {
	for _, b := range t.Blockers {
		if b.RequestID != "" && b.RequestID == requestID {
			return true
		}
	}
	return false
}

// PendingQuestionFor returns the posted question with this request id, if it is
// still unanswered.
func (t TurnState) PendingQuestionFor(requestID string) (PendingQuestion, bool) {
	if requestID == "" {
		return PendingQuestion{}, false
	}
	for _, q := range t.Unanswered {
		if q.RequestID == requestID {
			return q, true
		}
	}
	return PendingQuestion{}, false
}

// AwaitingUserAnswer reports whether the turn is stuck on an answer — a
// permission request, including one under review (Blocker.Reviewing), which a
// person may still answer and which still holds the CLI. Whether a person is
// the one needed is AwaitingPerson's question, not this. This is what the
// session's old NeedsInput flag used to be stored as, and deriving it is why
// that flag is gone: a stored copy had to be cleared by whoever cleared the
// thing it described, from three different places, and a missed one left a
// session marked as waiting forever.
func (t TurnState) AwaitingUserAnswer() bool {
	return t.BlockedOn(BlockerPermission)
}

// AwaitingPerson reports whether the turn waits on a permission request that
// nobody but a person is answering — one not under review (Blocker.Reviewing).
// The turn resumes only once every request is answered, so one such request is
// enough, whatever a reviewer does with the rest.
func (t TurnState) AwaitingPerson() bool {
	for _, b := range t.Blockers {
		if b.Kind == BlockerPermission && !b.Reviewing {
			return true
		}
	}
	return false
}

// WaitingForBackground reports whether the turn is parked on background work.
func (t TurnState) WaitingForBackground() bool {
	return t.BlockedOn(BlockerBackground)
}

// InProgress reports whether a turn is open at all, blocked or running. A
// process with one still owes an ending.
//
// Not "the phase is not idle": a prompt raised after its turn already ended
// leaves a blocked session with no turn behind it (see TurnState.Open).
func (t TurnState) InProgress() bool {
	return t.Open
}

// NormalizeTurn is what a stored TurnState becomes when it is read back after a
// restart, and it is why there is no migration script for the session index.
//
// Every blocker belongs to a process incarnation, and no incarnation survives a
// restart, so a session that was mid-turn when the server stopped is a session
// whose turn was aborted — whatever the file says. Reducing the stored state
// with SignalProcessEnded is how that is stated: the same rule that handles a
// process dying while the server runs, applied to the whole index at load.
//
// It is also what a session written by an older build gets. Those carry no turn
// at all, which reads back as the zero value, and the zero phase is idle — so
// the reduction is a no-op for them and the obsolete needs_input they still
// carry on disk is simply not read.
func NormalizeTurn(state TurnState, now time.Time) TurnTransition {
	return ReduceTurn(state, TurnInput{Signal: SignalProcessEnded, At: now})
}

// ReadTurns reports the turn state of every session in a data directory,
// without building a store over it.
//
// It exists for the work list, which spans worktrees: a work's activity is
// derived from the turn of the session it runs in, and most of those sessions
// live in worktrees nobody has opened. Building a store for one would start
// watchers, a process manager and git watches because somebody looked at a row.
//
// Every state is normalised on the way out, by the DirReader it reads through:
// a directory nobody has opened has no processes, so a turn the file still
// reports as running is a turn the last run left behind.
func ReadTurns(dataDir string) (map[string]TurnState, error) {
	sessions, err := NewDirReader(dataDir).List()
	if err != nil {
		return nil, err
	}

	turns := make(map[string]TurnState, len(sessions))
	for _, meta := range sessions {
		turns[meta.ID] = meta.Turn
	}
	return turns, nil
}
