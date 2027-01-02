package work

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// startReading is a starter that edits the work before and after the message's
// content is read, as a user's edit can land at any point of a start.
type startReading struct {
	before, after func()
	err           error
	got           OpeningContent
}

func (s *startReading) HandleWorkStart(ctx context.Context, _ Work, opening *Opening) error {
	s.before()
	content, err := opening.Read(ctx)
	if err != nil {
		return err
	}
	s.got = content
	s.after()
	return s.err
}

// Each edit made around a start reaches the agent exactly once: in the message
// when it was made before the message was built, in a notice after it when it
// was not — with nothing pending beforehand as much as with something.
func TestOpening_TellsEachEditAroundAStartOnce(t *testing.T) {
	for _, pendingBefore := range []bool{false, true} {
		f := newEngineFixture(t)
		refused := spyOnRefusedClaims(f)
		story := f.startedStory(t, "sess-1")
		if err := f.store.Stop(context.Background(), story.ID); err != nil {
			t.Fatal(err)
		}
		edit := func(body string) {
			if err := f.store.Update(context.Background(), story.ID, UpdateFields{Body: &body}, true); err != nil {
				t.Errorf("Update: %v", err)
			}
		}
		if pendingBefore {
			edit("while stopped")
		}

		starter := &startReading{
			before: func() { edit("before the message"); <-refused },
			after:  func() { edit("after the message"); <-refused },
		}
		ops := NewOperations(f.store, starter, f.engine, nil)
		if _, err := ops.StartWork(context.Background(), story.ID, nil); err != nil {
			t.Fatalf("StartWork: %v", err)
		}
		waitFor(t, func() bool { return f.sender.count() > 0 })
		f.drain()

		if got := starter.got; got.Body != "before the message" || got.Updates == nil || got.Updates.Body == nil {
			t.Errorf("the message was built from body %q, updates %+v", got.Body, got.Updates)
		}
		got := f.sender.contents()
		if len(got) != 1 || !strings.Contains(got[0], "after the message") || strings.Contains(got[0], "before the message") {
			t.Errorf("sent %q, want one notice of the later edit", got)
		}
		if f.pending(t, story.ID) {
			t.Error("a told change is still pending")
		}
	}
}

func TestOpening_AFailedStartKeepsAnEditItHadRead(t *testing.T) {
	f := newEngineFixture(t)
	story := f.startedStory(t, "sess-1")
	if err := f.store.Stop(context.Background(), story.ID); err != nil {
		t.Fatal(err)
	}
	starter := &startReading{
		before: func() {
			if err := f.store.Update(context.Background(), story.ID, UpdateFields{Body: ptr("edited")}, true); err != nil {
				t.Errorf("Update: %v", err)
			}
		},
		after: func() {},
		err:   errors.New("send failed"),
	}
	if _, err := NewOperations(f.store, starter, f.engine, nil).StartWork(context.Background(), story.ID, nil); err == nil {
		t.Fatal("StartWork succeeded with a failing starter")
	}
	f.drain()
	if !f.pending(t, story.ID) {
		t.Error("the edit the failed message carried was forgotten")
	}
}

// A notice left over from the previous run holds the claim; the message still
// carries the work as it is, and takes over what is pending once it can.
func TestOpening_ReadsTheWorkWhileANoticeHoldsTheClaim(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	story := createStory(t, store, "S")
	startWorkWithSession(t, store, story.ID, "sess-1")
	if err := store.Update(ctx, story.ID, UpdateFields{Body: ptr("edited")}, true); err != nil {
		t.Fatal(err)
	}
	notice, _, err := store.ClaimPendingUpdates(ctx, story.ID)
	if err != nil {
		t.Fatal(err)
	}

	opening := NewOpening(ctx, store, story.ID)
	content, err := opening.Read(ctx)
	if err != nil || content.Body != "edited" || content.Updates != nil {
		t.Fatalf("Read = %+v, %v; want the current body and no claimed updates", content, err)
	}

	if _, err := store.SettlePendingUpdates(ctx, notice, false); err != nil {
		t.Fatal(err)
	}
	if content, err = opening.Read(ctx); err != nil || content.Updates == nil || content.Updates.Body == nil {
		t.Fatalf("Read = %+v, %v; want the change the failed notice gave back", content, err)
	}
	if more := opening.Settle(ctx, true); more {
		t.Error("the delivered change is still pending")
	}
}

// rolelessProvider is a RoleProvider whose role has been deleted.
type rolelessProvider struct{}

func (rolelessProvider) GetSteps(string) ([]string, error) { return nil, errors.New("no such role") }
func (rolelessProvider) GetInstructions(string) (string, error) {
	return "", errors.New("no such role")
}

// The work is active by the time its reopen message is built, so a role that
// cannot be read must cost the agent a call, not the message.
func TestEngine_ReopenGoesOutWithoutAReadableRole(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider RoleProvider
		want     string
	}{
		{"readable", fixedSteps{"only"}, testInstructions},
		{"unreadable", rolelessProvider{}, "could not read its instructions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEngineFixture(t)
			f.engine.SetRoleProvider(tc.provider)
			story := f.startedStory(t, "sess-1")
			ops := NewOperations(f.store, nil, f.engine, nil)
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

			msg := f.sender.contents()[0]
			assertContains(t, msg, tc.want, "role instructions")
			if n := strings.Count(msg, "now also X"); n != 1 {
				t.Errorf("the changed description is told %d times, want once:\n%s", n, msg)
			}
			if f.pending(t, story.ID) {
				t.Error("the change the reopen carried is still pending")
			}
		})
	}
}

func TestEngine_NamesATasksStoryInItsFollowUps(t *testing.T) {
	f := newEngineFixture(t)
	story := createStory(t, f.store, "The parent's title")
	task := f.startedSubtask(t, story.ID, "T", "sess-1")
	notifiedComment(t, f.store, task.ID, "news")
	waitFor(t, func() bool { return f.sender.count() > 0 })
	f.drain()
	assertContains(t, f.sender.contents()[0], `the story "The parent's title"`, "story title")
}
