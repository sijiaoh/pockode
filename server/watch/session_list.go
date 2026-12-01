package watch

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"

	"github.com/pockode/server/process"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
	"github.com/pockode/server/work"
)

// ViewingChecker checks whether any client has an active subscription to a session.
type ViewingChecker interface {
	IsViewing(sessionID string) bool
}

// SessionListFilter is the narrowing a subscriber asked for, held for the life
// of its subscription so that its snapshot and its notifications cannot
// disagree about what belongs in the list.
type SessionListFilter struct {
	// ExcludeWorkSessions drops every session that belongs to a work item.
	//
	// The filter is the server's because a client cannot do it: deciding it
	// client-side means holding the whole work list, which makes the session
	// list wrong for as long as that list is incomplete.
	ExcludeWorkSessions bool
	// ExcludePermissionReviewerSessions drops every permission reviewer session.
	//
	// Simpler than the work filter: whether a session is a reviewer is fixed at
	// its birth, so a row can never move into or out of this narrowing, and
	// nothing ever has to be retracted for it.
	ExcludePermissionReviewerSessions bool
	// ExcludeHelperSessions drops every helper session. Fixed at birth like
	// a reviewer, so just as simple.
	ExcludeHelperSessions bool
}

// Keeps reports whether the row belongs in the list this filter narrows to.
func (f SessionListFilter) Keeps(item rpc.SessionListItem) bool {
	if f.ExcludeWorkSessions && item.WorkID != "" {
		return false
	}
	return !f.excludesForLife(item)
}

// excludesForLife reports a row this filter drops for what the session was at
// its birth, which it can never stop being: such a row was never on the
// subscriber's screen, so there is nothing to retract.
func (f SessionListFilter) excludesForLife(item rpc.SessionListItem) bool {
	return (f.ExcludePermissionReviewerSessions && item.PermissionReviewerOf != "") ||
		(f.ExcludeHelperSessions && item.HelperFor != "")
}

// sessionListState is everything a session list subscription remembers: the
// narrowing it asked for, and how much of the list it has been sent.
//
// The second is what a resync needs. A resync replaces the whole list, and
// replacing a reader five pages down with a first page strands them past the
// end of a list that just got shorter under them — so the server has to know
// how much to hand back (docs/list-paging-ui.md §3.4). It is counted here
// rather than asked of the client, because a resync is a push and there is
// nobody to ask at the moment it goes out.
//
// It is an approximation by design: a create or a delete moves what the client
// holds by a row without a page being fetched. A resync that restores a row too
// few or too many is the paging equivalent of a rounding error, and the cap
// below dwarfs it.
type sessionListState struct {
	filter SessionListFilter
	// loaded is the number of rows the subscriber holds from the top of the
	// list. Written by the subscribe, by every page served, and by every resync;
	// all of those run on one goroutine per subscription except the resync, so
	// it is atomic.
	loaded atomic.Int64
}

// filterOf reads back the filter a subscription was registered with. A
// subscription from anywhere else — a test notifying directly — filters nothing,
// which is what the list did before there was a filter at all.
func filterOf(sub *Subscription) SessionListFilter {
	if state := stateOf(sub); state != nil {
		return state.filter
	}
	return SessionListFilter{}
}

func stateOf(sub *Subscription) *sessionListState {
	state, _ := sub.Filter.(*sessionListState)
	return state
}

// record replaces the count with what a fresh snapshot or resync just sent.
func (s *sessionListState) record(rows int) {
	if s == nil {
		return
	}
	s.loaded.Store(int64(rows))
}

// add counts a page served on top of what the subscriber already had.
func (s *sessionListState) add(rows int) {
	if s == nil {
		return
	}
	s.loaded.Add(int64(rows))
}

