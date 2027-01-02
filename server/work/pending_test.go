package work

import (
	"context"
	"errors"
	"testing"
)

func claim(t *testing.T, s *FileStore, id string) (PendingUpdates, bool) {
	t.Helper()
	u, ok, err := s.ClaimPendingUpdates(context.Background(), id)
	if errors.Is(err, ErrUpdatesInFlight) {
		return u, false
	}
	if err != nil {
		t.Fatalf("ClaimPendingUpdates: %v", err)
	}
	return u, ok
}

func settle(t *testing.T, s *FileStore, u PendingUpdates, delivered bool) bool {
	t.Helper()
	more, err := s.SettlePendingUpdates(context.Background(), u, delivered)
	if err != nil {
		t.Fatalf("SettlePendingUpdates: %v", err)
	}
	return more
}

func hasPending(t *testing.T, s *FileStore, id string) bool {
	t.Helper()
	ok, err := s.HasPendingUpdates(id)
	if err != nil {
		t.Fatalf("HasPendingUpdates: %v", err)
	}
	return ok
}

func ptr(s string) *string { return &s }

// createStartedStory is a story that has run: an open one never has anything
// pending for its title or body, since there is no agent yet to tell.
func createStartedStory(t *testing.T, s *FileStore, title string) Work {
	t.Helper()
	w := createStory(t, s, title)
	startWork(t, s, w.ID)
	return w
}

// An open work has no agent to tell: its kickoff has the agent read the title
// and body as they are then. Once it has run, the same edit is news again.
func TestPendingUpdates_OpenWorkEditIsNotPending(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStory(t, s, "S")

	if err := s.Update(ctx, story.ID, UpdateFields{Title: ptr("T"), Body: ptr("B")}, true); err != nil {
		t.Fatal(err)
	}
	if hasPending(t, s, story.ID) {
		t.Fatal("an open work's edit is pending")
	}

	startWork(t, s, story.ID)
	if err := s.Stop(ctx, story.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, story.ID, UpdateFields{Body: ptr("B2")}, true); err != nil {
		t.Fatal(err)
	}
	u, ok := claim(t, s, story.ID)
	if !ok || u.Body == nil || *u.Body != "B2" || u.Title != nil {
		t.Errorf("claim = %+v, %v; want only the body edited while stopped", u, ok)
	}
}

