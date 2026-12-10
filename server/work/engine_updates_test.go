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

// --- input 9: a notified change ---

func notifiedComment(t *testing.T, s *FileStore, workID, body string) Comment {
	t.Helper()
	c, err := s.AddComment(context.Background(), workID, body, true)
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

	if _, err := f.store.AddComment(context.Background(), story.ID, "progress note", false); err != nil {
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

// While a turn runs, every change made during it waits for its end and arrives
// there together — in place of the nudge, and without spending the allowance.
func TestEngine_DeliversChangesMadeDuringATurnWhenItEnds(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.run("sess-1")

	if err := f.store.Update(context.Background(), story.ID, UpdateFields{Title: ptr("Renamed")}, true); err != nil {
		t.Fatal(err)
	}
	notifiedComment(t, f.store, story.ID, "first")
	notifiedComment(t, f.store, story.ID, "second")
	if f.sender.count() != 0 {
		t.Fatalf("told a running turn at once: %v", f.sender.subtypes())
	}

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Fatalf("sent %v at the turn end, want one work_updated instead of a nudge", got)
	}
	msg := f.sender.contents()[0]
	for _, want := range []string{"Renamed", "first", "second"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the notice is missing %q:\n%s", want, msg)
		}
	}
	if got := getWork(t, f.store, story.ID); got.NudgeCount != 0 {
		t.Errorf("nudges = %d, want the allowance untouched", got.NudgeCount)
	}

	// Told once: the next empty ending is the ordinary nudge.
	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)
	if got := f.sender.subtypes(); len(got) != 2 || got[1] != MessageSubtypeAutoContinue {
		t.Errorf("sent %v, want the second ending nudged", got)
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

// The same at a turn end: a change made during the turn of a story that then
// declared its wait is delivered, and the wait survives it.
func TestEngine_DeliversAtTheTurnEndOfAWaitingStoryWithoutClearingItsWait(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	f.turns.run("sess-1")
	notifiedComment(t, f.store, story.ID, "also cover Windows")
	waitOnChild(t, f.store, story.ID)

	f.engine.HandleTurnEnded("sess-1", session.OutcomeCompleted)

	if got := f.sender.subtypes(); len(got) != 1 || got[0] != MessageSubtypeWorkUpdated {
		t.Errorf("sent %v, want one work_updated", got)
	}
	if got := getWork(t, f.store, story.ID); got.Wait != WaitChild {
		t.Errorf("wait = %q, want child", got.Wait)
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

// fixedTurn is a session layer where one session is in a given turn state.
type fixedTurn struct {
	sessionID string
	turn      session.TurnState
}

func (f fixedTurn) SessionTurns(string) (map[string]session.TurnState, error) {
	return map[string]session.TurnState{f.sessionID: f.turn}, nil
}

// A turn held by a permission request refuses every message, and ends into
// HandleTurnEnded once answered; a turn parked on background work is waiting
// for exactly the kind of thing a message is.
func TestEngine_WhichBlockedTurnsAreToldAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind session.BlockerKind
		told bool
	}{
		{"permission request", session.BlockerPermission, false},
		{"background work", session.BlockerBackground, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEngineFixture(t)
			story := f.startedStory(t, "sess-1")
			f.engine.SetTurnSource(fixedTurn{sessionID: "sess-1", turn: session.TurnState{
				Phase: session.PhaseBlocked, Open: true, Blockers: []session.Blocker{{Kind: tc.kind}},
			}})

			notifiedComment(t, f.store, story.ID, "c")
			if tc.told {
				waitFor(t, func() bool { return f.sender.count() > 0 })
			}
			f.drain()

			if told := f.sender.count() > 0; told != tc.told {
				t.Errorf("told = %v, want %v", told, tc.told)
			}
			if f.pending(t, story.ID) == tc.told {
				t.Errorf("pending = %v, want %v", !tc.told, !tc.told)
			}
		})
	}
}