// resyncLimit is how many rows a subscriber gets back when the list is
// re-sent: what it had, never less than a page and never more than the cap.
func (s *sessionListState) resyncLimit() int {
	if s == nil {
		return session.MaxListPageSize
	}
	loaded := int(s.loaded.Load())
	if loaded < session.DefaultListPageSize {
		return session.DefaultListPageSize
	}
	if loaded > session.MaxListPageSize {
		return session.MaxListPageSize
	}
	return loaded
}

// sessionListEvent is a union of the two changes that alter a row: the session
// itself, and a work item whose session lives in this worktree. Exactly one
// field is set per event.
type sessionListEvent struct {
	session *session.SessionChangeEvent
	work    *work.ChangeEvent
}

type SessionListWatcher struct {
	*BaseWatcher
	store          session.Store
	works          *sessionWorkIndex
	viewingChecker ViewingChecker
	eventCh        chan sessionListEvent
	dirty          atomic.Bool // set when an event is dropped; triggers full sync
}

func NewSessionListWatcher(store session.Store, works SessionWorkSource) *SessionListWatcher {
	w := &SessionListWatcher{
		BaseWatcher: NewBaseWatcher(),
		store:       store,
		works:       newSessionWorkIndex(works, sameRow),
		eventCh:     make(chan sessionListEvent, 64), // Buffer to avoid blocking
	}
	store.AddOnChangeListener(w)
	return w
}

func (w *SessionListWatcher) SetViewingChecker(vc ViewingChecker) {
	w.viewingChecker = vc
}

func (w *SessionListWatcher) Start() error {
	w.Go(w.eventLoop)
	slog.Info("SessionListWatcher started")
	return nil
}

func (w *SessionListWatcher) Stop() {
	w.CancelAndWait()
	slog.Info("SessionListWatcher stopped")
}

// eventLoop processes session change events asynchronously.
func (w *SessionListWatcher) eventLoop() {
	for {
		select {
		case <-w.Context().Done():
			return
		case event := <-w.eventCh:
			switch {
			case w.dirty.Swap(false):
				w.notifySync()
			case event.session != nil:
				w.notifyChange(*event.session)
			case event.work != nil:
				w.notifyWorkChange(*event.work)
			}
		}
	}
}

// notifyChange sends notifications to all subscribers.
func (w *SessionListWatcher) notifyChange(event session.SessionChangeEvent) {
	if !w.HasSubscriptions() {
		return
	}

	if event.Op == session.OperationDelete {
		w.works.forget(event.Session.ID)
		w.pushRemoval(event.Session.ID)
		slog.Debug("notified session list change", "operation", event.Op)
		return
	}

	sw, ok := w.works.resolve(event.Session.ID)
	if !ok {
		return
	}
	w.pushSession(event.Op, event.Session, sw)

	slog.Debug("notified session list change", "operation", event.Op)
}

// notifyWorkChange re-sends the rows of the sessions a changed work item names:
// the one it runs in, and the one watching it (sessionsTouchedBy). Nothing
// about a session moves when either relation does, so without this a row would
// keep saying what was true when the session was last touched.
//
// The relation is resolved from the store rather than read off the event: a
// delete carries the work as it was, and the row has to say what it is now,
// which is gone.
//
// A work with no session and no watcher names no session to re-resolve, so
// nothing is pushed.
// That is the whole answer for a work that was never started, and for a start
// rolled back because the session could not be created. It is also right for a
// rollback after a failed kickoff, where the session *was* created: that session
// is deleted, and its own delete event is what takes the row away — the relation
// changing is not the news there, the session going away is.
//
// The residue is a session whose cleanup delete also failed
// (worktree.WorkStarter.createAndSendKickoff logs that and carries on). It
// survives with a row still naming the work that no longer runs it, until a full
// sync or a fresh subscription reads the relation again.
func (w *SessionListWatcher) notifyWorkChange(event work.ChangeEvent) {
	if !w.HasSubscriptions() {
		return
	}
	for _, sessionID := range sessionsTouchedBy(event) {
		w.refreshSession(sessionID, event.Work.ID)
	}
}

