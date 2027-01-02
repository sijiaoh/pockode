package work

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// --- input 9: a notified change ---

func notifiedComment(t *testing.T, s *FileStore, workID, body string) Comment {
	t.Helper()
	c, err := s.AddComment(context.Background(), workID, testAuthor, body, true)
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	return c
}

// drain waits for the follow-ups a change spawned, so that "nothing was sent"
// is decidable. Stops the engine: what is asserted afterwards is final.
func (f *engineFixture) drain() {
	f.engine.Stop()
}

func (f *engineFixture) pending(t *testing.T, workID string) bool {
	t.Helper()
	ok, err := f.store.HasPendingUpdates(workID)
	if err != nil {
		t.Fatalf("HasPendingUpdates: %v", err)
	}
	return ok
}

// An agent with no turn under way has nothing to wait for: the change is news
// now, and it carries the change itself.
func TestEngine_TellsAnIdleWorkOfANotifiedChangeAtOnce(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	notifiedComment(t, f.store, story.ID, "Use Postgres, not SQLite")
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Fatalf("sent %v, want one work_updated", got)
	}
	if msg := f.sender.contents()[0]; !strings.Contains(msg, "Use Postgres, not SQLite") {
		t.Errorf("the notice does not quote the comment:\n%s", msg)
	}
	if f.pending(t, story.ID) {
		t.Error("the delivered change is still pending")
	}
}

// A record is read when someone needs it; the agent is not told.
func TestEngine_DoesNotTellOfAChangeMadeWithoutNotify(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")

	if _, err := f.store.AddComment(context.Background(), story.ID, testAuthor, "progress note", false); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Update(context.Background(), story.ID, UpdateFields{Body: ptr("new body")}, false); err != nil {
		t.Fatal(err)
	}
	f.drain()

	if f.sender.count() != 0 {
		t.Errorf("sent %v for changes made without notify", f.sender.subtypes())
	}
}

// A running turn is told at once — the CLI steers the notice into it — and
// the notice is not a nudge: the allowance is untouched, and the turn's own
// end is read as ever.
func TestEngine_TellsARunningTurnOfANotifiedChangeAtOnce(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.run("sess-1")

	notifiedComment(t, f.store, story.ID, "Use Postgres, not SQLite")
	waitFor(t, func() bool { return f.sender.count() > 0 })
	if f.pending(t, story.ID) {
		t.Error("the delivered change is still pending")
	}

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	f.drain()

	if got := f.sender.subtypes(); len(got) != 2 || got[0] != MessageSubtypeWorkUpdated || got[1] != MessageSubtypeAutoContinue {
		t.Fatalf("sent %v, want the work_updated mid-turn and then the ordinary nudge", got)
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 1 {
		t.Errorf("nudges = %d, want only the turn end's", got.NudgeCount)
	}
}

// markedForRetry reports whether a delivery to sessionID was given up and
// settled, to be tried again on its next turn change.
func (f *engineFixture) markedForRetry(sessionID string) bool {
	f.engine.deliveryMu.Lock()
	defer f.engine.deliveryMu.Unlock()
	_, ok := f.engine.retryOnTurnChange[sessionID]
	return ok
}

// failFirstNotices refuses the first n work_updated sends.
type failFirstNotices struct {
	recordingSender
	n atomic.Int32
}

func (s *failFirstNotices) SendSystemMessage(ctx context.Context, sessionID, content string, subtype agent.MessageSubtype, meta *agent.MessageMeta) error {
	if subtype == MessageSubtypeWorkUpdated && s.n.Add(-1) >= 0 {
		return errors.New("session unreachable")
	}
	return s.recordingSender.SendSystemMessage(ctx, sessionID, content, subtype, meta)
}

// What could not be told mid-turn is told at the turn end, in place of the
// nudge: without spending the allowance, and without clearing a wait the story
// declared meanwhile.
func TestEngine_DeliversAtTheTurnEndWhatAMidTurnNoticeCouldNot(t *testing.T) {
	f := newEngineFixture(t)
	sender := &failFirstNotices{}
	sender.n.Store(1)
	f.engine.SetSender(sender)
	story := f.startedStory(t, "sess-1")
	f.turns.run("sess-1")

	notifiedComment(t, f.store, story.ID, "also cover Windows")
	waitFor(t, func() bool { return f.markedForRetry("sess-1") })
	waitOnChild(t, f.store, story.ID)

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	f.drain()

	if got := sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Fatalf("sent %v, want one work_updated", got)
	}
	if !strings.Contains(sender.contents()[0], "also cover Windows") {
		t.Errorf("the notice does not quote the comment:\n%s", sender.contents()[0])
	}
	if got := getWork(t, f.store, story.ID); got.Wait != WaitChild || got.NudgeCount != 0 {
		t.Errorf("wait/nudges = %q/%d, want child/0", got.Wait, got.NudgeCount)
	}
}

