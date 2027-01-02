package work

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// MessageSender sends system-driven automatic messages to agent sessions.
// Satisfied by *chat.Client. A send to a session that does not exist fails
// with an error wrapping session.ErrSessionNotFound.
type MessageSender interface {
	SendSystemMessage(ctx context.Context, sessionID, content string, subtype agent.MessageSubtype, meta *agent.MessageMeta) error
}

// SenderResolver resolves the MessageSender for a given worktree so that a
// work's automatic follow-up messages reach the worktree the work actually runs
// in. It returns a release func the caller MUST invoke once the send completes
// (worktrees are reference-counted). Satisfied by the worktree Manager.
type SenderResolver interface {
	ResolveSender(worktree string) (sender MessageSender, release func(), err error)
}

// staticResolver routes every worktree to a single sender. Used by SetSender
// for tests and callers that don't need per-worktree routing.
type staticResolver struct{ sender MessageSender }

func (s staticResolver) ResolveSender(string) (MessageSender, func(), error) {
	return s.sender, func() {}, nil
}

// RoleProvider reads what the engine's messages quote of an agent role.
// The work package uses this interface to avoid importing agentrole.
type RoleProvider interface {
	GetSteps(agentRoleID string) ([]string, error)
	GetInstructions(agentRoleID string) (string, error)
}

// SessionTerminator ends the agent process behind a work's session. Satisfied by
// the worktree Manager.
//
// It exists because a work leaving active is the one thing that takes a
// session's lease away: the lease table asks "what is this turn waiting for",
// and nothing it can see knows that the work above it has been handed back to a
// person, or finished. What is terminated is the process; the session id and its
// transcript stay, which is what makes Reopen and Restart resume rather than
// start over.
type SessionTerminator interface {
	// StopSession ends the process now. The user asked for the work to stop, and
	// a turn still running is precisely what they asked to be rid of.
	StopSession(worktree, sessionID string)
	// RetireSession lets the current turn finish and then ends the process.
	// Anything raised inside that grace — a question, a permission request — is
	// cancelled with a reason saying the work has closed, because nobody is
	// coming back to it.
	RetireSession(worktree, sessionID string)
}

// DefaultMaxNudges is how many times in a row the engine will tell an agent to
// carry on before handing the work to a person instead.
//
// A nudge is a guess that the agent stopped mid-task; three of them in a row
// with nothing to show is evidence the guess is wrong, and an agent that has
// nothing left to do will answer every further nudge with another empty turn.
const DefaultMaxNudges = 3

// Engine drives work items. It is the only thing that moves a work item without
// being told to by a person or by an agent, and it has exactly nine inputs:
//
//   - HandleTurnEnded — a turn of the work's session settled.
//   - HandleUserMessage — the user handed the session something to go on.
//   - HandleAnswer — questions the agent had posted were answered, by the user
//     or by another agent.
//   - HandleQuestionsPosted — this session's agent posted questions, which the
//     story above it may be able to answer, or — a story's own questions — the
//     session watching the story may.
//   - HandleQuestionsSettled — questions this session's agent posted stopped
//     waiting, which whoever HandleQuestionsPosted told about them has to hear.
//   - OnWorkChange (a child leaving active) — a subtask finished, or stopped
//     being something its parent's wait could be waiting for. A watched story
//     closing or stopping is read off the same event.
//   - OnSessionDeleted — the work's session, or a story's watcher, was deleted.
//   - RecoverStartup — the server started with work left over from a previous run.
//   - OnWorkChange / OnCommentChange (a notified change) — someone changed an
//     active work in a way its agent is to be told of (Store.ClaimPendingUpdates).
//     HandleTurnChanged is the same input tried again, once a turn that could
//     not be told of it — one held by a permission request — has moved on.
//
// There are no other triggers and no special cases beside them. What the old
// AutoResumer and StatusSyncer did with process state changes is gone: a process
// state is not a work state, and every rule that read one turned out to be a
// rule about a turn ending, which is what this reads instead (session.TurnSettler).
type Engine struct {
	store        Store
	resolver     atomic.Pointer[SenderResolver]
	roleProvider atomic.Pointer[RoleProvider]
	terminator   atomic.Pointer[SessionTerminator]
	turns        atomic.Pointer[TurnSource]
	endings      atomic.Pointer[EndingSource]
	ctx          context.Context
	cancel       context.CancelFunc
	maxNudges    int

	// deliveryMu guards what input 9 keeps per session between one turn
	// change and the next (HandleTurnChanged): retryOnTurnChange, the work
	// whose changes could not be delivered to it, to be tried again; and
	// steered, the notices sent into its open turn that the agent may not have
	// read yet, to be put back if that turn is aborted. Memory only — a server
	// restart takes every process, and every turn and request with it.
	deliveryMu        sync.Mutex
	retryOnTurnChange map[string]string
	steered           map[string][]PendingUpdates

	// Tracks every follow-up goroutine so Stop can wait for the writes they make.
	// spawnMu orders registration against cancellation: without it a follow-up
	// scheduled just as Stop runs could add to wg after Stop began waiting.
	spawnMu sync.Mutex
	wg      sync.WaitGroup
}

func NewEngine(store Store, maxNudges int) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{
		store:     store,
		ctx:       ctx,
		cancel:    cancel,
		maxNudges: maxNudges,

		retryOnTurnChange: make(map[string]string),
		steered:           make(map[string][]PendingUpdates),
	}
}

// Stop refuses every further input and waits for the ones in flight to return,
// so that a stopped engine is no longer writing to the work store or sending
// messages into agent sessions. Both kinds count: the follow-ups it runs on
// goroutines of its own, and the inputs it answers on the caller's (see enter).
func (e *Engine) Stop() {
	e.spawnMu.Lock()
	e.cancel()
	e.spawnMu.Unlock()

	e.wg.Wait()
}

// enter registers work about to be done on the caller's own goroutine, so that
// Stop waits for it and a stopped engine refuses to start it. It reports whether
// the caller may proceed; if it does, the caller must call leave.
//
// The inputs that need it are the ones nobody else is holding open: a settled
// turn ending arrives on a timer of the session layer's, and the engine's answer
// to it writes the work store and sends a message. Without this, Stop returns
// while that is still in flight — and "a stopped engine is no longer writing" is
// the whole of what Stop is for.
func (e *Engine) enter() bool {
	e.spawnMu.Lock()
	defer e.spawnMu.Unlock()
	if e.ctx.Err() != nil {
		return false
	}
	e.wg.Add(1)
	return true
}

func (e *Engine) leave() {
	e.wg.Done()
}

// goFollowUp runs a follow-up on a goroutine of its own, tracked by Stop.
func (e *Engine) goFollowUp(fn func()) {
	if !e.enter() {
		return
	}
	go func() {
		defer e.leave()
		fn()
	}()
}

// SetSenderResolver installs the per-worktree sender resolver. Production wires
// the worktree Manager here so each work's automatic messages route to its own
// worktree's chat client.
func (e *Engine) SetSenderResolver(resolver SenderResolver) {
	e.resolver.Store(&resolver)
}

// SetSender installs a single sender used for every worktree. Convenience for
// tests and callers that don't need per-worktree routing.
func (e *Engine) SetSender(sender MessageSender) {
	e.SetSenderResolver(staticResolver{sender: sender})
}

// SetRoleProvider sets where the engine reads agent roles.
func (e *Engine) SetRoleProvider(rp RoleProvider) {
	e.roleProvider.Store(&rp)
}

// SetSessionTerminator installs what ends the processes of work that has left
// active. Without one the work still transitions; only the process outlives it.
func (e *Engine) SetSessionTerminator(t SessionTerminator) {
	e.terminator.Store(&t)
}

// SetTurnSource installs where the engine reads a session's unanswered
// questions. Without one every session reads as having none, which is what the
// narrow tests in this package want and what a server that cannot see the
// session layer honestly knows.
func (e *Engine) SetTurnSource(t TurnSource) {
	e.turns.Store(&t)
}

// EndingSource says whether a session's turn ending is still to be acted on
// (session.TurnSettler.Settling). Implemented by worktree.Manager.
type EndingSource interface {
	EndingSettling(worktree, sessionID string) bool
}

// SetEndingSource installs where the engine asks whether a session's ending
// is still settling. Without one none is, and only an ending's age holds a
// change back from it (holdsUpdates).
func (e *Engine) SetEndingSource(s EndingSource) {
	e.endings.Store(&s)
}

func (e *Engine) endingSettling(w Work) bool {
	if p := e.endings.Load(); p != nil {
		return (*p).EndingSettling(w.Worktree, w.SessionID)
	}
	return false
}

func (e *Engine) getResolver() SenderResolver {
	if p := e.resolver.Load(); p != nil {
		return *p
	}
	return nil
}

func (e *Engine) getRoleProvider() RoleProvider {
	if p := e.roleProvider.Load(); p != nil {
		return *p
	}
	return nil
}

func (e *Engine) getTerminator() SessionTerminator {
	if p := e.terminator.Load(); p != nil {
		return *p
	}
	return nil
}

func (e *Engine) getTurnSource() TurnSource {
	if p := e.turns.Load(); p != nil {
		return *p
	}
	return nil
}

// awaitingAnswers reports whether this work's session has posted questions
// nobody has answered.
//
// It is the one thing a session knows that the work record does not, and the
// only thing the engine asks the session layer for. Read live, at the moment the
// decision is taken, rather than carried on the turn ending: an ending is held
// back for the settle delay, and a question answered inside it must not still
// look outstanding — nor must one posted inside it look absent.
func (e *Engine) awaitingAnswers(w Work) bool {
	turn, err := e.sessionTurn(w.Worktree, w.SessionID)
	if err != nil {
		// Not knowing is not a reason to nudge: a nudge that should not have
		// been sent spends the allowance that ends in a stop. The honest answer
		// to an unreadable session is "leave it alone", and the work is still
		// reachable — a person can restart it, and an answer still wakes it.
		slog.Warn("could not read a session's questions when its turn ended",
			"workId", w.ID, "sessionId", w.SessionID, "worktree", w.Worktree, "error", err)
		return true
	}
	return len(turn.Unanswered) > 0
}

