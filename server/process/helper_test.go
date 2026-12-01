package process

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
)

func newHelperManager(t *testing.T) (*Manager, *session.FileStore) {
	t.Helper()
	store, err := session.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	m := NewManager(mockRegistry(&mockAgent{}), "", "/tmp", "", "", store, projection.FromReader(store), idleOnly(10*time.Minute))
	t.Cleanup(m.Shutdown)
	return m, store
}

func startCommitDraft(t *testing.T, m *Manager) *HelperRun {
	t.Helper()
	run, err := m.StartHelper(context.Background(), HelperSpec{
		HelperSpec: session.HelperSpec{For: session.HelperCommitDraft, AgentType: session.AgentTypeClaude, Model: "sonnet"},
		Prompt:     "Write a commit message for this diff.",
		ProfileID:  "work",
	})
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	return run
}

type historyEntry struct {
	Type        string             `json:"type"`
	Content     string             `json:"content"`
	Origin      string             `json:"origin"`
	Error       string             `json:"error"`
	Message     string             `json:"message"`
	AuthFailure *agent.AuthFailure `json:"auth_failure"`
}

func helperHistory(t *testing.T, store session.Store, sessionID string) []historyEntry {
	t.Helper()
	records, err := store.GetHistory(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	entries := make([]historyEntry, len(records))
	for i, r := range records {
		if err := json.Unmarshal(r, &entries[i]); err != nil {
			t.Fatalf("unmarshal %s: %v", r, err)
		}
	}
	return entries
}

func historyTypes(entries []historyEntry) []string {
	types := make([]string, len(entries))
	for i, e := range entries {
		types[i] = e.Type
	}
	return types
}

func getSession(t *testing.T, store session.Store, id string) session.SessionMeta {
	t.Helper()
	meta, found, err := store.Get(id)
	if err != nil || !found {
		t.Fatalf("get %s: found %v, err %v", id, found, err)
	}
	return meta
}

// A call is recorded as a helper session holding the prompt Pockode wrote, the
// CLI's answer and what it cost, with no process and nothing unread.
func TestHelperRun_RecordsAnAnsweredCall(t *testing.T) {
	m, store := newHelperManager(t)
	run := startCommitDraft(t, m)

	running := getSession(t, store, run.SessionID())
	if running.HelperFor != session.HelperCommitDraft || running.Title != "Commit message draft" ||
		running.Model != "sonnet" || !running.Started || running.Turn.Phase != session.PhaseRunning {
		t.Errorf("session while running = %+v", running)
	}

	run.Record(agent.TextEvent{Content: "Fix the thing"})
	run.Record(agent.DoneEvent{})
	cost := 0.01
	run.AddUsage(session.UsageReport{Added: session.TokenUsage{InputTokens: 100, OutputTokens: 5}, AddedCostUSD: &cost})
	run.End(nil)

	history := helperHistory(t, store, run.SessionID())
	want := []string{"message", "turn_started", "text", "done", "process_ended"}
	if got := historyTypes(history); !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v", got, want)
	}
	if history[0].Origin != string(agent.MessageOriginSystem) || history[0].Content != "Write a commit message for this diff." {
		t.Errorf("prompt record = %+v", history[0])
	}

	ended := getSession(t, store, run.SessionID())
	if ended.Turn.Phase != session.PhaseIdle || ended.Turn.LastOutcome != session.OutcomeCompleted {
		t.Errorf("turn = %+v, want idle and completed", ended.Turn)
	}
	if !ended.Activated || ended.Unread {
		t.Errorf("activated %v, unread %v; want activated and read", ended.Activated, ended.Unread)
	}
	if ended.Usage.InputTokens != 100 || ended.Usage.CostUSD == nil || *ended.Usage.CostUSD != cost {
		t.Errorf("usage = %+v", ended.Usage)
	}
	if m.HasProcess(run.SessionID()) {
		t.Error("a helper session has a process")
	}
}

