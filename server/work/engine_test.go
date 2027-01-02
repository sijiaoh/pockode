package work

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// --- test doubles ---

type sentMessage struct {
	sessionID string
	subtype   agent.MessageSubtype
	content   string
	meta      *agent.MessageMeta
}

type recordingSender struct {
	mu   sync.Mutex
	sent []sentMessage
}

func (r *recordingSender) SendSystemMessage(_ context.Context, sessionID, content string, subtype agent.MessageSubtype, meta *agent.MessageMeta) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, sentMessage{sessionID: sessionID, subtype: subtype, content: content, meta: meta})
	return nil
}

func (r *recordingSender) subtypes() []agent.MessageSubtype {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]agent.MessageSubtype, len(r.sent))
	for i, m := range r.sent {
		out[i] = m.subtype
	}
	return out
}

// contents is for the assertions about what a message *says*: the wording of
// the child-done nudge depends on whether the closure cleared the parent's wait,
// and getting that backwards is invisible in the subtype.
func (r *recordingSender) contents() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.sent))
	for i, m := range r.sent {
		out[i] = m.content
	}
	return out
}

func (r *recordingSender) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sent)
}

type terminated struct {
	worktree  string
	sessionID string
	retired   bool
}

type recordingTerminator struct {
	mu    sync.Mutex
	calls []terminated
}

func (r *recordingTerminator) StopSession(worktree, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, terminated{worktree: worktree, sessionID: sessionID})
}

func (r *recordingTerminator) RetireSession(worktree, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, terminated{worktree: worktree, sessionID: sessionID, retired: true})
}

func (r *recordingTerminator) snapshot() []terminated {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]terminated(nil), r.calls...)
}

// stubTurns is the session layer as the engine sees it: which sessions have
// questions nobody has answered, which have a turn running, and which worktree
// each lives in — "" unless placed elsewhere. Locked, because the engine reads
// it from the follow-up goroutines as well as from the caller's.
type stubTurns struct {
	mu         sync.Mutex
	unanswered map[string]int
	running    map[string]bool
	worktreeOf map[string]string
	err        error
}

func newStubTurns() *stubTurns {
	return &stubTurns{unanswered: make(map[string]int), running: make(map[string]bool), worktreeOf: make(map[string]string)}
}

func (s *stubTurns) SessionTurns(worktree string) (map[string]session.TurnState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	turns := make(map[string]session.TurnState, len(s.unanswered))
	for sessionID, n := range s.unanswered {
		questions := make([]session.PendingQuestion, n)
		for i := range questions {
			questions[i] = session.PendingQuestion{RequestID: sessionID + "-q"}
		}
		turns[sessionID] = session.TurnState{Phase: session.PhaseIdle, Unanswered: questions}
	}
	for sessionID := range s.running {
		turn := turns[sessionID]
		turn.Phase = session.PhaseRunning
		turns[sessionID] = turn
	}
	for sessionID := range turns {
		if s.worktreeOf[sessionID] != worktree {
			delete(turns, sessionID)
		}
	}
	return turns, nil
}

// run makes sessionID look like one whose turn is being worked on.
func (s *stubTurns) run(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running[sessionID] = true
}

// place puts sessionID in a worktree other than the main one.
func (s *stubTurns) place(sessionID, worktree string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.worktreeOf[sessionID] = worktree
}

// post makes sessionID look like one whose agent asked the user something and
// carried on.
func (s *stubTurns) post(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unanswered[sessionID]++
}

func (s *stubTurns) answer(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.unanswered, sessionID)
}

type fixedSteps []string

func (f fixedSteps) GetSteps(string) ([]string, error)      { return f, nil }
func (f fixedSteps) GetInstructions(string) (string, error) { return testInstructions, nil }

// engineFixture is a store, an engine wired to it, and the two things the engine
// talks to.
type engineFixture struct {
	store      *FileStore
	engine     *Engine
	sender     *recordingSender
	terminator *recordingTerminator
	turns      *stubTurns
}

func newEngineFixture(t *testing.T) *engineFixture {
	t.Helper()

	f := newRecoveryFixture(t)
	f.store.AddOnChangeListener(f.engine)
	f.store.AddOnCommentChangeListener(f.engine)
	return f
}

// newRecoveryFixture is the fixture without the change listener, which is the
// state production is in while RecoverStartup runs (see main.go). A startup test
// that listened would be testing the running server's rules instead: the stops
// recovery makes would come back as events and *wake* the parents that recovery
// is supposed to stop.
func newRecoveryFixture(t *testing.T) *engineFixture {
	t.Helper()

	store := newTestStore(t)
	engine := NewEngine(store, DefaultMaxNudges)
	sender := &recordingSender{}
	terminator := &recordingTerminator{}
	turns := newStubTurns()
	engine.SetSender(sender)
	engine.SetSessionTerminator(terminator)
	engine.SetTurnSource(turns)
	t.Cleanup(engine.Stop)

	return &engineFixture{store: store, engine: engine, sender: sender, terminator: terminator, turns: turns}
}

// startedStory creates a story, starts it on a known session and returns it.
func (f *engineFixture) startedStory(t *testing.T, sessionID string) Work {
	t.Helper()
	story := createStory(t, f.store, "S")
	startWorkWithSession(t, f.store, story.ID, sessionID)
	return getWork(t, f.store, story.ID)
}

func (f *engineFixture) commentBodies(t *testing.T, workID string) []string {
	t.Helper()
	comments, err := f.store.ListComments(workID)
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	bodies := make([]string, len(comments))
	for i, c := range comments {
		bodies[i] = c.Body
	}
	return bodies
}

// --- input 1: a turn ended ---

func TestEngine_NudgesAWorkThatStoppedWithoutSayingWhy(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeAutoContinue {
		t.Fatalf("sent %v, want one auto-continuation", got)
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 1 || got.Status != StatusActive {
		t.Errorf("status/nudges = %q/%d, want active/1", got.Status, got.NudgeCount)
	}
}

// A failed turn is nudged like a completed one: an agent whose turn errored has
// usually lost a tool call, not the thread, and the limit bounds being wrong.
func TestEngine_NudgesAFailedTurnToo(t *testing.T) {
	f := newEngineFixture(t)
	f.startedStory(t, "sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeFailed)

	if f.sender.count() != 1 {
		t.Errorf("sent %d messages, want one auto-continuation", f.sender.count())
	}
}

// An auth failure is the exception: every further turn would fail the same way
// until a person signs in, so the work is stopped at once and says why.
func TestEngine_StopsAWorkWhoseTurnFailedToAuthenticate(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeAuthFailed)

	if f.sender.count() != 0 {
		t.Errorf("sent %d messages, want no nudge", f.sender.count())
	}
	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("status = %q, want stopped", got.Status)
	}
	if got := f.commentBodies(t, story.ID); len(got) != 1 || got[0] != authFailedComment {
		t.Errorf("comments = %q, want the auth failure explained", got)
	}
}

// Ahead of the question check: an agent that cannot authenticate cannot act on
// the answer either, so waiting for it would only hide the failure.
func TestEngine_StopsOnAnAuthFailureEvenWithAQuestionOutstanding(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.post("sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeAuthFailed)

	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("status = %q, want stopped", got.Status)
	}
}

func TestEngine_StopsAWorkAfterTheNudgeLimit(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	for range DefaultMaxNudges {
		f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	}
	if f.sender.count() != DefaultMaxNudges {
		t.Fatalf("sent %d nudges, want %d", f.sender.count(), DefaultMaxNudges)
	}
	if got := getWork(t, f.store, story.ID); got.Status != StatusActive {
		t.Fatalf("status = %q after %d nudges, want it still driven", got.Status, DefaultMaxNudges)
	}

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("status = %q, want %q once the allowance is spent", got.Status, StatusStopped)
	}
	if f.sender.count() != DefaultMaxNudges {
		t.Errorf("sent %d nudges, want no more than %d", f.sender.count(), DefaultMaxNudges)
	}
	// The stop has to say who stopped it: the agent reported nothing and the
	// user did nothing, so without a comment the work is simply found stopped.
	bodies := f.commentBodies(t, story.ID)
	if len(bodies) != 1 || !strings.Contains(bodies[0], "too many times in a row") {
		t.Errorf("comments = %v, want one explaining the nudge limit", bodies)
	}
}

// An aborted turn was taken away rather than finished — by a user interrupt, or
// by Pockode ending the process carrying it. Carrying on is the one thing nobody
// asked for.
func TestEngine_StopsAWorkWhoseTurnWasAborted(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeAborted)

	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("status = %q, want %q", got.Status, StatusStopped)
	}
	if f.sender.count() != 0 {
		t.Errorf("sent %d messages, want none — an abort is the instruction not to carry on", f.sender.count())
	}
	// No comment: the user pressed Stop, or interrupted. They know.
	if bodies := f.commentBodies(t, story.ID); len(bodies) != 0 {
		t.Errorf("comments = %v, want none for a stop the user performed", bodies)
	}
}

// A process that died unasked aborts its turn too, but nobody knows why the
// work stopped unless it says.
func TestEngine_ExplainsAStopItsProcessDyingCaused(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeProcessDied)
	f.engine.HandleTurnEnded("sess-1", session.OutcomeProcessDied)

	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("status = %q, want %q", got.Status, StatusStopped)
	}
	if got := f.commentBodies(t, story.ID); len(got) != 1 || got[0] != processDiedComment {
		t.Errorf("comments = %q, want the death explained once", got)
	}
}