// A failed notice is tried again when the session's turn next changes, rather
// than only at its end.
func TestEngine_RetriesAFailedNoticeOnTheNextTurnChange(t *testing.T) {
	f := newEngineFixture(t)
	sender := &failFirstNotices{}
	sender.n.Store(1)
	f.engine.SetSender(sender)
	story := f.startedStory(t, "sess-1")
	f.turns.run("sess-1")

	notifiedComment(t, f.store, story.ID, "c")
	waitFor(t, func() bool { return f.markedForRetry("sess-1") })
	f.engine.HandleTurnChanged("sess-1")
	waitFor(t, func() bool { return sender.count() > 0 })
	f.drain()

	if got := sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Errorf("sent %v, want one work_updated", got)
	}
	if f.pending(t, story.ID) {
		t.Error("the retried change is still pending")
	}
}

// A story waiting on its subtasks is idle and is told at once; the notice ends
// nothing it was waiting for, so the wait stands, and the ending of the turn
// the notice started leaves it alone as before.
func TestEngine_TellsAWaitingStoryWithoutClearingItsWait(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	waitOnChild(t, f.store, story.ID)

	notifiedComment(t, f.store, story.ID, "also cover Windows")
	waitFor(t, func() bool { return f.sender.count() > 0 })

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	f.drain()

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Errorf("sent %v, want only the work_updated", got)
	}
	if got := getWork(t, f.store, story.ID); got.Wait != WaitChild || got.NudgeCount != 0 {
		t.Errorf("wait/nudges = %q/%d, want child/0", got.Wait, got.NudgeCount)
	}
}

// An agent waiting on its own question is idle too: the change may be the
// very thing that settles it.
func TestEngine_TellsAWorkWaitingOnItsQuestion(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.post("sess-1")

	notifiedComment(t, f.store, story.ID, "the answer is B")
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Errorf("sent %v, want one work_updated", got)
	}
}

// A work the engine is not driving is told nothing: a message would start a
// turn on a work a person has taken back. Its changes wait for the restart.
func TestEngine_TellsAStoppedWorkNothingAndItsRestartCarriesTheChanges(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatal(err)
	}
	notifiedComment(t, f.store, story.ID, "do it differently")
	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	starter := &recordingStarter{}
	ops := NewOperations(f.store, starter, f.engine, nil)
	if _, err := ops.StartWork(context.Background(), story.ID, nil); err != nil {
		t.Fatalf("StartWork: %v", err)
	}
	f.drain()

	if f.sender.count() != 0 {
		t.Errorf("sent %v around a stopped work's change", f.sender.subtypes())
	}
	if u := starter.gotUpdates; u == nil || len(u.Comments) != 1 || u.Comments[0].Body != "do it differently" {
		t.Fatalf("restart carried %+v, want the comment", u)
	}
	if f.pending(t, story.ID) {
		t.Error("the change the restart carried is still pending")
	}
}

// A start that failed delivered nothing, so nothing is forgotten.
func TestEngine_AFailedStartKeepsTheChangesPending(t *testing.T) {
	f := newEngineFixture(t)
	story := createStory(t, f.store, "S")
	notifiedComment(t, f.store, story.ID, "before the start")

	ops := NewOperations(f.store, &recordingStarter{err: errors.New("kickoff failed")}, f.engine, nil)
	if _, err := ops.StartWork(context.Background(), story.ID, nil); err == nil {
		t.Fatal("StartWork succeeded with a failing starter")
	}
	f.drain()

	if !f.pending(t, story.ID) {
		t.Error("a failed kickoff forgot the change it was carrying")
	}
}