// mayHoldCopy reports whether a session passed someone else's question could
// be asking the user a copy of it: it has a question of its own up, or its turn
// is running and may be posting one now. The second is what keeps news of the
// original being settled from slipping past a copy still on its way — passed
// the question, the session starts a turn to read it, and the user can answer
// the original before that turn gets to question_post.
//
// Read like awaitingAnswers, and a session that cannot be read is told: an
// extra message costs a turn, a missed one leaves the user being asked a
// settled question.
func (e *Engine) mayHoldCopy(worktree, sessionID string) bool {
	turn, err := e.sessionTurn(worktree, sessionID)
	if err != nil {
		slog.Warn("could not read a session's questions to tell it of a settled one",
			"sessionId", sessionID, "worktree", worktree, "error", err)
		return true
	}
	return len(turn.Unanswered) > 0 || turn.Phase == session.PhaseRunning
}

// sessionTurn reads a session's turn state live. No session, and no source,
// read as a session with nothing going on — the latter on purpose: a missing
// source is a deliberate configuration (the narrow tests in this package), and
// reading it as "everything has questions" would switch nudging off entirely.
// A source that *failed* is a session that exists and cannot be read, and is
// returned as the error it is.
func (e *Engine) sessionTurn(worktree, sessionID string) (session.TurnState, error) {
	source := e.getTurnSource()
	if sessionID == "" || source == nil {
		return session.TurnState{}, nil
	}
	turns, err := source.SessionTurns(worktree)
	if err != nil {
		return session.TurnState{}, err
	}
	return turns[sessionID], nil
}

// childQuestion is one question a subtask of some work has posted and nobody
// has answered, as the story above it is told about it.
//
// It is built from live session state every time it is needed and never stored:
// the answer can arrive at any moment, and a copy of "this was unanswered"
// would go on saying so afterwards.
type childQuestion struct {
	ChildID    string
	ChildTitle string
	SessionID  string
	quotedQuestion
}

// childrenAwaitingAnswers lists the questions this work's subtasks are waiting
// on answers to.
//
// It is the other half of awaitingAnswers, and it exists because a story is the
// coordinator of its subtasks: a question one of them asked is the story's to
// settle — by answering it, or by asking the user itself — and a story that
// does neither is stuck without looking stuck.
//
// Only an active child's questions count, and the two this leaves out are left
// out for different reasons. A closed or never-started one has nothing to read:
// closing withdraws a session's questions (worktree.Manager.RetireSession) and
// an open child never had a session to ask from, so anything found on either is
// a leftover. A *stopped* one does still hold its question — and that question
// is still the user's to answer, which is why RowStateFor goes on counting it
// for them — but it is no longer the story's to settle: a person took that
// subtask back, the subtask is not blocked on an answer any more, and an answer
// would restart it (HandleAnswer). Nudging the story about it would spend the
// story's allowance, and possibly stop the story too, over one stop the user
// asked for. It is the same line notifyParentOfChildQuestion will not cross in
// the other direction.
//
// An unreadable worktree yields nothing, which is the opposite of what
// awaitingAnswers does with one, and deliberately: this list is what *sends* a
// nudge, so guessing at it would make up work for a story to do, while
// awaitingAnswers only ever suppresses one. The two cannot disagree in practice
// — a story's subtasks inherit its worktree — and the parent's own read is
// taken first anyway.
func (e *Engine) childrenAwaitingAnswers(w Work) []childQuestion {
	works, err := e.store.List()
	if err != nil {
		slog.Warn("could not list a work's subtasks when its turn ended", "workId", w.ID, "error", err)
		return nil
	}

	// One resolver for this one decision: it reads each worktree at most once
	// and is thrown away here, because turn state changes with every event an
	// agent produces.
	resolver := NewActivityResolver(e.getTurnSource())
	var pending []childQuestion
	for _, child := range TasksOf(works, w.ID) {
		if child.Status != StatusActive {
			continue
		}
		for _, q := range resolver.PendingQuestions(child) {
			pending = append(pending, childQuestion{
				ChildID:        child.ID,
				ChildTitle:     child.Title,
				SessionID:      child.SessionID,
				quotedQuestion: quoteQuestion(q),
			})
		}
	}
	return pending
}

// resolveSender resolves the sender for the given worktree. Returns ok=false
// when no resolver is installed or resolution fails. When ok is true the caller
// MUST invoke the returned release once the send completes.
func (e *Engine) resolveSender(worktree string) (sender MessageSender, release func(), ok bool) {
	resolver := e.getResolver()
	if resolver == nil {
		return nil, nil, false
	}
	sender, release, err := resolver.ResolveSender(worktree)
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to resolve message sender", "worktree", worktree, "error", err)
		}
		return nil, nil, false
	}
	if sender == nil {
		if release != nil {
			release()
		}
		return nil, nil, false
	}
	if release == nil {
		release = func() {}
	}
	return sender, release, true
}

// roleSteps reads the steps the work's role defines, or none when they are
// unknown. Unknown and stepless are deliberately the same answer: both mean
// "no step context to report", and a missing provider must not block a message.
func (e *Engine) roleSteps(w Work) []string {
	rp := e.getRoleProvider()
	if rp == nil {
		return nil
	}
	steps, err := rp.GetSteps(w.AgentRoleID)
	if err != nil {
		slog.Warn("failed to get a role's steps for a message", "workId", w.ID, "agentRoleId", w.AgentRoleID, "error", err)
		return nil
	}
	return steps
}

// stepCount is how many steps roleSteps finds.
func (e *Engine) stepCount(w Work) int {
	return len(e.roleSteps(w))
}

// roleInstructions reads the instructions of w's role for an opening message,
// or nil when they cannot be read. A nil does not hold the message back: the
// work is active already, and a message that sends the agent to read them
// itself is worth more than none.
func (e *Engine) roleInstructions(w Work) *string {
	rp := e.getRoleProvider()
	if rp == nil {
		return nil
	}
	instructions, err := rp.GetInstructions(w.AgentRoleID)
	if err != nil {
		slog.Warn("could not read a role's instructions for a message; its agent is told to read them itself",
			"workId", w.ID, "agentRoleId", w.AgentRoleID, "error", err)
		return nil
	}
	return &instructions
}

// --- Input 1: a turn ended ---

// nudgeLimitComment explains a stop the user did not ask for and the agent did
// not report. Without it the work is simply found stopped after a run of empty
// turns, with nothing saying that Pockode gave up rather than the agent.
const nudgeLimitComment = "Stopped automatically: the agent ended its turn without moving this work along " +
	"(no step_done, no wait, no question) too many times in a row, so Pockode stopped nudging it. " +
	"Restart the work to continue, or say what it should do next."

// childQuestionLimitComment explains the other stop this input can produce, and
// says what is still outstanding: the subtask's question, which nothing here has
// touched. The user is pointed at it because they can answer it where it was
// asked, and answering it is also what unblocks the subtask — restarting this
// story is only the way to get its coordinator back.
const childQuestionLimitComment = "Stopped automatically: a subtask of this story is waiting on a question the story " +
	"neither answered nor took to the user, and the story's nudge allowance is spent, so Pockode stopped nudging it. " +
	"The subtask is still waiting for that answer: answer it on the subtask, or restart this story to have it decide."

// authFailedComment explains the stop an auth failure causes. Restarting is left
// to the user because signing in is theirs to do, and the failed turn in the
// work's chat is where the way to sign in is.
const authFailedComment = "Stopped automatically: the agent's CLI couldn't authenticate, so every further turn " +
	"would fail the same way. Sign in to the CLI — from the failed turn in this work's chat, or Settings → AI CLIs — " +
	"then restart the work."

// processDiedComment explains a stop nobody asked for: the turn was taken away
// by its process dying (session.OutcomeProcessDied), which a person who finds
// the work stopped cannot tell from a stop somebody pressed.
const processDiedComment = "Stopped automatically: the agent's process ended unexpectedly in the middle of a turn — " +
	"it crashed, or something outside Pockode ended it. Any error it left is in this work's chat. " +
	"Restart the work to continue."

