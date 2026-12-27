package process

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
)

// handoverSetup is a session whose first turn, opened by msg-1, has msg-2
// queued behind it, and ends handing over to msg-2.
func handoverSetup(t *testing.T, lapse time.Duration) (*Manager, *Process, *mockSession, session.Store, *stateRecorder) {
	t.Helper()
	store, _ := session.NewFileStore(t.TempDir())
	mock := &mockAgent{}
	m := NewManager(mockRegistry(mock), "", "/tmp", "", "", store, projection.FromReader(store), idleOnly(10*time.Minute))
	t.Cleanup(m.Shutdown)
	m.handoverLapse = lapse
	rec := &stateRecorder{}
	m.SetOnStateChange(rec.record)

	proc, _, _ := m.GetOrCreateProcess(context.Background(), createSession(t, store, "sess-1"))
	sess := mock.session(t, "sess-1")
	rec.waitForCount(t, 1) // initial idle
	rec.reset()

	for _, id := range []string{"msg-1", "msg-2"} {
		if err := proc.SendMessage(agent.Prompt{Text: id, ID: id}, time.Now()); err != nil {
			t.Fatalf("SendMessage(%s): %v", id, err)
		}
	}
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-1"})
	sess.emit(t, agent.TextEvent{Content: "on msg-1"})
	sess.emit(t, agent.DoneEvent{NextMessageID: "msg-2"})
	return m, proc, sess, store, rec
}

func turnStarts(t *testing.T, store session.Store) []agent.TurnStartedRecord {
	t.Helper()
	var out []agent.TurnStartedRecord
	for _, rec := range historyRecords(t, store, "sess-1") {
		if r, ok := rec.(agent.TurnStartedRecord); ok {
			out = append(out, r)
		}
	}
	return out
}

// An ending that hands over leaves the session running throughout: no idle
// reaches a listener, so nothing reads the agent as stopped while the CLI is
// starting on the queued message. The queued message opens the next turn and
// keeps its read point, which only a prompt's opener gives up.
func TestProcess_AHandoverNeverGoesIdle(t *testing.T) {
	_, proc, sess, store, rec := handoverSetup(t, time.Hour)

	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-2"})
	sess.emit(t, agent.TextEvent{Content: "on msg-2"})
	waitForHistory(t, store, "sess-1", 6) // turn_started, text, done, turn_started, read point, text

	if !proc.TurnState().Open {
		t.Fatal("turn closed, want the handed-over turn running")
	}
	for _, e := range rec.snapshot() {
		if e.State == ProcessStateIdle {
			t.Fatalf("state changes %v, want no idle across the handover", rec.snapshot())
		}
	}
	starts := turnStarts(t, store)
	if len(starts) != 2 || starts[1].Origin != agent.TurnOriginPrompt || starts[1].MessageID != "msg-2" {
		t.Errorf("turn starts = %+v, want a second turn opened by msg-2", starts)
	}
	if got := readPoints(t, store, "sess-1"); len(got) != 1 || got[0] != "msg-2" {
		t.Errorf("read points = %v, want msg-2's kept", got)
	}

	// Once a turn ends with nothing queued, the session goes idle as ever.
	sess.emit(t, agent.DoneEvent{})
	waitUntil(t, "idle once a turn ends with nothing queued", func() bool {
		snap := rec.snapshot()
		return len(snap) > 0 && snap[len(snap)-1].State == ProcessStateIdle
	})
}

// A handover the agent never takes up — its echo lost, the message dropped —
// would leave the session running under a turn nothing ends. Once the lapse
// passes with no sign of work, the turn ends as failed, which settles and is
// carried on from like any failure.
func TestProcess_AHandoverNothingTakesUpLapses(t *testing.T) {
	_, proc, _, store, _ := handoverSetup(t, 20*time.Millisecond)

	// The record is written after the turn state moves, so it is what to wait on.
	waitUntil(t, "the lapse's error", func() bool {
		records := historyRecords(t, store, "sess-1")
		last, ok := records[len(records)-1].(agent.ErrorRecord)
		return ok && last.Error == handoverLapsedError
	})
	if turn := proc.TurnState(); turn.Open || turn.LastOutcome != session.OutcomeFailed {
		t.Errorf("turn = %+v, want it ended as failed", turn)
	}
}