// Every failed run says why in its history, once, and ends its turn the way
// the failure means.
func TestHelperRun_RecordsWhyACallFailed(t *testing.T) {
	cases := []struct {
		name string
		// cli is what the CLI printed before the run ended.
		cli         []agent.AgentEvent
		runErr      error
		wantTypes   []string
		wantOutcome session.TurnOutcome
		wantText    string
	}{
		{
			name:        "tool use",
			cli:         []agent.AgentEvent{agent.ToolCallEvent{ToolName: "Bash", ToolUseID: "t1", ToolInput: json.RawMessage(`{}`)}},
			runErr:      agent.ErrOneShotToolUse,
			wantTypes:   []string{"message", "turn_started", "tool_call", "error", "process_ended"},
			wantOutcome: session.OutcomeFailed,
			wantText:    agent.ErrOneShotToolUse.Error(),
		},
		{
			name:        "auth refusal",
			runErr:      &agent.OneShotAuthError{Agent: session.AgentTypeClaude, Message: "invalid api key"},
			wantTypes:   []string{"message", "turn_started", "error", "process_ended"},
			wantOutcome: session.OutcomeAuthFailed,
			wantText:    "claude is not signed in: invalid api key",
		},
		{
			name:        "exit without an answer",
			runErr:      &agent.OneShotFailedError{Message: "claude exited with status 1 without an answer: boom"},
			wantTypes:   []string{"message", "turn_started", "error", "process_ended"},
			wantOutcome: session.OutcomeFailed,
			wantText:    "claude exited with status 1 without an answer: boom",
		},
		{
			name:        "failure the CLI reported itself",
			cli:         []agent.AgentEvent{agent.ErrorEvent{Error: "overloaded"}},
			runErr:      &agent.OneShotFailedError{Message: "overloaded"},
			wantTypes:   []string{"message", "turn_started", "error", "process_ended"},
			wantOutcome: session.OutcomeFailed,
			wantText:    "overloaded",
		},
		{
			// An error result with an abort terminal_reason is parsed as an
			// interruption, which carries no reason of its own.
			name:        "failure the CLI ended as interrupted",
			cli:         []agent.AgentEvent{agent.InterruptedEvent{}},
			runErr:      &agent.OneShotFailedError{Message: "aborted by hook"},
			wantTypes:   []string{"message", "turn_started", "interrupted", "warning", "process_ended"},
			wantOutcome: session.OutcomeAborted,
			wantText:    "aborted by hook",
		},
		{
			name:        "cancelled",
			runErr:      fmt.Errorf("draft: %w", context.Canceled),
			wantTypes:   []string{"message", "turn_started", "warning", "process_ended"},
			wantOutcome: session.OutcomeAborted,
			wantText:    "The call was cancelled.",
		},
		{
			name:        "timed out",
			cli:         []agent.AgentEvent{agent.TextEvent{Content: "Fix"}},
			runErr:      context.DeadlineExceeded,
			wantTypes:   []string{"message", "turn_started", "text", "warning", "process_ended"},
			wantOutcome: session.OutcomeAborted,
			wantText:    "The call timed out.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, store := newHelperManager(t)
			run := startCommitDraft(t, m)
			for _, event := range c.cli {
				run.Record(event)
			}
			run.End(c.runErr)

			history := helperHistory(t, store, run.SessionID())
			if got := historyTypes(history); !slices.Equal(got, c.wantTypes) {
				t.Fatalf("history = %v, want %v", got, c.wantTypes)
			}
			explained := history[len(history)-2]
			if explained.Error+explained.Message != c.wantText {
				t.Errorf("explanation = %+v, want %q", explained, c.wantText)
			}
			if turn := getSession(t, store, run.SessionID()).Turn; turn.Phase != session.PhaseIdle || turn.LastOutcome != c.wantOutcome {
				t.Errorf("turn = %+v, want idle and %s", turn, c.wantOutcome)
			}
		})
	}
}