// HandleTurnEnded is the engine's main input: a turn of this session has ended
// and stayed ended (session.TurnSettler decided the second half).
//
// An aborted turn was taken away rather than finished, by a user interrupt or
// by the end of the process carrying it — one that died unasked has an outcome
// of its own (session.OutcomeProcessDied), and is an abort all the same.
// Carrying on is the one thing nobody asked for, so the work stops; only the
// death nobody asked for is explained in a comment.
//
// A turn that completed or failed first delivers any changes to the work its
// agent is still to be told of (deliverUpdates) — they are normally told at
// once, into the running turn (input 9), so what is left here is what that
// could not do: a send that failed, a session that could not be read, a change
// whose own delivery had not run yet. It is otherwise read off three things,
// in this order:
//
//  1. This session's own unanswered questions. One is enough to leave the work
//     alone: the agent asked and stopped, and the answer is what carries on
//     from here.
//  2. Its subtasks' unanswered questions. A story is its subtasks'
//     coordinator, so a question one of them asked is the story's to settle —
//     it answers it (question_answer) or asks the user itself (question_post),
//     and "nothing" is not one of the options. Ending a turn with one
//     outstanding and none of its own is nudged, with its own message, because
//     what this story has to do is not what the ordinary nudge describes.
//  3. Its wait on its subtasks, and then nothing at all. A wait means it said
//     what it is waiting for; nothing at all means the agent stopped without
//     saying it was done, which is the ordinary nudge.
//
// The order is the whole rule. Asking about the story's own questions first is
// what keeps a story that is *already* asking the user on its subtask's behalf
// from being nudged for that subtask — and out of the stop at the end of the
// allowance. And the wait is asked last, after the subtasks' questions, because
// a story waiting on its subtasks is the commonest holder of an unanswered one:
// a wait says "there is nothing for me to do until a subtask closes", which a
// question addressed to it makes untrue.
//
// The things being read are kept in different places for good reason. A wait is
// on the work, declared by the agent about the work. An unanswered question is
// on a *session*: an agent posted it and carried on, Pockode is holding it, and
// the answer arrives as an ordinary message. They are orthogonal — a story can
// be waiting on its subtasks and have a question outstanding at once.
//
// A failed turn is nudged like a completed one on purpose: an agent whose turn
// errored has usually lost a tool call, not the thread, and the nudge limit is
// what bounds the cost of being wrong about that. An auth failure is the
// exception, and stops the work like an abort does: nothing the agent does can
// fix it, so every nudge would fail the same way until the limit.
//
// A stale ending — one whose session came back inside the settle delay — never
// reaches here: the settler drops an ending as soon as a new turn starts
// (session.TurnSettler.Observe). The one gap that leaves is a work claimed by a
// restart whose kickoff message has not gone out yet, which would be stopped by
// the abort of the run before it. It is left alone rather than guarded against:
// the gap is at most the settle delay, and a work with a turn to abort had a
// process, which means its worktree is loaded and stays loaded for the idle
// release delay — so the kickoff is milliseconds away, not seconds. Guarding it
// would need the ending's age weighed against a "when was this work last
// started", and the only field that could carry that also moves when somebody
// edits the title — which would swallow real stops instead.
func (e *Engine) HandleTurnEnded(sessionID string, outcome session.TurnOutcome) {
	if !e.enter() {
		return
	}
	defer e.leave()

	w := e.findActiveWork(sessionID)
	if w == nil {
		return
	}

	if outcome.Aborted() {
		// Whoever asked for a stop knows why the work stopped.
		reason, comment := "turn aborted", ""
		if outcome == session.OutcomeProcessDied {
			reason, comment = "agent process died", processDiedComment
		}
		e.stop(w.ID, reason, comment)
		return
	}

	// Ahead of the questions: an agent that cannot authenticate cannot act on
	// an answer either, and a nudge would only buy another identical failure.
	if outcome == session.OutcomeAuthFailed {
		e.stop(w.ID, "authentication failed", authFailedComment)
		return
	}

	// Ahead of everything that reads what the agent left behind: whatever it
	// was doing, it has not been told what is still pending, and the notice
	// starts the turn a nudge would have — without spending the
	// allowance, since the agent going quiet is not what it is about, and
	// without touching a wait, since nothing it was waiting for has happened.
	if e.deliverUpdates(*w, false) {
		return
	}

	if e.awaitingAnswers(*w) {
		slog.Debug("turn ended on a work whose questions are unanswered, leaving it alone",
			"workId", w.ID, "sessionId", sessionID)
		return
	}

	if pending := e.childrenAwaitingAnswers(*w); len(pending) > 0 {
		slog.Info("turn ended on a story whose subtask is waiting for an answer",
			"workId", w.ID, "sessionId", sessionID, "questions", len(pending))
		if count, ok := e.spendNudge(*w, childQuestionLimitComment); ok {
			e.sendChildQuestionReminder(*w, pending, count)
		}
		return
	}

	if w.Wait != WaitNone {
		slog.Debug("turn ended on a work that is waiting, leaving it alone",
			"workId", w.ID, "wait", w.Wait)
		return
	}

	if count, ok := e.spendNudge(*w, nudgeLimitComment); ok {
		e.sendAutoContinuation(*w, count)
	}
}

// spendNudge takes one off the work's allowance and reports whether there is
// still a nudge to send. When the allowance is gone the work is stopped, with
// limitComment saying what the work was last being nudged about — the two
// nudges this input can send share one allowance, so neither the count nor the
// last ending alone says what is still outstanding.
//
// Sharing it is deliberate. The allowance exists to bound how long Pockode goes
// on telling an agent something it is not acting on, and an agent ignoring its
// subtask's question is exactly that. Either way of acting takes the story out
// of this branch before the count runs out: an answer settles the question, and
// asking the user makes every later ending "leave it alone" — so a story that is
// asking on its subtask's behalf is never the one stopped here.
//
// What acting does not do is give the allowance back. The answer clears the
// *subtask's* nudges, not the story's (HandleAnswer is keyed by the session that
// asked), so a story that answered and then goes quiet carries the count into
// the ordinary rule. That is the ordinary rule doing its job: an agent ending
// empty turns is what it counts, and answering was one turn ago.
func (e *Engine) spendNudge(w Work, limitComment string) (int, bool) {
	count, err := e.store.RecordNudge(e.ctx, w.ID)
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to count a nudge", "workId", w.ID, "error", err)
		}
		return 0, false
	}
	if count > e.maxNudges {
		slog.Info("nudge limit reached, stopping work", "workId", w.ID, "sessionId", w.SessionID)
		e.stop(w.ID, "nudge limit reached", limitComment)
		return 0, false
	}
	return count, true
}

// sendChildQuestionReminder tells a story that its subtasks are still waiting
// on questions it has done nothing about.
//
// It goes out as an auto_continue rather than as a child_question, because that
// is what it is: the message a subtask's question first arrived in was news, and
// this one is a nudge — it spends the allowance, and a run of them ends in a
// stop. Reusing child_question would also have to name one child in the message
// meta, and this message may be about several.
func (e *Engine) sendChildQuestionReminder(w Work, pending []childQuestion, nudge int) {
	e.sendNudge(w, BuildChildQuestionReminderMessage(w, pending), e.stepCount(w), nudge, "subtask question")
}

func (e *Engine) sendAutoContinuation(w Work, nudge int) {
	var msg string
	totalSteps := 0
	to := recipientOf(e.store, w)
	if rp := e.getRoleProvider(); rp != nil {
		if steps, err := rp.GetSteps(w.AgentRoleID); err == nil && len(steps) > 0 {
			msg = BuildAutoContinuationMessageWithSteps(to, steps, w.CurrentStep)
			totalSteps = len(steps)
		}
	}
	if msg == "" {
		msg = BuildAutoContinuationMessage(to)
	}
	e.sendNudge(w, msg, totalSteps, nudge, "empty turn")
}

// sendNudge delivers a nudge that has already been counted. kind names what the
// work is being nudged about, for the log — the two callers build different
// messages out of different things, but everything that happens to a message
// after it is built is the same, and the allowance was spent before either got
// here (spendNudge), so a failure to send is not given back.
func (e *Engine) sendNudge(w Work, msg string, totalSteps, nudge int, kind string) {
	sender, release, ok := e.resolveSender(w.Worktree)
	if !ok {
		return
	}
	defer release()

	meta := NewMessageMeta(w, w.CurrentStep+1, totalSteps)
	if err := sender.SendSystemMessage(e.ctx, w.SessionID, msg, MessageSubtypeAutoContinue, meta); err != nil {
		if e.ctx.Err() != nil {
			return // shutting down, don't log
		}
		slog.Warn("failed to send a nudge", "kind", kind, "sessionId", w.SessionID, "workId", w.ID, "error", err)
		return
	}
	slog.Info("nudge sent", "kind", kind, "sessionId", w.SessionID, "workId", w.ID, "nudge", nudge)
}

// --- Input 2: the user handed the session something to go on ---

// HandleUserMessage records that the user handed this session something to go
// on: a typed message, a permission answer. The work behind it goes back to
// active with its wait and its nudge count cleared — a person is the one thing
// every wait is defined to be woken by, and their attention is what the
// allowance was counting down to in the first place.
//
// A message that *answers posted questions* is the one exception, and it has its
// own input (HandleAnswer).
//
// Interrupt is deliberately not this event, even though a user pressed it: it
// takes the turn away rather than handing the session something, and the abort
// it produces stops the work. Deleting the session is not this event either —
// it removes the place an answer would go, and the store's own deletion tells
// the engine so.
//
// The system-driven senders (kickoff, restart, step advance, reopen, child
// closure) put a message into a session too, but they are not a person looking
// at the work, and each already clears what it means to clear.
func (e *Engine) HandleUserMessage(sessionID string) {
	if !e.enter() {
		return
	}
	defer e.leave()

	w, found := e.findWork(sessionID)
	if !found || ValidateProgress(w.Status) != nil {
		return
	}
	if w.Status == StatusActive && w.Wait == WaitNone && w.NudgeCount == 0 {
		return // Nothing to clear; the common case for a live conversation.
	}

	if err := e.store.Activate(e.ctx, w.ID); err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to activate work on user message",
				"workId", w.ID, "from", w.Status, "error", err)
		}
		return
	}
	slog.Info("work activated by a user message",
		"workId", w.ID, "from", w.Status, "wait", w.Wait, "sessionId", sessionID)
	e.deliverUpdatesOnWake(w)
}

// deliverUpdatesOnWake tells a work a person's message just woke what changed
// while nothing was driving it, into the turn that message started. Only a
// work that was not active: an active one was told as each change landed, and
// its change events leave out a work becoming active (OnWorkChange).
func (e *Engine) deliverUpdatesOnWake(w Work) {
	if w.Status != StatusActive {
		e.goFollowUp(func() { e.deliverUpdatesNow(w.ID) })
	}
}

// --- Input 3: the questions the agent had posted were answered ---

// HandleAnswer records that questions this session's agent posted were
// answered — or refused. The answer may come from the user or from another
// agent (the question_answer tool), and it has the same effect either way:
// either one hands the agent the one thing it stopped for, and a turn starts
// on the back of it. A work whose session is running has to be active, or the
// engine is not driving something that is genuinely under way. Who answered is
// a fact the transcript keeps; it is not a fact about the work's status.
//
// It does one less thing than HandleUserMessage on purpose: the nudge
// allowance starts over, and a wait on subtasks is left exactly where it was.
//
// The reason is that an answer is not general-purpose attention. The agent asked
// one specific thing and went on working; a story that afterwards declared it
// was waiting for its subtasks to close is still waiting for exactly that, and
// no subtask closed. Clearing the wait would resume a story with nothing to do
// and then nudge it for having nothing to do. Typing a message *without*
// answering anything is different and still clears the wait — that is a person
// redirecting the work, which is the one thing a `child` wait yields to besides
// a subtask closing.
//
// A stopped work is woken, as by any message. That is why this goes through
// Activate rather than ClearNudges when the work is not active — the narrowing
// is about the wait, not about the status.
func (e *Engine) HandleAnswer(sessionID string) {
	if !e.enter() {
		return
	}
	defer e.leave()

	w, found := e.findWork(sessionID)
	if !found || ValidateProgress(w.Status) != nil {
		return
	}
	if w.Status != StatusActive {
		if err := e.store.Activate(e.ctx, w.ID); err != nil {
			if e.ctx.Err() == nil {
				slog.Warn("failed to activate work on an answer",
					"workId", w.ID, "from", w.Status, "error", err)
			}
			return
		}
		slog.Info("work activated by an answer", "workId", w.ID, "from", w.Status, "sessionId", sessionID)
		e.deliverUpdatesOnWake(w)
		return
	}

	if w.NudgeCount == 0 {
		return
	}
	if err := e.store.ClearNudges(e.ctx, w.ID); err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to clear the nudge count on an answer", "workId", w.ID, "error", err)
		}
		return
	}
	slog.Info("nudge allowance reset by an answer", "workId", w.ID, "sessionId", sessionID)
}