func TestEngine_LeavesAWaitingWorkAloneWhenItsTurnEnds(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	waitOnChild(t, f.store, story.ID)

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if f.sender.count() != 0 {
		t.Errorf("nudged a work that said what it is waiting for (%d messages)", f.sender.count())
	}
	if got := getWork(t, f.store, story.ID); got.Wait != WaitChild || got.NudgeCount != 0 {
		t.Errorf("wait/nudges = %q/%d, want child/0", got.Wait, got.NudgeCount)
	}
}

// The second reason an ending is not an accident, and the one that is not on the
// work at all: the agent asked the user something and stopped. Nobody is nudged
// and no allowance is spent, because the answer is what carries on from here.
func TestEngine_LeavesAWorkWithUnansweredQuestionsAloneWhenItsTurnEnds(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.post("sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if f.sender.count() != 0 {
		t.Errorf("nudged a work whose agent is waiting for an answer (%d messages)", f.sender.count())
	}
	got := getWork(t, f.store, story.ID)
	if got.Status != StatusActive || got.Wait != WaitNone || got.NudgeCount != 0 {
		t.Errorf("work = %q/%q/%d, want active, no wait, no nudge spent",
			got.Status, got.Wait, got.NudgeCount)
	}
}

// The moment the last question is resolved the work is back to an ordinary one,
// and an ending of it is back to being an accident. Nothing has to be told: the
// engine reads the list when it needs the answer, so it cannot be stale.
func TestEngine_NudgesOnceTheQuestionsAreAnswered(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.post("sess-1")
	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	f.turns.answer("sess-1")
	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeAutoContinue {
		t.Errorf("messages = %v, want one nudge", got)
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 1 {
		t.Errorf("nudges = %d, want 1 — only the second ending spent one", got.NudgeCount)
	}
}

// Not knowing must not be read as "no questions": a nudge that should not have
// been sent spends the allowance that ends in a stop.
func TestEngine_DoesNotNudgeWhenTheSessionLayerCannotBeRead(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.err = errors.New("index is not json")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if f.sender.count() != 0 {
		t.Errorf("nudged on an unreadable session (%d messages)", f.sender.count())
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 0 {
		t.Errorf("nudges = %d, want none spent on a guess", got.NudgeCount)
	}
}

// Every input starts from "is the engine driving this work". A stopped or closed
// work is one it must not move.
func TestEngine_IgnoresATurnEndingOnAWorkItDoesNotDrive(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if f.sender.count() != 0 {
		t.Errorf("nudged a stopped work (%d messages)", f.sender.count())
	}
}

// --- input 2: the user handed the session something to go on ---

func TestEngine_AUserMessageClearsTheWaitAndTheNudges(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	waitOnChild(t, f.store, story.ID)
	if _, err := f.store.RecordNudge(context.Background(), story.ID); err != nil {
		t.Fatalf("RecordNudge: %v", err)
	}

	f.engine.HandleUserMessage("sess-1")

	got := getWork(t, f.store, story.ID)
	if got.Status != StatusActive || got.Wait != WaitNone || got.NudgeCount != 0 {
		t.Errorf("work = %q/%q/%d, want active with nothing left over",
			got.Status, got.Wait, got.NudgeCount)
	}
}

// --- input 3: the questions the agent asked were answered ---

// An answer is not general-purpose attention: it answers the one thing the agent
// asked, and a story waiting for its subtasks is still waiting for exactly that.
// Clearing the wait would resume a story with nothing to do, then nudge it for
// having nothing to do.
func TestEngine_AnAnswerClearsTheNudgesButNotTheChildWait(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	waitOnChild(t, f.store, story.ID)
	if _, err := f.store.RecordNudge(context.Background(), story.ID); err != nil {
		t.Fatalf("RecordNudge: %v", err)
	}

	f.engine.HandleAnswer("sess-1")

	got := getWork(t, f.store, story.ID)
	if got.Wait != WaitChild {
		t.Errorf("wait = %q, want it still waiting on its subtasks — no subtask closed", got.Wait)
	}
	if got.NudgeCount != 0 {
		t.Errorf("nudges = %d, want the allowance back: the agent was handed what it asked for", got.NudgeCount)
	}
}

// A stopped work is woken by an answer as by any message, whoever gave it: the
// answer starts a turn in that session either way, and a work whose session is
// running has to be active for the engine to drive it and to see the turn out.
// The narrowing above is about the wait, not about the status.
func TestEngine_AnAnswerRevivesAStoppedWork(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	f.engine.HandleAnswer("sess-1")

	if got := getWork(t, f.store, story.ID); got.Status != StatusActive {
		t.Errorf("status = %q, want %q", got.Status, StatusActive)
	}
}

// A closed work is not woken by anything but work_reopen, answer or not.
func TestEngine_AnAnswerLeavesAClosedWorkClosed(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}

	f.engine.HandleAnswer("sess-1")

	if got := getWork(t, f.store, story.ID); got.Status != StatusClosed {
		t.Errorf("status = %q, want %q", got.Status, StatusClosed)
	}
}

func TestEngine_AUserMessageRevivesAStoppedWork(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	f.engine.HandleUserMessage("sess-1")

	if got := getWork(t, f.store, story.ID); got.Status != StatusActive {
		t.Errorf("status = %q, want %q — the user is talking to it again", got.Status, StatusActive)
	}
}

// A closed work is outside the agent lifecycle; only Reopen brings it back, and
// a message into its old transcript is not that.
func TestEngine_AUserMessageDoesNotReopenAClosedWork(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}

	f.engine.HandleUserMessage("sess-1")

	if got := getWork(t, f.store, story.ID); got.Status != StatusClosed {
		t.Errorf("status = %q, want %q", got.Status, StatusClosed)
	}
}

// --- input 3: a child closed ---

func TestEngine_ChildClosureWakesAParentWaitingOnIt(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	setChildWait(t, f.store, story.ID)
	if _, err := f.store.AddComment(context.Background(), story.ID, WorkAuthor(task.ID), "the parser is done", false); err != nil {
		t.Fatal(err)
	}

	if _, err := f.store.StepDone(context.Background(), task.ID, 0); err != nil {
		t.Fatalf("StepDone on the child: %v", err)
	}

	waitFor(t, func() bool { return f.sender.count() > 0 })
	if !strings.Contains(f.sender.contents()[0], "the parser is done") {
		t.Error("the message does not carry the child's report")
	}
	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeChildDone {
		t.Fatalf("sent %v, want one child-done message", got)
	}
	got := getWork(t, f.store, story.ID)
	if got.Wait != WaitNone || got.Status != StatusActive {
		t.Errorf("parent = %q/%q, want active with its wait cleared", got.Status, got.Wait)
	}
	// The parent has to be told, or a story with a second task still running has
	// no reason to ask for the wait again and is nudged for going quiet.
	if !strings.Contains(f.sender.contents()[0], "This message cleared your wait") {
		t.Error("the parent was not told its wait is gone")
	}
}

// A parent that declared no wait is told its child closed and told that nothing
// was cleared — it was not waiting, so there is nothing to ask for again.
func TestEngine_ChildClosureTellsAParentThatWasNotWaiting(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")

	if _, err := f.store.StepDone(context.Background(), task.ID, 0); err != nil {
		t.Fatalf("StepDone on the child: %v", err)
	}

	waitFor(t, func() bool { return f.sender.count() > 0 })
	if strings.Contains(f.sender.contents()[0], "cleared your wait") {
		t.Error("a parent that was not waiting was told its wait was cleared")
	}
}

// --- input 3, the other half: a child left active without closing ---

// A `child` wait is ended by a subtask closing and by nothing else, so a subtask
// that leaves active without closing can strand it. The engine clears the wait
// and tells the agent rather than deciding for it: only the agent knows whether
// the subtask should be restarted, replaced, or was never needed — and once the
// wait is gone the ordinary nudge allowance is the backstop.
func TestEngine_ClearsAWaitNothingCouldEnd(t *testing.T) {
	cases := []struct {
		name string
		// leave takes the last subtask out of active without closing it.
		leave func(t *testing.T, f *engineFixture, childID string)
		// The ways back differ, so the message has to differ: a stopped subtask
		// is restarted by ID, a deleted one no longer has an ID to restart.
		wants   []string
		unwants []string
	}{
		{
			name: "stopped",
			leave: func(t *testing.T, f *engineFixture, childID string) {
				if err := f.store.Stop(context.Background(), childID); err != nil {
					t.Fatalf("Stop the child: %v", err)
				}
			},
			wants:   []string{"was stopped instead of closing", "restart it with task_start"},
			unwants: []string{"was deleted"},
		},
		{
			name: "deleted",
			leave: func(t *testing.T, f *engineFixture, childID string) {
				if err := f.store.Delete(context.Background(), childID); err != nil {
					t.Fatalf("Delete the child: %v", err)
				}
			},
			wants:   []string{"was deleted", "create a replacement with task_create"},
			unwants: []string{"task_start using ID"},
		},
		{
			// A fresh start that failed puts the subtask back to `open`. It is
			// startable by id like a stopped one, but it was never running, so
			// "restart" would be describing something that did not happen.
			name: "rolled back to open",
			leave: func(t *testing.T, f *engineFixture, childID string) {
				if err := f.store.RollbackStart(context.Background(), childID, "sess-child", false); err != nil {
					t.Fatalf("RollbackStart the child: %v", err)
				}
			},
			wants:   []string{"is not running", "start it with task_start"},
			unwants: []string{"was deleted", "restart it"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-parent")
			task := createTask(t, f.store, story.ID, "T")
			startWorkWithSession(t, f.store, task.ID, "sess-child")
			setChildWait(t, f.store, story.ID)

			tc.leave(t, f, task.ID)

			waitFor(t, func() bool { return f.sender.count() > 0 })
			if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWaitStranded {
				t.Fatalf("sent %v, want one stranded-wait message", got)
			}
			got := getWork(t, f.store, story.ID)
			if got.Status != StatusActive || got.Wait != WaitNone {
				t.Errorf("parent = %q/%q, want active with its wait cleared", got.Status, got.Wait)
			}
			content := f.sender.contents()[0]
			for _, want := range append(tc.wants, "None of your tasks is running now") {
				if !strings.Contains(content, want) {
					t.Errorf("message does not mention %q", want)
				}
			}
			for _, unwanted := range tc.unwants {
				if strings.Contains(content, unwanted) {
					t.Errorf("message mentions %q, which is the other kind of disappearance", unwanted)
				}
			}
		})
	}
}

