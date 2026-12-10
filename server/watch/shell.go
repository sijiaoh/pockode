package watch

import (
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/shell"
)

// QueueReporter is a Notifier that can say how much its connection still has
// to write. ShellWatcher skips a subscriber that is too far behind rather
// than queue every update for it; a Notifier without it is never skipped.
type QueueReporter interface {
	QueuedBytes() int
}

// shellSlowSubscriberBytes is how much a connection may have queued before a
// Shell flush skips it (docs/shell.md, "Batching and subscribers"): far below
// the connection's own limit, so a phone on a slow link is sent the latest
// state when it catches up instead of being closed on.
const shellSlowSubscriberBytes = 256 << 10

// NewShellListener is what a worktree's shell.Store reports to: its list
// changes go to list, everything about one Shell to detail.
func NewShellListener(list *ShellListWatcher, detail *ShellWatcher) shell.Listener {
	return shellListener{list: list, detail: detail}
}

type shellListener struct {
	list   *ShellListWatcher
	detail *ShellWatcher
}

func (l shellListener) ListChanged(op shell.ListOp, item shell.ListItem) {
	l.list.listChanged(op, item)
}

func (l shellListener) RecordWritten(s *shell.Shell, r shell.Record) {
	l.detail.recordWritten(s, r)
}

func (l shellListener) Flushed(s *shell.Shell, c shell.Changes) {
	l.detail.flushed(s, c)
}

func (l shellListener) Deleted(s *shell.Shell) {
	l.detail.deleted(s)
}

// ShellListWatcher notifies subscribers of the worktree's Shells: one created
// or deleted, or a list item's process or command changed. Event-driven like
// the other list watchers: the Store reports under a Shell's lock, so the
// notification goes out from the watcher's own goroutine.
type ShellListWatcher struct {
	*BaseWatcher
	store   *shell.Store
	eventCh chan shellListEvent
	dirty   atomic.Bool
}

type shellListEvent struct {
	op   shell.ListOp
	item shell.ListItem
}

func NewShellListWatcher(store *shell.Store) *ShellListWatcher {
	return &ShellListWatcher{
		BaseWatcher: NewBaseWatcher(),
		store:       store,
		eventCh:     make(chan shellListEvent, 64),
	}
}

func (w *ShellListWatcher) Start() error {
	w.Go(w.eventLoop)
	return nil
}

func (w *ShellListWatcher) Stop() {
	w.CancelAndWait()
}

// Subscribe registers a subscriber under the client-chosen id and returns
// every Shell, oldest first. Registered before the list is read, so a change
// landing between the two is notified rather than lost.
func (w *ShellListWatcher) Subscribe(id string, notifier Notifier) ([]shell.ListItem, error) {
	if err := w.AddSubscription(&Subscription{ID: id, Notifier: notifier}); err != nil {
		return nil, err
	}
	return w.store.List(), nil
}

func (w *ShellListWatcher) listChanged(op shell.ListOp, item shell.ListItem) {
	select {
	case <-w.Context().Done():
	case w.eventCh <- shellListEvent{op: op, item: item}:
	default:
		w.dirty.Store(true)
		slog.Warn("shell list change event dropped, will sync on next event", "operation", op)
	}
}

func (w *ShellListWatcher) eventLoop() {
	for {
		select {
		case <-w.Context().Done():
			return
		case event := <-w.eventCh:
			if w.dirty.Swap(false) {
				w.drain()
				w.notifySync()
			} else {
				w.notifyChange(event)
			}
		}
	}
}

// drain drops the events queued before a sync. Each says what one Shell was
// when it was queued, so one applied after the sync would take that Shell
// back to it; an event queued during the sync is newer than or equal to what
// the sync read, and is applied after it.
func (w *ShellListWatcher) drain() {
	for {
		select {
		case <-w.eventCh:
		default:
			return
		}
	}
}

func (w *ShellListWatcher) notifyChange(event shellListEvent) {
	if !w.HasSubscriptions() {
		return
	}
	params := rpc.ShellListChangedParams{Operation: string(event.op)}
	if event.op == shell.ListDelete {
		params.ShellID = event.item.ID
	} else {
		item := rpc.NewShellListItem(event.item)
		params.Shell = &item
	}
	w.NotifyAll("shell.list.changed", func(sub *Subscription) any {
		p := params
		p.ID = sub.ID
		return p
	})
}

func (w *ShellListWatcher) notifySync() {
	if !w.HasSubscriptions() {
		return
	}
	shells := rpc.NewShellListItems(w.store.List())
	w.NotifyAll("shell.list.changed", func(sub *Subscription) any {
		return rpc.ShellListChangedParams{ID: sub.ID, Operation: rpc.ShellListSync, Shells: shells}
	})
	slog.Info("sent full shell list sync to subscribers after event drop")
}

// ShellWatcher notifies the subscribers of one Shell, keyed by Shell id, of
// its records, live state and running output (docs/shell.md, "Batching and
// subscribers").
//
// It has no goroutine of its own: the Store calls it under the Shell's lock,
// at most every shell.FlushInterval, and it sends from there. That lock is
// what orders the snapshot against the updates: Subscribe registers inside
// it, so every change after the snapshot reaches the subscriber and none
// before it. A send only queues on the connection's writer.
type ShellWatcher struct {
	*BaseWatcher

	// subsMu guards subs, the subscribers of each Shell by Shell id and then by
	// subscription id. What a shellSub owes is guarded by its Shell's lock.
	subsMu sync.Mutex
	subs   map[string]map[string]*shellSub
}

