package chat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// records reads the session's whole transcript back as typed records, which is
// what a client replaying the conversation sees.
func (f *midTurnFixture) records(t *testing.T) []agent.Record {
	t.Helper()
	return sessionRecords(t, f.store, "sess")
}

// sessionRecords reads a session's whole transcript back as typed records.
func sessionRecords(t *testing.T, store session.Store, sessionID string) []agent.Record {
	t.Helper()
	raws, err := store.GetHistory(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	return decodeRecords(t, raws)
}

func decodeRecords(t *testing.T, raws []json.RawMessage) []agent.Record {
	t.Helper()
	records := make([]agent.Record, 0, len(raws))
	for _, raw := range raws {
		rec, err := agent.DecodeRecord(raw)
		if err != nil {
			t.Fatalf("parse history record %s: %v", raw, err)
		}
		records = append(records, rec)
	}
	return records
}

// recordAs asserts rec is a T, failing the test with what it is instead.
func recordAs[T agent.Record](t *testing.T, rec agent.Record) T {
	t.Helper()
	got, ok := rec.(T)
	if !ok {
		var want T
		t.Fatalf("record = %q %+v, want %q", rec.Type(), rec, want.Type())
	}
	return got
}

// A message that arrives mid-turn is steered into the turn already running, so
// the turn's own ending says nothing about which message the output that
// follows belongs to. The read point is what says it, and only the agent knows
// where it falls: the send path writes none of its own, and records the one
// the agent reports — in the transcript, since the split it marks must survive
// a reload, a resubscribe and a second device.
func TestClient_MidTurnMessageRecordsTheAgentsReadPoint(t *testing.T) {
	f := newMidTurnFixture(t)
	sess := f.startTurn(t)

	reply, err := f.client.SendMessage(context.Background(), "sess", "second", nil, "")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if records := f.records(t); len(records) != 3 {
		t.Fatalf("history = %+v, want both messages and the first's turn_started, and no read point before the agent reports one", records)
	}
	second := recordAs[agent.MessageRecord](t, f.records(t)[2])
	if second.MessageID == "" {
		t.Fatal("the message record carries no id for the read point to name")
	}
	// The agent was handed the same id, which is the only way it can name the
	// message it read.
	sent := sess.sent()
	if len(sent) != 2 || sent[1].ID != second.MessageID {
		t.Errorf("prompts handed to the agent = %+v, want the second carrying %q", sent, second.MessageID)
	}
	// And so was the sender, which the broadcast of the record leaves out: it
	// has to recognise its own message when a later record names it.
	if reply.MessageID != second.MessageID {
		t.Errorf("sender told id %q, want the record's %q", reply.MessageID, second.MessageID)
	}

	sess.events <- agent.MessageIngestedEvent{MessageID: second.MessageID}
	f.waitForRecords(t, 4)

	readPoint := recordAs[agent.MessageIngestedRecord](t, f.records(t)[3])
	if readPoint.MessageID != second.MessageID {
		t.Errorf("read point names %q, want the second message %q", readPoint.MessageID, second.MessageID)
	}
	// Everyone is told, the sender included: unlike the message itself, no
	// client has a local echo of this to fall back on.
	last := f.stream.records()[len(f.stream.records())-1]
	if ingested, ok := last.(agent.MessageIngestedRecord); !ok || ingested.MessageID != second.MessageID {
		t.Errorf("last broadcast = %+v, want the read point", last)
	}
}

// The message that starts a turn has nothing above it to cut away, so a read
// point for it would only mark a boundary where the message record already is —
// and the frontend would draw an empty bubble for the content that never
// preceded it. The agent reports reading it all the same; it goes no further.
func TestClient_MessageThatStartsATurnRecordsNoReadPoint(t *testing.T) {
	f := newMidTurnFixture(t)
	sess := f.startTurn(t)

	records := f.records(t)
	if len(records) != 2 {
		t.Fatalf("history = %+v, want only the message that started the turn and the turn's start", records)
	}
	message := recordAs[agent.MessageRecord](t, records[0])
	started := recordAs[agent.TurnStartedRecord](t, records[1])
	if started.MessageID != message.MessageID || started.Origin != agent.TurnOriginPrompt {
		t.Errorf("turn_started = %+v, want it to name the message %q as its prompt", started, message.MessageID)
	}

	sess.events <- agent.MessageIngestedEvent{MessageID: message.MessageID}
	// Anything recorded after it, to know it has been handled.
	sess.events <- agent.TextEvent{Content: "on it"}
	f.waitForRecords(t, 3)

	for _, rec := range f.records(t) {
		if rec.Type() == agent.EventTypeMessageIngested {
			t.Fatalf("history = %+v, want no read point for the message that started the turn", f.records(t))
		}
	}
}

// A reply's span is measured between moments its records carry, so the record
// of a message that opens a turn has to carry the very instant the turn opened
// at: the tail line's clock counts from TurnState.OpenedAt, and the settled
// figure from the record, and the two must start together.
func TestClient_MessageThatOpensATurnCarriesTheTurnsOpeningMoment(t *testing.T) {
	f := newMidTurnFixture(t)

	if _, err := f.client.SendMessage(context.Background(), "sess", "first", nil, ""); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	records := f.records(t)
	if len(records) != 2 {
		t.Fatalf("history = %+v, want one message carrying observed_at and its turn_started", records)
	}
	message, ok := records[0].(agent.MessageRecord)
	if !ok || message.ObservedAt == nil {
		t.Fatalf("history = %+v, want one message carrying observed_at", records)
	}
	at := *message.ObservedAt
	if opened := f.pm.GetProcess("sess").TurnState().OpenedAt; !opened.Equal(at) {
		t.Errorf("turn opened at %v, record says %v", opened, at)
	}
	if started := recordAs[agent.TurnStartedRecord](t, records[1]); started.ObservedAt == nil || !started.ObservedAt.Equal(at) {
		t.Errorf("turn_started observed at %v, message record says %v", started.ObservedAt, at)
	}
}
