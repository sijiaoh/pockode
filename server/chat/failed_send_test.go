package chat

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/pockode/server/agent"
	"github.com/pockode/server/process"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
)

var errUnreadable = errors.New("shot.png: input/output error")

func twoFiles() []agent.Attachment {
	return []agent.Attachment{
		{File: agent.FileBlock{Name: "report.pdf", MIME: "application/pdf", AttachmentID: "a"}, Path: "/data/a"},
		{File: agent.FileBlock{Name: "shot.png", MIME: "image/png", AttachmentID: "b"}, Path: "/data/b"},
	}
}

func (f *midTurnFixture) messages(t *testing.T) []agent.MessageRecord {
	t.Helper()
	var out []agent.MessageRecord
	for _, rec := range f.stream.records() {
		if m, ok := rec.(agent.MessageRecord); ok {
			out = append(out, m)
		}
	}
	return out
}

func (f *midTurnFixture) meta(t *testing.T) session.SessionMeta {
	t.Helper()
	meta, found, err := f.store.Get("sess")
	if err != nil || !found {
		t.Fatalf("Get session = %v, %v", found, err)
	}
	return meta
}

// A message whose files cannot be read never happened: no record, no turn, the
// session as unstarted as it was, and its id free to be sent again.
func TestSendMessage_UnreadableAttachmentLeavesNoTrace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, f *midTurnFixture)
	}{
		{"the first message", func(*testing.T, *midTurnFixture) {}},
		{"while idle", func(t *testing.T, f *midTurnFixture) {
			f.startTurn(t).events <- agent.DoneEvent{}
			f.waitForPhase(t, session.PhaseIdle)
			f.waitForRecords(t, 3) // the message, turn_started, done
		}},
		{"while a turn runs", func(t *testing.T, f *midTurnFixture) { f.startTurn(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMidTurnFixture(t)
			var broken atomic.Bool
			f.agent.receivesAttachments = true
			f.agent.loadAttachments = func(files []agent.Attachment) ([]agent.Attachment, error) {
				if broken.Load() {
					return nil, errUnreadable
				}
				return files, nil
			}
			tc.prepare(t, f)
			before, records, messages := f.meta(t), f.historyLen(t), len(f.messages(t))
			id := uuid.NewString()

			broken.Store(true)
			_, err := f.client.SendMessage(context.Background(), "sess", "look", twoFiles(), id)
			if !errors.Is(err, ErrAttachmentUnreadable) || !errors.Is(err, errUnreadable) {
				t.Fatalf("SendMessage = %v, want ErrAttachmentUnreadable with the reason", err)
			}
			after := f.meta(t)
			if after.Started != before.Started || after.Turn.Open != before.Turn.Open || !after.Turn.OpenedAt.Equal(before.Turn.OpenedAt) {
				t.Errorf("session went from started %v, turn %+v to started %v, turn %+v",
					before.Started, before.Turn, after.Started, after.Turn)
			}
			if got := f.historyLen(t); got != records {
				t.Errorf("history went from %d records to %d", records, got)
			}

			broken.Store(false)
			sent, err := f.client.SendMessage(context.Background(), "sess", "look", twoFiles(), id)
			if err != nil || sent.Retried || sent.MessageID != id {
				t.Fatalf("sent again = %+v, %v; want a send of its own", sent, err)
			}
			got := f.messages(t)
			if len(got) != messages+1 {
				t.Fatalf("%d message records, want %d", len(got), messages+1)
			}
			files := got[messages].Attachments
			if len(files) != 2 || files[0].Name != "report.pdf" || files[1].Name != "shot.png" {
				t.Errorf("recorded files = %+v, want them as sent", files)
			}
		})
	}
}