// Only the *last* one strands the wait. A subtask stopping while another still
// runs is ordinary, and the wait still has something that can end it properly.
func TestEngine_LeavesAWaitAloneWhileAnotherSubtaskRuns(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	stopped := createTask(t, f.store, story.ID, "T1")
	startWorkWithSession(t, f.store, stopped.ID, "sess-child-1")
	running := createTask(t, f.store, story.ID, "T2")
	startWorkWithSession(t, f.store, running.ID, "sess-child-2")
	setChildWait(t, f.store, story.ID)

	if err := f.store.Stop(context.Background(), stopped.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Asserted through a second change that *does* strand it: waiting on the
	// absence of a message would pass just as well if the engine were broken.
	if err := f.store.Stop(context.Background(), running.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitFor(t, func() bool { return f.sender.count() > 0 })
	if got := f.sender.count(); got != 1 {
		t.Errorf("sent %d messages, want only the one for the last subtask", got)
	}
}

// lostTheRace answers every stranded-wait clear with "somebody else ended this
// wait". That is the interleaving two subtasks leaving active at once produce —
// both follow-ups read a parent that is still waiting, and only one of them can
// be the caller that clears it — and real goroutines cannot be made to reproduce
// it on demand, which is why the store's answer is a test double here.
type lostTheRace struct{ *FileStore }

func (lostTheRace) ClearChildWaitIfStranded(context.Context, string) (bool, error) {
	return false, nil
}

// The store's answer is the whole permission to speak: a follow-up that did not
// end the wait has no news, and sending anyway is how one story gets told twice
// that its subtasks stopped.
func TestEngine_OnlyTheCallerThatClearedTheWaitSends(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	setChildWait(t, f.store, story.ID)
	loser := NewEngine(lostTheRace{f.store}, DefaultMaxNudges)
	loser.SetSender(f.sender)
	t.Cleanup(loser.Stop)

	loser.OnWorkChange(ChangeEvent{Op: OperationUpdate, Work: Work{
		ID: task.ID, StoryID: story.ID, Status: StatusStopped, Title: "T",
	}})

	loser.Stop() // Waits for the follow-up rather than for a message never sent.
	if got := f.sender.count(); got != 0 {
		t.Errorf("sent %d messages, want none: this caller did not end the wait", got)
	}
}

// A parent that declared no wait has not been stranded by anything: nothing was
// waiting, so nothing needs rescuing and nothing needs saying.
func TestEngine_LeavesAParentNotWaitingOnChildrenAlone(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")

	if err := f.store.Stop(context.Background(), task.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	waitFor(t, func() bool { return len(f.terminator.snapshot()) > 0 })
	if got := f.sender.count(); got != 0 {
		t.Errorf("sent %d messages, want none", got)
	}
	if got := getWork(t, f.store, story.ID); got.Wait != WaitNone {
		t.Errorf("parent wait = %q, want it left with none", got.Wait)
	}
}

// Deleting a story emits a delete for every task under it, so the parent lookup
// runs against a store the parent has already left. It must not panic, message
// anybody, or resurrect anything.
func TestEngine_DeletingAWholeStoryStrandsNobody(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	setChildWait(t, f.store, story.ID)

	if err := f.store.Delete(context.Background(), story.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	f.engine.Stop() // Waits for the follow-ups the deletes spawned.
	if got := f.sender.count(); got != 0 {
		t.Errorf("sent %d messages, want none — there is no parent left to tell", got)
	}
}

// --- a parent the engine cannot reach ---

// failingResolver is a worktree whose sender cannot be had — the shape of a
// worktree that will not load, or of an engine asked for one before the resolver
// is installed.
type failingResolver struct{}

func (failingResolver) ResolveSender(string) (MessageSender, func(), error) {
	return nil, nil, errors.New("worktree unavailable")
}

// The news is lost either way; what must not be lost is the parent. A wait left
// standing here would be waiting for a subtask that is already gone, and nothing
// would ever come back to it.
func TestEngine_StopsAWaitingParentItCannotReach(t *testing.T) {
	// The comment differs with the news, and that is the point of asserting on
	// it: telling an agent its subtask *finished* in words that say its subtasks
	// went wrong sends the user hunting for a problem that is not there.
	tests := []struct {
		name  string
		leave func(*testing.T, *engineFixture, string)
		says  string
	}{
		{"the last subtask stopped", func(t *testing.T, f *engineFixture, id string) {
			if err := f.store.Stop(context.Background(), id); err != nil {
				t.Fatalf("Stop: %v", err)
			}
		}, "none of them is running any more"},
		{"the last subtask closed", func(t *testing.T, f *engineFixture, id string) {
			if _, err := f.store.StepDone(context.Background(), id, 0); err != nil {
				t.Fatalf("StepDone: %v", err)
			}
		}, "a subtask of this work finished"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			f.engine.SetSenderResolver(failingResolver{})
			story := f.startedStory(t, "sess-parent")
			task := createTask(t, f.store, story.ID, "T")
			startWorkWithSession(t, f.store, task.ID, "sess-child")
			setChildWait(t, f.store, story.ID)

			tt.leave(t, f, task.ID)

			waitFor(t, func() bool { return len(f.commentBodies(t, story.ID)) > 0 })
			got := getWork(t, f.store, story.ID)
			if got.Status != StatusStopped || got.Wait != WaitNone {
				t.Errorf("parent = %q + wait %q, want %q with no wait", got.Status, got.Wait, StatusStopped)
			}
			bodies := f.commentBodies(t, story.ID)
			if len(bodies) != 1 || !strings.Contains(bodies[0], "could not reach") {
				t.Fatalf("comments = %v, want one saying the agent could not be reached", bodies)
			}
			if !strings.Contains(bodies[0], tt.says) {
				t.Errorf("comment = %q, want it to say %q — it describes the wrong news otherwise",
					bodies[0], tt.says)
			}
		})
	}
}

// The other half of the same rule: an unreachable parent that still has a
// subtask running is left waiting. Its wait is not stranded, and that subtask's
// own exit brings the engine back here — stopping now would take a recovery
// away rather than offer one.
func TestEngine_LeavesAnUnreachableParentThatStillHasASubtask(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetSenderResolver(failingResolver{})
	story := f.startedStory(t, "sess-parent")
	stopping := createTask(t, f.store, story.ID, "T1")
	startWorkWithSession(t, f.store, stopping.ID, "sess-1")
	running := createTask(t, f.store, story.ID, "T2")
	startWorkWithSession(t, f.store, running.ID, "sess-2")
	setChildWait(t, f.store, story.ID)

	if err := f.store.Stop(context.Background(), stopping.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	f.engine.Stop() // Waits for the follow-up the stop spawned.
	got := getWork(t, f.store, story.ID)
	if got.Status != StatusActive || got.Wait != WaitChild {
		t.Errorf("parent = %q + wait %q, want it still waiting on %q", got.Status, got.Wait, running.Title)
	}
	if bodies := f.commentBodies(t, story.ID); len(bodies) != 0 {
		t.Errorf("comments = %v, want none — nothing has happened to this parent yet", bodies)
	}
}

// failingSender resolves — the worktree is there — and then fails to deliver.
// That is a different dead end from failingResolver: the wait has already been
// cleared by the time the send is attempted, so the parent is left waiting for
// nothing with nobody told.
type failingSender struct{}

func (failingSender) SendSystemMessage(context.Context, string, string, agent.MessageSubtype, *agent.MessageMeta) error {
	return errors.New("session unreachable")
}

// The branch that fires after the wait is gone. It is the one case where another
// subtask may still be running, and the comment must not claim otherwise — a
// user sent to look for subtasks that "were not left running" would find one.
func TestEngine_StopsAParentWhoseChildReportCouldNotBeSent(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetSender(failingSender{})
	story := f.startedStory(t, "sess-parent")
	closing := createTask(t, f.store, story.ID, "T1")
	startWorkWithSession(t, f.store, closing.ID, "sess-1")
	running := createTask(t, f.store, story.ID, "T2")
	startWorkWithSession(t, f.store, running.ID, "sess-2")
	setChildWait(t, f.store, story.ID)

	if _, err := f.store.StepDone(context.Background(), closing.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}

	waitFor(t, func() bool { return len(f.commentBodies(t, story.ID)) > 0 })
	got := getWork(t, f.store, story.ID)
	if got.Status != StatusStopped || got.Wait != WaitNone {
		t.Errorf("parent = %q + wait %q, want %q with no wait — its wait was cleared and the news never landed",
			got.Status, got.Wait, StatusStopped)
	}
	bodies := f.commentBodies(t, story.ID)
	if len(bodies) != 1 || !strings.Contains(bodies[0], "could not reach") {
		t.Fatalf("comments = %v, want one saying the agent could not be reached", bodies)
	}
	if strings.Contains(bodies[0], "no other subtask") {
		t.Errorf("comment = %q, but %q is still active — it must not claim otherwise", bodies[0], running.Title)
	}
	if got := getWork(t, f.store, running.ID); got.Status != StatusActive {
		t.Errorf("%q = %q, want it left alone — stopping a parent does not stop its subtasks",
			running.Title, got.Status)
	}
}

// The same dead end on the other message: the wait was cleared because nothing
// could end it, and the agent could not be told.
func TestEngine_StopsAParentWhoseStrandedWaitNewsCouldNotBeSent(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetSender(failingSender{})
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	setChildWait(t, f.store, story.ID)

	if err := f.store.Stop(context.Background(), task.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	waitFor(t, func() bool { return len(f.commentBodies(t, story.ID)) > 0 })
	got := getWork(t, f.store, story.ID)
	if got.Status != StatusStopped || got.Wait != WaitNone {
		t.Errorf("parent = %q + wait %q, want %q with no wait", got.Status, got.Wait, StatusStopped)
	}
	if bodies := f.commentBodies(t, story.ID); !strings.Contains(bodies[0], "none of them is running any more") {
		t.Errorf("comment = %q, want the wording for a wait nothing could end", bodies[0])
	}
}

// --- input 4: the session was deleted ---

func TestEngine_StopsAWorkWhoseSessionWasDeleted(t *testing.T) {
	for _, wait := range []WorkWait{WaitNone, WaitChild} {
		t.Run(string("wait="+wait), func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")
			if wait == WaitChild {
				task := createTask(t, f.store, story.ID, "T")
				startWorkWithSession(t, f.store, task.ID, "sess-child")
				setChildWait(t, f.store, story.ID)
			}
			// And a question outstanding, which is the other reason an ending is
			// left alone — a deleted session takes away the place its answer
			// would have arrived.
			f.turns.post("sess-1")

			f.engine.OnSessionDeleted("", "sess-1")

			// Waited on the comment, not on the status: the stop lands first and
			// the explanation a moment later, so the status is the weaker of the
			// two conditions and waiting on it would race the write it precedes.
			waitFor(t, func() bool { return len(f.commentBodies(t, story.ID)) > 0 })

			if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
				t.Errorf("status = %q, want %q", got.Status, StatusStopped)
			}
			bodies := f.commentBodies(t, story.ID)
			if len(bodies) != 1 || !strings.Contains(bodies[0], "chat session was deleted") {
				t.Errorf("comments = %v, want one naming the deleted session", bodies)
			}
		})
	}
}

// A deleted chat lets go of every story it was watching, and of nothing else:
// a watch is a session in a worktree, so the same id elsewhere is another chat.
// The stories themselves are left exactly as they were.
func TestEngine_ADeletedSessionReleasesItsWatches(t *testing.T) {
	f := newEngineFixture(t)
	ctx := context.Background()
	deleted := Watcher{SessionID: "sess-w", Worktree: "feature-x"}

	watch := func(title string, watcher Watcher) Work {
		t.Helper()
		w, _, err := f.store.Claim(ctx, createStory(t, f.store, title).ID, &watcher)
		if err != nil {
			t.Fatalf("Claim %q: %v", title, err)
		}
		return w
	}
	released := []Work{watch("Mine", deleted), watch("Also mine", deleted)}
	kept := []Work{
		watch("Same id, main worktree", Watcher{SessionID: "sess-w"}),
		watch("Another chat", Watcher{SessionID: "sess-other", Worktree: "feature-x"}),
	}

	f.engine.OnSessionDeleted("feature-x", "sess-w")
	f.engine.Stop()

	for _, before := range released {
		got := getWork(t, f.store, before.ID)
		if got.Watcher != nil {
			t.Errorf("%q watcher = %+v, want none", got.Title, *got.Watcher)
		}
		if got.Status != before.Status || got.SessionID != before.SessionID {
			t.Errorf("%q = %q on %q, want it untouched (%q on %q)",
				got.Title, got.Status, got.SessionID, before.Status, before.SessionID)
		}
	}
	for _, before := range kept {
		if got := getWork(t, f.store, before.ID); got.Watcher == nil || *got.Watcher != *before.Watcher {
			t.Errorf("%q watcher = %+v, want %+v kept", got.Title, got.Watcher, *before.Watcher)
		}
	}
}

// --- input 5: startup ---

func TestEngine_RecoverStartup(t *testing.T) {
	f := newRecoveryFixture(t)

	driven := f.startedStory(t, "sess-driven")

	askedTheUser := createStory(t, f.store, "asking the user something")
	startWorkWithSession(t, f.store, askedTheUser.ID, "sess-asked")
	f.turns.post("sess-asked")

	// A `child` wait only survives a restart if a child does, and the only child
	// that survives one is a child that is itself waiting.
	waitingOnChild := createStory(t, f.store, "waiting on its children")
	startWorkWithSession(t, f.store, waitingOnChild.ID, "sess-child")
	survivingChild := createTask(t, f.store, waitingOnChild.ID, "asking the user something too")
	startWorkWithSession(t, f.store, survivingChild.ID, "sess-task")
	f.turns.post("sess-task")
	setChildWait(t, f.store, waitingOnChild.ID)

	f.engine.RecoverStartup(f.turns)

	// The one nothing will wake: no process survives a restart, so the turn it
	// was carrying is never going to end.
	if got := getWork(t, f.store, driven.ID); got.Status != StatusStopped {
		t.Errorf("a work being carried by a dead process = %q, want %q", got.Status, StatusStopped)
	}
	bodies := f.commentBodies(t, driven.ID)
	if len(bodies) != 1 || !strings.Contains(bodies[0], "server restarted") {
		t.Errorf("comments = %v, want one explaining the restart", bodies)
	}

	// The two whose wake-up call comes from outside the session, and therefore
	// survives the restart along with them.
	for _, kept := range []Work{askedTheUser, waitingOnChild, survivingChild} {
		if got := getWork(t, f.store, kept.ID); got.Status != StatusActive {
			t.Errorf("%q = %q, want it left active — what it waits for outlives the process",
				kept.Title, got.Status)
		}
		if bodies := f.commentBodies(t, kept.ID); len(bodies) != 0 {
			t.Errorf("%q got comments %v, want none — nothing happened to it", kept.Title, bodies)
		}
	}
}

// The failure this whole second pass exists for. Startup stops the last running
// subtask, which empties its parent's wait — and the stop reaches no listener,
// because the engine is not one yet. Without a re-examination the parent sits
// active, waiting on children, with no child that could ever close: no nudge
// (it declares a wait), no process (it died with the last run), and no attention
// dot (`waiting_children` is outside it). It is invisible and permanent.
func TestEngine_RecoverStartupStopsAWaitItsOwnStopsStranded(t *testing.T) {
	f := newRecoveryFixture(t)

	story := f.startedStory(t, "sess-story")
	task := createTask(t, f.store, story.ID, "the last subtask")
	startWorkWithSession(t, f.store, task.ID, "sess-task")
	setChildWait(t, f.store, story.ID)

	f.engine.RecoverStartup(f.turns)

	if got := getWork(t, f.store, task.ID); got.Status != StatusStopped {
		t.Fatalf("the subtask = %q, want %q", got.Status, StatusStopped)
	}
	got := getWork(t, f.store, story.ID)
	if got.Status != StatusStopped {
		t.Errorf("the story = %q + wait %q, want %q — nothing was left that could end its wait",
			got.Status, got.Wait, StatusStopped)
	}
	if got.Wait != WaitNone {
		t.Errorf("the story kept wait %q, want it cleared by the stop", got.Wait)
	}
	bodies := f.commentBodies(t, story.ID)
	if len(bodies) != 1 || !strings.Contains(bodies[0], "no agent process survives a server restart") {
		t.Errorf("comments = %v, want one saying its subtasks did not survive the restart", bodies)
	}
}

// A story whose `child` wait is stranded is stopped even though it also has a
// question outstanding, and that is the rule rather than a gap in it: nothing is
// left that could end the wait, the engine never nudges a waiting work, and an
// answer clears the nudge count rather than the wait. Stopping is what makes it
// findable — and the question survives the stop, so answering it still wakes the
// work.
func TestEngine_RecoverStartupStopsAStrandedWaitEvenWithQuestionsOutstanding(t *testing.T) {
	f := newRecoveryFixture(t)

	story := f.startedStory(t, "sess-story")
	task := createTask(t, f.store, story.ID, "the last subtask")
	startWorkWithSession(t, f.store, task.ID, "sess-task")
	setChildWait(t, f.store, story.ID)
	f.turns.post("sess-story")

	f.engine.RecoverStartup(f.turns)

	got := getWork(t, f.store, story.ID)
	if got.Status != StatusStopped || got.Wait != WaitNone {
		t.Errorf("story = %q/%q, want stopped with its wait cleared", got.Status, got.Wait)
	}
}

// --- the session lease ---

// A work leaving active is what takes its session's lease away, and it holds for
// every way of leaving: the rule is hung on the transition, not on the command.
func TestEngine_TerminatesTheSessionOfWorkThatLeftActive(t *testing.T) {
	tests := []struct {
		name       string
		leave      func(*testing.T, *engineFixture, string)
		wantRetire bool
	}{
		{"stopped by the user", func(t *testing.T, f *engineFixture, id string) {
			if err := f.store.Stop(context.Background(), id); err != nil {
				t.Fatalf("Stop: %v", err)
			}
		}, false},
		{"stopped by the engine", func(t *testing.T, f *engineFixture, _ string) {
			f.engine.HandleTurnEnded("sess-1", session.OutcomeAborted)
		}, false},
		{"closed", func(t *testing.T, f *engineFixture, id string) {
			if _, err := f.store.StepDone(context.Background(), id, 0); err != nil {
				t.Fatalf("StepDone: %v", err)
			}
		}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")

			tt.leave(t, f, story.ID)

			calls := f.terminator.snapshot()
			if len(calls) != 1 {
				t.Fatalf("terminator calls = %+v, want exactly one", calls)
			}
			if calls[0].sessionID != "sess-1" || calls[0].retired != tt.wantRetire {
				t.Errorf("call = %+v, want sess-1 with retired=%v", calls[0], tt.wantRetire)
			}
		})
	}
}

func TestEngine_LeavesTheSessionOfAWorkStillBeingDriven(t *testing.T) {
	f := newEngineFixture(t)
	f.startedStory(t, "sess-1")

	f.turns.post("sess-1")
	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if calls := f.terminator.snapshot(); len(calls) != 0 {
		t.Errorf("terminator calls = %+v, want none — the work is still active", calls)
	}
}

// --- the command path's follow-ups ---

func TestEngine_StepAdvanceAndReopenMessages(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetRoleProvider(fixedSteps{"first", "second"})
	ops := NewOperations(f.store, nil, f.engine, fixedSteps{"first", "second"})
	story := f.startedStory(t, "sess-1")

	hasMore, totalSteps, err := ops.StepDone(context.Background(), story.ID)
	if err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	if !hasMore || totalSteps != 2 {
		t.Fatalf("hasMoreSteps/totalSteps = %v/%d, want true/2", hasMore, totalSteps)
	}
	waitFor(t, func() bool { return f.sender.count() > 0 })
	if got := f.sender.subtypes(); got[0] != MessageSubtypeStepAdvance {
		t.Errorf("subtype = %q, want %q", got[0], MessageSubtypeStepAdvance)
	}

	if _, _, err := ops.StepDone(context.Background(), story.ID); err != nil {
		t.Fatalf("final StepDone: %v", err)
	}
	if err := ops.ReopenWork(context.Background(), story.ID); err != nil {
		t.Fatalf("ReopenWork: %v", err)
	}
	waitFor(t, func() bool { return f.sender.count() > 1 })
	if got := f.sender.subtypes(); got[len(got)-1] != MessageSubtypeReopen {
		t.Errorf("subtypes = %v, want the last to be %q", got, MessageSubtypeReopen)
	}
}

// What a reopened work is told of its step, in the message and in its metadata,
// is what the next step_done then does, whatever became of the role's steps
// while the work was closed.
func TestEngine_AReopenedWorkIsToldWhatStepDoneWillDo(t *testing.T) {
	for _, tc := range []struct {
		name     string
		now      fixedSteps
		want     string
		wantStep *agent.StepInfo
		advances bool
	}{
		{"steps unchanged", fixedSteps{"first", "second"}, "Step 2 of 2\n\nsecond", &agent.StepInfo{Current: 2, Total: 2}, false},
		{"a step added", fixedSteps{"first", "second", "third"}, "Step 2 of 3\n\nsecond", &agent.StepInfo{Current: 2, Total: 3}, true},
		{"a step removed", fixedSteps{"first"}, "had reached step 2, and your agent role now defines only 1 step.", nil, false},
		{"all steps removed", nil, "This story has been reopened", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")
			before := NewOperations(f.store, nil, nil, fixedSteps{"first", "second"})
			for range 2 {
				if _, _, err := before.StepDone(ctx, story.ID); err != nil {
					t.Fatalf("StepDone: %v", err)
				}
			}

			f.engine.SetRoleProvider(tc.now)
			ops := NewOperations(f.store, nil, f.engine, tc.now)
			if err := ops.ReopenWork(ctx, story.ID); err != nil {
				t.Fatalf("ReopenWork: %v", err)
			}
			waitFor(t, func() bool { return f.sender.count() > 0 })
			f.drain()

			sent := f.sender.sent[0]
			assertContains(t, sent.content, tc.want, "step")
			if len(tc.now) == 0 && strings.Contains(sent.content, "## Current Step") {
				t.Errorf("a work without steps is told of one:\n%s", sent.content)
			}
			if got := sent.meta.Step; (got == nil) != (tc.wantStep == nil) || (got != nil && *got != *tc.wantStep) {
				t.Errorf("meta step = %+v, want %+v", got, tc.wantStep)
			}

			advanced, _, err := ops.StepDone(ctx, story.ID)
			if err != nil {
				t.Fatalf("StepDone after the reopen: %v", err)
			}
			if advanced != tc.advances {
				t.Errorf("step_done advanced = %v, want %v", advanced, tc.advances)
			}
		})
	}
}

// A step advance is progress, so the nudges collected before it are no longer
// evidence that the agent is stuck.
func TestEngine_AStepAdvanceStartsTheNudgeAllowanceOver(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetRoleProvider(fixedSteps{"first", "second"})
	ops := NewOperations(f.store, nil, f.engine, fixedSteps{"first", "second"})
	story := f.startedStory(t, "sess-1")

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 1 {
		t.Fatalf("nudges = %d, want 1", got.NudgeCount)
	}

	if _, _, err := ops.StepDone(context.Background(), story.ID); err != nil {
		t.Fatalf("StepDone: %v", err)
	}

	if got := getWork(t, f.store, story.ID); got.NudgeCount != 0 {
		t.Errorf("nudges = %d after a step advance, want the allowance back", got.NudgeCount)
	}
}

// Stop's promise is that a stopped engine writes nothing more. The inputs it
// answers on the caller's own goroutine — a settled turn ending above all,
// which arrives on a timer nobody else is holding open — have to be inside that
// promise, or the promise is about the follow-up goroutines alone.
func TestEngine_StopRefusesFurtherInputs(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	f.engine.Stop()

	f.engine.HandleTurnEnded("sess-1", session.OutcomeAborted)
	f.engine.HandleUserMessage("sess-1")

	if got := getWork(t, f.store, story.ID); got.Status != StatusActive {
		t.Errorf("status = %q, want it untouched by a stopped engine", got.Status)
	}
	if f.sender.count() != 0 {
		t.Errorf("a stopped engine sent %d messages", f.sender.count())
	}
}

// A message is not a note left on a desk: it starts a turn, and on a session
// whose process has been collected it builds a new one. Telling a stopped parent
// would put a CLI to work on a story a person has taken back.
func TestEngine_ChildClosureLeavesAStoppedParentAlone(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "T")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if _, err := f.store.StepDone(context.Background(), task.ID, 0); err != nil {
		t.Fatalf("StepDone on the child: %v", err)
	}

	// The child's own close is what the engine acts on, so waiting for the task
	// to be closed is waiting for the decision this test is about.
	waitFor(t, func() bool { return getWork(t, f.store, task.ID).Status == StatusClosed })
	if f.sender.count() != 0 {
		t.Errorf("sent %v to a stopped parent", f.sender.subtypes())
	}
	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("parent = %q, want it left %q", got.Status, StatusStopped)
	}
}

