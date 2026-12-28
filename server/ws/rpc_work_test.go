package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/work"
	"github.com/sourcegraph/jsonrpc2"
)

// --- work.create ---

func TestHandler_WorkCreate_Story(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Build login page",
	})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result work.Work
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	if result.ID == "" {
		t.Error("expected non-empty ID")
	}
	if result.Type() != work.WorkTypeStory {
		t.Errorf("expected type story, got %s", result.Type())
	}
	if result.Title != "Build login page" {
		t.Errorf("expected title 'Build login page', got %q", result.Title)
	}
	if result.Status != work.StatusOpen {
		t.Errorf("expected status open, got %s", result.Status)
	}
	if result.AgentRoleID != env.testRoleID {
		t.Errorf("expected agent_role_id %q, got %q", env.testRoleID, result.AgentRoleID)
	}
}

// A task is created by its story's agent (MCP task_create); work.create is the
// human's door and makes stories only. Naming a story is refused rather than
// ignored: ignoring it would answer a request for a task with a new story.
// Only a schedule makes a job. work.create has no schedule_id to take, and a
// client that sends one anyway gets the story it asked for everything else of,
// never a job.
func TestHandler_WorkCreate_CannotMakeAJob(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.create", map[string]string{
		"schedule_id":   "sch1",
		"agent_role_id": env.testRoleID,
		"title":         "Sneaky run",
	})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	works, err := env.workStore.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(works) != 1 || works[0].ScheduleID != "" || works[0].Type() != work.WorkTypeStory {
		t.Errorf("works = %+v, want one story and no job", works)
	}
}

func TestHandler_WorkCreate_RefusesATask(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	story := createStory(t, env, "Parent story")

	resp := env.call("work.create", rpc.WorkCreateParams{
		StoryID:     story.ID,
		AgentRoleID: env.testRoleID,
		Title:       "Implement auth",
	})

	if resp.Error == nil {
		t.Fatal("work.create with a story_id was accepted, want a refusal")
	}
	if resp.Error.Code != jsonrpc2.CodeInvalidParams {
		t.Errorf("error code = %d, want %d", resp.Error.Code, jsonrpc2.CodeInvalidParams)
	}
	if !strings.Contains(resp.Error.Message, "task_create") {
		t.Errorf("error = %q, want it to name task_create", resp.Error.Message)
	}
	works, err := env.workStore.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(works) != 1 {
		t.Errorf("work count = %d, want only the story", len(works))
	}
}

// The create and start replies answer with the same shape the detail does, so
// the kind of the item a call just acted on is read the same way everywhere. A
// key that is merely present proves nothing: what the caller needs is the kind
// derived from the story_id the reply itself carries, which is why each case
// asserts the value and work.start covers both kinds (work.create only ever
// makes a story).
func TestHandler_WorkCreateAndStart_CarryTheDerivedType(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Feature X",
	})
	var story rpc.WorkDetailItem
	if err := json.Unmarshal(storyResp.Result, &story); err != nil {
		t.Fatalf("unmarshal story create result: %v", err)
	}
	if story.Type != work.WorkTypeStory {
		t.Errorf("work.create of a story: type = %q, want %q", story.Type, work.WorkTypeStory)
	}

	task := createTask(t, env, story.ID, "Implement backend")

	for _, tc := range []struct {
		name string
		id   string
		want work.WorkType
	}{
		{"story", story.ID, work.WorkTypeStory},
		{"task", task.ID, work.WorkTypeTask},
	} {
		resp := env.call("work.start", rpc.WorkStartParams{ID: tc.id})
		if resp.Error != nil {
			t.Fatalf("work.start %s: unexpected error: %s", tc.name, resp.Error.Message)
		}
		var started rpc.WorkDetailItem
		if err := json.Unmarshal(resp.Result, &started); err != nil {
			t.Fatalf("unmarshal %s start result: %v", tc.name, err)
		}
		if started.ID != tc.id {
			t.Errorf("work.start %s: id = %q, want %q", tc.name, started.ID, tc.id)
		}
		if started.Type != tc.want {
			t.Errorf("work.start %s: type = %q, want %q", tc.name, started.Type, tc.want)
		}
	}
}