// refreshSession re-sends one session's row if its relation to the work layer
// moved since it last went out.
func (w *SessionListWatcher) refreshSession(sessionID, changedWorkID string) {
	sw, ok := w.works.resolve(sessionID)
	if !ok {
		return
	}
	if w.works.alreadySent(sessionID, sw) {
		return
	}

	meta, found, err := w.store.Get(sessionID)
	if err != nil {
		slog.Error("failed to read the session of a changed work item", "sessionId", sessionID, "error", err)
		return
	}
	if !found {
		// A work is given its session id before that session exists (work.Claim,
		// then WorkStarter). The session's own create event carries the relation.
		// A watcher in another worktree is not this store's either; that
		// worktree's watcher answers for it (worktree.Manager.OnWorkChange).
		return
	}

	w.pushSession(session.OperationUpdate, meta, sw)
	slog.Debug("notified session list of a work change", "workId", changedWorkID, "sessionId", sessionID)
}

// pushSession sends one session's row, which is news to a subscriber that wants
// work sessions and must not exist for one that does not.
//
// A subscriber filtering them out gets a *removal* the first time a session it
// may still be holding turns out to belong to work — that is the only way to
// retract a row already on its screen — and nothing at all on the pushes after
// it, which is most of them: a running work session is touched several times a
// turn, and none of it can put back a row that has already gone.
//
// "May still be holding" is read off the work id last broadcast for this
// session: if that was already this work item, no subscriber can be holding the
// row. Unknown counts as maybe, so the removal goes out — a client drops a
// session id it does not hold, the same as any delete it cannot place.
func (w *SessionListWatcher) pushSession(op session.Operation, meta session.SessionMeta, sw rpc.SessionWork) {
	// Built once and shared by pointer across subscribers; read-only from here on.
	item := rpc.NewSessionListItem(meta, sw)
	previous, known := w.works.remember(item.ID, sw)
	retract := !known || previous.WorkID == ""
	unread := w.unreadFlags()

	w.NotifyAll("session.list.changed", func(sub *Subscription) any {
		filter := filterOf(sub)
		if filter.excludesForLife(item) {
			return nil
		}
		if !filter.Keeps(item) {
			if !retract {
				return nil
			}
			return sessionListChangedParams{
				ID:        sub.ID,
				Operation: string(session.OperationDelete),
				SessionID: item.ID,
				HasUnread: unread.forFilter(filter),
			}
		}
		return sessionListChangedParams{
			ID:        sub.ID,
			Operation: string(op),
			Session:   &item,
			HasUnread: unread.forFilter(filter),
		}
	})
}

func (w *SessionListWatcher) pushRemoval(sessionID string) {
	unread := w.unreadFlags()

	w.NotifyAll("session.list.changed", func(sub *Subscription) any {
		return sessionListChangedParams{
			ID:        sub.ID,
			Operation: string(session.OperationDelete),
			SessionID: sessionID,
			HasUnread: unread.forFilter(filterOf(sub)),
		}
	})
}

// unreadTally is "is anything unread", for any narrowing of the list, or
// nothing at all when it could not be read. It holds the unread rows
// themselves — few, on any list somebody reads — so that each subscriber's
// filter is applied to them rather than a flag per combination of filters.
//
// It rides along on every notification because the sidebar's tab badge is an
// "is there any" over the whole list, and a page cannot answer that: an unread
// session is one an agent finished with while nobody was looking, which is
// exactly the session a reader has not scrolled to (docs/list-paging-ui.md
// §2.1).
type unreadTally struct {
	known  bool
	unread []rpc.SessionListItem
}

// forFilter is nil when there is no answer, which leaves the client holding the
// last one it was given. A badge that guesses is worse than a badge that is a
// moment stale — and the next event carries the answer.
func (t unreadTally) forFilter(filter SessionListFilter) *bool {
	if !t.known {
		return nil
	}
	value := slices.ContainsFunc(t.unread, filter.Keeps)
	return &value
}