// shellSub is what one subscriber is owed since its last update: a subscriber
// a flush skipped keeps it, and the next flush it takes sends all of it.
type shellSub struct {
	sub     *Subscription
	records []shell.Record
	live    bool
	// outRunID and outFrom: the lowest line of that run that changed or was
	// not sent; outFrom is -1 when no output is owed.
	outRunID string
	outFrom  int
}

func NewShellWatcher() *ShellWatcher {
	return &ShellWatcher{
		BaseWatcher: NewBaseWatcher(),
		subs:        make(map[string]map[string]*shellSub),
	}
}

func (w *ShellWatcher) Start() error { return nil }

func (w *ShellWatcher) Stop() {
	w.CancelAndWait()
}

// Subscribe registers a subscriber to s and returns the snapshot it starts
// from: the live state, the running output and the newest limit records.
func (w *ShellWatcher) Subscribe(id string, s *shell.Shell, limit int, notifier Notifier) (shell.Snapshot, error) {
	var snap shell.Snapshot
	var addErr error
	err := s.Snapshot(limit, func(sn shell.Snapshot) {
		sub := &Subscription{ID: id, Key: s.ID(), Notifier: notifier}
		// Both registrations under subsMu, as Unsubscribe undoes both under
		// it: one landing between them would leave a shellSub nothing removes.
		w.subsMu.Lock()
		defer w.subsMu.Unlock()
		if addErr = w.AddSubscription(sub); addErr != nil {
			return
		}
		if w.subs[s.ID()] == nil {
			w.subs[s.ID()] = make(map[string]*shellSub)
		}
		w.subs[s.ID()][id] = &shellSub{sub: sub, outFrom: -1}
		snap = sn
	})
	if err != nil {
		return shell.Snapshot{}, err
	}
	return snap, addErr
}

func (w *ShellWatcher) Unsubscribe(id string) {
	w.subsMu.Lock()
	defer w.subsMu.Unlock()
	sub := w.RemoveSubscription(id)
	if sub == nil {
		return
	}
	delete(w.subs[sub.Key], id)
	if len(w.subs[sub.Key]) == 0 {
		delete(w.subs, sub.Key)
	}
}

func (w *ShellWatcher) subsOf(shellID string) []*shellSub {
	w.subsMu.Lock()
	defer w.subsMu.Unlock()
	subs := make([]*shellSub, 0, len(w.subs[shellID]))
	for _, ss := range w.subs[shellID] {
		subs = append(subs, ss)
	}
	return subs
}

func (w *ShellWatcher) recordWritten(s *shell.Shell, r shell.Record) {
	for _, ss := range w.subsOf(s.ID()) {
		ss.records = append(ss.records, r)
	}
}

func (w *ShellWatcher) flushed(s *shell.Shell, c shell.Changes) {
	skipped := false
	for _, ss := range w.subsOf(s.ID()) {
		ss.merge(c)
		if q, ok := ss.sub.Notifier.(QueueReporter); ok && q.QueuedBytes() > shellSlowSubscriberBytes {
			skipped = true
			continue
		}
		w.send(s, ss)
	}
	if skipped {
		s.FlushAgainLocked()
	}
}

func (ss *shellSub) merge(c shell.Changes) {
	ss.live = ss.live || c.Live
	if c.OutputFrom < 0 {
		return
	}
	if ss.outRunID != c.OutputRunID || ss.outFrom < 0 || c.OutputFrom < ss.outFrom {
		ss.outRunID = c.OutputRunID
		ss.outFrom = c.OutputFrom
	}
}

// send is what ss is owed: records, then the live state, then the output,
// so the block record that ends a run arrives before the live state that no
// longer shows it running. With s's lock held.
func (w *ShellWatcher) send(s *shell.Shell, ss *shellSub) {
	w.sendRecords(ss)
	if ss.live {
		ss.live = false
		w.notify(ss, "shell.live", rpc.ShellLiveParams{ID: ss.sub.ID, Live: rpc.NewShellLive(s.LiveLocked())})
	}
	if ss.outFrom >= 0 {
		runID, from := ss.outRunID, ss.outFrom
		ss.outRunID, ss.outFrom = "", -1
		// A run that is over was ended by its record, sent above.
		if out, ok := s.OutputLocked(from); ok && out.RunID == runID {
			w.notify(ss, "shell.output", rpc.ShellOutputParams{
				ID:        ss.sub.ID,
				RunID:     out.RunID,
				HeadEnd:   out.HeadEnd,
				TailStart: out.TailStart,
				Total:     out.Total,
				From:      out.From,
				Lines:     nonNil(out.Lines),
			})
		}
	}
}

func (w *ShellWatcher) sendRecords(ss *shellSub) {
	for _, r := range ss.records {
		w.notify(ss, "shell.record", rpc.ShellRecordParams{ID: ss.sub.ID, Record: r})
	}
	ss.records = nil
}

// deleted tells s's subscribers it is gone, after the records written while
// stopping it — to a subscriber a flush skipped too, as nothing follows.
func (w *ShellWatcher) deleted(s *shell.Shell) {
	for _, ss := range w.subsOf(s.ID()) {
		w.sendRecords(ss)
		w.notify(ss, "shell.deleted", rpc.ShellDeletedParams{ID: ss.sub.ID, ShellID: s.ID()})
	}
	w.subsMu.Lock()
	delete(w.subs, s.ID())
	w.subsMu.Unlock()
}

func (w *ShellWatcher) notify(ss *shellSub, method string, params any) {
	if err := ss.sub.Notifier.Notify(w.Context(), Notification{Method: method, Params: params}); err != nil {
		slog.Debug("failed to notify subscriber", "id", ss.sub.ID, "error", err)
	}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