func TestHandler_WorkCreate_EmptyTitle(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "",
	})

	if resp.Error == nil {
		t.Fatal("expected error for empty title")
	}
}

func TestHandler_WorkCreate_MissingAgentRoleID(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.create", rpc.WorkCreateParams{
		Title: "Story without role",
	})

	if resp.Error == nil {
		t.Fatal("expected error for missing agent_role_id")
	}
	if !strings.Contains(resp.Error.Message, "agent_role_id is required") {
		t.Errorf("expected 'agent_role_id is required' error, got %q", resp.Error.Message)
	}
}

func TestHandler_WorkCreate_InvalidAgentRoleID(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: "nonexistent-role-id",
		Title:       "Story with bad role",
	})

	if resp.Error == nil {
		t.Fatal("expected error for nonexistent agent role")
	}
	if !strings.Contains(resp.Error.Message, "agent role not found") {
		t.Errorf("expected 'agent role not found' error, got %q", resp.Error.Message)
	}
}

// work.create and work.update refuse a role that does not take the work's type
// as InvalidParams, so the client shows the reason instead of "internal error".
func TestHandler_Work_RefusesARoleOfTheWrongWorkType(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	resp := env.call("agent_role.create", map[string]any{"name": "Engineer", "work_type": "task"})
	if resp.Error != nil {
		t.Fatalf("create role: %s", resp.Error.Message)
	}
	var engineer agentrole.AgentRole
	if err := json.Unmarshal(resp.Result, &engineer); err != nil {
		t.Fatal(err)
	}
	storyResp := env.call("work.create", rpc.WorkCreateParams{AgentRoleID: env.testRoleID, Title: "S"})
	if storyResp.Error != nil {
		t.Fatalf("create story: %s", storyResp.Error.Message)
	}
	var story work.Work
	if err := json.Unmarshal(storyResp.Result, &story); err != nil {
		t.Fatal(err)
	}

	for method, params := range map[string]any{
		"work.create": rpc.WorkCreateParams{AgentRoleID: engineer.ID, Title: "S2"},
		"work.update": rpc.WorkUpdateParams{ID: story.ID, AgentRoleID: &engineer.ID},
	} {
		resp := env.call(method, params)
		if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
			t.Errorf("%s: error = %+v, want InvalidParams", method, resp.Error)
			continue
		}
		if !strings.Contains(resp.Error.Message, "only takes task work") {
			t.Errorf("%s: message = %q, want the reason", method, resp.Error.Message)
		}
	}
}

// --- work.update ---

func TestHandler_WorkUpdate_Title(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Create a story
	createResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Original title",
	})
	var created work.Work
	json.Unmarshal(createResp.Result, &created)

	// Update title
	newTitle := "Updated title"
	notify := true
	resp := env.call("work.update", rpc.WorkUpdateParams{
		ID:     created.ID,
		Title:  &newTitle,
		Notify: &notify,
	})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
}

func TestHandler_WorkUpdate_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	newTitle := "title"
	notify := true
	resp := env.call("work.update", rpc.WorkUpdateParams{
		ID:     "non-existent-id",
		Title:  &newTitle,
		Notify: &notify,
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "work not found") {
		t.Errorf("expected 'work not found' error, got %+v", resp)
	}
}

// --- work.delete ---

func TestHandler_WorkDelete(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Create a story
	createResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "To be deleted",
	})
	var created work.Work
	json.Unmarshal(createResp.Result, &created)

	// Delete it
	resp := env.call("work.delete", rpc.WorkDeleteParams{ID: created.ID})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
}

func TestHandler_WorkDelete_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.delete", rpc.WorkDeleteParams{ID: "non-existent-id"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "work not found") {
		t.Errorf("expected 'work not found' error, got %+v", resp)
	}
}

func TestHandler_WorkDelete_WithChildren(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Create story with a child task
	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Parent",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	task := createTask(t, env, story.ID, "Child task")

	// Cascade delete: parent and children should both be removed
	resp := env.call("work.delete", rpc.WorkDeleteParams{ID: story.ID})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	// Verify both are gone
	if _, found, _ := env.workStore.Get(story.ID); found {
		t.Error("expected story to be deleted")
	}
	if _, found, _ := env.workStore.Get(task.ID); found {
		t.Error("expected child task to be cascade-deleted")
	}
}

