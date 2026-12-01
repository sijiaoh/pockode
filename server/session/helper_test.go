package session

import (
	"context"
	"errors"
	"testing"
)

// A helper session is born what it stays: named by its feature, on the agent,
// model and effort the call ran on, started, and still a helper after a restart.
func TestCreateHelper(t *testing.T) {
	store, dataDir := newReviewerTestStore(t)
	created, err := store.CreateHelper(context.Background(), "helper", HelperSpec{
		For: HelperCommitDraft, AgentType: AgentTypeClaude, Model: "sonnet", Effort: "low",
	})
	if err != nil {
		t.Fatalf("CreateHelper: %v", err)
	}

	reopened, err := NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, found, err := reopened.Get(created.ID)
	if err != nil || !found {
		t.Fatalf("Get after reopen: found %v, err %v", found, err)
	}
	if !got.IsHelper() || got.HelperFor != HelperCommitDraft || got.Title != "Commit message draft" ||
		got.Model != "sonnet" || got.Effort != "low" || got.Mode != ModeDefault || !got.Started || got.Unread {
		t.Errorf("helper = %+v", got)
	}

	other, err := store.CreateHelper(context.Background(), "other", HelperSpec{For: "something_new"})
	if err != nil {
		t.Fatalf("CreateHelper: %v", err)
	}
	if other.Title != "Helper" {
		t.Errorf("title of an untitled feature = %q, want the generic one", other.Title)
	}
}

func TestCreateHelper_RefusesWhatTheAgentCannotRun(t *testing.T) {
	store, _ := newReviewerTestStore(t)
	_, err := store.CreateHelper(context.Background(), "helper", HelperSpec{
		For: HelperCommitDraft, AgentType: AgentTypeClaude, Model: "no-such-model",
	})
	if !errors.Is(err, ErrModelNotAvailable) {
		t.Fatalf("err = %v, want ErrModelNotAvailable", err)
	}
	if sessions, _ := store.List(); len(sessions) != 0 {
		t.Errorf("sessions = %d, want none", len(sessions))
	}
}