// --- a subtask's question reaching its story ---

func subtaskQuestion() session.PendingQuestion {
	return session.PendingQuestion{
		RequestID: "req-1", Header: "Database", Question: "Which database?",
		Options: []session.QuestionOption{{Label: "Postgres"}, {Label: "SQLite"}},
	}
}

// TestEngine_ASubtaskQuestionReachesItsStory: a story often knows what its
// subtask is asking about, so it is shown the question and told the two ways
// forward.
func TestEngine_ASubtaskQuestionReachesItsStory(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "Wire the store")
	startWorkWithSession(t, f.store, task.ID, "sess-child")

	// Asked in one call, so told in one message: a message each would hand the
	// story a turn per question.
	f.engine.HandleQuestionsPosted("sess-child", []session.PendingQuestion{
		subtaskQuestion(),
		{RequestID: "req-2", Header: "Name", Question: "What name?"},
	})

	// Stopping waits for every follow-up, so a second message would be here.
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.engine.Stop()
	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeChildQuestion {
		t.Fatalf("sent %v, want one child-question message", got)
	}
	body := f.sender.contents()[0]
	for _, want := range []string{"Which database?", "req-1", "Postgres", "What name?", "req-2", "question_answer", "question_post"} {
		if !strings.Contains(body, want) {
			t.Errorf("message does not contain %q; it is the story's only copy of the question", want)
		}
	}
}