func TestHandler_WorkDelete_CascadesSessionDeletion(t *testing.T) {
	mock := &mockAgent{}
	env := newTestEnv(t, mock)

	// Create story → task, then start the task (which creates a session)
	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Parent story",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	task := createTask(t, env, story.ID, "Child task")

	startResp := env.call("work.start", rpc.WorkStartParams{ID: task.ID})
	var started work.Work
	json.Unmarshal(startResp.Result, &started)
	sessionID := started.SessionID
	if sessionID == "" {
		t.Fatal("expected non-empty session_id after start")
	}

	// Verify session exists before delete
	wt := env.getMainWorktree()
	defer env.worktreeManager.Release(wt)
	if _, found, _ := wt.SessionStore.Get(sessionID); !found {
		t.Fatal("expected session to exist before delete")
	}

	// Delete parent story — should cascade delete work items AND sessions
	resp := env.call("work.delete", rpc.WorkDeleteParams{ID: story.ID})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	// Verify session is also deleted
	if _, found, _ := wt.SessionStore.Get(sessionID); found {
		t.Error("expected session to be cascade-deleted with work")
	}
}

// --- work.start ---

func TestHandler_WorkStart(t *testing.T) {
	mock := &mockAgent{}
	env := newTestEnv(t, mock)

	// Create a story, then a task under it
	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Feature X",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	task := createTask(t, env, story.ID, "Implement backend")

	// Start the task
	resp := env.call("work.start", rpc.WorkStartParams{ID: task.ID})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result work.Work
	json.Unmarshal(resp.Result, &result)

	if result.Status != work.StatusActive {
		t.Errorf("expected status %s, got %s", work.StatusActive, result.Status)
	}
	if result.SessionID == "" {
		t.Error("expected non-empty session_id after start")
	}

	// Verify kickoff message references agent role ID (not inline prompt)
	msgs := mock.sentMessages()
	if len(msgs) == 0 {
		t.Fatal("expected at least one message sent to agent")
	}
	kickoff := msgs[0]
	if !strings.Contains(kickoff, "agent_role_get") {
		t.Errorf("expected agent_role_get reference in kickoff message, got %q", kickoff)
	}
}

func TestHandler_WorkStart_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.start", rpc.WorkStartParams{ID: "non-existent-id"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "work not found") {
		t.Errorf("expected 'work not found' error, got %+v", resp)
	}
}

func TestHandler_WorkStart_AlreadyActive(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Create and start a story
	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Story",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	// First start should succeed
	resp := env.call("work.start", rpc.WorkStartParams{ID: story.ID})
	if resp.Error != nil {
		t.Fatalf("first start failed: %s", resp.Error.Message)
	}

	// Second start should fail (already active)
	resp = env.call("work.start", rpc.WorkStartParams{ID: story.ID})
	if resp.Error == nil {
		t.Fatal("expected error for starting a work that is already active")
	}
}

func TestHandler_WorkStart_RollbackOnKickoffFailure(t *testing.T) {
	mock := &mockAgent{startErr: fmt.Errorf("agent unavailable")}
	env := newTestEnv(t, mock)

	// Create a task under a story
	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Feature X",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	task := createTask(t, env, story.ID, "Implement backend")

	// Start should fail (agent start error propagates through ChatClient.SendMessage)
	resp := env.call("work.start", rpc.WorkStartParams{ID: task.ID})
	if resp.Error == nil {
		t.Fatal("expected error when agent start fails")
	}
	if !strings.Contains(resp.Error.Message, "send kickoff message") {
		t.Errorf("expected kickoff failure message, got %q", resp.Error.Message)
	}

	// Verify rollback: work should be back to open with no session
	w, found, err := env.workStore.Get(task.ID)
	if err != nil || !found {
		t.Fatalf("failed to get work after rollback: err=%v, found=%v", err, found)
	}
	if w.Status != work.StatusOpen {
		t.Errorf("expected status open after rollback, got %s", w.Status)
	}
	if w.SessionID != "" {
		t.Errorf("expected empty session_id after rollback, got %q", w.SessionID)
	}
}