// --- Input 4: an agent posted a question ---

// HandleQuestionsPosted passes a subtask's questions up to the story above it.
//
// A story knows things its subtasks do not — what it decided, what a sibling
// already settled, what the user told it an hour ago — so a subtask asking
// "which database?" is often a question the story can simply answer, and the
// user never has to be interrupted at all. The story decides: it answers with
// question_answer, or asks the user itself with question_post.
//
// qs are the questions one question_post call asked, and they travel as one
// message: they were asked together so that whoever answers takes them in at
// once, and a message each would hand the story one turn per question.
//
// What this deliberately does *not* do is clear the parent's `child` wait. That
// wait is ended by a subtask closing and nothing else; a subtask asking a
// question is not one closing, and the subtask carries on either way. So a
// story that answers and ends its turn is still waiting for exactly what it was
// waiting for, and is not nudged for it. That is the mirror image of
// notifyParentOfChild, which does clear it, because there the thing the wait
// was for has happened.
//
// A story's own questions go to the session watching it, if one is: it
// started the story and may know what the story is asking. A task's questions
// never do — the watcher asked about the story, and the story is the one a
// task's question is for.
func (e *Engine) HandleQuestionsPosted(sessionID string, qs []session.PendingQuestion) {
	if len(qs) == 0 || !e.enter() {
		return
	}
	defer e.leave()

	w, found := e.findWork(sessionID)
	if !found {
		return
	}
	if w.StoryID == "" {
		if w.Watcher != nil {
			e.goFollowUp(func() {
				e.notifyWatcher(*w.Watcher, w, BuildWatchedStoryQuestionMessage(w, qs), MessageSubtypeWatchedStoryQuestion)
			})
		}
		return
	}
	e.goFollowUp(func() { e.notifyParentOfChildQuestions(w, qs) })
}

// notifyParentOfChildQuestions delivers a subtask's questions to its story.
//
// Nothing is retried and nothing is stopped when it cannot be delivered — a
// stopped or closed parent, a parent whose turn is held open by a permission
// request — and that is the difference from notifyParentOfChild and
// notifyParentOfStrandedWait.
// Those two carry news a waiting parent is *owed*: the wait is cleared by them,
// so an undelivered one leaves a work waiting for something that already
// happened. This one clears nothing. The questions stay on the subtask, where
// the user can see them and answer them, and the parent's wait is exactly as it
// was. Nor is an undelivered one forgotten: the questions are on the subtask's
// session, and the story's next turn to end is read against that live list
// (HandleTurnEnded), so a story that never received this message is still
// asked to settle them. Restarting or reopening the story says the same thing
// sooner.
func (e *Engine) notifyParentOfChildQuestions(child Work, qs []session.PendingQuestion) {
	e.tellParentAboutQuestions(child, "asked", len(qs), MessageSubtypeChildQuestion, func(parent Work) (string, bool) {
		return BuildChildQuestionMessage(parent, child.Title, child.ID, child.SessionID, qs), true
	})
}

// tellParentAboutQuestions is the one way news about a subtask's questions
// reaches its story — asked, or settled. what is the log's word for which.
// build may decline to send, having seen the parent.
func (e *Engine) tellParentAboutQuestions(child Work, what string, count int, subtype agent.MessageSubtype, build func(parent Work) (string, bool)) {
	parent, found, err := e.store.Get(child.StoryID)
	if err != nil {
		slog.Warn("failed to get parent work for a child's question", "parentId", child.StoryID, "error", err)
		return
	}
	if !found || parent.SessionID == "" {
		return
	}
	if parent.Status != StatusActive {
		slog.Debug("a subtask's question news under a parent the engine is not driving",
			"parentId", parent.ID, "parentStatus", parent.Status, "childId", child.ID, "questions", what)
		return
	}

	msg, send := build(parent)
	if !send {
		return
	}

	sender, release, ok := e.resolveSender(parent.Worktree)
	if !ok {
		slog.Warn("could not reach a story with its subtask's question news",
			"parentId", parent.ID, "childId", child.ID, "questions", what, "count", count)
		return
	}
	defer release()

	meta := NewMessageMeta(parent, parent.CurrentStep+1, e.stepCount(parent))
	meta.Child = &agent.ChildInfo{ID: child.ID, Title: child.Title}
	if err := sender.SendSystemMessage(e.ctx, parent.SessionID, msg, subtype, meta); err != nil {
		if e.ctx.Err() != nil {
			return
		}
		// Warn and stop there: no wait of the parent's hangs on this. What an
		// undelivered message costs differs by kind, and each says so where it
		// is sent.
		slog.Warn("failed to pass a subtask's question news to its story",
			"parentId", parent.ID, "childId", child.ID, "questions", what, "count", count, "error", err)
		return
	}
	slog.Info("subtask question news passed to its story",
		"parentId", parent.ID, "childId", child.ID, "questions", what, "count", count)
}

// --- Input 5: an agent's posted questions stopped waiting ---

// HandleQuestionsSettled passes on that questions this session's agent posted
// are no longer being asked, along the path HandleQuestionsPosted passed them up.
//
// A story told a subtask's question may have forwarded it — posted its own copy
// to the user, because it could not decide. Nothing else would ever tell it the
// original is settled, so its copy would go on asking the user something nobody
// is asking any more, and the story would go on counting as having a question
// outstanding. So whoever was told a question was asked is told when it stops
// waiting, however it stopped:
//
//   - Answered or declined, by the user or by an agent: news, with the answer —
//     the story's copy can be withdrawn, and the answer may be what the story
//     needed too. The one exception is an answer given by the agent working on
//     the story itself: it already knows, having given it.
//   - Withdrawn by the asking agent (question_cancel), by step_done, or by the
//     work closing: news — nobody is asking any more, whatever the reason. A
//     subtask closing reports to its story separately (notifyParentOfChild),
//     but that report says nothing about questions, and a copy left open is
//     the very failure this exists for.
//
// Stopping a work is not here because it withdraws nothing: a stopped work's
// question still waits, and answering it is what restarts the work.
//
// It is told only to a story that may be holding a copy (mayHoldCopy): one
// with a question of its own up, or one whose turn is running and may be
// posting it now.
//
// A story's own questions went to the session watching it, and go back there
// by the same rules but one: the story closing reaches the watcher as
// watched_story_ended instead (notifyWatcherOfSettledQuestions). That is what
// carries a chain to its end: a user answering a task's question tells the
// story, the story withdrawing its forwarded copy is itself a settling, and
// that tells the watcher, which withdraws its own.
//
// Nothing orders this against the other news of the same moment: a subtask
// that closes with a question up sends child_done beside this, and each stands
// on its own, which is what makes either order readable. Nor is it ordered
// against the "asked" message, and there the order can matter: a question
// posted and withdrawn within the instant before its "asked" goes out can be
// told settled first, to someone who holds no copy yet and so is not told at
// all — and then be offered to forward. A copy forwarded then stays up like an
// undelivered one, below.
//
// settled are the questions one act settled, and they travel as one message,
// for the reason HandleQuestionsPosted's travel together. Like that one, this
// clears no wait and is retried nowhere — but unlike that one, nothing makes up
// for an undelivered one later: the question has left the subtask's live list,
// which is what the story's turn end reads, so a copy the story forwarded stays
// up until the user answers it or the story's step ends. The reverse is not
// told either: an answer a Stop discards puts the question back on the
// subtask's list, and the story learns of it only from the turn-end reminder
// (childrenAwaitingAnswers).
func (e *Engine) HandleQuestionsSettled(sessionID string, settled []agent.SettledQuestion) {
	if len(settled) == 0 || !e.enter() {
		return
	}
	defer e.leave()

	w, found := e.findWork(sessionID)
	if !found {
		return
	}
	if w.StoryID == "" {
		if w.Watcher != nil {
			watcher := *w.Watcher
			e.goFollowUp(func() { e.notifyWatcherOfSettledQuestions(watcher, w, settled) })
		}
		return
	}
	news := make([]agent.SettledQuestion, 0, len(settled))
	for _, q := range settled {
		if !answeredBy(q, w.StoryID) {
			news = append(news, q)
		}
	}
	if len(news) == 0 {
		return
	}
	e.goFollowUp(func() {
		e.tellParentAboutQuestions(w, "settled", len(news), MessageSubtypeChildQuestionSettled, func(parent Work) (string, bool) {
			// A story that can be holding no copy has none to withdraw, and a
			// message would start a turn — often on a story idle in
			// story_wait — to say so. The subtask already has its answer; the
			// story is not the one waiting for it.
			if !e.mayHoldCopy(parent.Worktree, parent.SessionID) {
				return "", false
			}
			return BuildChildQuestionSettledMessage(parent, w.Title, w.ID, w.SessionID, news), true
		})
	})
}

// notifyWatcherOfSettledQuestions is HandleQuestionsSettled's leg for a
// story's own questions, which HandleQuestionsPosted passed to its watcher. It
// tells the watcher by the rules the story is told by, with two differences
// that come from the watcher not being a work of the story's:
//
//   - Whether it may hold a copy is read off its session, not off a work: a
//     plain chat can forward a question as well as a story can.
//   - Its own answer is recognised by the answering session rather than by a
//     work id, which a plain chat does not have.
//
// The story closing never comes this way: closing releases the watch in the
// same write as the close, so by the time its questions are withdrawn the
// story names no watcher. watched_story_ended says it for them instead.
func (e *Engine) notifyWatcherOfSettledQuestions(watcher Watcher, story Work, settled []agent.SettledQuestion) {
	e.tellWatcher(watcher, story, MessageSubtypeWatchedStoryQuestionSettled, func() (string, bool) {
		if !e.mayHoldCopy(watcher.Worktree, watcher.SessionID) {
			return "", false
		}
		news := make([]agent.SettledQuestion, 0, len(settled))
		for _, q := range settled {
			if !answeredFromSession(q, watcher.SessionID) {
				news = append(news, q)
			}
		}
		if len(news) == 0 {
			return "", false
		}
		return BuildWatchedStoryQuestionSettledMessage(story, news), true
	})
}