// TestEngine_ASubtaskQuestionLeavesTheParentsWaitAlone is the rule that tells
// this message from child_done: a `child` wait ends when a subtask closes, and
// a subtask asking a question is not that. The subtask is still running, and a
// story that answers and ends its turn is still waiting for exactly what it was.
func TestEngine_ASubtaskQuestionLeavesTheParentsWaitAlone(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "Wire the store")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	setChildWait(t, f.store, story.ID)

	f.engine.HandleQuestionsPosted("sess-child", []session.PendingQuestion{subtaskQuestion()})

	waitFor(t, func() bool { return f.sender.count() > 0 })
	got := getWork(t, f.store, story.ID)
	if got.Wait != WaitChild || got.Status != StatusActive {
		t.Errorf("parent = %q/%q, want it still waiting on its subtasks", got.Status, got.Wait)
	}
	if !strings.Contains(f.sender.contents()[0], "you still are") {
		t.Error("the story was not told its wait is untouched")
	}
}

// A stopped story has been handed back to a person and Pockode sends it
// nothing: a message would spawn a CLI and set it working on a story somebody
// took back. Nothing is retried — the question is still on the subtask, where
// the user can see it.
func TestEngine_ASubtaskQuestionIsNotDeliveredToAStoppedStory(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "Wire the store")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	f.engine.HandleQuestionsPosted("sess-child", []session.PendingQuestion{subtaskQuestion()})
	f.engine.Stop() // waits for the follow-up, so "nothing was sent" is decidable

	if got := f.sender.count(); got != 0 {
		t.Errorf("sent %d messages, want none into a stopped story", got)
	}
	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("story = %q, want it left stopped", got.Status)
	}
}