// unreadFlags reads the whole list for unread sessions.
//
// The work index is only consulted when something is unread at all, which on a
// list nobody has left unread is the whole of the work: the narrowed answer
// cannot differ from the unnarrowed one when the unnarrowed one is already no.
func (w *SessionListWatcher) unreadFlags() unreadTally {
	sessions, err := w.store.List()
	if err != nil {
		slog.Error("failed to read sessions for the unread flag", "error", err)
		return unreadTally{}
	}

	unread := make([]session.SessionMeta, 0, 4)
	for _, sess := range sessions {
		if sess.Unread {
			unread = append(unread, sess)
		}
	}
	if len(unread) == 0 {
		return unreadTally{known: true}
	}

	relations, err := w.works.bySession()
	if err != nil {
		slog.Error("failed to read work items for the unread flag", "error", err)
		return unreadTally{}
	}
	rows := make([]rpc.SessionListItem, len(unread))
	for i, sess := range unread {
		rows[i] = rpc.NewSessionListItem(sess, relations[sess.ID])
	}
	return unreadTally{known: true, unread: rows}
}

// listRows reads the whole session list and resolves each row's relation to
// the work layer, reading the work index once rather than once per row. Session
// ids are unique across worktrees, so the index needs no worktree filter. The
// index is returned beside the rows for the one caller that records it.
func (w *SessionListWatcher) listRows() ([]rpc.SessionListItem, map[string]rpc.SessionWork, error) {
	sessions, err := w.store.List()
	if err != nil {
		return nil, nil, err
	}

	relations, err := w.works.bySession()
	if err != nil {
		return nil, nil, err
	}

	items := make([]rpc.SessionListItem, len(sessions))
	for i, sess := range sessions {
		items[i] = rpc.NewSessionListItem(sess, relations[sess.ID])
	}

	return items, relations, nil
}

// resetSentWorkIDs records a whole list as sent. Only for a sync, which goes to
// every subscriber: recording a list that went to one of them — a snapshot a new
// subscriber asked for — would suppress the very notification that tells all the
// others about the change it read.
func (w *SessionListWatcher) resetSentWorkIDs(items []rpc.SessionListItem, relations map[string]rpc.SessionWork) {
	entries := make(map[string]rpc.SessionWork, len(items))
	for _, item := range items {
		entries[item.ID] = relations[item.ID]
	}
	w.works.reset(entries)
}

// filterRows narrows a whole list for one subscriber. The result is allocated
// rather than filtered in place, so an empty one goes out as `[]` — which a
// client can iterate — and not `null`, which it cannot.
func filterRows(items []rpc.SessionListItem, filter SessionListFilter) []rpc.SessionListItem {
	if filter == (SessionListFilter{}) {
		return items
	}
	kept := make([]rpc.SessionListItem, 0, len(items))
	for _, item := range items {
		if filter.Keeps(item) {
			kept = append(kept, item)
		}
	}
	return kept
}