func TestHandler_WorkStart_RollbackAllowsRetry(t *testing.T) {
	mock := &mockAgent{startErr: fmt.Errorf("temporary error")}
	env := newTestEnv(t, mock)

	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Retry story",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	// First attempt fails
	resp := env.call("work.start", rpc.WorkStartParams{ID: story.ID})
	if resp.Error == nil {
		t.Fatal("expected error")
	}

	// Fix the agent and retry
	mock.startErr = nil
	resp = env.call("work.start", rpc.WorkStartParams{ID: story.ID})
	if resp.Error != nil {
		t.Fatalf("retry should succeed after rollback, got: %s", resp.Error.Message)
	}

	var result work.Work
	json.Unmarshal(resp.Result, &result)
	if result.Status != work.StatusActive {
		t.Errorf("expected status %s after retry, got %s", work.StatusActive, result.Status)
	}
}

func TestHandler_WorkStart_CapturesMainWorktree(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Main story",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	resp := env.call("work.start", rpc.WorkStartParams{ID: story.ID})
	if resp.Error != nil {
		t.Fatalf("start failed: %s", resp.Error.Message)
	}

	got, found, err := env.workStore.Get(story.ID)
	if err != nil || !found {
		t.Fatalf("get story: found=%v err=%v", found, err)
	}
	if got.Worktree != "" {
		t.Errorf("worktree = %q, want empty (main)", got.Worktree)
	}
}

func TestHandler_WorkStart_CapturesFrontendWorktree(t *testing.T) {
	dir := setupGitRepo(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0644)
	runGitIn(t, dir, "add", ".")
	runGitIn(t, dir, "commit", "-m", "initial")

	env := newWorkDirTestEnv(t, dir)

	if resp := env.call("worktree.create", rpc.WorktreeCreateParams{Name: "feature", Branch: "feature-branch"}); resp.Error != nil {
		t.Fatalf("worktree create failed: %s", resp.Error.Message)
	}
	if resp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: "feature"}); resp.Error != nil {
		t.Fatalf("worktree switch failed: %s", resp.Error.Message)
	}

	// A story started while the frontend sits on "feature" pins to it.
	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Feature story",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	if resp := env.call("work.start", rpc.WorkStartParams{ID: story.ID}); resp.Error != nil {
		t.Fatalf("start failed: %s", resp.Error.Message)
	}

	got, _, _ := env.workStore.Get(story.ID)
	if got.Worktree != "feature" {
		t.Errorf("story worktree = %q, want %q", got.Worktree, "feature")
	}

	// A child created under the started story inherits its worktree.
	task := createTask(t, env, story.ID, "Feature task")
	if task.Worktree != "feature" {
		t.Errorf("child worktree = %q, want inherited %q", task.Worktree, "feature")
	}
}

// A job runs where its schedule put it, not wherever the frontend happens to
// be when someone starts it by hand.
func TestHandler_WorkStart_JobKeepsItsWorktree(t *testing.T) {
	dir := setupGitRepo(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0644)
	runGitIn(t, dir, "add", ".")
	runGitIn(t, dir, "commit", "-m", "initial")

	env := newWorkDirTestEnv(t, dir)

	if resp := env.call("worktree.create", rpc.WorktreeCreateParams{Name: "feature", Branch: "feature-branch"}); resp.Error != nil {
		t.Fatalf("worktree create failed: %s", resp.Error.Message)
	}
	if resp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: "feature"}); resp.Error != nil {
		t.Fatalf("worktree switch failed: %s", resp.Error.Message)
	}

	job, err := env.workStore.CreateJob(context.Background(), work.Work{
		ScheduleID:  "sch1",
		AgentRoleID: env.testRoleID,
		Title:       "Nightly run",
	})
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if resp := env.call("work.start", rpc.WorkStartParams{ID: job.ID}); resp.Error != nil {
		t.Fatalf("start failed: %s", resp.Error.Message)
	}

	got, _, _ := env.workStore.Get(job.ID)
	if got.Worktree != "" {
		t.Errorf("job worktree = %q, want the schedule's (main)", got.Worktree)
	}
	if got.Status != work.StatusActive {
		t.Errorf("job status = %q, want active", got.Status)
	}
}