func TestEngine_TheReopenMessageCarriesTheChanges(t *testing.T) {
	f := newEngineFixture(t)
	ops := NewOperations(f.store, nil, f.engine, nil)
	story := f.startedStory(t, "sess-1")
	if _, _, err := ops.StepDone(context.Background(), story.ID); err != nil {
		t.Fatalf("StepDone: %v", err)
	}
	if err := f.store.Update(context.Background(), story.ID, UpdateFields{Body: ptr("now also X")}, true); err != nil {
		t.Fatal(err)
	}

	if err := ops.ReopenWork(context.Background(), story.ID); err != nil {
		t.Fatalf("ReopenWork: %v", err)
	}
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeReopen {
		t.Fatalf("sent %v, want only the reopen", got)
	}
	if msg := f.sender.contents()[0]; !strings.Contains(msg, "now also X") {
		t.Errorf("the reopen does not carry the change:\n%s", msg)
	}
	if f.pending(t, story.ID) {
		t.Error("the change the reopen carried is still pending")
	}
}

// A send that failed is not a delivery: the change stays for the next one.
func TestEngine_AFailedNoticeKeepsTheChangesPending(t *testing.T) {
	f := newEngineFixture(t)
	f.engine.SetSender(failingSender{})
	story := f.startedStory(t, "sess-1")

	notifiedComment(t, f.store, story.ID, "c")
	f.drain()

	if !f.pending(t, story.ID) {
		t.Error("a failed notice forgot the change")
	}
}

// blockingSender holds every send until released, to keep a delivery in
// flight.
type blockingSender struct {
	recordingSender
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingSender) SendSystemMessage(ctx context.Context, sessionID, content string, subtype agent.MessageSubtype, meta *agent.MessageMeta) error {
	if subtype == MessageSubtypeWorkUpdated {
		b.once.Do(func() { close(b.entered) })
		<-b.release
	}
	return b.recordingSender.SendSystemMessage(ctx, sessionID, content, subtype, meta)
}

// A turn ending while a notice is on its way sends nothing more: the notice
// starts the next turn, and a nudge beside it would spend the allowance on an
// agent that is about to be busy.
func TestEngine_ATurnEndDuringADeliveryDoesNotNudge(t *testing.T) {
	f := newEngineFixture(t)
	sender := &blockingSender{entered: make(chan struct{}), release: make(chan struct{})}
	f.engine.SetSender(sender)
	story := f.startedStory(t, "sess-1")

	notifiedComment(t, f.store, story.ID, "c")
	<-sender.entered

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	close(sender.release)
	f.drain()

	if got := sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Errorf("sent %v, want only the work_updated", got)
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 0 {
		t.Errorf("nudges = %d, want none spent", got.NudgeCount)
	}
}

// settableTurn is a session layer where one session is in a turn state the
// test changes.
type settableTurn struct {
	sessionID string
	mu        sync.Mutex
	turn      session.TurnState
}

func (s *settableTurn) set(turn session.TurnState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turn = turn
}

func (s *settableTurn) SessionTurns(string) (map[string]session.TurnState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]session.TurnState{s.sessionID: s.turn}, nil
}

func blockedOn(kind session.BlockerKind) session.TurnState {
	return session.TurnState{Phase: session.PhaseBlocked, Open: true, Blockers: []session.Blocker{{Kind: kind}}}
}

// A turn parked on background work is waiting for exactly the kind of thing a
// message is, and is told at once.
func TestEngine_TellsATurnParkedOnBackgroundWorkAtOnce(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.engine.SetTurnSource(&settableTurn{sessionID: "sess-1", turn: blockedOn(session.BlockerBackground)})

	notifiedComment(t, f.store, story.ID, "c")
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()

	if f.pending(t, story.ID) {
		t.Error("the delivered change is still pending")
	}
}