// notifySync sends the full session list to all subscribers after dropped events.
func (w *SessionListWatcher) notifySync() {
	if !w.HasSubscriptions() {
		return
	}

	items, relations, err := w.listRows()
	if err != nil {
		// The flag goes back up: this sync is the only thing that can replace the
		// events that were dropped, and without it the next event would push one
		// row incrementally onto a list still missing them.
		w.dirty.Store(true)
		slog.Error("failed to list sessions for sync", "error", err)
		return
	}
	w.resetSentWorkIDs(items, relations)
	// Each narrowing built once rather than per subscriber: there are only a
	// handful, and a sync goes to every subscriber at once. NotifyAll calls back
	// one subscriber at a time, so the cache needs no lock.
	narrowed := map[SessionListFilter][]rpc.SessionListItem{}
	unread := w.unreadFlags()

	w.NotifyAll("session.list.changed", func(sub *Subscription) any {
		filter := filterOf(sub)
		sessions, built := narrowed[filter]
		if !built {
			sessions = filterRows(items, filter)
			narrowed[filter] = sessions
		}
		// As much of the list as this subscriber had, not the first page of it:
		// a resync that hands a reader five pages down a single page strands
		// them past the end of a list that just got shorter under them
		// (docs/list-paging-ui.md §3.4).
		state := stateOf(sub)
		sessions, next, hasMore, err := session.PageList(sessions, rpc.SessionListItem.Cursor, "", state.resyncLimit())
		if err != nil {
			// Only a malformed cursor or a negative limit gets here, and this
			// call has neither.
			slog.Error("failed to cut a resync page", "error", err)
			return nil
		}
		state.record(len(sessions))
		return sessionListSyncParams{
			ID:         sub.ID,
			Operation:  "sync",
			Sessions:   sessions,
			NextCursor: cursorString(next, hasMore),
			HasMore:    hasMore,
			HasUnread:  unread.forFilter(filter),
		}
	})

	slog.Info("sent full sync to subscribers after event drop")
}

// Subscribe registers a subscriber under the client-chosen id and returns the
// current session list, narrowed by filter — which is kept on the subscription
// and applied to everything it is sent afterwards.
//
// Registered before the list is read, so a change landing between the two is
// notified rather than lost; see BaseWatcher.AddSubscription.
func (w *SessionListWatcher) Subscribe(id string, notifier Notifier, filter SessionListFilter) (SessionListSnapshot, error) {
	state := &sessionListState{filter: filter}
	sub := &Subscription{
		ID:       id,
		Filter:   state,
		Notifier: notifier,
	}
	if err := w.AddSubscription(sub); err != nil {
		return SessionListSnapshot{}, err
	}

	items, _, err := w.listRows()
	if err != nil {
		w.RemoveSubscription(id)
		return SessionListSnapshot{}, err
	}

	page, next, hasMore, err := session.PageList(filterRows(items, filter), rpc.SessionListItem.Cursor, "", 0)
	if err != nil {
		w.RemoveSubscription(id)
		return SessionListSnapshot{}, err
	}
	state.record(len(page))

	// A snapshot has nowhere to put "could not tell", and no last answer for the
	// client to keep: no is the honest default — a badge that is missing for a
	// moment, rather than one claiming something waits.
	hasUnread := false
	if flag := w.unreadFlags().forFilter(filter); flag != nil {
		hasUnread = *flag
	}

	return SessionListSnapshot{
		Sessions:   page,
		NextCursor: cursorString(next, hasMore),
		HasMore:    hasMore,
		HasUnread:  hasUnread,
	}, nil
}

// Page serves the rows after the cursor, to the subscription that asked — which
// is what carries the filter, so that a page and the snapshot it extends cannot
// be pages of two different lists.
func (w *SessionListWatcher) Page(id, cursor string, limit int) (SessionListPage, error) {
	sub := w.GetSubscription(id)
	if sub == nil {
		return SessionListPage{}, fmt.Errorf("%w: %s", ErrSubscriptionNotFound, id)
	}
	state := stateOf(sub)

	items, _, err := w.listRows()
	if err != nil {
		return SessionListPage{}, err
	}

	rows, next, hasMore, err := session.PageList(
		filterRows(items, filterOf(sub)), rpc.SessionListItem.Cursor, cursor, limit)
	if err != nil {
		return SessionListPage{}, err
	}
	state.add(len(rows))

	return SessionListPage{
		Sessions:   rows,
		NextCursor: cursorString(next, hasMore),
		HasMore:    hasMore,
	}, nil
}

// cursorString is empty when there is no next page, so that "no cursor" is one
// value on the wire rather than two.
func cursorString(c session.ListCursor, hasMore bool) string {
	if !hasMore {
		return ""
	}
	return c.String()
}