// A question from a story nobody is watching has no one above it to tell.
func TestEngine_AQuestionFromAStoryGoesNowhere(t *testing.T) {
	f := newEngineFixture(t)
	f.startedStory(t, "sess-1")

	f.engine.HandleQuestionsPosted("sess-1", []session.PendingQuestion{subtaskQuestion()})
	f.engine.Stop()

	if got := f.sender.count(); got != 0 {
		t.Errorf("sent %d messages, want none — there is no parent to tell", got)
	}
}

// TestEngine_AnUndeliverableSubtaskQuestionChangesNothing: unlike the two
// notifications that clear a wait, this one is not owed to anybody. A story
// whose turn is held open by a permission request simply does not get it, and
// is neither stopped nor retried.
func TestEngine_AnUndeliverableSubtaskQuestionChangesNothing(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetSender(failingSender{})
	story := f.startedStory(t, "sess-parent")
	task := createTask(t, f.store, story.ID, "Wire the store")
	startWorkWithSession(t, f.store, task.ID, "sess-child")
	setChildWait(t, f.store, story.ID)

	f.engine.HandleQuestionsPosted("sess-child", []session.PendingQuestion{subtaskQuestion()})
	f.engine.Stop()

	got := getWork(t, f.store, story.ID)
	if got.Status != StatusActive || got.Wait != WaitChild {
		t.Errorf("story = %q/%q, want it untouched", got.Status, got.Wait)
	}
	if bodies := f.commentBodies(t, story.ID); len(bodies) != 0 {
		t.Errorf("comments = %v, want none: nothing was lost", bodies)
	}
}

// --- a subtask's question stopping waiting ---

func settledBy(resolver agent.QuestionResolver, answers ...string) agent.SettledQuestion {
	return agent.SettledQuestion{
		Question: subtaskQuestion(),
		Answer: &agent.QuestionAnswer{
			RequestID: "req-1", Header: "Database", Question: "Which database?",
			Answers: answers, ResolvedBy: &resolver,
		},
	}
}

// TestEngine_ASubtasksSettledQuestionReachesItsStory: a story that forwarded a
// subtask's question is asking the user a copy, and nothing else would ever
// tell it the original stopped waiting. So every way it stops is passed up —
// which question, how, and that the story's copy is now its to withdraw. Only
// an answer gives the story something to carry on with.
func TestEngine_ASubtasksSettledQuestionReachesItsStory(t *testing.T) {
	const carryOn = "carry on with the answer"
	tests := []struct {
		name     string
		settled  agent.SettledQuestion
		want     string
		answered bool
	}{
		{"answered by the user", settledBy(agent.UserResolver(), "Postgres"), "Answered by the user: Postgres", true},
		{"declined by the user", agent.SettledQuestion{Question: subtaskQuestion(), Answer: &agent.QuestionAnswer{
			RequestID: "req-1", Declined: true, ResolvedBy: &agent.QuestionResolver{Kind: agent.ResolverUser},
		}}, "Declined by the user", false},
		{"answered by another agent", settledBy(agent.QuestionResolver{
			Kind: agent.ResolverAgent, WorkID: "w-other", Title: "Other",
		}, "SQLite"), `Answered by the agent working on "Other" (w-other): SQLite`, true},
		{"withdrawn by the task", agent.SettledQuestion{Question: subtaskQuestion()}, "Withdrawn by the task itself", false},
		{"withdrawn by step_done", agent.SettledQuestion{Question: subtaskQuestion(), Reason: agent.ReasonStepDone}, "completed the step", false},
		{"withdrawn by the task closing", agent.SettledQuestion{Question: subtaskQuestion(), Reason: agent.ReasonWorkClosed}, "the task was closed", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-parent")
			f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
			setChildWait(t, f.store, story.ID)
			f.turns.post("sess-parent") // the copy it may have forwarded

			f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{tt.settled})
			f.engine.Stop()

			if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeChildQuestionSettled {
				t.Fatalf("sent %v, want one settled message", got)
			}
			body := f.sender.contents()[0]
			for _, want := range []string{tt.want, "Which database?", "req-1", "question_cancel", "you still are"} {
				if !strings.Contains(body, want) {
					t.Errorf("message does not contain %q:\n%s", want, body)
				}
			}
			if got := strings.Contains(body, carryOn); got != tt.answered {
				t.Errorf("says %q = %v, want %v", carryOn, got, tt.answered)
			}
			// Like a subtask's question, its settling is not a subtask closing.
			if got := getWork(t, f.store, story.ID); got.Wait != WaitChild {
				t.Errorf("story wait = %q, want it still waiting on its subtasks", got.Wait)
			}
		})
	}
}

// The story answering its subtask's question is the one settle that is no news
// to it: it gave the answer. Only the rest of the batch is passed up, and a
// batch of nothing but its own answers is not passed up at all.
func TestEngine_AStoryIsNotToldOfItsOwnAnswer(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	f.turns.post("sess-parent")
	byStory := agent.QuestionResolver{Kind: agent.ResolverAgent, WorkID: story.ID}

	f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{settledBy(byStory, "Postgres")})
	other := agent.SettledQuestion{Question: session.PendingQuestion{RequestID: "req-2", Header: "Name", Question: "What name?"}}
	f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{settledBy(byStory, "Postgres"), other})
	f.engine.Stop()

	if got := f.sender.subtypes(); len(got) != 1 {
		t.Fatalf("sent %v, want only the batch with somebody else's news in it", got)
	}
	body := f.sender.contents()[0]
	if strings.Contains(body, "req-1") || !strings.Contains(body, "req-2") {
		t.Errorf("message = %q, want only the question the story did not answer", body)
	}
}

// A story asking the user nothing holds no copy of the question, so there is
// nothing for it to withdraw — and a message would start a turn to say so,
// typically on a story idle in story_wait. The same goes for a story the engine
// is not driving.
func TestEngine_ASettledQuestionIsNotToldToAStoryWithNoCopy(t *testing.T) {
	t.Run("asking nothing", func(t *testing.T) {
		f := newEngineFixture(t)
		story := f.startedStory(t, "sess-parent")
		f.startedSubtask(t, story.ID, "Wire the store", "sess-child")

		f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{settledBy(agent.UserResolver(), "Postgres")})
		f.engine.Stop()

		if got := f.sender.subtypes(); len(got) != 0 {
			t.Errorf("sent %v, want nothing to a story with no question up", got)
		}
	})
	// Its turn running is the exception: told the subtask's question, it may be
	// about to forward it, and the original can be settled before it does.
	t.Run("mid-turn", func(t *testing.T) {
		f := newEngineFixture(t)
		story := f.startedStory(t, "sess-parent")
		f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
		f.turns.run("sess-parent")

		f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{settledBy(agent.UserResolver(), "Postgres")})
		f.engine.Stop()

		if got := f.sender.subtypes(); len(got) != 1 {
			t.Errorf("sent %v, want the settled message to a story mid-turn", got)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		f := newEngineFixture(t)
		story := f.startedStory(t, "sess-parent")
		f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
		f.turns.post("sess-parent")
		if err := f.store.Stop(context.Background(), story.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}

		f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{settledBy(agent.UserResolver(), "Postgres")})
		f.engine.Stop()

		if got := f.sender.subtypes(); len(got) != 0 {
			t.Errorf("sent %v, want nothing into a stopped story", got)
		}
	})
}

// --- input 1, continued: a subtask of this story is waiting on an answer ---

// startedSubtask gives the story a running subtask on a known session, which is
// what it takes for that subtask to have a question of its own.
func (f *engineFixture) startedSubtask(t *testing.T, storyID, title, sessionID string) Work {
	t.Helper()
	task := createTask(t, f.store, storyID, title)
	startWorkWithSession(t, f.store, task.ID, sessionID)
	return getWork(t, f.store, task.ID)
}

// Row one of the rule: the subtask is waiting and the story is not. Being shown
// a subtask's question and doing nothing about it is the one thing a
// coordinator may not do, so the story is nudged — and told what it is being
// nudged about, which the ordinary nudge cannot say.
func TestEngine_NudgesAStoryThatLeftItsSubtasksQuestionAlone(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	f.turns.post("sess-child")

	f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)

	if f.sender.count() != 1 {
		t.Fatalf("sent %v, want one nudge about the subtask's question", f.sender.subtypes())
	}
	body := f.sender.contents()[0]
	for _, want := range []string{task.ID, "Wire the store", "sess-child-q", "session_id: sess-child", "question_answer", "question_post"} {
		if !strings.Contains(body, want) {
			t.Errorf("the nudge does not contain %q; it is what the story has to act on", want)
		}
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 1 {
		t.Errorf("nudges = %d, want 1 — this one spends the allowance like any other", got.NudgeCount)
	}
}