func TestPendingUpdates_OnlyNotifiedChangesArePending(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")

	if err := s.Update(ctx, story.ID, UpdateFields{Body: ptr("record")}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment(ctx, story.ID, testAuthor, "progress", false); err != nil {
		t.Fatal(err)
	}
	if hasPending(t, s, story.ID) {
		t.Fatal("changes made without notify are pending")
	}

	// Notified, but altering nothing: a title saved as it was, and a role,
	// which is who runs the work rather than what it asks.
	if err := s.Update(ctx, story.ID, UpdateFields{Title: ptr("S"), AgentRoleID: ptr("other")}, true); err != nil {
		t.Fatal(err)
	}
	if hasPending(t, s, story.ID) {
		t.Fatal("a notified change that altered neither title nor body is pending")
	}

	if err := s.Update(ctx, story.ID, UpdateFields{Title: ptr("S2"), Body: ptr("record")}, true); err != nil {
		t.Fatal(err)
	}
	u, ok := claim(t, s, story.ID)
	if !ok {
		t.Fatal("claim found nothing after a notified title change")
	}
	if u.Title == nil || *u.Title != "S2" {
		t.Errorf("Title = %v, want S2", u.Title)
	}
	if u.Body != nil {
		t.Errorf("Body = %q, want none: it was saved unchanged", *u.Body)
	}
	if len(u.Comments) != 0 {
		t.Errorf("Comments = %+v, want none: the only one was added without notify", u.Comments)
	}
}

func TestPendingUpdates_CarryCurrentState(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")

	for _, body := range []string{"one", "two", "three"} {
		if err := s.Update(ctx, story.ID, UpdateFields{Body: ptr(body)}, true); err != nil {
			t.Fatal(err)
		}
	}
	// A later unnotified edit is still what the work says now.
	if err := s.Update(ctx, story.ID, UpdateFields{Body: ptr("four")}, false); err != nil {
		t.Fatal(err)
	}
	u, _ := claim(t, s, story.ID)
	if u.Body == nil || *u.Body != "four" {
		t.Errorf("Body = %v, want the current body", u.Body)
	}
}

func TestPendingUpdates_Comments(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	other := createStory(t, s, "Other")

	record, _ := s.AddComment(ctx, story.ID, testAuthor, "record", false)
	added, _ := s.AddComment(ctx, story.ID, testAuthor, "do this", true)
	if _, err := s.AddComment(ctx, other.ID, testAuthor, "elsewhere", true); err != nil {
		t.Fatal(err)
	}
	// Edited before its creation was delivered: still new to the agent.
	if _, err := s.UpdateComment(ctx, added.ID, testAuthor, "do this instead", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateComment(ctx, record.ID, testAuthor, "record, corrected", true); err != nil {
		t.Fatal(err)
	}

	u, _ := claim(t, s, story.ID)
	if len(u.Comments) != 2 {
		t.Fatalf("Comments = %+v, want the two notified ones on this work", u.Comments)
	}
	if c := u.Comments[0]; c.ID != record.ID || c.Body != "record, corrected" || !c.Edited {
		t.Errorf("first = %+v, want the record as an edit with its current text", c)
	}
	if c := u.Comments[1]; c.ID != added.ID || c.Body != "do this instead" || c.Edited {
		t.Errorf("second = %+v, want the new comment, not an edit, with its current text", c)
	}
	settle(t, s, u, true)

	// Once its creation has been delivered, a further edit is an edit.
	if _, err := s.UpdateComment(ctx, added.ID, testAuthor, "final", true); err != nil {
		t.Fatal(err)
	}
	u, _ = claim(t, s, story.ID)
	if len(u.Comments) != 1 || !u.Comments[0].Edited || u.Comments[0].Body != "final" {
		t.Errorf("Comments = %+v, want one edit", u.Comments)
	}

	// An unchanged body saved with notify is not news.
	settle(t, s, u, true)
	if _, err := s.UpdateComment(ctx, added.ID, testAuthor, "final", true); err != nil {
		t.Fatal(err)
	}
	if hasPending(t, s, story.ID) {
		t.Error("a comment saved unchanged is pending")
	}
}

func TestPendingUpdates_DeliveredClaimIsForgotten(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	s.Update(ctx, story.ID, UpdateFields{Title: ptr("T")}, true)

	u, _ := claim(t, s, story.ID)
	if more := settle(t, s, u, true); more {
		t.Error("settle reported more after delivering everything")
	}
	if hasPending(t, s, story.ID) {
		t.Error("pending after a delivered claim")
	}
	if _, ok := claim(t, s, story.ID); ok {
		t.Error("claimed again after everything was delivered")
	}
}

func TestPendingUpdates_FailedDeliveryKeepsEverything(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	s.Update(ctx, story.ID, UpdateFields{Title: ptr("T")}, true)
	c, _ := s.AddComment(ctx, story.ID, testAuthor, "c", true)

	u, _ := claim(t, s, story.ID)
	if more := settle(t, s, u, false); !more {
		t.Error("settle of a failed delivery reported nothing more")
	}
	again, ok := claim(t, s, story.ID)
	if !ok || again.Title == nil || len(again.Comments) != 1 || again.Comments[0].ID != c.ID || again.Comments[0].Edited {
		t.Errorf("reclaim = %+v, %v; want the same updates", again, ok)
	}
}

func TestPendingUpdates_OneClaimAtATime(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	s.Update(ctx, story.ID, UpdateFields{Title: ptr("T1")}, true)

	first, _ := claim(t, s, story.ID)
	if hasPending(t, s, story.ID) {
		t.Error("pending while the only change is being delivered")
	}

	// A change made while the first notice is out is not in it, so it is
	// pending — but it is the first claim's settle that hands it on.
	s.Update(ctx, story.ID, UpdateFields{Body: ptr("B")}, true)
	if !hasPending(t, s, story.ID) {
		t.Error("a change made during a delivery is not pending")
	}
	if _, _, err := s.ClaimPendingUpdates(ctx, story.ID); !errors.Is(err, ErrUpdatesInFlight) {
		t.Fatalf("second claim while the first is in flight: err = %v, want ErrUpdatesInFlight", err)
	}

	if more := settle(t, s, first, true); !more {
		t.Error("settle did not report the change made while it was in flight")
	}
	second, ok := claim(t, s, story.ID)
	if !ok {
		t.Fatal("nothing to claim after the first delivery")
	}
	if second.Title != nil {
		t.Errorf("Title = %q, want none: the first delivery carried it", *second.Title)
	}
	if second.Body == nil || *second.Body != "B" {
		t.Errorf("Body = %v, want B", second.Body)
	}
}

func TestPendingUpdates_RetitledDuringDeliveryStaysPending(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	s.Update(ctx, story.ID, UpdateFields{Title: ptr("T1")}, true)

	first, _ := claim(t, s, story.ID)
	s.Update(ctx, story.ID, UpdateFields{Title: ptr("T2")}, true)
	settle(t, s, first, true)

	second, ok := claim(t, s, story.ID)
	if !ok || second.Title == nil || *second.Title != "T2" {
		t.Errorf("claim = %+v, %v; want the title changed during the first delivery", second, ok)
	}
}

func TestPendingUpdates_Persist(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s1, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	story := createStartedStory(t, s1, "S")
	s1.Update(ctx, story.ID, UpdateFields{Body: ptr("B")}, true)
	// A claim cut short by a restart was never settled: its updates are
	// delivered again rather than lost.
	claim(t, s1, story.ID)

	s2, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := claim(t, s2, story.ID)
	if !ok || u.Body == nil || *u.Body != "B" {
		t.Fatalf("after reload claim = %+v, %v; want the body", u, ok)
	}
	settle(t, s2, u, true)

	// The revision carries on from where it was, so a new change is not
	// mistaken for one already delivered.
	s2.Update(ctx, story.ID, UpdateFields{Title: ptr("T")}, true)
	s3, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	u, ok = claim(t, s3, story.ID)
	if !ok || u.Title == nil || u.Body != nil {
		t.Errorf("after second reload claim = %+v, %v; want only the title", u, ok)
	}
}

func TestPendingUpdates_DeleteForgets(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	task := createTask(t, s, story.ID, "T")
	s.AddComment(ctx, task.ID, testAuthor, "c", true)

	if err := s.Delete(ctx, story.ID); err != nil {
		t.Fatal(err)
	}
	if hasPending(t, s, task.ID) {
		t.Error("a deleted task still has pending updates")
	}
	if _, _, err := s.ClaimPendingUpdates(ctx, task.ID); err != ErrWorkNotFound {
		t.Errorf("claim on a deleted work: err = %v, want ErrWorkNotFound", err)
	}
}

// A claim settled twice must not end the claim taken after it, even one taken
// at the same revision.
func TestPendingUpdates_StaleSettleLeavesTheNextClaimOut(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	story := createStartedStory(t, s, "S")
	s.Update(ctx, story.ID, UpdateFields{Title: ptr("T")}, true)

	first, _ := claim(t, s, story.ID)
	settle(t, s, first, false)
	second, ok := claim(t, s, story.ID)
	if !ok {
		t.Fatal("nothing to claim after a failed delivery")
	}

	settle(t, s, first, true)
	if _, ok := claim(t, s, story.ID); ok {
		t.Error("a stale settle released the claim that replaced it")
	}
	// Nor may it drop what the live claim carries on its word: if the live
	// one fails, everything is still there.
	if more := settle(t, s, second, false); !more {
		t.Error("the stale settle dropped the updates the live claim carries")
	}
}