func TestHandler_WorkStart_WorktreeImmutableOnRestart(t *testing.T) {
	dir := setupGitRepo(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0644)
	runGitIn(t, dir, "add", ".")
	runGitIn(t, dir, "commit", "-m", "initial")

	env := newWorkDirTestEnv(t, dir)

	if resp := env.call("worktree.create", rpc.WorktreeCreateParams{Name: "feature", Branch: "feature-branch"}); resp.Error != nil {
		t.Fatalf("worktree create failed: %s", resp.Error.Message)
	}
	if resp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: "feature"}); resp.Error != nil {
		t.Fatalf("worktree switch failed: %s", resp.Error.Message)
	}

	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Feature story",
	})
	var story work.Work
	json.Unmarshal(storyResp.Result, &story)

	if resp := env.call("work.start", rpc.WorkStartParams{ID: story.ID}); resp.Error != nil {
		t.Fatalf("start failed: %s", resp.Error.Message)
	}

	// Stop, switch the frontend back to main, and restart. The work keeps its
	// original worktree — it is not re-captured.
	if resp := env.call("work.stop", rpc.WorkStopParams{ID: story.ID}); resp.Error != nil {
		t.Fatalf("stop failed: %s", resp.Error.Message)
	}
	if resp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: ""}); resp.Error != nil {
		t.Fatalf("switch to main failed: %s", resp.Error.Message)
	}
	if resp := env.call("work.start", rpc.WorkStartParams{ID: story.ID}); resp.Error != nil {
		t.Fatalf("restart failed: %s", resp.Error.Message)
	}

	got, _, _ := env.workStore.Get(story.ID)
	if got.Worktree != "feature" {
		t.Errorf("worktree = %q, want unchanged %q after restart from main", got.Worktree, "feature")
	}
}

// --- work.list.subscribe ---

func TestHandler_WorkListSubscribe_Empty(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("work.list.subscribe", rpc.SubscribeParams{ID: env.nextSubID()})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.WorkListSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	if len(result.Items) != 0 {
		t.Errorf("expected 0 items, got %d", len(result.Items))
	}
}

func TestHandler_WorkListSubscribe_WithItems(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Create some work items
	env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Story A",
	})
	env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Story B",
	})

	resp := env.call("work.list.subscribe", rpc.SubscribeParams{ID: env.nextSubID()})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.WorkListSubscribeResult
	json.Unmarshal(resp.Result, &result)

	if len(result.Items) != 2 {
		t.Errorf("expected 2 items, got %d", len(result.Items))
	}
}

// The detail's activity is derived, like its usage, so it rides on the result
// rather than on the work item — and the reply is where a client gets its first
// value. Sending the zero value here would leave the page reading Idle until the
// first notification moved it.
func TestHandler_WorkDetailSubscribe_CarriesTheActivity(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	workID, _ := startWorkWaiting(t, env, work.WaitChild)

	resp := env.call("work.detail.subscribe", rpc.WorkDetailSubscribeParams{
		ID:     "watch-1",
		WorkID: workID,
	})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.WorkDetailSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.Activity != work.ActivityWaitingChildren {
		t.Errorf("activity = %q, want %q", result.Activity, work.ActivityWaitingChildren)
	}
}

// The detail's `type` is derived by rpc.NewWorkDetailItem, and the rpc package
// asserts that derivation. What it cannot assert is that this reply goes through
// it: a WorkDetailItem built as a struct literal here compiles and marshals, and
// leaves `type` empty — which the detail page reads as "not a story", so a story
// loses its Tasks section with nothing red.
//
// Both kinds, because an empty value is wrong for one of them whichever way a
// mistake falls.
func TestHandler_WorkDetailSubscribe_CarriesTheDerivedType(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "A story",
	})
	var story work.Work
	if err := json.Unmarshal(storyResp.Result, &story); err != nil {
		t.Fatalf("unmarshal story: %v", err)
	}
	task := createTask(t, env, story.ID, "A task")

	for _, tc := range []struct {
		name   string
		workID string
		want   work.WorkType
	}{
		{"story", story.ID, work.WorkTypeStory},
		{"task", task.ID, work.WorkTypeTask},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := env.call("work.detail.subscribe", rpc.WorkDetailSubscribeParams{
				ID:     "watch-" + tc.name,
				WorkID: tc.workID,
			})
			if resp.Error != nil {
				t.Fatalf("unexpected error: %s", resp.Error.Message)
			}
			var result rpc.WorkDetailSubscribeResult
			if err := json.Unmarshal(resp.Result, &result); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if result.Work.Type != tc.want {
				t.Errorf("detail type = %q, want %q", result.Work.Type, tc.want)
			}
		})
	}
}