// A turn held by a permission request refuses every message, so its changes
// wait for the request to clear — the turn change that clears it delivers
// them, and one that leaves it held does not.
func TestEngine_TellsATurnHeldByAPermissionRequestOnceItClears(t *testing.T) {
	for _, reviewing := range []bool{false, true} {
		t.Run(fmt.Sprintf("reviewing=%v", reviewing), func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")
			held := blockedOn(session.BlockerPermission)
			held.Blockers[0].Reviewing = reviewing
			turns := &settableTurn{sessionID: "sess-1", turn: held}
			f.engine.SetTurnSource(turns)

			notifiedComment(t, f.store, story.ID, "c")
			waitFor(t, func() bool { return f.markedForRetry("sess-1") })
			f.engine.HandleTurnChanged("sess-1") // still held: marked again
			waitFor(t, func() bool { return f.markedForRetry("sess-1") })
			if f.sender.count() != 0 {
				t.Fatalf("told a held turn: %v", f.sender.subtypes())
			}

			turns.set(session.TurnState{Phase: session.PhaseRunning, Open: true})
			f.engine.HandleTurnChanged("sess-1")
			waitFor(t, func() bool { return f.sender.count() > 0 })
			f.drain()

			if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
				t.Errorf("sent %v, want one work_updated", got)
			}
			if f.pending(t, story.ID) {
				t.Error("the delivered change is still pending")
			}
		})
	}
}

// claimsRefused reports each claim the engine finds already out, so a test
// can let the claim's holder go only once a change's own delivery has given up
// on it — otherwise that delivery may simply run after the settle and send the
// change itself, and the chase is never exercised.
type claimsRefused struct {
	Store
	refused chan struct{}
}

func spyOnRefusedClaims(f *engineFixture) <-chan struct{} {
	spy := &claimsRefused{Store: f.engine.store, refused: make(chan struct{}, 8)}
	f.engine.store = spy
	return spy.refused
}

func (s *claimsRefused) ClaimPendingUpdates(ctx context.Context, id string) (PendingUpdates, bool, error) {
	u, ok, err := s.Store.ClaimPendingUpdates(ctx, id)
	if errors.Is(err, ErrUpdatesInFlight) {
		s.refused <- struct{}{}
	}
	return u, ok, err
}

// A change made while a notice is on its way finds the claim taken and sends
// nothing itself; the notice's holder sends it once its own has gone.
func TestEngine_SendsAChangeMadeDuringADeliveryAfterIt(t *testing.T) {
	f := newEngineFixture(t)
	refused := spyOnRefusedClaims(f)
	sender := &blockingSender{entered: make(chan struct{}), release: make(chan struct{})}
	f.engine.SetSender(sender)
	story := f.startedStory(t, "sess-1")
	f.turns.run("sess-1")

	notifiedComment(t, f.store, story.ID, "comment-alpha")
	<-sender.entered
	notifiedComment(t, f.store, story.ID, "comment-beta")
	<-refused
	close(sender.release)
	waitFor(t, func() bool { return sender.count() == 2 })
	f.drain()

	got := sender.contents()
	if len(got) != 2 || !strings.Contains(got[1], "comment-beta") || strings.Contains(got[1], "comment-alpha") {
		t.Errorf("sent %q, want the second notice to carry only the second change", got)
	}
	if f.pending(t, story.ID) {
		t.Error("the chased change is still pending")
	}
}

// startDuring runs during in the middle of a kickoff.
type startDuring func()

func (s startDuring) HandleWorkStart(context.Context, Work, *PendingUpdates) error {
	s()
	return nil
}

// A change made while a restart's message is on its way is sent after it,
// not held for the end of the turn that message starts.
func TestEngine_SendsAChangeMadeDuringARestartAfterIt(t *testing.T) {
	f := newEngineFixture(t)
	refused := spyOnRefusedClaims(f)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatal(err)
	}
	notifiedComment(t, f.store, story.ID, "carried by the restart")

	ops := NewOperations(f.store, startDuring(func() {
		notifiedComment(t, f.store, story.ID, "made during the restart")
		<-refused
	}), f.engine, nil)
	if _, err := ops.StartWork(context.Background(), story.ID, nil); err != nil {
		t.Fatalf("StartWork: %v", err)
	}
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()

	got := f.sender.contents()
	if len(got) != 1 || !strings.Contains(got[0], "made during the restart") || strings.Contains(got[0], "carried by the restart") {
		t.Errorf("sent %q, want one notice of the change made during the restart", got)
	}
}