// An auth failure names the account the CLI ran as, as a session's does, so a
// client can offer to sign that account in.
func TestHelperRun_AuthFailureNamesTheAccount(t *testing.T) {
	m, store := newHelperManager(t)
	run := startCommitDraft(t, m)
	run.End(&agent.OneShotAuthError{Agent: session.AgentTypeClaude, Message: "expired"})

	history := helperHistory(t, store, run.SessionID())
	failure := history[len(history)-2].AuthFailure
	if failure == nil || failure.Agent != session.AgentTypeClaude || failure.ProfileID != "work" {
		t.Errorf("auth failure = %+v, want claude as profile work", failure)
	}
}

// A call that failed for its credentials after the CLI said it was done keeps
// the auth failure on the warning it gets, so the sign-in is still offered.
func TestHelperRun_AuthFailureAfterTheTurnEnded(t *testing.T) {
	m, store := newHelperManager(t)
	run := startCommitDraft(t, m)
	run.Record(agent.DoneEvent{})
	run.End(&agent.OneShotAuthError{Agent: session.AgentTypeClaude, Message: "expired"})

	history := helperHistory(t, store, run.SessionID())
	want := []string{"message", "turn_started", "done", "warning", "process_ended"}
	if got := historyTypes(history); !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v", got, want)
	}
	if failure := history[3].AuthFailure; failure == nil || failure.ProfileID != "work" {
		t.Errorf("auth failure = %+v, want it on the warning, as profile work", failure)
	}
	if turn := getSession(t, store, run.SessionID()).Turn; turn.LastOutcome != session.OutcomeCompleted {
		t.Errorf("turn = %+v, want it left completed", turn)
	}
}

// Whatever the reader hands over after End is dropped: written, it would open
// a turn after the run's process_ended that nothing would ever end.
func TestHelperRun_IgnoresEventsAfterEnd(t *testing.T) {
	m, store := newHelperManager(t)
	run := startCommitDraft(t, m)
	run.Record(agent.DoneEvent{})
	run.End(nil)
	run.Record(agent.TextEvent{Content: "late"})
	run.End(context.Canceled)

	want := []string{"message", "turn_started", "done", "process_ended"}
	if got := historyTypes(helperHistory(t, store, run.SessionID())); !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v", got, want)
	}
	if turn := getSession(t, store, run.SessionID()).Turn; turn.Open {
		t.Errorf("turn = %+v, want ended", turn)
	}
}

// A runner's recording becomes the feature's helper session: the engine and the
// account the run reported, the prompt it was handed.
func TestHelperRecorder_StartsTheFeaturesHelperSession(t *testing.T) {
	m, store := newHelperManager(t)
	recording, err := m.HelperRecorder(session.HelperCommitDraft).StartRecording(context.Background(), agent.OneShotRun{
		AgentType: session.AgentTypeClaude,
		ProfileID: "work",
		Prompt:    "Draft it.",
		Model:     "sonnet",
		Effort:    "high",
	})
	if err != nil {
		t.Fatalf("start recording: %v", err)
	}
	recording.End(&agent.OneShotAuthError{Agent: session.AgentTypeClaude, Message: "expired"})

	sessions, err := store.List()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v; want one", sessions, err)
	}
	meta := sessions[0]
	if meta.HelperFor != session.HelperCommitDraft || meta.AgentType != session.AgentTypeClaude || meta.Model != "sonnet" || meta.Effort != "high" {
		t.Errorf("session = %+v", meta)
	}
	history := helperHistory(t, store, meta.ID)
	if history[0].Content != "Draft it." {
		t.Errorf("prompt = %q", history[0].Content)
	}
	if failure := history[len(history)-2].AuthFailure; failure == nil || failure.ProfileID != "work" {
		t.Errorf("auth failure = %+v, want it to name profile work", failure)
	}
}

// A recording that cannot start is an error, never a nil recording handed on
// as if it were one.
func TestHelperRecorder_RefusalIsAnError(t *testing.T) {
	m, _ := newHelperManager(t)
	recording, err := m.HelperRecorder(session.HelperCommitDraft).StartRecording(context.Background(), agent.OneShotRun{
		AgentType: session.AgentTypeClaude,
		Model:     "gpt-5",
	})
	if err == nil || recording != nil {
		t.Fatalf("got %v, %v; want an error and no recording", recording, err)
	}
}