// SessionListSnapshot is the first page of the list and the two facts a page
// cannot be asked for; see rpc.SessionListSubscribeResult.
type SessionListSnapshot struct {
	Sessions   []rpc.SessionListItem
	NextCursor string
	HasMore    bool
	HasUnread  bool
}

// SessionListPage is one page beyond the first.
type SessionListPage struct {
	Sessions   []rpc.SessionListItem
	NextCursor string
	HasMore    bool
}

type sessionListChangedParams struct {
	ID        string               `json:"id"`
	Operation string               `json:"operation"`
	Session   *rpc.SessionListItem `json:"session,omitempty"`
	SessionID string               `json:"sessionId,omitempty"`
	// HasUnread is over the whole list, never over what the client holds; see
	// unreadTally. Absent means the server could not read it, and the client
	// keeps the answer it has.
	HasUnread *bool `json:"has_unread,omitempty"`
}

type sessionListSyncParams struct {
	ID         string                `json:"id"`
	Operation  string                `json:"operation"`
	Sessions   []rpc.SessionListItem `json:"sessions"`
	NextCursor string                `json:"next_cursor,omitempty"`
	HasMore    bool                  `json:"has_more,omitempty"`
	HasUnread  *bool                 `json:"has_unread,omitempty"`
}

// HandleProcessStateChange marks a session unread. That and nothing else.
//
// It notifies no subscriber. The process writes the session's turn before it
// sends this event (process.Manager.emitTurn), so the store's own change
// notification is already on its way — and the turn is the whole of what a row
// draws. The manual push that used to sit at the end of this function was there
// for the volatile process state the row no longer carries, and the three places
// that used to set and clear a needs_input flag, each with its own rule for
// when, are gone along with that flag.
//
// The work item is not touched from here at all any more. Every rule that used
// to read a process state turned out to be a rule about a turn ending, which the
// work engine hears directly and settled (session.TurnSettler).
func (w *SessionListWatcher) HandleProcessStateChange(e process.StateChangeEvent) {
	if e.State != process.ProcessStateIdle {
		return
	}
	if w.viewingChecker != nil && w.viewingChecker.IsViewing(e.SessionID) {
		return
	}
	if err := w.store.SetUnread(context.Background(), e.SessionID, true); err != nil {
		slog.Warn("failed to set unread", "sessionId", e.SessionID, "error", err)
	}
}

func (w *SessionListWatcher) MarkRead(sessionID string) {
	meta, found, err := w.store.Get(sessionID)
	if err != nil || !found || !meta.Unread {
		return
	}
	if err := w.store.SetUnread(context.Background(), sessionID, false); err != nil {
		slog.Warn("failed to mark read", "sessionId", sessionID, "error", err)
	}
}

// OnSessionChange implements session.OnChangeListener.
// This method is called from the session store's mutex, so it must not block.
// Events are queued to the channel for async processing.
func (w *SessionListWatcher) OnSessionChange(event session.SessionChangeEvent) {
	w.sendEvent(sessionListEvent{session: &event})
}

// HandleWorkChange is told that a work item changed in this worktree, because a
// row names the work item its session runs.
//
// Called by worktree.Manager rather than registered on the work store directly:
// that store is global and keeps its listeners for the life of the process,
// while worktrees are built and dropped as clients come and go — a watcher
// registered there would outlive its worktree and hold it alive. Same mutex
// contract as OnSessionChange: queued, never handled here.
func (w *SessionListWatcher) HandleWorkChange(event work.ChangeEvent) {
	w.sendEvent(sessionListEvent{work: &event})
}

func (w *SessionListWatcher) sendEvent(event sessionListEvent) {
	// Skip if watcher is stopped
	if w.Context().Err() != nil {
		return
	}

	select {
	case w.eventCh <- event:
	default:
		w.dirty.Store(true)
		slog.Warn("session list change event dropped, will sync on next event")
	}
}
