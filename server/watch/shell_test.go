//go:build !windows

package watch

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/shell"
)

// queueNotifier records what it is sent and reports as queued whatever the
// test sets.
type queueNotifier struct {
	queued atomic.Int64

	sentMu sync.Mutex
	sent   []Notification
}

func (n *queueNotifier) Notify(_ context.Context, notif Notification) error {
	n.sentMu.Lock()
	defer n.sentMu.Unlock()
	n.sent = append(n.sent, notif)
	return nil
}

func (n *queueNotifier) QueuedBytes() int { return int(n.queued.Load()) }

func (n *queueNotifier) methods() []string {
	n.sentMu.Lock()
	defer n.sentMu.Unlock()
	methods := make([]string, len(n.sent))
	for i, notif := range n.sent {
		methods[i] = notif.Method
	}
	return methods
}

func (n *queueNotifier) await(t *testing.T, count int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if m := n.methods(); len(m) >= count {
			return m
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %v, want %d notifications", n.methods(), count)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func shellStore(t *testing.T) (*shell.Store, *ShellListWatcher, *ShellWatcher) {
	t.Helper()
	dir := t.TempDir()
	st := shell.Open(shell.Config{DataDir: dir, WorkDir: dir})
	list, detail := NewShellListWatcher(st), NewShellWatcher()
	st.SetListener(NewShellListener(list, detail))
	t.Cleanup(func() {
		st.Close()()
		list.Stop()
		detail.Stop()
	})
	return st, list, detail
}

// A subscriber whose connection is behind is skipped, not queued more, and
// is sent what it missed once it catches up, even with nothing new happening.
func TestShellWatcher_SlowSubscriberCatchesUp(t *testing.T) {
	st, _, w := shellStore(t)
	s, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	slow, fast := &queueNotifier{}, &queueNotifier{}
	slow.queued.Store(shellSlowSubscriberBytes + 1)
	for id, n := range map[string]*queueNotifier{"slow": slow, "fast": fast} {
		if _, err := w.Subscribe(id, s, 50, n); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if got := fast.await(t, 1); got[0] != "shell.record" {
		t.Fatalf("fast subscriber got %v", got)
	}
	time.Sleep(3 * shell.FlushInterval)
	if got := slow.methods(); len(got) != 0 {
		t.Fatalf("a subscriber behind was sent %v", got)
	}

	slow.queued.Store(0)
	if got := slow.await(t, 1); got[0] != "shell.record" {
		t.Fatalf("after catching up: %v", got)
	}
}

// A deleted Shell's subscribers get its last records and then shell.deleted,
// behind or not: nothing follows to carry them.
func TestShellWatcher_DeletedAfterRecords(t *testing.T) {
	st, _, w := shellStore(t)
	s, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	slow := &queueNotifier{}
	slow.queued.Store(shellSlowSubscriberBytes + 1)
	if _, err := w.Subscribe("slow", s, 50, slow); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(s.ID()); err != nil {
		t.Fatal(err)
	}
	got := slow.methods()
	if len(got) != 2 || got[0] != "shell.record" || got[1] != "shell.deleted" {
		t.Errorf("got %v, want the record, then shell.deleted", got)
	}
}

// After dropping events the list watcher sends the whole list once, and none
// of the events queued before it, which would take a Shell back to what it
// was when they were queued.
func TestShellListWatcher_SyncsAfterDrop(t *testing.T) {
	st, list, _ := shellStore(t)
	s, err := st.Create()
	if err != nil {
		t.Fatal(err)
	}
	n := &queueNotifier{}
	if _, err := list.Subscribe("list", n); err != nil {
		t.Fatal(err)
	}
	stale := shell.ListItem{ID: s.ID(), Process: shell.Busy, Command: "stale"}
	for range cap(list.eventCh) + 1 {
		list.listChanged(shell.ListUpdate, stale)
	}
	if !list.dirty.Load() {
		t.Fatal("no event was dropped")
	}
	if err := list.Start(); err != nil {
		t.Fatal(err)
	}
	n.await(t, 1)
	time.Sleep(50 * time.Millisecond)

	n.sentMu.Lock()
	defer n.sentMu.Unlock()
	if len(n.sent) != 1 {
		t.Fatalf("sent %d notifications, want the sync alone", len(n.sent))
	}
	p := n.sent[0].Params.(rpc.ShellListChangedParams)
	if p.Operation != rpc.ShellListSync || len(p.Shells) != 1 || p.Shells[0].Process != shell.None || p.Shells[0].Command != "" {
		t.Errorf("sync = %+v", p)
	}
}