// answeredBy reports whether q was answered by the agent working on workID.
func answeredBy(q agent.SettledQuestion, workID string) bool {
	by := agentResolver(q)
	return by != nil && by.WorkID == workID
}

// answeredFromSession reports whether q was answered by the agent in sessionID.
func answeredFromSession(q agent.SettledQuestion, sessionID string) bool {
	by := agentResolver(q)
	return by != nil && by.SessionID == sessionID
}

func agentResolver(q agent.SettledQuestion) *agent.QuestionResolver {
	if q.Answer == nil || q.Answer.ResolvedBy == nil || q.Answer.ResolvedBy.Kind != agent.ResolverAgent {
		return nil
	}
	return q.Answer.ResolvedBy
}

// --- Input 6: a child work left active ---

// OnWorkChange implements OnChangeListener. Three things are read off a work
// changing: a child leaving active, which its parent may have to be told about,
// a work leaving active, which takes its session's lease away, and an active
// work changed with notify, whose agent may have to be told (input 9).
func (e *Engine) OnWorkChange(event ChangeEvent) {
	// A work is born open with no session and nothing to report, so a create is
	// news to nobody.
	if event.Op == OperationCreate {
		return
	}
	child := event.Work
	if event.Op == OperationUpdate {
		e.enforceSessionLease(child)
		e.notifyWatcherOfEnd(event)
		// Only a work that was already active: one that just became active
		// is being started, restarted or reopened, and that message carries
		// its changes — or is woken by a person's message, whose input
		// delivers them (HandleUserMessage, HandleAnswer).
		if event.PrevStatus == StatusActive && child.Status == StatusActive {
			e.goFollowUp(func() { e.deliverUpdatesNow(child.ID) })
		}
	}
	// A missing resolver is deliberately *not* checked here. It used to be, and
	// it silently dropped every event that arrived before the resolver was
	// installed — which is to say it turned "I cannot reach this parent" into
	// "this parent was never owed anything". Each follow-up below now answers
	// that for itself, and none of them may leave a `child` wait standing (see
	// failedToReach). A `user` wait is untouched either way — a person is
	// reachable whether or not this process can find a worktree.
	if child.StoryID == "" {
		return
	}

	// What the parent is owed depends on how the child left, and a child that is
	// still active owes it nothing — which is why there is no case for it.
	//
	// Every branch below tests a *condition* rather than a transition, so an
	// ordinary edit to a subtask that stopped some time ago re-checks a parent
	// that may be stuck. That is deliberate: it is one more chance to notice,
	// and on a parent that is fine it costs a store read.
	switch {
	case event.Op == OperationDelete:
		e.goFollowUp(func() { e.notifyParentOfStrandedWait(child, childDeleted) })
	case child.Status == StatusClosed:
		// A closing child has a report to deliver, so its parent is told whether
		// or not other subtasks are still running.
		e.goFollowUp(func() { e.notifyParentOfChild(child) })
	case child.Status == StatusStopped:
		e.goFollowUp(func() { e.notifyParentOfStrandedWait(child, childStopped) })
	case child.Status == StatusOpen:
		e.goFollowUp(func() { e.notifyParentOfStrandedWait(child, childNotStarted) })
	}
}

// notifyWatcherOfEnd tells the session watching a story that the story closed
// or was stopped.
//
// Read off the transition, not the condition the child branches below test: a
// watcher is owed one message per ending, and every later edit of a closed
// story's title would otherwise send it another. A story that is reopened or
// restarted and ends again has ended again, and says so again.
//
// Stopped is reported beside closed because both are the story ceasing to move
// by itself: a watcher waiting for it to finish would otherwise wait forever on
// a story a person has taken back. Deletion is not: whoever deleted it — a
// person, or the watcher itself — already knows, and there is no story left for
// the message to point at.
//
// The watcher told is the one from before the change: closing releases the
// watch in the same write (FileStore.StepDone), so the closed story no longer
// names who was watching it, and the event is what remembers.
func (e *Engine) notifyWatcherOfEnd(event ChangeEvent) {
	story := event.Work
	if event.PrevWatcher == nil || event.PrevStatus == story.Status {
		return
	}
	watcher := *event.PrevWatcher
	switch story.Status {
	case StatusClosed:
		e.goFollowUp(func() {
			e.notifyWatcher(watcher, story, BuildWatchedStoryEndedMessage(story), MessageSubtypeWatchedStoryClosed)
		})
	case StatusStopped:
		e.goFollowUp(func() {
			e.notifyWatcher(watcher, story, BuildWatchedStoryEndedMessage(story), MessageSubtypeWatchedStoryStopped)
		})
	}
}

// notifyWatcher delivers one piece of a story's news to the session watching it.
//
// Like notifyParentOfChildQuestion, it is owed nothing and clears nothing: the
// watcher declared no wait, so an undelivered message leaves nobody stuck, and
// it is logged rather than retried. The story itself is where the news stays —
// its status, its comments, its question.
//
// Two kinds of watcher are skipped on purpose rather than failed on:
//
//   - A session that no longer exists. Deleting a chat is an ordinary thing to
//     do, and a story does not have to be told. Deletion releases the watch
//     (OnSessionDeleted), but news already on its way can still arrive after.
//   - One WakesWatcher rules out: the story's own session, or a session running
//     a work the engine is not driving.
//
// Anything else that goes wrong is a fault and is logged as one — including a
// watcher whose turn is holding a request on screen, which refuses every
// message: the news is lost there, not queued.
func (e *Engine) notifyWatcher(watcher Watcher, story Work, msg string, subtype agent.MessageSubtype) {
	e.tellWatcher(watcher, story, subtype, func() (string, bool) { return msg, true })
}

// tellWatcher is notifyWatcher for news the watcher may turn out not to need:
// build runs once the watcher is known to be one news reaches, and may decline.
func (e *Engine) tellWatcher(watcher Watcher, story Work, subtype agent.MessageSubtype, build func() (string, bool)) {
	w, found, err := e.store.FindBySessionID(watcher.SessionID)
	if err != nil {
		slog.Warn("failed to find the work of a story's watcher",
			"storyId", story.ID, "watcherSessionId", watcher.SessionID, "error", err)
		return
	}
	var own *Work
	if found {
		own = &w
	}
	if !WakesWatcher(story, watcher.SessionID, own) {
		slog.Debug("a watched story's news for a session it does not wake",
			"storyId", story.ID, "watcherSessionId", watcher.SessionID)
		return
	}
	msg, send := build()
	if !send {
		return
	}

	meta := &agent.MessageMeta{}
	if found {
		meta = NewMessageMeta(w, w.CurrentStep+1, e.stepCount(w))
	}
	meta.Story = &agent.StoryInfo{ID: story.ID, Title: story.Title}

	sender, release, ok := e.resolveSender(watcher.Worktree)
	if !ok {
		slog.Warn("could not reach the session watching a story",
			"storyId", story.ID, "watcherSessionId", watcher.SessionID, "subtype", subtype)
		return
	}
	defer release()

	if err := sender.SendSystemMessage(e.ctx, watcher.SessionID, msg, subtype, meta); err != nil {
		switch {
		case e.ctx.Err() != nil:
		case errors.Is(err, session.ErrSessionNotFound):
			slog.Debug("the session watching a story is gone",
				"storyId", story.ID, "watcherSessionId", watcher.SessionID)
		default:
			slog.Warn("failed to tell a watcher about its story",
				"storyId", story.ID, "watcherSessionId", watcher.SessionID, "subtype", subtype, "error", err)
		}
		return
	}
	slog.Info("story news sent to its watcher",
		"storyId", story.ID, "watcherSessionId", watcher.SessionID, "subtype", subtype)
}

// childExit is how a child stopped being something a parent's wait could be
// waiting for: deleted, stopped short of closing, or never started (a claim
// rolled back). The three are kept apart rather than flattened into "gone",
// because the way back differs and the parent is the one choosing it: a stopped
// or unstarted child is started by id, a deleted one has no id left and has to
// be replaced.
type childExit string

const (
	childDeleted    childExit = "deleted"
	childStopped    childExit = "stopped"
	childNotStarted childExit = "not_started"
)

// enforceSessionLease is the whole of "a work that has left active has no
// lease". It is hung on the change event rather than on each command so that
// every way a work leaves active — a user's Stop, an abort, the nudge limit, a
// deleted session, a step that closed it — ends the process the same way.
func (e *Engine) enforceSessionLease(w Work) {
	terminator := e.getTerminator()
	if terminator == nil || w.SessionID == "" {
		return
	}
	switch w.Status {
	case StatusStopped:
		terminator.StopSession(w.Worktree, w.SessionID)
	case StatusClosed:
		terminator.RetireSession(w.Worktree, w.SessionID)
	}
}