// A turn that ends while a message's files are being read has nothing of that
// message's to hold on for: it was never told of it.
func TestSendMessage_ATurnEndingDuringTheReadJustEnds(t *testing.T) {
	f := newMidTurnFixture(t)
	reading, fail := make(chan struct{}), make(chan struct{})
	f.agent.receivesAttachments = true
	f.agent.loadAttachments = func([]agent.Attachment) ([]agent.Attachment, error) {
		close(reading)
		<-fail
		return nil, errUnreadable
	}
	sess := f.startTurn(t)

	errc := make(chan error, 1)
	go func() {
		_, err := f.client.SendMessage(context.Background(), "sess", "look", twoFiles(), "")
		errc <- err
	}()
	<-reading
	sess.events <- agent.DoneEvent{}
	f.waitForPhase(t, session.PhaseIdle)
	close(fail)
	if err := <-errc; !errors.Is(err, ErrAttachmentUnreadable) {
		t.Fatalf("SendMessage = %v, want ErrAttachmentUnreadable", err)
	}
	if turn := f.meta(t).Turn; turn.Open {
		t.Errorf("turn = %+v, want it over", turn)
	}
	if got := sess.sentPrompts(); len(got) != 1 {
		t.Errorf("agent was sent %q, want the first message alone", got)
	}
}

// markStartedHook runs a step between a process being picked for a message and
// the message reaching it.
type markStartedHook struct {
	session.Store
	then func()
	// always runs the step for every pick, not the first alone.
	always bool
}

func (s *markStartedHook) MarkStarted(ctx context.Context, id string) (session.SessionMeta, error) {
	meta, err := s.Store.MarkStarted(ctx, id)
	if then := s.then; then != nil {
		if !s.always {
			s.then = nil
		}
		then()
	}
	return meta, err
}

func newMarkStartedFixture(t *testing.T) (*midTurnFixture, *markStartedHook) {
	t.Helper()
	base, err := session.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := &markStartedHook{Store: base}
	pm, ag := newTestManagerWithAgent(t, store)
	t.Cleanup(pm.Shutdown)
	if _, err := store.Create(context.Background(), "sess", session.CreateSpec{AgentType: session.AgentTypeClaude, Mode: session.ModeDefault}); err != nil {
		t.Fatal(err)
	}
	return &midTurnFixture{store: store, client: NewClient(store, projection.FromReader(store), pm), agent: ag, pm: pm, stream: recordStream(pm)}, store
}

// A CLI that exits after its process was picked takes nothing with it: the
// message goes to a new one, once, under the one record.
func TestSendMessage_ToAProcessThatHasExitedReachesANewOne(t *testing.T) {
	f, store := newMarkStartedFixture(t)
	ag, pm := f.agent, f.pm
	store.then = func() {
		first := ag.session(t, 1)
		first.events <- agent.ProcessEndedEvent{}
		first.Close()
		waitFor(t, func() bool { return !pm.HasProcess("sess") })
	}

	if _, err := f.client.SendMessage(context.Background(), "sess", "hello", nil, uuid.NewString()); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if got := ag.session(t, 1).sentPrompts(); len(got) != 0 {
		t.Errorf("the exited process was sent %q", got)
	}
	second := ag.session(t, 2)
	if got := second.sentPrompts(); len(got) != 1 || got[0] != "hello" {
		t.Errorf("the new process was sent %q, want the message once", got)
	}
	if got := f.messages(t); len(got) != 1 {
		t.Errorf("%d message records, want one", len(got))
	}
	f.waitForPhase(t, session.PhaseRunning)
	second.events <- agent.DoneEvent{}
	f.waitForPhase(t, session.PhaseIdle)
}

// A CLI that dies every time it starts fails the send instead of being started
// for ever.
func TestSendMessage_GivesUpOnACLIThatKeepsExiting(t *testing.T) {
	f, store := newMarkStartedFixture(t)
	started := 0
	store.always = true
	store.then = func() {
		started++
		if started > maxHandovers {
			t.Fatalf("started %d processes for one message", started)
		}
		f.agent.session(t, started).Close()
		waitFor(t, func() bool { return !f.pm.HasProcess("sess") })
	}

	_, err := f.client.SendMessage(context.Background(), "sess", "hello", nil, uuid.NewString())
	if !errors.Is(err, process.ErrProcessReplaced) {
		t.Fatalf("SendMessage = %v, want it to give up with ErrProcessReplaced", err)
	}
	if started != maxHandovers {
		t.Errorf("started %d processes, want %d", started, maxHandovers)
	}
	if turn := f.meta(t).Turn; turn.Open {
		t.Errorf("turn = %+v, want none open", turn)
	}
	if got := f.messages(t); len(got) != 1 {
		t.Errorf("%d message records, want one", len(got))
	}
}