// Anything that shows the agent at work on a request ends the watch: the
// echo of the message, the model thinking, its output, a frame written only on
// the way to the model. Other `system` frames do not — an idle CLI writes those
// too. Asserted on the watch itself, then on a
// lapse arriving late, so no timer has to win a race.
func TestProcess_WhatEndsAHandoverWatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event agent.AgentEvent
		ends  bool
	}{
		{"its echo", agent.MessageIngestedEvent{MessageID: "msg-2"}, true},
		{"thinking", agent.ThinkingDeltaEvent{}, true},
		{"content", agent.TextEvent{Content: "on msg-2"}, true},
		{"a retry banner", agent.SystemEvent{Content: `{"type":"system","subtype":"api_retry"}`, OnRequest: true}, true},
		{"another system frame", agent.SystemEvent{Content: `{"type":"system","subtype":"informational"}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, proc, sess, store, _ := handoverSetup(t, time.Hour)
			waitForHistory(t, store, "sess-1", 4) // turn_started, text, done, turn_started
			turnID := proc.TurnState().TurnID
			sess.emit(t, tc.event)
			sess.emit(t, agent.WarningEvent{Message: "marker"}) // processed after the event
			waitUntil(t, "the marker", func() bool {
				records := historyRecords(t, store, "sess-1")
				_, ok := records[len(records)-1].(agent.WarningRecord)
				return ok
			})

			proc.handoverLapsed(turnID)
			if open := proc.TurnState().Open; open != tc.ends {
				t.Errorf("turn open after a lapse = %v, want %v", open, tc.ends)
			}
		})
	}
}

// resumedSetup is a session with a turn opened by msg-1, which the agent has
// not read when it reports a done naming that same message: what a resumed
// Claude's empty result comes through as (claude.unreadMessages.handOver).
func resumedSetup(t *testing.T, lapse time.Duration) (*Process, *mockSession, session.Store, *stateRecorder) {
	t.Helper()
	store, _ := session.NewFileStore(t.TempDir())
	mock := &mockAgent{}
	m := NewManager(mockRegistry(mock), "", "/tmp", "", "", store, projection.FromReader(store), idleOnly(10*time.Minute))
	t.Cleanup(m.Shutdown)
	m.handoverLapse = lapse
	m.settler = session.NewTurnSettler(time.Millisecond)
	t.Cleanup(m.settler.Stop)
	rec := &stateRecorder{}
	m.SetOnStateChange(rec.record)

	proc, _, _ := m.GetOrCreateProcess(context.Background(), createSession(t, store, "sess-1"))
	sess := mock.session(t, "sess-1")
	rec.waitForCount(t, 1) // initial idle
	rec.reset()
	if err := proc.SendMessage(agent.Prompt{Text: "go", ID: "msg-1"}, time.Now()); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	sess.emit(t, agent.DoneEvent{NextMessageID: "msg-1"})
	return proc, sess, store, rec
}

func recordTypes(t *testing.T, store session.Store) []agent.EventType {
	t.Helper()
	var types []agent.EventType
	for _, rec := range historyRecords(t, store, "sess-1") {
		types = append(types, rec.Type())
	}
	return types
}

// A done that goes on to the message its own turn was opened by is not that
// turn's ending: the turn stays open, unrecorded and unannounced, until the
// reply ends it. A message sent meanwhile joins the turn. Only the last reply
// settles, which is what the work engine nudges on.
func TestProcess_ADoneAheadOfTheTurnsOwnMessageHoldsTheTurn(t *testing.T) {
	proc, sess, store, rec := resumedSetup(t, time.Hour)
	settled := make(chan session.TurnEnd, 8)
	proc.manager.SetOnTurnEnded(func(e session.TurnEnd) { settled <- e })
	turnID := proc.TurnState().TurnID
	if err := proc.SendMessage(agent.Prompt{Text: "also", ID: "msg-2"}, time.Now()); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-1"})
	sess.emit(t, agent.TextEvent{Content: "on msg-1"})
	waitForHistory(t, store, "sess-1", 2) // turn_started, text

	if turn := proc.TurnState(); !turn.Open || turn.TurnID != turnID {
		t.Fatalf("turn = %+v, want %q still open", turn, turnID)
	}
	for _, e := range rec.snapshot() {
		if e.State == ProcessStateIdle {
			t.Fatalf("state changes %v, want no idle before the reply ends", rec.snapshot())
		}
	}

	sess.emit(t, agent.DoneEvent{NextMessageID: "msg-2"})
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-2"})
	sess.emit(t, agent.DoneEvent{})
	waitUntil(t, "idle once the last reply ends", func() bool {
		snap := rec.snapshot()
		return len(snap) > 0 && snap[len(snap)-1].State == ProcessStateIdle
	})
	if end := <-settled; end.Outcome != session.OutcomeCompleted {
		t.Errorf("settled as %s, want completed", end.Outcome)
	}
	time.Sleep(20 * time.Millisecond) // past the settle delay of any other ending
	if n := len(settled); n != 0 {
		t.Errorf("%d more endings settled, want only the last reply's", n)
	}
	want := []agent.EventType{
		agent.EventTypeTurnStarted, agent.EventTypeText, agent.EventTypeDone,
		agent.EventTypeTurnStarted, agent.EventTypeMessageIngested, agent.EventTypeDone,
	}
	if got := recordTypes(t, store); !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
}

// Whatever really ends a held turn does, and once.
func TestProcess_WhatEndsAHeldTurn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event agent.AgentEvent
		want  session.TurnOutcome
	}{
		{"its ending", agent.DoneEvent{}, session.OutcomeCompleted},
		{"a failure", agent.ErrorEvent{Error: "bad model"}, session.OutcomeFailed},
		{"a stop", agent.InterruptedEvent{}, session.OutcomeAborted},
		{"the process ending", agent.ProcessEndedEvent{}, session.OutcomeAborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, sess, store, _ := resumedSetup(t, time.Hour)
			sess.emit(t, tc.event)
			waitForHistory(t, store, "sess-1", 2) // turn_started, the ending
			if turn := proc.TurnState(); turn.Open || turn.LastOutcome != tc.want {
				t.Errorf("turn = %+v, want it ended as %s", turn, tc.want)
			}
		})
	}
}

// A turn held for a message the agent never starts on fails after the lapse;
// one whose message it has read does not.
func TestProcess_AHeldTurnLapses(t *testing.T) {
	proc, _, store, _ := resumedSetup(t, 20*time.Millisecond)
	waitForHistory(t, store, "sess-1", 2) // turn_started, the lapse's error
	if turn := proc.TurnState(); turn.Open || turn.LastOutcome != session.OutcomeFailed {
		t.Errorf("turn = %+v, want it ended as failed", turn)
	}

	proc, sess, store, _ := resumedSetup(t, time.Hour)
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-1"})
	sess.emit(t, agent.WarningEvent{Message: "marker"})
	waitForHistory(t, store, "sess-1", 2) // turn_started, the marker
	proc.handoverLapsed(proc.TurnState().TurnID)
	if !proc.TurnState().Open {
		t.Error("turn ended by a lapse after its message was read")
	}
}

// A failure ahead of the message has something to say, so it is recorded, and
// hands over to a second turn on the same message.
func TestProcess_AFailureAheadOfTheTurnsOwnMessageHandsOver(t *testing.T) {
	proc, sess, store, rec := resumedSetup(t, time.Hour)
	sess.emit(t, agent.ErrorEvent{Error: "boom", NextMessageID: "msg-1"})
	waitForHistory(t, store, "sess-1", 3) // turn_started, error, turn_started
	if !proc.TurnState().Open {
		t.Error("turn closed, want the message's turn open")
	}
	for _, e := range rec.snapshot() {
		if e.State == ProcessStateIdle {
			t.Errorf("state changes %v, want no idle", rec.snapshot())
		}
	}
}