// notifyParentOfChild tells a parent that one of its children closed, and wakes
// it if it was waiting for exactly that.
//
// Only an active parent is told, and that is stricter than it used to be. A
// message is not a note left on a desk: it starts a turn, and starting a turn on
// a session whose process has been collected builds a new one. Sending to a
// *stopped* parent therefore spawns a CLI and lets it work on a story a person
// has taken back — which is the one thing `stopped` exists to prevent. Nothing
// is lost by waiting: the child's report is a comment on the work, the closure
// is in the work store, and the restart prompt tells the agent to review its
// tasks before doing anything.
func (e *Engine) notifyParentOfChild(child Work) {
	parent, found, err := e.store.Get(child.StoryID)
	if err != nil {
		slog.Warn("failed to get parent work for child closure", "parentId", child.StoryID, "error", err)
		return
	}
	if !found || parent.SessionID == "" {
		return
	}
	if parent.Status != StatusActive {
		slog.Debug("child closed under a parent the engine is not driving",
			"parentId", parent.ID, "parentStatus", parent.Status, "childId", child.ID)
		return
	}

	// Resolved before the transition so a resolve failure does not leave a
	// waiting parent resumed but un-nudged. Routed to the parent's own worktree:
	// children share it, but the parent is authoritative for its session.
	sender, release, ok := e.resolveSender(parent.Worktree)
	if !ok {
		e.failedToReach(parent.ID, "could not deliver a closing child's report", childReportUndelivered)
		return
	}
	defer release()

	// Read before the transition for the same reason.
	comments, err := e.store.ListComments(parent.ID)
	if err != nil {
		slog.Warn("failed to read a closing child's report", "parentId", parent.ID, "childId", child.ID, "error", err)
		e.failedToReach(parent.ID, "could not deliver a closing child's report", childReportUndelivered)
		return
	}

	// A parent waiting on its children has been handed what it was waiting for.
	// A parent that declared no wait has nothing to be cleared — it was already
	// being driven — and the child's news arrives in the transcript either way.
	waitCleared := parent.Wait == WaitChild
	if waitCleared {
		if err := e.store.Activate(e.ctx, parent.ID); err != nil {
			if e.ctx.Err() != nil {
				return
			}
			slog.Warn("failed to resume a parent waiting on its children", "parentId", parent.ID, "error", err)
			return
		}
	}

	// The message says whether the wait is gone, so the parent knows whether it
	// has to ask for one again; the same decision governs both, which is why it
	// is taken once here.
	msg := BuildChildCompletionMessage(parent, child, comments, waitCleared)
	// Addressed to the parent's session, so the meta describes the parent; the
	// child rides along in its own field.
	meta := NewMessageMeta(parent, parent.CurrentStep+1, e.stepCount(parent))
	meta.Child = &agent.ChildInfo{ID: child.ID, Title: child.Title}
	if err := sender.SendSystemMessage(e.ctx, parent.SessionID, msg, MessageSubtypeChildDone, meta); err != nil {
		if e.ctx.Err() != nil {
			return
		}
		slog.Warn("failed to send child completion message to parent", "parentId", parent.ID, "childId", child.ID, "error", err)
		if waitCleared {
			// The wait is already gone, so this parent is no longer waiting for
			// anything — but nothing told it so, and nothing else will.
			e.stop(parent.ID, "could not deliver a closing child's report", childReportUndelivered)
		}
		return
	}
	slog.Info("child completion message sent to parent", "parentId", parent.ID, "childId", child.ID, "parentStatus", parent.Status)
}

// notifyParentOfStrandedWait wakes a parent whose wait on its subtasks has
// nothing left that could end it.
//
// A `child` wait is cleared by exactly one event — a subtask closing — so a
// parent waiting with no subtask running is waiting for something that is never
// going to happen. The engine does not nudge a waiting work (that is what a wait
// means), its process is collected by the idle lease minutes later, and
// `waiting_children` is deliberately outside the attention dot
// (docs/lifecycle-ui.md §4). Nothing else would ever look at it again.
//
// So the wait is cleared and the agent is told, and the engine does not decide
// what should happen instead: only the agent knows whether the subtask should be
// restarted, replaced, or was never needed. Once the wait is gone the ordinary
// nudge allowance applies again, which is the backstop if the agent does nothing
// with the news.
//
// Deciding and clearing are one store call. A check followed by a write would
// send this news twice when two subtasks leave at once, and would send it at all
// when a person starts another subtask in between.
//
// Waking is deliberately *not* stopping the parent — *while the server is
// running*. Stopping would take away the one recovery that costs nobody
// anything — the agent restarting the subtask itself — and would make a user who
// stopped one subtask restart two things. That reasoning holds exactly as long
// as there is an agent to wake: at startup there is not, and RecoverStartup
// stops the same shape of parent for that reason, not because this one is wrong.
// The same fork appears below, where the news cannot be delivered.
func (e *Engine) notifyParentOfStrandedWait(child Work, exit childExit) {
	parent, found, err := e.store.Get(child.StoryID)
	if err != nil {
		slog.Warn("failed to get parent work for a child leaving active", "parentId", child.StoryID, "error", err)
		return
	}
	// Not found is the ordinary case of a deleted story: the cascade emits the
	// children too, and by then the parent is gone with them.
	if !found || parent.SessionID == "" {
		return
	}
	if parent.Status != StatusActive || parent.Wait != WaitChild {
		return
	}

	// Resolved before the transition for the reason notifyParentOfChild gives:
	// a resolve failure must not leave the parent resumed but un-nudged — and
	// here it would be resumed with nothing having told it why. failedToReach
	// then asks the same question this function was about to, and hands the
	// parent to the user if the answer is still "nothing is left".
	sender, release, ok := e.resolveSender(parent.Worktree)
	if !ok {
		e.failedToReach(parent.ID, "could not tell a parent its wait had nothing left to end it", strandedNewsUndelivered)
		return
	}
	defer release()

	// The store takes the whole decision — is this wait stranded, and am I the
	// one ending it — under its own lock, and the answer is what says there is
	// news to deliver. The checks above are only a cheap way not to reach for a
	// sender for the parents that plainly have nothing to hear.
	cleared, err := e.store.ClearChildWaitIfStranded(e.ctx, parent.ID)
	if err != nil {
		if e.ctx.Err() != nil {
			return
		}
		slog.Warn("failed to clear a wait nothing could end", "parentId", parent.ID, "error", err)
		return
	}
	if !cleared {
		return
	}

	msg := BuildStrandedWaitMessage(parent, child.Title, child.ID, exit)
	meta := NewMessageMeta(parent, parent.CurrentStep+1, e.stepCount(parent))
	meta.Child = &agent.ChildInfo{ID: child.ID, Title: child.Title}
	if err := sender.SendSystemMessage(e.ctx, parent.SessionID, msg, MessageSubtypeWaitStranded, meta); err != nil {
		if e.ctx.Err() != nil {
			return
		}
		slog.Warn("failed to tell a parent its wait had nothing left to end it",
			"parentId", parent.ID, "childId", child.ID, "error", err)
		// The wait is gone but the news never landed, so nobody in this process
		// knows the parent has something to decide. Hand it to the user.
		e.stop(parent.ID, "could not tell a parent its wait had nothing left to end it", strandedNewsUndelivered)
		return
	}
	slog.Info("cleared a wait nothing could end", "parentId", parent.ID, "childId", child.ID, "exit", exit)
}

// The two comments below explain a stop that no user asked for and no agent
// reported: the engine had news a waiting work needed and could not get it into
// the session. Stopping is what keeps the failure findable: `stopped` has a list
// group of its own, ordered above `open`, and a Restart in the row. A work left
// waiting on a subtask that is gone sits in *Active* among the works that are
// genuinely running, which is where it is never looked at again. Neither state
// carries the attention dot (docs/lifecycle-ui.md §4) — a stopped work needs a
// person whenever they get to it, not now.
//
// They are two and not one because they describe opposite news. Telling an agent
// its subtask finished, in words that say its subtasks went wrong, would send the
// user looking for a problem that is not there.
const (
	strandedNewsUndelivered = "Stopped automatically: this work was waiting on its subtasks, none of them is " +
		"running any more, and Pockode could not reach its agent session to say so. Check its subtasks and " +
		"restart the work to continue."

	// It deliberately does not say whether other subtasks are still running. One
	// of the two paths that use it — a send that failed after the wait was
	// already cleared — is reached with another subtask alive, so the claim
	// would be false there.
	childReportUndelivered = "Stopped automatically: a subtask of this work finished, but Pockode could not reach " +
		"this work's agent session to deliver the report. Anything the subtask reported is in this work's comments. " +
		"Check this work's subtasks and restart it to continue."
)

// failedToReach is what the engine does with a parent it owes news to and cannot
// reach. The news is lost either way; the parent must not be.
//
// If the wait still has a running subtask behind it, that subtask's own exit
// brings the engine back here, so there is a later chance and nothing to do now.
// If nothing is left, the wait is ended and the work is stopped — the same
// answer RecoverStartup gives, and for the same reason: waking presumes an agent
// to wake, and an unreachable session is not one.
func (e *Engine) failedToReach(parentID, reason, comment string) {
	cleared, err := e.store.ClearChildWaitIfStranded(e.ctx, parentID)
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to clear the wait of a parent that could not be reached",
				"parentId", parentID, "error", err)
		}
		return
	}
	if !cleared {
		return
	}
	e.stop(parentID, reason, comment)
}

// --- Input 7: the session was deleted ---

// deletedSessionComment explains a stop whose cause is no longer on screen: the
// chat the work ran in is gone, so there is nothing for the user to open and
// nothing that says why the work stopped.
const deletedSessionComment = "Stopped automatically: this work's chat session was deleted, so there is nowhere " +
	"for its agent to continue. Restarting the work begins a new session."

// OnSessionDeleted is the engine's input for a deleted session. worktree is the
// one the session lived in ("" being the main one): a watch names its session
// by both, because sessions are stored per worktree, so the session's id alone
// is not who it was. The worktree manager calls this for every way a session is
// deleted, with or without its worktree still there.
//
// Two things went with the session. The work above it stops, because the place
// every answer and every nudge would have gone is gone — including a work that
// was waiting, which is the case a dying process deliberately does not cover (a
// process can die and be resumed; a deleted session cannot). And every story it
// was watching is released, so that no story goes on naming a chat that no
// longer exists; the stories themselves run on untouched.
func (e *Engine) OnSessionDeleted(worktree, sessionID string) {
	// The session store may hold its lock across this call, and everything
	// below reads and writes the work store.
	e.deliveryMu.Lock()
	delete(e.retryOnTurnChange, sessionID)
	delete(e.steered, sessionID)
	e.deliveryMu.Unlock()
	e.goFollowUp(func() {
		if w, found := e.findWork(sessionID); found && w.Status != StatusStopped && ValidateProgress(w.Status) == nil {
			e.stop(w.ID, "session deleted", deletedSessionComment)
		}
		e.releaseWatchesOf(Watcher{SessionID: sessionID, Worktree: worktree})
	})
}

