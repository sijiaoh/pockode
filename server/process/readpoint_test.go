package process

import (
	"context"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
)

// readPoints is the message ids the session's history holds read points for,
// in order.
func readPoints(t *testing.T, store session.Store, sessionID string) []string {
	t.Helper()
	var ids []string
	for _, rec := range historyRecords(t, store, sessionID) {
		if r, ok := rec.(agent.MessageIngestedRecord); ok {
			ids = append(ids, r.MessageID)
		}
	}
	return ids
}

// The message that opened a turn has nothing above it to cut away, so the
// agent reading it is no boundary; a message that joined the turn is one. The
// agent reports both alike, and the process tells them apart by id.
//
// By id and not by "the first read point of a turn": Claude may read a message
// queued into one turn only once the next has opened, ahead of that turn's own
// opener, and that message is answered below it all the same.
func TestProcess_DropsTheReadPointOfTheTurnsOpener(t *testing.T) {
	store, _ := session.NewFileStore(t.TempDir())
	mock := &mockAgent{}
	m := NewManager(mockRegistry(mock), "", "/tmp", "", "", store, projection.FromReader(store), idleOnly(10*time.Minute))
	defer m.Shutdown()
	proc, _, _ := m.GetOrCreateProcess(context.Background(), createSession(t, store, "sess-1"))
	sess := mock.session(t, "sess-1")

	send := func(id string) {
		t.Helper()
		if err := proc.SendMessage(agent.Prompt{Text: id, ID: id}, time.Now()); err != nil {
			t.Fatalf("SendMessage(%s): %v", id, err)
		}
	}

	// Turn 1: opened by msg-1, joined by msg-2, which the agent leaves unread.
	send("msg-1")
	send("msg-2")
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-1"})
	sess.emit(t, agent.DoneEvent{})
	waitForHistory(t, store, "sess-1", 2) // turn_started, done

	// Turn 2: opened by msg-3, after the agent has read msg-2 at last.
	send("msg-3")
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-2"})
	sess.emit(t, agent.MessageIngestedEvent{MessageID: "msg-3"})
	sess.emit(t, agent.DoneEvent{})
	waitForHistory(t, store, "sess-1", 5) // + turn_started, msg-2's read point, done

	if got := readPoints(t, store, "sess-1"); len(got) != 1 || got[0] != "msg-2" {
		t.Errorf("read points = %v, want only msg-2's", got)
	}
}