// The same value on the row, which is the one a client cannot compute itself:
// the list spans worktrees and it holds the turn state of at most one.
func TestHandler_WorkListSubscribe_CarriesTheActivity(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	workID, _ := startWorkWaiting(t, env, work.WaitChild)

	resp := env.call("work.list.subscribe", rpc.SubscribeParams{ID: "watch-2"})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.WorkListSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var row *rpc.WorkListItem
	for i := range result.Items {
		if result.Items[i].ID == workID {
			row = &result.Items[i]
		}
	}
	if row == nil {
		t.Fatalf("work %s is not in the list", workID)
	}
	if row.Activity != work.ActivityWaitingChildren || row.Wait != work.WaitChild {
		t.Errorf("row activity/wait = %q/%q, want %q/%q",
			row.Activity, row.Wait, work.ActivityWaitingChildren, work.WaitChild)
	}
}

// A work that has left active has no lease on its session's process. The rule
// is hung on the transition rather than on the command, and these two are the
// user-visible halves of it: Stop ends the process now, and the session stays
// behind for the restart.
func TestHandler_WorkStop_EndsTheProcessAndKeepsTheSession(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	workID, sessionID := startWorkWaiting(t, env, work.WaitNone)

	wt := env.getMainWorktree()
	defer env.worktreeManager.Release(wt)
	if !wt.ProcessManager.HasProcess(sessionID) {
		t.Fatal("expected a process after start")
	}

	if resp := env.call("work.stop", rpc.WorkStopParams{ID: workID}); resp.Error != nil {
		t.Fatalf("stop failed: %s", resp.Error.Message)
	}

	waitForCleanup(func() bool { return !wt.ProcessManager.HasProcess(sessionID) })
	if wt.ProcessManager.HasProcess(sessionID) {
		t.Error("the process outlived the work that was holding it")
	}
	// The session and its transcript stay: that is what makes Restart resume
	// rather than start over.
	if _, found, _ := wt.SessionStore.Get(sessionID); !found {
		t.Error("stopping a work deleted its session; only its process should end")
	}
}

func subscribeWorkDetail(t *testing.T, env *testEnv, workID string) rpc.WorkDetailSubscribeResult {
	t.Helper()
	resp := env.call("work.detail.subscribe", rpc.WorkDetailSubscribeParams{ID: env.nextSubID(), WorkID: workID})
	if resp.Error != nil {
		t.Fatalf("work.detail.subscribe: %s", resp.Error.Message)
	}
	var result rpc.WorkDetailSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return result
}

// A job's page names the schedule it is a run of, and stops naming it once the
// schedule is gone; nothing else is a run of anything.
func TestHandler_WorkDetailSubscribe_NamesAJobsSchedule(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	sched := createSchedule(t, env, rpc.ScheduleCreateParams{Title: "Nightly report"})
	run := runSchedule(t, env, sched.ID)

	got := subscribeWorkDetail(t, env, run.ID).Schedule
	if got == nil || got.ID != sched.ID || got.Title != "Nightly report" {
		t.Errorf("schedule = %+v, want the run's schedule by id and title", got)
	}

	if resp := env.call("schedule.delete", rpc.ScheduleDeleteParams{ID: sched.ID}); resp.Error != nil {
		t.Fatalf("schedule.delete: %s", resp.Error.Message)
	}
	if got := subscribeWorkDetail(t, env, run.ID).Schedule; got != nil {
		t.Errorf("schedule after its delete = %+v, want none", got)
	}

	story := createStory(t, env, "A story")
	if got := subscribeWorkDetail(t, env, story.ID).Schedule; got != nil {
		t.Errorf("a story's schedule = %+v, want none", got)
	}
}

