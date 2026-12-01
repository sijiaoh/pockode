package watch

import (
	"encoding/json"
	"testing"

	"github.com/pockode/server/session"
)

// Helper sessions are narrowed away on the server, snapshot, badge and every
// later notification alike, and a change to one is never news to a subscriber
// hiding them — not even as a retraction, since it was never on its screen.
func TestSessionListWatcher_ExcludeHelperSessions(t *testing.T) {
	store := &mockSessionStore{
		sessions: []session.SessionMeta{
			{ID: "sess-main", Title: "Main"},
			// Only the helper is unread, so the badge tells the two lists apart.
			{ID: "sess-helper", Title: "Commit message draft", HelperFor: session.HelperCommitDraft, Unread: true},
		},
	}
	w := NewSessionListWatcher(store, nil)
	plain := &captureNotifier{}

	all, err := w.Subscribe("all", &captureNotifier{}, SessionListFilter{})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if len(all.Sessions) != 2 || !all.HasUnread {
		t.Errorf("unfiltered snapshot = %d rows, unread %v; want both rows and the helper's unread", len(all.Sessions), all.HasUnread)
	}
	for _, row := range all.Sessions {
		if row.ID == "sess-helper" && row.HelperFor != session.HelperCommitDraft {
			t.Errorf("helper row helper_for = %q, want %q", row.HelperFor, session.HelperCommitDraft)
		}
	}

	snapshot, err := w.Subscribe("plain", plain, SessionListFilter{ExcludeHelperSessions: true})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if len(snapshot.Sessions) != 1 || snapshot.Sessions[0].ID != "sess-main" || snapshot.HasUnread {
		t.Errorf("filtered snapshot = %+v, unread %v; want only sess-main and nothing unread", snapshot.Sessions, snapshot.HasUnread)
	}

	w.Start()
	defer w.Stop()
	w.OnSessionChange(session.SessionChangeEvent{Op: session.OperationUpdate, Session: store.sessions[1]})
	// Handled in order, so once sess-main's change arrives the helper's has
	// been dealt with too.
	w.OnSessionChange(session.SessionChangeEvent{Op: session.OperationUpdate, Session: store.sessions[0]})
	waitFor(t, func() bool { return plain.count() >= 1 })

	if plain.count() != 1 {
		t.Fatalf("filtering subscriber got %d notifications, want only sess-main's", plain.count())
	}
	var got sessionListChangedParams
	if err := json.Unmarshal(plain.last(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Session == nil || got.Session.ID != "sess-main" || got.HasUnread == nil || *got.HasUnread {
		t.Errorf("filtering subscriber got %+v; want sess-main's row with nothing unread", got)
	}
}