// releaseWatchesOf releases every story watcher is watching. Only open stories
// can be found here — closing a story releases its watch in the same write — so
// "watching" needs no status check of its own.
//
// The listing only picks candidates; the release itself compares and clears
// under the store's lock (FileStore.Unwatch), so a story that changed hands in
// between keeps its new watcher.
func (e *Engine) releaseWatchesOf(watcher Watcher) {
	works, err := e.store.List()
	if err != nil {
		slog.Warn("failed to list works to release a deleted session's watches",
			"sessionId", watcher.SessionID, "worktree", watcher.Worktree, "error", err)
		return
	}
	for _, w := range works {
		if w.Watcher == nil || *w.Watcher != watcher {
			continue
		}
		if _, released, err := e.store.Unwatch(e.ctx, w.ID, watcher); err != nil {
			if e.ctx.Err() == nil {
				slog.Warn("failed to release a deleted session's watch",
					"storyId", w.ID, "sessionId", watcher.SessionID, "worktree", watcher.Worktree, "error", err)
			}
		} else if released {
			slog.Info("watch released: the watching session was deleted",
				"storyId", w.ID, "sessionId", watcher.SessionID, "worktree", watcher.Worktree)
		}
	}
}

// --- Input 8: startup ---

// orphanedWorkComment explains a stop nobody asked for. Background tasks are
// called out because they are the part a user is least likely to expect to have
// died: they were started to outlive a turn, and they do — but not the process.
const orphanedWorkComment = "Stopped automatically: the Pockode server restarted while this work was still open. " +
	"No agent process survives a restart, so anything that was running for this work — including background tasks — " +
	"is gone and no result is coming from it. Restart the work to continue it."

// strandedWaitComment explains the second half of startup recovery: a work that
// declared a wait, whose wait the first half emptied out from under it.
const strandedWaitComment = "Stopped automatically: this work was waiting for its subtasks to finish, and none " +
	"of them is running any more — no agent process survives a server restart. Nothing is left that could end " +
	"the wait, so the work would have sat here forever. Check its subtasks and restart the work to continue."

// RecoverStartup deals with the work a previous run left active. Call it at
// startup, before any session can be created.
//
// turns is where a session's unanswered questions are read from, and it is a
// parameter rather than the engine's own TurnSource because of when this runs:
// before the worktree manager exists (see main.go, where that order is
// deliberate). What is passed is a reader of the session index on disk, which is
// exactly right here — no process survived the restart, so no worktree holds a
// value newer than the file.
//
// A work with nothing outstanding was being carried by a process that no longer
// exists, and nothing is going to end the turn it was in the middle of: it
// stops, and says why. A work that declared a wait, or whose session has a
// question nobody answered, is left exactly as it is — what it is waiting for
// outlives the process, because a closing child and a person's answer both reach
// it from outside the session. That is the difference the old code could not
// express, and why every paused work used to come back from a restart stopped.
//
// The catch is that the first half invalidates the second: stopping a subtask is
// exactly what empties a parent's `child` wait. So the waits are re-examined
// afterwards, as a *condition* — "is anything left that could end this" — rather
// than as a reaction to the stops just made. A reaction would have to be ordered
// against them, and ordering is what produced the bug this exists to close: the
// engine is not yet a listener on the work store when RecoverStartup runs (see
// main.go, where that order is deliberate), so its own stops reach nobody.
func (e *Engine) RecoverStartup(turns TurnSource) {
	works, err := e.store.List()
	if err != nil {
		slog.Warn("failed to list works for startup recovery", "error", err)
		return
	}

	// One resolver for the whole pass: it reads each worktree's session index
	// once, and a restart is exactly the moment when nothing is changing
	// underneath it.
	resolver := NewActivityResolver(turns)
	for _, w := range works {
		if w.Status != StatusActive || w.Wait != WaitNone {
			continue
		}
		if len(resolver.PendingQuestions(w)) > 0 {
			slog.Info("work left active with questions outstanding, keeping it",
				"workId", w.ID, "sessionId", w.SessionID)
			continue
		}
		e.stop(w.ID, "server restarted while the work was active", orphanedWorkComment)
	}

	e.recoverStrandedWaits()
}

// recoverStrandedWaits stops every work left waiting on subtasks that no longer
// run. It is the startup counterpart of notifyParentOfStrandedWait, and it takes
// the opposite action on purpose: that one wakes an agent and lets it decide,
// which presumes an agent. Here every process died with the last run, so there
// is nobody to decide and nothing to tell. Stopping is also the only way this
// stays findable: `stopped` is its own list group with a Restart in the row,
// while a work waiting on children sits in *Active* alongside the ones that are
// really running (docs/lifecycle-ui.md §6.1).
//
// A work with questions outstanding is *not* exempt here, and that is not an
// oversight. This pass is only about works that declared a `child` wait, and
// such a work is stuck whatever else is true of it: nothing is left that could
// end the wait, the engine does not nudge a waiting work, and an answer to one
// of its questions clears the nudge count rather than the wait
// (HandleAnswer). Stopping is what makes it findable — and the questions
// survive the stop, so the user is still offered them and answering one wakes
// the work.
//
// One pass is enough, and that rests on the shape rather than on luck: a
// `child` wait is only ever set by Store.SetChildWait, which requires an active
// task, and only a story can hold tasks (Work.StoryID). Nothing sits above a
// story stopped here, so no stop in this pass can strand another wait. A third
// level is what would turn this into a loop to a fixed point, and the model
// cannot express one — TestCreate_StoryIDMustNameAStory is where that is held.
func (e *Engine) recoverStrandedWaits() {
	works, err := e.store.List()
	if err != nil {
		slog.Warn("failed to list works while re-examining stranded waits", "error", err)
		return
	}

	for _, w := range works {
		if w.Status != StatusActive || w.Wait != WaitChild {
			continue
		}
		if HasActiveTask(works, w.ID) {
			continue
		}
		e.stop(w.ID, "server restarted and nothing was left to end the work's wait", strandedWaitComment)
	}
}

// --- Input 9: a notified change ---

// OnCommentChange implements OnCommentChangeListener: a comment added or
// edited with notify may be news for the agent running its work.
func (e *Engine) OnCommentChange(event CommentEvent) {
	workID := event.Comment.WorkID
	e.goFollowUp(func() { e.deliverUpdatesNow(workID) })
}

// deliverUpdatesNow tells an active work's agent what changed, at once —
// into the running turn, if one is: both CLIs steer a message sent mid-turn
// into it, and a change made with notify is meant to redirect exactly the
// turn it lands in. A work the engine is not driving is told nothing:
// starting, restarting or reopening it carries its changes instead.
//
// Two turns are not told yet (holdsUpdates), and their changes wait for the
// session's next turn change (HandleTurnChanged), or its turn end if that
// comes first. The mark goes on before the turn is read again, so a turn that
// moved on in between is either seen here or retried from there.
//
// Called for every change to an active work and every comment, notified or
// not; the store's pending state is what says whether there is anything to
// tell.
func (e *Engine) deliverUpdatesNow(workID string) {
	pending, err := e.store.HasPendingUpdates(workID)
	if err != nil || !pending {
		return
	}
	w, found, err := e.store.Get(workID)
	if err != nil {
		slog.Warn("failed to read a work to tell its agent of changes", "workId", workID, "error", err)
		return
	}
	if !found || w.Status != StatusActive || w.SessionID == "" {
		return
	}
	turn, ok := e.turnForUpdates(w)
	if !ok || e.holdsUpdates(w, turn) {
		e.retryOnNextTurnChange(w)
		if turn, ok = e.turnForUpdates(w); !ok || e.holdsUpdates(w, turn) {
			return
		}
	}
	e.deliverUpdates(w, turn.Open)
}

// turnForUpdates reads w's session's turn. A session that cannot be read is
// not told: its changes stay pending for its next turn change or turn end,
// where they are tried again.
func (e *Engine) turnForUpdates(w Work) (session.TurnState, bool) {
	turn, err := e.sessionTurn(w.Worktree, w.SessionID)
	if err != nil {
		slog.Warn("could not read a session's turn to tell it of changes; trying again on its next turn change",
			"workId", w.ID, "sessionId", w.SessionID, "worktree", w.Worktree, "error", err)
		return session.TurnState{}, false
	}
	return turn, true
}

// endingStops reports whether a turn ending this way stops its work whatever
// else is outstanding (HandleTurnEnded).
func endingStops(outcome session.TurnOutcome) bool {
	return outcome.Aborted() || outcome == session.OutcomeAuthFailed
}

// holdsUpdates reports whether w's session, in turn, is not to be told of
// changes yet, for one of two reasons:
//
//   - A permission request holds the turn — a person's or one under review —
//     and the CLI, inside a tool call waiting for its answer, refuses every
//     message (chat.ErrTurnAwaitingAnswer).
//   - The turn ended aborted or unable to authenticate, and that ending has
//     not been acted on yet. It is what stops the work (HandleTurnEnded), and
//     a message now would open a turn that cancels it: a user's Stop undone
//     by a notice. The settler says whether the ending is still held back or
//     being announced (EndingSource); the ending's age covers the moment
//     before the settler has heard of it. Any other such ending has been
//     acted on — a session a server restart left with one, kept active for
//     its questions, is told as any idle session is.
func (e *Engine) holdsUpdates(w Work, turn session.TurnState) bool {
	if turn.AwaitingUserAnswer() {
		return true
	}
	if turn.Open || !endingStops(turn.LastOutcome) {
		return false
	}
	return time.Since(turn.Since) < session.DefaultSettleDelay || e.endingSettling(w)
}

// retryOnNextTurnChange marks w's session so that its next turn change tries
// w's changes again.
func (e *Engine) retryOnNextTurnChange(w Work) {
	e.deliveryMu.Lock()
	e.retryOnTurnChange[w.SessionID] = w.ID
	e.deliveryMu.Unlock()
}

// HandleTurnChanged is told of every change to a live session's turn
// (process.Manager.SetOnTurnChanged): a permission request answered, withdrawn
// or expired, a turn opening or ending. Two things kept for the session wait
// for it.
//
// A delivery that could not be made is tried again. The mark is taken by the
// first change whatever it was: the retry reads the turn afresh and marks the
// session again if it is still not to be told.
//
// Notices steered into a turn that has now closed are settled: put back as
// pending if it ended aborted or unable to authenticate, since the agent may
// never have read them — a Stop throws away what Claude has taken in and not
// yet folded into the turn (agent.MessageDiscardedEvent), and a process that
// died took its input with it — and otherwise forgotten, read. Putting back
// one the agent did read tells it twice, which is the side this errs on.
//
// It runs on the goroutine that changed the turn and must not block, so both
// run on another.
func (e *Engine) HandleTurnChanged(sessionID string) {
	e.deliveryMu.Lock()
	workID, retry := e.retryOnTurnChange[sessionID]
	delete(e.retryOnTurnChange, sessionID)
	_, steered := e.steered[sessionID]
	e.deliveryMu.Unlock()
	if steered {
		e.goFollowUp(func() { e.settleSteered(sessionID) })
	}
	if retry {
		e.goFollowUp(func() { e.deliverUpdatesNow(workID) })
	}
}