// work.start on a job is the schedule's run rule, not only the scheduler's: an
// older run is refused while another is active, as Run now is, and the message
// is the user's to read.
func TestHandler_WorkStart_RefusesAJobWhileAnotherRunIsActive(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	sched := createSchedule(t, env, rpc.ScheduleCreateParams{})
	older := runSchedule(t, env, sched.ID)
	if resp := env.call("work.stop", rpc.WorkStopParams{ID: older.ID}); resp.Error != nil {
		t.Fatalf("work.stop: %s", resp.Error.Message)
	}
	latest := runSchedule(t, env, sched.ID)

	resp := env.call("work.start", rpc.WorkStartParams{ID: older.ID})
	if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams || !strings.Contains(resp.Error.Message, "still active") {
		t.Fatalf("work.start: error = %+v, want InvalidParams saying a run is still active", resp.Error)
	}

	if resp := env.call("work.stop", rpc.WorkStopParams{ID: latest.ID}); resp.Error != nil {
		t.Fatalf("work.stop: %s", resp.Error.Message)
	}
	if resp := env.call("work.start", rpc.WorkStartParams{ID: older.ID}); resp.Error != nil {
		t.Fatalf("work.start once nothing else runs: %s", resp.Error.Message)
	}
	if got, _, _ := env.scheduleStore.Get(sched.ID); got.LastRunWorkID != older.ID {
		t.Errorf("last_run_work_id = %q, want the restarted run %q", got.LastRunWorkID, older.ID)
	}
}

// Whether a person's title or body edit is news for the agent is the person's
// choice, never a default: the server cannot tell a typo from an instruction.
func TestHandler_WorkUpdate_RequiresNotify(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	createResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Original title",
	})
	var created work.Work
	json.Unmarshal(createResp.Result, &created)

	text := "changed"
	for name, params := range map[string]rpc.WorkUpdateParams{
		"title": {ID: created.ID, Title: &text},
		"body":  {ID: created.ID, Body: &text},
	} {
		resp := env.call("work.update", params)
		if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
			t.Errorf("%s without notify: error = %+v, want invalid params", name, resp.Error)
		}
	}

	got, _, err := env.workStore.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Original title" || got.Body != "" {
		t.Errorf("refused update was applied: %+v", got)
	}
}

// Whether an update reaches the agent is what the caller asked for with notify.
//
// Read off what the agent is sent, not off the store's pending state: the
// engine claims a notified change on a goroutine of its own, so whether it is
// still pending when the reply arrives is a matter of scheduling.
func TestHandler_WorkUpdate_Notify(t *testing.T) {
	for _, notify := range []bool{true, false} {
		t.Run(fmt.Sprintf("notify=%v", notify), func(t *testing.T) {
			env := newTestEnv(t, &mockAgent{})
			// The environment leaves this out, and without it the engine can
			// reach no agent.
			env.handler.workEngine.SetSenderResolver(env.worktreeManager)
			// Waiting, so that the mock's ended turns are not nudged.
			workID, sessionID := startWorkWaiting(t, env, work.WaitChild)

			update := func(params rpc.WorkUpdateParams) {
				t.Helper()
				params.ID = workID
				if resp := env.call("work.update", params); resp.Error != nil {
					t.Fatalf("unexpected error: %s", resp.Error.Message)
				}
			}
			told := func(text string) (n int) {
				for _, msg := range env.mock.sentMessagesFor(sessionID) {
					if strings.Contains(msg, text) {
						n++
					}
				}
				return n
			}

			body := "Changed requirement"
			update(rpc.WorkUpdateParams{Body: &body, Notify: &notify})
			// A second, always notified change decides "not told": a delivery
			// carries everything pending, so once this one has arrived the body
			// has too, or never will.
			title, always := "Changed title", true
			update(rpc.WorkUpdateParams{Title: &title, Notify: &always})

			deadline := time.Now().Add(opTimeout)
			for told(title) == 0 {
				if time.Now().After(deadline) {
					t.Fatalf("the agent was never told of the title; sent %q", env.mock.sentMessagesFor(sessionID))
				}
				time.Sleep(5 * time.Millisecond)
			}

			want := 0
			if notify {
				want = 1
			}
			if got := told(body); got != want {
				t.Errorf("agent told of the body %d times, want %d; sent %q", got, want, env.mock.sentMessagesFor(sessionID))
			}
		})
	}
}