// Row two: the story is asking the user on its subtask's behalf. That is the
// answer to "I cannot decide this", so it is an ordinary ending — and the story
// must never be stopped for it, which is why this is asked before the subtasks
// are.
func TestEngine_LeavesAStoryAskingOnItsSubtasksBehalfAlone(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	f.turns.post("sess-child")
	f.turns.post("sess-parent")

	for range DefaultMaxNudges + 1 {
		f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)
	}

	if f.sender.count() != 0 {
		t.Errorf("nudged a story that is asking the user (%v)", f.sender.subtypes())
	}
	got := getWork(t, f.store, story.ID)
	if got.Status != StatusActive || got.NudgeCount != 0 {
		t.Errorf("story = %q/%d, want active with nothing spent", got.Status, got.NudgeCount)
	}
}

// The order the two are read in, stated on its own: a `child` wait is the
// commonest state for a story that has just been shown a subtask's question,
// and it does not excuse leaving that question alone. "Nothing to do until a
// subtask closes" is untrue while a subtask is waiting on this story.
func TestEngine_NudgesAWaitingStoryForItsSubtasksQuestion(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	setChildWait(t, f.store, story.ID)
	f.turns.post("sess-child")

	f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)

	if f.sender.count() != 1 {
		t.Fatalf("sent %v, want the waiting story nudged about the question", f.sender.subtypes())
	}
	// The nudge asks for an answer, not for the wait to be given up: nothing
	// here is a subtask closing.
	if got := getWork(t, f.store, story.ID); got.Wait != WaitChild {
		t.Errorf("wait = %q, want it left on the subtasks", got.Wait)
	}
	if !strings.Contains(f.sender.contents()[0], "if you were waiting you still are") {
		t.Error("the story was not told its wait is untouched")
	}
}

// The allowance is one allowance: a story that goes on ignoring its subtask is
// handed back to a person, like any other agent that stops acting on what it is
// told. The comment has to name what is still outstanding, because the subtask
// is still waiting and the user is the one who can answer it now.
func TestEngine_StopsAStoryThatKeepsIgnoringItsSubtasksQuestion(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	f.turns.post("sess-child")

	for range DefaultMaxNudges + 1 {
		f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)
	}

	if got := getWork(t, f.store, story.ID); got.Status != StatusStopped {
		t.Errorf("status = %q, want %q once the allowance is spent", got.Status, StatusStopped)
	}
	bodies := f.commentBodies(t, story.ID)
	if len(bodies) != 1 || !strings.Contains(bodies[0], "still waiting for that answer") {
		t.Errorf("comments = %v, want one naming the question nobody answered", bodies)
	}
}

// The moment the question is settled the story is an ordinary one again, and its
// empty endings are ordinary accidents. Nothing is told: the list is read live,
// so it cannot go on saying "unanswered" after the answer.
func TestEngine_NudgesOrdinarilyOnceTheSubtasksQuestionIsSettled(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	f.turns.post("sess-child")
	f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)

	f.turns.answer("sess-child")
	f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)

	if f.sender.count() != 2 {
		t.Fatalf("sent %d messages, want the reminder and then an ordinary nudge", f.sender.count())
	}
	if !strings.Contains(f.sender.contents()[1], "no story_wait") {
		t.Error("the second ending was not read as an ordinary empty turn")
	}
}

// Only an active subtask's question is the story's to settle. A person who
// stops a subtask has taken it back: it is not blocked on an answer any more,
// and an answer would restart it — so nudging the story about it would turn one
// stop the user asked for into pressure on the story, and possibly a second
// stop. The question is still the user's to answer where it was asked.
func TestEngine_LeavesAStoppedSubtasksQuestionToTheUser(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-parent")
	task := f.startedSubtask(t, story.ID, "Wire the store", "sess-child")
	f.turns.post("sess-child")
	if err := f.store.Stop(context.Background(), task.ID); err != nil {
		t.Fatalf("Stop the subtask: %v", err)
	}

	f.engine.HandleTurnEnded("sess-parent", session.OutcomeCompleted)

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeAutoContinue {
		t.Fatalf("sent %v, want one ordinary nudge", got)
	}
	if strings.Contains(f.sender.contents()[0], "still waiting on questions") {
		t.Error("the story was pushed to answer for a subtask a person had stopped")
	}
}

// --- a story watched by the session that started it ---

// watchedStory creates a story and starts it the way story_start with watch
// does: the watcher is recorded in the same claim.
func (f *engineFixture) watchedStory(t *testing.T, watcherSessionID string) Work {
	t.Helper()
	story := createStory(t, f.store, "Watched")
	w, _, err := f.store.Claim(context.Background(), story.ID, &Watcher{SessionID: watcherSessionID})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	return w
}

func (r *recordingSender) sentTo(sessionID string) []sentMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []sentMessage
	for _, m := range r.sent {
		if m.sessionID == sessionID {
			out = append(out, m)
		}
	}
	return out
}

// The watcher is told once per ending: the notification is read off the
// transition, so an edit to a story that is already closed repeats nothing.
func TestEngine_AWatchedStoryClosingWakesItsWatcherOnce(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")

	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	waitFor(t, func() bool { return len(f.sender.sentTo("sess-watcher")) > 0 })
	title := "Renamed after closing"
	if err := f.store.Update(context.Background(), story.ID, UpdateFields{Title: &title}, false); err != nil {
		t.Fatalf("Update: %v", err)
	}
	f.engine.Stop()

	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 1 || sent[0].subtype != MessageSubtypeWatchedStoryClosed {
		t.Fatalf("watcher got %v, want one %s message", sent, MessageSubtypeWatchedStoryClosed)
	}
	if !strings.HasPrefix(sent[0].content, "Story ") || !strings.Contains(sent[0].content, story.ID) || !strings.Contains(sent[0].content, "work_comment_list") {
		t.Errorf("message = %q, want it to open on the story and say where its report is", sent[0].content)
	}
}