// settleSteered settles the notices steered into sessionID's turn once that
// turn has closed; see HandleTurnChanged. A turn still open, or a session that
// cannot be read, keeps them for its next change.
func (e *Engine) settleSteered(sessionID string) {
	w, found := e.findWork(sessionID)
	if !found {
		e.deliveryMu.Lock()
		delete(e.steered, sessionID)
		e.deliveryMu.Unlock()
		return
	}
	turn, err := e.sessionTurn(w.Worktree, sessionID)
	if err != nil || turn.Open {
		return
	}
	e.deliveryMu.Lock()
	notices := e.steered[sessionID]
	delete(e.steered, sessionID)
	e.deliveryMu.Unlock()
	if !endingStops(turn.LastOutcome) {
		return
	}
	for _, u := range notices {
		if err := e.store.RestorePendingUpdates(context.WithoutCancel(e.ctx), u); err != nil {
			slog.Warn("failed to put back changes an aborted turn may not have read; they are lost to the agent",
				"workId", u.WorkID, "sessionId", sessionID, "error", err)
			continue
		}
		slog.Info("changes steered into an aborted turn put back as pending", "workId", u.WorkID, "sessionId", sessionID)
	}
	// Held while the ending settles, and carried by the restart once it has
	// stopped the work; told into the next turn if that ending is superseded.
	e.deliverUpdatesNow(w.ID)
}

// deliverUpdates sends w's agent a work_updated notice of everything changed
// with notify that it has not been told of, and reports whether a notice is
// on its way: this one, or another delivery's already in flight. Either
// starts a turn when none is running, which is what a turn-end caller needs to
// know to send nothing more. intoOpenTurn says the session was in a turn when
// it was read: a notice delivered there is steered, and is kept until that
// turn closes (HandleTurnChanged).
//
// The store's claim is what keeps two deliveries from carrying one change,
// and the settle is what keeps a failed send from losing it: undelivered,
// everything stays pending, the session is marked for a retry on its next
// turn change, and its turn end or next start delivers them otherwise.
// Changes made while the notice was being sent found the claim out and sent
// nothing, so a delivered settle that leaves some behind sends them next.
func (e *Engine) deliverUpdates(w Work, intoOpenTurn bool) bool {
	u, ok, err := e.store.ClaimPendingUpdates(e.ctx, w.ID)
	if errors.Is(err, ErrUpdatesInFlight) {
		return true
	}
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to claim a work's changes for its agent", "workId", w.ID, "error", err)
		}
		return false
	}
	if !ok {
		return false
	}

	// Settled even while shutting down: an unsettled claim holds the work's
	// changes until the server restarts.
	delivered := false
	defer func() {
		if delivered && intoOpenTurn {
			e.deliveryMu.Lock()
			e.steered[w.SessionID] = append(e.steered[w.SessionID], u)
			e.deliveryMu.Unlock()
		}
		more, err := e.store.SettlePendingUpdates(context.WithoutCancel(e.ctx), u, delivered)
		if err != nil {
			slog.Warn("failed to record a delivery of a work's changes; they may be told again",
				"workId", w.ID, "delivered", delivered, "error", err)
			return
		}
		if !delivered && more {
			e.retryOnNextTurnChange(w)
		}
		e.chaseUpdates(w.ID, delivered, more)
	}()

	sender, release, ok := e.resolveSender(w.Worktree)
	if !ok {
		slog.Warn("could not reach a work's agent with its changes; they stay pending",
			"workId", w.ID, "sessionId", w.SessionID)
		return false
	}
	defer release()

	// The claim read the title as it is now; w may predate it.
	if u.Title != nil {
		w.Title = *u.Title
	}
	msg := BuildWorkUpdatedMessage(recipientOf(e.store, w), u)
	meta := NewMessageMeta(w, w.CurrentStep+1, e.stepCount(w))
	if err := sender.SendSystemMessage(e.ctx, w.SessionID, msg, MessageSubtypeWorkUpdated, meta); err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to tell a work's agent of changes; they stay pending",
				"workId", w.ID, "sessionId", w.SessionID, "error", err)
		}
		return false
	}
	delivered = true
	slog.Info("work changes sent to its agent", "workId", w.ID, "sessionId", w.SessionID,
		"title", u.Title != nil, "body", u.Body != nil, "comments", len(u.Comments), "steered", intoOpenTurn)
	return true
}

// chaseUpdates follows up a delivered claim on a work's changes, whoever held
// it, when the settle reported more (Store.SettlePendingUpdates): those landed
// while the claim was out, and their own follow-up found it taken and sent
// nothing. An undelivered claim is not chased — the same send would fail the
// same way.
func (e *Engine) chaseUpdates(workID string, delivered, more bool) {
	if delivered && more {
		e.goFollowUp(func() { e.deliverUpdatesNow(workID) })
	}
}

// NotifyPendingUpdates is told the outcome of a claim the command path took
// for a kickoff or a restart and has settled (Operations.start).
func (e *Engine) NotifyPendingUpdates(workID string, delivered, more bool) {
	e.chaseUpdates(workID, delivered, more)
}

// --- Follow-ups requested by the command path ---

// NotifyStepDone sends the next-step prompt after an in-process step advance.
// Requested explicitly by Operations.StepDone rather than read off the change
// event, because only the caller knows the advance is the one it just made.
// Safe to call when the work has closed: sendStepAdvance bounds-checks the step.
func (e *Engine) NotifyStepDone(w Work) {
	rp := e.getRoleProvider()
	// Only prompt the next step while the work is still being driven: a
	// concurrent transition may have landed between the caller's StepDone and
	// its re-read.
	if e.getResolver() == nil || rp == nil || w.SessionID == "" || w.Status != StatusActive {
		return
	}
	e.goFollowUp(func() { e.sendStepAdvance(w, rp) })
}

// NotifyReopen sends the reopen message after an in-process work_reopen,
// built from the opening the caller took for it.
func (e *Engine) NotifyReopen(w Work, opening *Opening) {
	if e.getResolver() == nil || w.SessionID == "" || !e.enter() {
		opening.Settle(context.WithoutCancel(e.ctx), false)
		return
	}
	go func() {
		defer e.leave()
		e.sendReopen(w, opening)
	}()
}

func (e *Engine) sendStepAdvance(w Work, rp RoleProvider) {
	steps, err := rp.GetSteps(w.AgentRoleID)
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to get steps for step advance", "agentRoleId", w.AgentRoleID, "error", err)
		}
		return
	}

	// CurrentStep is already advanced; validate bounds
	if len(steps) == 0 || w.CurrentStep >= len(steps) {
		return
	}

	sender, release, ok := e.resolveSender(w.Worktree)
	if !ok {
		return
	}
	defer release()

	msg := BuildStepAdvanceMessage(recipientOf(e.store, w), steps[w.CurrentStep], w.CurrentStep+1, len(steps))
	meta := NewMessageMeta(w, w.CurrentStep+1, len(steps))
	if err := sender.SendSystemMessage(e.ctx, w.SessionID, msg, MessageSubtypeStepAdvance, meta); err != nil {
		if e.ctx.Err() != nil {
			return
		}
		slog.Warn("failed to send step advance message", "workId", w.ID, "step", w.CurrentStep, "error", err)
		return
	}
	slog.Info("step advance message sent", "workId", w.ID, "sessionId", w.SessionID, "step", w.CurrentStep+1, "totalSteps", len(steps))
}

func (e *Engine) sendReopen(w Work, opening *Opening) {
	sender, release, ok := e.resolveSender(w.Worktree)
	settleCtx := context.WithoutCancel(e.ctx)
	if !ok {
		opening.Settle(settleCtx, false)
		return
	}
	defer release()

	content, err := opening.Read(settleCtx)
	if err != nil {
		slog.Warn("failed to read a reopened work for its message", "workId", w.ID, "error", err)
		opening.Settle(settleCtx, false)
		return
	}
	w = content.Work
	// One read for the message and its metadata, so they name the same step.
	steps := e.roleSteps(w)
	msg := BuildReopenMessage(content, e.roleInstructions(w), steps)
	meta := NewMessageMeta(w, w.CurrentStep+1, len(steps))
	err = sender.SendSystemMessage(e.ctx, w.SessionID, msg, MessageSubtypeReopen, meta)
	e.chaseUpdates(w.ID, err == nil, opening.Settle(settleCtx, err == nil))
	if err != nil {
		if e.ctx.Err() != nil {
			return
		}
		slog.Warn("failed to send reopen message", "workId", w.ID, "error", err)
		return
	}
	slog.Info("reopen message sent", "workId", w.ID, "sessionId", w.SessionID)
}

// --- Helpers ---

// stop stops a work and, when there is something to explain, says why in a
// comment. reason is for the log; comment is for the user, and is empty for the
// stops whose cause they just performed themselves.
func (e *Engine) stop(workID, reason, comment string) {
	if err := e.store.Stop(e.ctx, workID); err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to stop work", "workId", workID, "reason", reason, "error", err)
		}
		return
	}
	slog.Info("work stopped", "workId", workID, "reason", reason)

	if comment == "" {
		return
	}
	if _, err := e.store.AddComment(e.ctx, workID, Author{Kind: AuthorPockode}, comment, false); err != nil {
		if e.ctx.Err() == nil {
			slog.Warn("failed to explain why work was stopped", "workId", workID, "error", err)
		}
	}
}

func (e *Engine) findWork(sessionID string) (Work, bool) {
	w, found, err := e.store.FindBySessionID(sessionID)
	if err != nil {
		slog.Warn("failed to find work by session ID", "sessionId", sessionID, "error", err)
		return Work{}, false
	}
	return w, found
}

// findActiveWork is the lookup every engine input starts from: a work the engine
// is not driving is one it must not move.
func (e *Engine) findActiveWork(sessionID string) *Work {
	w, found := e.findWork(sessionID)
	if !found || w.Status != StatusActive {
		return nil
	}
	return &w
}