// A person's message waking a stopped work starts a turn, and that turn is
// told what changed while the work was stopped.
func TestEngine_TellsAWorkWokenByAPersonWhatChangedWhileStopped(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatal(err)
	}
	notifiedComment(t, f.store, story.ID, "do it differently")
	f.turns.run("sess-1")

	f.engine.HandleUserMessage("sess-1")
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Errorf("sent %v, want one work_updated", got)
	}
}

// settlingEndings is an EndingSource with a fixed answer.
type settlingEndings bool

func (s settlingEndings) EndingSettling(string, string) bool { return bool(s) }

// An ending that stops the work is not acted on until it has settled and been
// announced, and a notice sent before then would open a turn that cancels it —
// a user's Stop undone. Such an ending is not told into, however old, while
// the settler still holds it; one it no longer holds — a session a server
// restart left aborted, kept active for its questions — is.
func TestEngine_DoesNotTellASessionWhoseStoppingEndingIsSettling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		outcome  session.TurnOutcome
		age      time.Duration
		settling bool
		told     bool
	}{
		{"aborted just now", session.OutcomeAborted, 0, false, false},
		{"auth failed just now", session.OutcomeAuthFailed, 0, false, false},
		{"aborted, still being announced", session.OutcomeAborted, time.Hour, true, false},
		{"process died just now", session.OutcomeProcessDied, 0, false, false},
		{"aborted and acted on", session.OutcomeAborted, time.Hour, false, true},
		{"completed, still settling", session.OutcomeCompleted, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")
			f.engine.SetTurnSource(&settableTurn{sessionID: "sess-1", turn: session.TurnState{
				Phase: session.PhaseIdle, LastOutcome: tc.outcome, Since: time.Now().Add(-tc.age),
			}})
			f.engine.SetEndingSource(settlingEndings(tc.settling))

			notifiedComment(t, f.store, story.ID, "c")
			if tc.told {
				waitFor(t, func() bool { return f.sender.count() > 0 })
			} else {
				waitFor(t, func() bool { return f.markedForRetry("sess-1") })
			}
			f.drain()

			if told := f.sender.count() > 0; told != tc.told {
				t.Errorf("told = %v, want %v", told, tc.told)
			}
		})
	}
}

// A notice steered into a turn may not have been read when that turn is
// aborted — a Stop throws away what Claude has not folded in yet — so its
// changes are put back, as they were, for the restart to carry. A turn that
// ended otherwise read them.
func TestEngine_PutsBackChangesSteeredIntoAnAbortedTurn(t *testing.T) {
	for _, tc := range []struct {
		outcome  session.TurnOutcome
		restored bool
	}{
		{session.OutcomeAborted, true},
		{session.OutcomeProcessDied, true},
		{session.OutcomeCompleted, false},
	} {
		t.Run(string(tc.outcome), func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")
			turns := &settableTurn{sessionID: "sess-1", turn: session.TurnState{Phase: session.PhaseRunning, Open: true}}
			f.engine.SetTurnSource(turns)

			c := notifiedComment(t, f.store, story.ID, "c")
			waitFor(t, func() bool { return f.sender.count() > 0 })
			waitFor(t, func() bool { return !f.pending(t, story.ID) })

			turns.set(session.TurnState{Phase: session.PhaseIdle, LastOutcome: tc.outcome, Since: time.Now()})
			f.engine.HandleTurnChanged("sess-1")
			f.drain()

			if got := f.pending(t, story.ID); got != tc.restored {
				t.Fatalf("pending = %v, want %v", got, tc.restored)
			}
			if !tc.restored {
				return
			}
			u, ok, err := f.store.ClaimPendingUpdates(context.Background(), story.ID)
			if err != nil || !ok {
				t.Fatalf("ClaimPendingUpdates: ok=%v err=%v", ok, err)
			}
			if len(u.Comments) != 1 || u.Comments[0].ID != c.ID || u.Comments[0].Edited {
				t.Errorf("put back %+v, want the comment as new again", u.Comments)
			}
			if f.sender.count() != 1 {
				t.Errorf("sent %v, want nothing into the ending being settled", f.sender.subtypes())
			}
		})
	}
}