// The watch outlives a stop: a story stopped, restarted by someone else and
// closed has ended twice, and the watcher hears about both.
func TestEngine_AWatchedStoryRestartedAfterStoppingWakesItsWatcherAgain(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")
	ctx := context.Background()

	if err := f.store.Stop(ctx, story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Each notification is its own follow-up goroutine, so the two endings
	// arrive in order only if the first has before the second happens.
	waitFor(t, func() bool { return len(f.sender.sentTo("sess-watcher")) > 0 })
	if _, _, err := f.store.Claim(ctx, story.ID, nil); err != nil {
		t.Fatalf("unwatched Claim: %v", err)
	}
	if _, err := f.store.StepDone(ctx, story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	f.engine.Stop()

	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 2 || sent[0].subtype != MessageSubtypeWatchedStoryStopped || sent[1].subtype != MessageSubtypeWatchedStoryClosed {
		t.Errorf("watcher got %v, want a stopped then a closed message", sent)
	}
}

// Closing ends the watch: a story reopened and closed again does not wake the
// chat that watched its first run, which may have long moved on.
func TestEngine_AClosedStoryNoLongerWakesItsFormerWatcher(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")
	ctx := context.Background()

	if _, err := f.store.StepDone(ctx, story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	if err := f.store.Reopen(ctx, story.ID); err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	if err := f.store.Stop(ctx, story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, _, err := f.store.Claim(ctx, story.ID, nil); err != nil {
		t.Fatalf("unwatched Claim: %v", err)
	}
	if _, err := f.store.StepDone(ctx, story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	f.engine.Stop()

	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 1 || sent[0].subtype != MessageSubtypeWatchedStoryClosed {
		t.Errorf("watcher got %v, want only the first close", sent)
	}
}

// A stopped story will not move again by itself, so a watcher waiting for it to
// finish is told — otherwise it would wait forever.
func TestEngine_AWatchedStoryStoppingWakesItsWatcher(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")

	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	waitFor(t, func() bool { return len(f.sender.sentTo("sess-watcher")) > 0 })
	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 1 || sent[0].subtype != MessageSubtypeWatchedStoryStopped {
		t.Fatalf("watcher got %v, want one %s message", sent, MessageSubtypeWatchedStoryStopped)
	}
	if !strings.Contains(sent[0].content, "story_start") {
		t.Errorf("message = %q, want it to say how the story is restarted", sent[0].content)
	}
}

func TestEngine_AWatchedStorysQuestionReachesItsWatcher(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")

	f.engine.HandleQuestionsPosted(story.SessionID, []session.PendingQuestion{subtaskQuestion()})

	waitFor(t, func() bool { return len(f.sender.sentTo("sess-watcher")) > 0 })
	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 1 || sent[0].subtype != MessageSubtypeWatchedStoryQuestion {
		t.Fatalf("watcher got %v, want one %s message", sent, MessageSubtypeWatchedStoryQuestion)
	}
	for _, want := range []string{"Which database?", "req-1", story.SessionID, "question_answer"} {
		if !strings.Contains(sent[0].content, want) {
			t.Errorf("message does not contain %q; it is the watcher's only copy of the question", want)
		}
	}
	// A watcher that forwards it will be told when the story's is settled, and
	// has to know that is its cue to withdraw the copy.
	if !strings.Contains(sent[0].content, "question_cancel") {
		t.Errorf("message = %q, want it to say a forwarded copy is withdrawn once settled", sent[0].content)
	}
}

// Nobody asked to watch this story, so its ending is nobody's news.
func TestEngine_AnUnwatchedStoryEndsSilently(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-story")

	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	f.engine.Stop()

	if got := f.sender.count(); got != 0 {
		t.Errorf("sent %v, want nothing", f.sender.subtypes())
	}
}

// The watcher asked about the story. Its tasks starting, asking and closing are
// the story's business, and reach the story exactly as they always have.
func TestEngine_AWatchedStorysTasksAreNotReportedToItsWatcher(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")
	task := f.startedSubtask(t, story.ID, "Wire the store", "sess-child")

	f.engine.HandleQuestionsPosted("sess-child", []session.PendingQuestion{subtaskQuestion()})
	doneWork(t, f.store, task.ID)
	waitFor(t, func() bool { return len(f.sender.sentTo(story.SessionID)) == 2 })
	f.engine.Stop()

	if sent := f.sender.sentTo("sess-watcher"); len(sent) != 0 {
		t.Errorf("watcher got %v, want nothing about the story's tasks", sent)
	}
}

// --- a watched story's question stopping waiting ---

// A watcher handed a story's question may have forwarded it — asked the user a
// copy — and nothing else would tell it the story's original stopped waiting.
// So it is told the way a story is told of its subtask's: which question, how
// it was settled, and that its copy is now its to withdraw.
func TestEngine_AWatchedStorysSettledQuestionReachesItsWatcher(t *testing.T) {
	tests := []struct {
		name    string
		settled agent.SettledQuestion
		want    string
	}{
		{"answered by the user", settledBy(agent.UserResolver(), "Postgres"), "Answered by the user: Postgres"},
		{"answered by another agent", settledBy(agent.QuestionResolver{
			Kind: agent.ResolverAgent, WorkID: "w-other", Title: "Other",
		}, "SQLite"), `Answered by the agent working on "Other" (w-other): SQLite`},
		{"withdrawn by the story", agent.SettledQuestion{Question: subtaskQuestion()}, "Withdrawn by the story itself"},
		{"withdrawn by step_done", agent.SettledQuestion{Question: subtaskQuestion(), Reason: agent.ReasonStepDone}, "the story completed the step"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.watchedStory(t, "sess-watcher")
			f.turns.post("sess-watcher") // the copy it may have forwarded

			f.engine.HandleQuestionsSettled(story.SessionID, []agent.SettledQuestion{tt.settled})
			f.engine.Stop()

			sent := f.sender.sentTo("sess-watcher")
			if len(sent) != 1 || sent[0].subtype != MessageSubtypeWatchedStoryQuestionSettled {
				t.Fatalf("watcher got %v, want one %s message", sent, MessageSubtypeWatchedStoryQuestionSettled)
			}
			for _, want := range []string{tt.want, "Which database?", "req-1", story.ID, "question_cancel"} {
				if !strings.Contains(sent[0].content, want) {
					t.Errorf("message does not contain %q:\n%s", want, sent[0].content)
				}
			}
		})
	}
}

// A watcher can hold a copy only if it is asking something itself, or its turn
// is running and may be posting one now; and its own answer is no news to it.
// The same filters a story's leg applies, with the watcher named by its session,
// because a plain chat has no work to be named by.
func TestEngine_AWatcherIsToldOnlyWhatItMayHoldACopyOf(t *testing.T) {
	answer := settledBy(agent.UserResolver(), "Postgres")
	tests := []struct {
		name    string
		prepare func(f *engineFixture)
		settled agent.SettledQuestion
		told    bool
	}{
		{"asking nothing", func(*engineFixture) {}, answer, false},
		{"asking something", func(f *engineFixture) { f.turns.post("sess-watcher") }, answer, true},
		// Handed the question, it starts a turn to read it, and the user can
		// answer the story's original before that turn gets to question_post.
		{"mid-turn", func(f *engineFixture) { f.turns.run("sess-watcher") }, answer, true},
		{"its own answer", func(f *engineFixture) { f.turns.post("sess-watcher") },
			settledBy(agent.QuestionResolver{Kind: agent.ResolverAgent, SessionID: "sess-watcher"}, "Postgres"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := createStory(t, f.store, "Watched")
			if _, _, err := f.store.Claim(context.Background(), story.ID, &Watcher{SessionID: "sess-watcher", Worktree: "wt-watcher"}); err != nil {
				t.Fatalf("Claim: %v", err)
			}
			story = getWork(t, f.store, story.ID)
			// What it holds is read in its own worktree, not the story's.
			f.turns.place("sess-watcher", "wt-watcher")
			tt.prepare(f)

			f.engine.HandleQuestionsSettled(story.SessionID, []agent.SettledQuestion{tt.settled})
			f.engine.Stop()

			if got := len(f.sender.sentTo("sess-watcher")) == 1; got != tt.told {
				t.Errorf("watcher told = %v, want %v (sent %v)", got, tt.told, f.sender.sentTo("sess-watcher"))
			}
		})
	}
}

// Closing a story withdraws its questions after the close has already released
// the watch, so the settle finds no watcher to tell. The closed message is
// where the watcher hears it, once, for every question at once.
func TestEngine_AWatchedStoryClosingWithAQuestionUpTellsItsWatcherOnce(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")
	f.turns.post("sess-watcher")

	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	f.engine.HandleQuestionsSettled(story.SessionID, []agent.SettledQuestion{
		{Question: subtaskQuestion(), Reason: agent.ReasonWorkClosed},
	})
	f.engine.Stop()

	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 1 || sent[0].subtype != MessageSubtypeWatchedStoryClosed {
		t.Fatalf("watcher got %v, want only the closed message", sent)
	}
	if !strings.Contains(sent[0].content, "question_cancel") {
		t.Errorf("message = %q, want it to say a forwarded copy is to be withdrawn", sent[0].content)
	}
}

// The whole chain: a task asks, its story forwards it to the user and so does
// the session watching the story. The user answers on the task. The story is
// told and withdraws its copy, and that withdrawal is what tells the watcher to
// withdraw its own — nobody is left asking the user a settled question.
func TestEngine_ASettledQuestionTravelsTheWholeChain(t *testing.T) {
	f := newEngineFixture(t)
	story := f.watchedStory(t, "sess-watcher")
	f.startedSubtask(t, story.ID, "Wire the store", "sess-child")

	f.engine.HandleQuestionsPosted("sess-child", []session.PendingQuestion{subtaskQuestion()})
	storyCopy := session.PendingQuestion{RequestID: "req-story", Header: "Database", Question: "Which database?"}
	f.turns.post(story.SessionID)
	f.engine.HandleQuestionsPosted(story.SessionID, []session.PendingQuestion{storyCopy})
	f.turns.post("sess-watcher")
	waitFor(t, func() bool {
		return len(f.sender.sentTo(story.SessionID)) == 1 && len(f.sender.sentTo("sess-watcher")) == 1
	})

	f.engine.HandleQuestionsSettled("sess-child", []agent.SettledQuestion{settledBy(agent.UserResolver(), "Postgres")})
	waitFor(t, func() bool { return len(f.sender.sentTo(story.SessionID)) == 2 })
	if got := f.sender.sentTo(story.SessionID)[1]; got.subtype != MessageSubtypeChildQuestionSettled {
		t.Fatalf("story got %s, want %s", got.subtype, MessageSubtypeChildQuestionSettled)
	}

	f.turns.answer(story.SessionID)
	f.engine.HandleQuestionsSettled(story.SessionID, []agent.SettledQuestion{{Question: storyCopy}})
	f.engine.Stop()

	sent := f.sender.sentTo("sess-watcher")
	if len(sent) != 2 || sent[1].subtype != MessageSubtypeWatchedStoryQuestionSettled {
		t.Fatalf("watcher got %v, want the question and then its settling", sent)
	}
	for _, want := range []string{"req-story", "Withdrawn by the story itself", "question_cancel"} {
		if !strings.Contains(sent[1].content, want) {
			t.Errorf("message does not contain %q:\n%s", want, sent[1].content)
		}
	}
}

// sessionGoneSender is a chat whose sessions have all been deleted.
type sessionGoneSender struct{}

func (sessionGoneSender) SendSystemMessage(context.Context, string, string, agent.MessageSubtype, *agent.MessageMeta) error {
	return session.ErrSessionNotFound
}

// Deleting a chat that was watching a story is an ordinary thing to do: the
// story ends exactly as it would have, with nothing stopped and nothing noted.
func TestEngine_AWatcherWhoseSessionIsGoneIsSkipped(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetSender(sessionGoneSender{})
	story := f.watchedStory(t, "sess-deleted")

	f.engine.HandleQuestionsPosted(story.SessionID, []session.PendingQuestion{subtaskQuestion()})
	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	f.engine.Stop()

	if got := getWork(t, f.store, story.ID); got.Status != StatusClosed {
		t.Errorf("story = %q, want it closed as it asked", got.Status)
	}
	if bodies := f.commentBodies(t, story.ID); len(bodies) != 0 {
		t.Errorf("comments = %v, want none", bodies)
	}
}

// A watcher that is itself a work handed back to a person is not woken: a
// message starts a turn, and a stopped work must not be set running.
func TestEngine_AWatcherRunningAStoppedWorkIsNotWoken(t *testing.T) {
	f := newEngineFixture(t)
	watcher := f.startedStory(t, "sess-watcher")
	if err := f.store.Stop(context.Background(), watcher.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	story := f.watchedStory(t, "sess-watcher")

	if _, err := f.store.StepDone(context.Background(), story.ID, 0); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	f.engine.Stop()

	if sent := f.sender.sentTo("sess-watcher"); len(sent) != 0 {
		t.Errorf("watcher got %v, want nothing while it is stopped", sent)
	}
}
