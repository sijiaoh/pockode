package work

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

func assertContains(t *testing.T, msg, substr, label string) {
	t.Helper()
	if !strings.Contains(msg, substr) {
		t.Errorf("expected %s (%q) in message:\n%s", label, substr, msg)
	}
}

func TestBuildKickoffMessage_Task(t *testing.T) {
	w := Work{
		ID:          "task-1",
		StoryID:     "story-1",
		AgentRoleID: testRoleID,
		Title:       "Fix the bug",
	}

	msg := BuildKickoffMessage(w)

	assertContains(t, msg, testRoleID, "agent role ID")
	assertContains(t, msg, "agent_role_get", "agent_role_get instruction")
	assertContains(t, msg, "Fix the bug", "task title")
	assertContains(t, msg, "task-1", "work ID")
	assertContains(t, msg, "agent role", "agent-role-driven lifecycle instruction")
	assertContains(t, msg, "`step_done` with ID task-1", "step_done instruction")
	assertContains(t, msg, "Ask with `question_post`", "how to reach the user")
	// When and how to ask is agent.Guidance and question_post's
	// description, which every session gets; the lifecycle rules keep only what
	// Pockode does around a question.
	if strings.Contains(msg, "only way to ask") || strings.Contains(msg, "ask-the-user tool") {
		t.Error("task message repeats the asking guidance")
	}

	if strings.Contains(msg, "COORDINATOR") {
		t.Error("task message should not contain story coordination rules")
	}
	// A task has no tasks, so the tool it would wait on is not offered to it.
	if strings.Contains(msg, "story_wait") {
		t.Error("task message should not mention story_wait")
	}
}

func TestBuildKickoffMessage_Story(t *testing.T) {
	w := Work{
		ID:          "story-1",
		AgentRoleID: testRoleID,
		Title:       "Big feature",
	}

	msg := BuildKickoffMessage(w)

	assertContains(t, msg, "Big feature", "story title")
	assertContains(t, msg, "`story_wait` with ID story-1", "story_wait instruction")
	assertContains(t, msg, "`step_done` with ID story-1", "step_done instruction")
	assertContains(t, msg, "rejects a `step_done` that would close a story with active subtasks",
		"the rule that a story waits for its tasks instead of closing over them")
}

// The lifecycle section is the *other* place a rule can be read before it is
// hit, and unlike a tool description it rides on every message, including the
// ones that land in a conversation with no memory of this work. The two
// subtask refusals are complementary, so naming one without the other is worse
// than naming neither: it tells a story to wait for its tasks a line above the
// only sentence that would have said when it may not.
func TestLifecycleRules_AnnounceBothSubtaskRefusals(t *testing.T) {
	msg := BuildKickoffMessage(Work{
		ID: "s1", AgentRoleID: testRoleID, Title: "S",
	})

	assertContains(t, msg, "rejects a `step_done` that would close a story with active subtasks",
		"the step_done refusal")
	assertContains(t, msg, "rejects a `story_wait` when none of them is running",
		"the story_wait refusal")
}

// The coordinator rules are the half of a story prompt that is not in the
// lifecycle section, and they reached no story at all while they were built from
// a package-level var (see storyBehaviorRules). Asserting the text itself is
// what makes that a failure rather than a comparison against "".
func TestBuildKickoffMessage_StoryCarriesTheCoordinatorRules(t *testing.T) {
	msg := BuildKickoffMessage(Work{
		ID: "s1", AgentRoleID: testRoleID, Title: "S",
	})

	assertContains(t, msg, "You are a COORDINATOR for this story", "coordinator opening")
	assertContains(t, msg, "using task_create, with story_id set to this story's ID", "task breakdown instruction")
	assertContains(t, msg, "Start the tasks you created with task_start, then wait for them with story_wait",
		"how the tasks are run")
	assertContains(t, msg, "Do NOT call step_done on your tasks", "task lifecycle rule")
}

// Every number the lifecycle section quotes at the agent is a promise about what
// the server does, so each is read from the constant that governs it.
func TestLifecycleRules_QuoteTheLimitsTheServerActuallyKeeps(t *testing.T) {
	msg := BuildKickoffMessage(Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"})

	assertContains(t, msg, "after "+strconv.Itoa(DefaultMaxNudges)+" of those in a row", "the nudge allowance")
}

// The one thing about asking that an agent can only learn from the prompt,
// because it is about the work and not the tool: ending a turn with a posted
// question outstanding is not the accident an ordinary quiet ending is.
func TestLifecycleRules_SendLongWaitsToQuestionPost(t *testing.T) {
	msg := BuildKickoffMessage(Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"})

	assertContains(t, msg, "question_post", "how to ask")
	assertContains(t, msg, "does not nudge you and does not spend your allowance",
		"that a posted question makes an ending unsurprising")
}

func TestBuildKickoffMessage_RoleRefComesFirst(t *testing.T) {
	msg := BuildKickoffMessage(Work{
		ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T",
	})

	roleIdx := strings.Index(msg, testRoleID)
	workIdx := strings.Index(msg, "You are working on")
	if roleIdx < 0 || workIdx < 0 || roleIdx >= workIdx {
		t.Error("role reference should appear before work context")
	}
}

func TestBuildAutoContinuationMessage_ContainsBaseAndNudge(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w     Work
		nudge string
	}{
		{
			"task",
			Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"},
			"Your last turn ended without moving this task along",
		},
		{
			"story",
			Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"},
			"Your last turn ended without moving this story along",
		},
		{
			"job",
			Work{ID: "j1", ScheduleID: "sched-1", AgentRoleID: testRoleID, Title: "J"},
			"Your last turn ended without moving this job along",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := buildBase(tc.w)
			cont := BuildAutoContinuationMessage(tc.w)

			if !strings.Contains(cont, base) {
				t.Error("auto-continuation should contain the full base")
			}
			assertContains(t, cont, tc.nudge, "nudge")
		})
	}
}

func TestBuildKickoffMessage_TaskReportsViaComment(t *testing.T) {
	w := Work{
		ID:          "task-1",
		StoryID:     "story-1",
		AgentRoleID: testRoleID,
		Title:       "Fix bug",
	}

	msg := BuildKickoffMessage(w)

	assertContains(t, msg, "work_comment_add with work_id story-1", "where to report")
	assertContains(t, msg, "`step_done` with ID task-1", "step_done instruction")
}

// A task reads its story's comments when it is set going and is notified of
// anything new after that, so only the opening messages send it to read them.
// Which story it belongs to and how to report there is in every message: any of
// them can land in a conversation with no memory of the task.
func TestTaskMessages_SendItToReadTheStorysCommentsOnlyWhenSetGoing(t *testing.T) {
	const read = "work_comment_list with work_id story-1"
	task := Work{ID: "task-1", StoryID: "story-1", AgentRoleID: testRoleID, Title: "T"}
	steps := []string{"Do A", "Do B"}
	updates := PendingUpdates{Title: ptr("Renamed")}

	for _, tc := range []struct {
		name  string
		msg   string
		reads bool
	}{
		{"kickoff", BuildKickoffMessageWithSteps(task, nil, 0, nil), true},
		{"kickoff with steps", BuildKickoffMessageWithSteps(task, steps, 0, nil), true},
		{"restart", BuildRestartMessage(task, nil), true},
		{"reopen", BuildReopenMessage(task, nil), true},
		{"step_advance", BuildStepAdvanceMessage(task, "Do B", 2, 2), false},
		{"auto_continue", BuildAutoContinuationMessage(task), false},
		{"auto_continue with steps", BuildAutoContinuationMessageWithSteps(task, steps, 0), false},
		{"work_updated", BuildWorkUpdatedMessage(task, updates), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Contains(tc.msg, read); got != tc.reads {
				t.Errorf("tells the task to read its story's comments = %v, want %v", got, tc.reads)
			}
			assertContains(t, tc.msg, "belongs to a story (ID: story-1)", "which story the task belongs to")
			assertContains(t, tc.msg, "work_comment_add with work_id story-1", "where to report")
		})
	}
}

// A job does the work itself and has nobody above it, so its kickoff tells it
// so and carries none of what a story or a task is told about the other.
func TestBuildKickoffMessage_Job(t *testing.T) {
	w := Work{
		ID:          "job-1",
		ScheduleID:  "sched-1",
		AgentRoleID: testRoleID,
		Title:       "Nightly report",
	}

	msg := BuildKickoffMessage(w)

	assertContains(t, msg, "Nightly report", "job title")
	assertContains(t, msg, "This work is a job", "job rules")
	assertContains(t, msg, "Do the work it asks for yourself", "that a job does the work itself")
	assertContains(t, msg, "`step_done` with ID job-1", "step_done instruction")
	for _, wrong := range []string{"COORDINATOR", "work_comment_list with work_id", "work_comment_add with work_id"} {
		if strings.Contains(msg, wrong) {
			t.Errorf("job message says %q", wrong)
		}
	}
}

func TestBuildRestartMessage_ContainsBaseAndNudge(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w     Work
		nudge string
	}{
		{
			"task",
			Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"},
			"Your task was stopped and is now being restarted",
		},
		{
			"story",
			Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"},
			"Your story was stopped and is now being restarted",
		},
		{
			"job",
			Work{ID: "j1", ScheduleID: "sched-1", AgentRoleID: testRoleID, Title: "J"},
			"Your job was stopped and is now being restarted",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := BuildKickoffMessage(tc.w)
			restart := BuildRestartMessage(tc.w, nil)

			if !strings.Contains(restart, base) {
				t.Error("restart message should contain the full kickoff base")
			}
			assertContains(t, restart, tc.nudge, "nudge")
		})
	}
}

func TestFormatStepSection(t *testing.T) {
	tests := []struct {
		name     string
		steps    []string
		index    int
		wantNil  bool
		contains []string
	}{
		{
			name:    "empty steps",
			steps:   []string{},
			index:   0,
			wantNil: true,
		},
		{
			name:    "negative index",
			steps:   []string{"Step 1"},
			index:   -1,
			wantNil: true,
		},
		{
			name:    "index out of bounds",
			steps:   []string{"Step 1"},
			index:   1,
			wantNil: true,
		},
		{
			name:     "first step of three",
			steps:    []string{"Do A", "Do B", "Do C"},
			index:    0,
			contains: []string{"## Current Step", "Step 1 of 3", "Do A"},
		},
		{
			name:     "second step of three",
			steps:    []string{"Do A", "Do B", "Do C"},
			index:    1,
			contains: []string{"Step 2 of 3", "Do B"},
		},
		{
			name:     "last step of three",
			steps:    []string{"Do A", "Do B", "Do C"},
			index:    2,
			contains: []string{"Step 3 of 3", "Do C"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := formatStepSection("test-work-id", tc.steps, tc.index)
			if tc.wantNil {
				if result != "" {
					t.Errorf("expected empty string, got %q", result)
				}
				return
			}
			for _, s := range tc.contains {
				assertContains(t, result, s, s)
			}
		})
	}
}

func TestBuildKickoffMessageWithSteps_NoSteps(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}

	msgWithoutSteps := BuildKickoffMessage(w)
	msgWithEmptySteps := BuildKickoffMessageWithSteps(w, []string{}, 0, nil)

	if msgWithoutSteps != msgWithEmptySteps {
		t.Error("empty steps should produce same message as no steps")
	}
}

func TestBuildKickoffMessageWithSteps_WithSteps(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}
	steps := []string{"Implement feature", "Write tests", "Update docs"}

	msg := BuildKickoffMessageWithSteps(w, steps, 0, nil)

	// Should contain base message
	base := BuildKickoffMessage(w)
	if !strings.Contains(msg, base) {
		t.Error("message should contain base kickoff")
	}

	// Should contain step info
	assertContains(t, msg, "## Current Step", "step header")
	assertContains(t, msg, "Step 1 of 3", "step number")
	assertContains(t, msg, "Implement feature", "step content")
}

func TestBuildStepAdvanceMessage_Format(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}

	msg := BuildStepAdvanceMessage(w, "Write tests", 2, 3)

	// Should contain base message
	base := buildBase(w)
	if !strings.Contains(msg, base) {
		t.Error("message should contain the base")
	}

	// Should contain completion notice and new step
	assertContains(t, msg, "Step 1 of 3 completed", "completion notice")
	assertContains(t, msg, "## Current Step", "step header")
	assertContains(t, msg, "Step 2 of 3", "new step number")
	assertContains(t, msg, "Write tests", "step content")
}

func TestBuildAutoContinuationMessageWithSteps_NoSteps(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}

	msgWithoutSteps := BuildAutoContinuationMessage(w)
	msgWithEmptySteps := BuildAutoContinuationMessageWithSteps(w, []string{}, 0)

	if msgWithoutSteps != msgWithEmptySteps {
		t.Error("empty steps should produce same message as no steps")
	}
}

func TestBuildAutoContinuationMessageWithSteps_WithSteps(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T", CurrentStep: 1}
	steps := []string{"Implement feature", "Write tests", "Update docs"}

	msg := BuildAutoContinuationMessageWithSteps(w, steps, w.CurrentStep)

	// Should contain base message
	base := buildBase(w)
	if !strings.Contains(msg, base) {
		t.Error("message should contain the base")
	}

	// Should contain step info and step completion check prompt
	assertContains(t, msg, "## Current Step", "step header")
	assertContains(t, msg, "Step 2 of 3", "step number")
	assertContains(t, msg, "Write tests", "step content")
	assertContains(t, msg, "ended on step 2 of 3", "step context")
	assertContains(t, msg, "If YES and this is NOT the last step: Call step_done", "step_done instruction")
	assertContains(t, msg, "If YES and this IS the last step: Call step_done", "step_done instruction")
	assertContains(t, msg, "If NO: Continue working", "no instruction")
}

func TestBuildAutoContinuationMessageWithSteps_Story(t *testing.T) {
	w := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	steps := []string{"Step 1", "Step 2"}

	msg := BuildAutoContinuationMessageWithSteps(w, steps, 0)

	assertContains(t, msg, "## Current Step", "step header")
	assertContains(t, msg, "Step 1 of 2", "step number")
	assertContains(t, msg, "ended on step 1 of 2", "step context")
	assertContains(t, msg, "Call story_wait with ID s1", "how a story waits for its tasks")
}

func TestBuildAutoContinuationMessageWithSteps_InvalidIndex(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}
	steps := []string{"Step 1", "Step 2"}

	// Invalid index should fall back to standard message
	for _, idx := range []int{-1, 2, 100} {
		msg := BuildAutoContinuationMessageWithSteps(w, steps, idx)
		expected := BuildAutoContinuationMessage(w)
		if msg != expected {
			t.Errorf("index %d should fall back to standard message", idx)
		}
	}
}

func TestBuildReopenMessage_ContainsBaseAndNudge(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w     Work
		nudge string
	}{
		{
			"task",
			Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"},
			"This task has been reopened",
		},
		{
			"story",
			Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"},
			"This story has been reopened",
		},
		{
			"job",
			Work{ID: "j1", ScheduleID: "sched-1", AgentRoleID: testRoleID, Title: "J"},
			"This job has been reopened",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := BuildKickoffMessage(tc.w)
			reopen := BuildReopenMessage(tc.w, nil)

			if !strings.Contains(reopen, base) {
				t.Error("reopen message should contain the full kickoff base")
			}
			assertContains(t, reopen, tc.nudge, "nudge")
		})
	}
}

// Every message the engine sends carries the lifecycle section, and none of them
// may carry the vocabulary it replaced: an agent told its work is "in_progress"
// will go looking for a status the store cannot produce, and one told to call
// work_create is answered with "unknown tool" instead of doing the work. Checked
// over every send site rather than over prompts.yaml, because a stale word can
// just as easily be appended in Go.
func TestEverySystemMessage_SpeaksTheCurrentVocabulary(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	task := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}
	job := Work{ID: "j1", ScheduleID: "sched-1", AgentRoleID: testRoleID, Title: "J"}
	steps := []string{"Do A", "Do B"}

	messages := map[string]string{}
	for _, w := range []Work{story, task, job} {
		prefix := string(w.Type())
		messages[prefix+" kickoff"] = BuildKickoffMessageWithSteps(w, steps, 0, nil)
		messages[prefix+" restart"] = BuildRestartMessage(w, nil)
		messages[prefix+" auto_continue"] = BuildAutoContinuationMessage(w)
		messages[prefix+" auto_continue with steps"] = BuildAutoContinuationMessageWithSteps(w, steps, 0)
		messages[prefix+" step_advance"] = BuildStepAdvanceMessage(w, "Do B", 2, 2)
		messages[prefix+" reopen"] = BuildReopenMessage(w, nil)
		messages[prefix+" work_updated"] = BuildWorkUpdatedMessage(w, PendingUpdates{
			Title: ptr("T2"), Body: ptr("B2"),
			Comments: []PendingComment{{Comment: Comment{ID: "c1", Body: "new"}}, {Comment: Comment{ID: "c2", Body: "edit"}, Edited: true}},
		})
	}
	messages["child_question"] = BuildChildQuestionMessage(story, "Child", "c1", "sess-c1",
		[]session.PendingQuestion{{RequestID: "req-1", Header: "Database", Question: "Which?"}})
	messages["child_question_reminder"] = BuildChildQuestionReminderMessage(story, []childQuestion{
		{ChildID: "c1", ChildTitle: "Child", SessionID: "sess-c1", quotedQuestion: quotedQuestion{RequestID: "req-1", Header: "Database", Question: "Which?"}},
	})
	messages["child_question_settled"] = BuildChildQuestionSettledMessage(story, "Child", "c1", "sess-c1",
		[]agent.SettledQuestion{{Question: session.PendingQuestion{RequestID: "req-1", Header: "Database", Question: "Which?"}}})
	messages["child_done"] = BuildChildCompletionMessage(story, Work{ID: "c1", Title: "Child"}, nil, true)
	messages["child_done, wait standing"] = BuildChildCompletionMessage(story, Work{ID: "c1", Title: "Child"}, nil, false)
	for _, exit := range []childExit{childDeleted, childStopped, childNotStarted} {
		messages["wait_stranded, "+string(exit)] = BuildStrandedWaitMessage(story, "Child", "c1", exit)
	}

	for name, msg := range messages {
		for _, retired := range []string{
			"in_progress", "needs_input state", "still in_progress",
			// The tools the story/task split replaced, and the two-field way of
			// naming a task's story that it made unrepresentable.
			"work_create", "work_list", "work_start", "work_wait", "parent_id", `type="task"`,
			// What text/template renders for a map key the template names and
			// Go no longer passes — a renamed variable fails as this, silently.
			"<no value>",
		} {
			if strings.Contains(msg, retired) {
				t.Errorf("%s message still says %q", name, retired)
			}
		}
		// The rules are what makes a message survive an agent that has lost all
		// memory of this work, so every send site has to carry them.
		assertContains(t, msg, "How Pockode drives this work", name+" lifecycle section")
		// A task has no tasks to wait for, so no message to one may offer the
		// tool — the step nudge offered it to tasks while the lifecycle section
		// was already careful not to — nor speak of its subtasks at all, which
		// the lifecycle section's "ask and wait for your subtasks" did. A job
		// has no tasks either, and no story: it is offered neither the tools
		// that make one nor a story to report to.
		if strings.HasPrefix(name, "task ") || strings.HasPrefix(name, "job ") {
			for _, storyOnly := range []string{"story_wait", "subtask"} {
				if strings.Contains(msg, storyOnly) {
					t.Errorf("%s message says %q", name, storyOnly)
				}
			}
		}
		if strings.HasPrefix(name, "job ") {
			for _, notForAJob := range []string{"task_create", "task_start", "task_list", "story_start", "work_comment_add", "your story", "your tasks"} {
				if strings.Contains(msg, notForAJob) {
					t.Errorf("%s message says %q", name, notForAJob)
				}
			}
		}
	}
}

// A parent's wait is cleared by the very message telling it a child closed, so
// a story with two running tasks has to ask again or be nudged for going quiet.
func TestBuildChildCompletionMessage_TellsTheParentItsWaitIsGone(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}

	msg := BuildChildCompletionMessage(story, Work{ID: "c1", Title: "Write the parser"}, nil, true)

	assertContains(t, msg, "Write the parser", "child title")
	assertContains(t, msg, "This message cleared your wait", "the cleared wait")
	assertContains(t, msg, "call story_wait with ID s1 again", "how to wait again")

	// A parent that never declared a wait has none to be cleared
	// (Engine.notifyParentOfChild), and must not be told to "wait again": it was
	// working, and story_wait is rejected outright once no subtask is running.
	standing := BuildChildCompletionMessage(story, Work{ID: "c1", Title: "Write the parser"}, nil, false)
	if strings.Contains(standing, "cleared your wait") {
		t.Error("a parent whose wait still stands is told it was cleared")
	}
	if strings.Contains(standing, "call story_wait with ID s1 again") {
		t.Error("a parent whose wait still stands is told to wait again")
	}
	if strings.HasSuffix(standing, "\n") {
		t.Error("the omitted paragraph left a trailing blank line")
	}
}

// The message is the story's whole reading of a report, so it has to carry the
// task's words, nobody else's, and say exactly what it does not carry.
func TestBuildChildCompletionMessage_CarriesTheTasksReport(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	created := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	task := Work{ID: "t1", StoryID: "s1", Title: "T", CreatedAt: created}
	by := func(a Author, body string) Comment {
		return Comment{ID: "id-" + body[:min(len(body), 8)], Body: body, Author: a, CreatedAt: created.Add(time.Hour)}
	}
	self, unknown := WorkAuthor("t1"), Author{Kind: AuthorUnknown}
	long := strings.Repeat("é", updateTextLimit+1)
	many := make([]Comment, updateCommentLimit+2)
	for i := range many {
		many[i] = by(self, fmt.Sprintf("report-%02d", i))
	}
	edited := by(self, "rewritten")
	edited.EditedBy = &Author{Kind: AuthorSession, SessionID: "sess-x"}
	before := by(unknown, "ancient")
	before.CreatedAt = created.Add(-time.Hour)

	const (
		none      = "It left no comment on this story"
		narrowed  = "work_comment_list (work_id s1, author t1)"
		unsigned  = "work_comment_list (work_id s1, author unknown)"
		shownHead = "### Comment by the task"
	)
	for _, tc := range []struct {
		name     string
		comments []Comment
		wants    []string
		unwants  []string
	}{
		{"one", []Comment{by(self, "only report")},
			[]string{"### Comment by the task (ID: id-only rep, posted 2027-01-01T01:00:00Z)\nonly report"},
			[]string{none, narrowed, unsigned, "rewritten by"}},
		{"several, oldest first", []Comment{by(self, "first"), by(self, "second")},
			[]string{"\nfirst\n\n### Comment by the task (ID: id-second, posted 2027-01-01T01:00:00Z)\nsecond"},
			[]string{none, narrowed}},
		{"cut short", []Comment{by(self, long)},
			[]string{strings.Repeat("é", updateTextLimit) + " " + truncationMark, "longer than this message shows", narrowed},
			[]string{long, "not shown here"}},
		{"too many", many,
			[]string{"2 earlier comments of the task's are not shown here", narrowed, "report-02", "report-11"},
			[]string{"report-00", "report-01", truncationMark}},
		{"none", nil, []string{none}, []string{shownHead, unsigned}},
		{"others are left out", []Comment{
			by(WorkAuthor("t2"), "sibling"), by(SessionAuthor("x"), "chat"), by(Author{Kind: AuthorPockode}, "engine"), by(self, "mine"),
		}, []string{"\nmine"}, []string{"\nsibling", "\nchat", "\nengine", none}},
		{"only others", []Comment{by(WorkAuthor("t2"), "sibling")}, []string{none}, []string{shownHead, "\nsibling"}},
		{"none recorded, one unattributed", []Comment{by(unknown, "mystery")},
			[]string{"No comment on this story is recorded as written by it", "1 comment on this story since the task was created has no recorded author", unsigned},
			[]string{none, "\nmystery"}},
		{"some recorded, some unattributed", []Comment{by(unknown, "mystery"), by(unknown, "riddle"), by(self, "mine")},
			[]string{"\nmine", "2 comments on this story since the task was created have no recorded author", unsigned},
			[]string{none, "No comment on this story"}},
		// Older than the task, so it cannot be the task's.
		{"unattributed from before the task", []Comment{before}, []string{none}, []string{unsigned}},
		{"rewritten by another", []Comment{edited}, []string{"text since rewritten by sess-x)\nrewritten"}, []string{none}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := BuildChildCompletionMessage(story, task, tc.comments, true)
			for _, want := range tc.wants {
				assertContains(t, msg, want, "text")
			}
			for _, unwant := range tc.unwants {
				if strings.Contains(msg, unwant) {
					t.Errorf("message says %q:\n%s", unwant, msg)
				}
			}
			// Under a comment, Pockode's own words would read as the report's.
			if head := strings.Index(msg, shownHead); head >= 0 && strings.Index(msg, "This message cleared your wait") > head {
				t.Errorf("Pockode's text follows the quoted comments:\n%s", msg)
			}
		})
	}
}

// A stopped story is told nothing while it is stopped — child closures included —
// so the restart message is the only thing that can send it to look.
func TestBuildRestartMessage_SendsAStoryToRereadItsTasks(t *testing.T) {
	msg := BuildRestartMessage(Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}, nil)

	assertContains(t, msg, "While a story is stopped Pockode sends it nothing", "why re-reading is needed")
	assertContains(t, msg, "task_list (story_id = this story's ID)", "how to re-read the tasks")
	assertContains(t, msg, "work_comment_list", "how to read the reports")
}

// TestBuildChildQuestionMessage_HandsTheStoryTheWholeQuestion: the story cannot
// fetch it — the question is on the subtask's session, not on its work item —
// so everything needed to answer travels in the message.
func TestBuildChildQuestionMessage_HandsTheStoryTheWholeQuestion(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	q := session.PendingQuestion{
		RequestID: "req-7", Header: "Database", Question: "Which database?",
		Options:     []session.QuestionOption{{Label: "Postgres"}, {Label: "SQLite"}},
		MultiSelect: true,
	}

	msg := BuildChildQuestionMessage(story, "Write the parser", "c1", "sess-c1", []session.PendingQuestion{q})

	assertContains(t, msg, "Write the parser", "child title")
	assertContains(t, msg, "Which database?", "the question itself")
	assertContains(t, msg, "req-7", "the request id")
	// The other half of the question's identity. Without it a story answering a
	// question a fork left in two sessions spends a refused call finding out.
	assertContains(t, msg, "sess-c1", "the session the question is waiting in")
	assertContains(t, msg, "Postgres | SQLite", "the options it may pick from")
	assertContains(t, msg, "more than one may be picked", "that it is multi-select")
	assertContains(t, msg, "question_answer", "the way to answer it")
	assertContains(t, msg, "question_post", "the way to ask the user instead")
	// The one thing an agent cannot work out from the tools: this message did
	// not end its wait.
	assertContains(t, msg, "if you were waiting for your subtasks you still are", "that the wait stands")

	// A question with no options must not print an empty "Options:" line, and
	// must not point at `answers`: there is no list for a label to come from,
	// and the server refuses one.
	plain := BuildChildQuestionMessage(story, "Write the parser", "c1", "sess-c1",
		[]session.PendingQuestion{{RequestID: "req-8", Header: "Name", Question: "What name?"}})
	if strings.Contains(plain, "Options:") {
		t.Error("a question that offered nothing still printed an options line")
	}
	if strings.Contains(plain, "`answers`") {
		t.Error("a question that offered nothing still offered the labels field")
	}
	assertContains(t, plain, "offered nothing to pick", "where the answer goes instead")
}

// TestBuildChildQuestionMessage_NamesTheTasksOwnPick: a story deciding in the
// user's place should see what the task would have chosen — on a line of its
// own, so the options line stays the labels an answer names verbatim.
func TestBuildChildQuestionMessage_NamesTheTasksOwnPick(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}

	msg := BuildChildQuestionMessage(story, "Write the parser", "c1", "sess-c1", []session.PendingQuestion{
		{RequestID: "req-1", Header: "Database", Question: "Which database?",
			Options: []session.QuestionOption{{Label: "Postgres", Recommended: true}, {Label: "SQLite"}}},
		{RequestID: "req-2", Header: "Engine", Question: "Which engine?",
			Options: []session.QuestionOption{{Label: "A"}, {Label: "B"}}},
	})

	assertContains(t, msg, "Options: Postgres | SQLite\n", "the options, unmarked")
	assertContains(t, msg, "The task would pick: Postgres", "the task's own pick")
	if strings.Count(msg, "would pick") != 1 {
		t.Errorf("want a pick line only for the question that recommended one:\n%s", msg)
	}
}

// TestBuildChildQuestionReminderMessage_NamesTheTasksOwnPick: the reminder is
// the same decision asked again, so it carries the same help.
func TestBuildChildQuestionReminderMessage_NamesTheTasksOwnPick(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	q := quoteQuestion(session.PendingQuestion{RequestID: "req-1", Header: "Database", Question: "Which database?",
		Options: []session.QuestionOption{{Label: "Postgres"}, {Label: "SQLite", Recommended: true}}})

	msg := BuildChildQuestionReminderMessage(story, []childQuestion{
		{ChildID: "c1", ChildTitle: "Write the parser", SessionID: "sess-c1", quotedQuestion: q},
		{ChildID: "c2", ChildTitle: "Wire the store", SessionID: "sess-c2", quotedQuestion: quotedQuestion{RequestID: "req-2", Header: "Name", Question: "What name?"}},
	})

	assertContains(t, msg, "Options: Postgres | SQLite", "the options it may pick from")
	assertContains(t, msg, "The task would pick: SQLite", "the task's own pick")
	if strings.Count(msg, "Options:") != 1 {
		t.Errorf("a question that offered nothing still printed an options line:\n%s", msg)
	}
}

// TestBuildWatchedStoryQuestionMessage_NamesTheStorysOwnPick: a watcher is
// offered the answer too, so it gets the same help a story gets from its task.
func TestBuildWatchedStoryQuestionMessage_NamesTheStorysOwnPick(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S", SessionID: "sess-s1"}

	msg := BuildWatchedStoryQuestionMessage(story, []session.PendingQuestion{
		{RequestID: "req-1", Header: "Targets", Question: "Which targets?", MultiSelect: true,
			Options: []session.QuestionOption{{Label: "Linux", Recommended: true}, {Label: "macOS", Recommended: true}, {Label: "Windows"}}},
	})

	assertContains(t, msg, "Options: Linux | macOS | Windows (more than one may be picked)", "the options, unmarked")
	assertContains(t, msg, "The story would pick: Linux | macOS", "every option the story recommended")
}

// The watcher may be a lead whose skill has it forward what it cannot decide, or
// a plain chat nobody gave that job: the message offers the forwarding without
// arguing against it and without demanding it.
func TestBuildWatchedStoryQuestionMessage_OffersToForwardIt(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S", SessionID: "sess-s1"}

	msg := BuildWatchedStoryQuestionMessage(story, []session.PendingQuestion{
		{RequestID: "req-1", Header: "Name", Question: "What name?"},
	})

	assertContains(t, msg, "you can ask them a copy here with question_post", "that forwarding is open to it")
	if strings.Contains(msg, "being asked already") {
		t.Error("the watcher is still told the user being asked is a reason not to forward")
	}
}

// TestBuildChildQuestionMessage_QuotesABatchInOrder: questions asked in one
// call reach the story in one message, in the order they were asked, each with
// its own request id.
func TestBuildChildQuestionMessage_QuotesABatchInOrder(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}

	msg := BuildChildQuestionMessage(story, "Write the parser", "c1", "sess-c1", []session.PendingQuestion{
		{RequestID: "req-1", Header: "Database", Question: "Which database?",
			Options: []session.QuestionOption{{Label: "Postgres"}, {Label: "SQLite"}}},
		{RequestID: "req-2", Header: "Name", Question: "What name?"},
	})

	assertContains(t, msg, "2 questions", "how many were asked")
	first, second := strings.Index(msg, "req-1"), strings.Index(msg, "req-2")
	if first < 0 || second < 0 || first > second {
		t.Errorf("request ids at %d and %d, want both, in the order asked", first, second)
	}
	assertContains(t, msg, "Postgres | SQLite", "the first question's options")
	assertContains(t, msg, "`answers`", "the labels field, since one question offered options")
}

// The subtask-question rules are a story's: only a story has subtasks that
// could ask.
func TestLifecycleRules_TellOnlyAStoryAboutItsSubtasksQuestions(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	task := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}

	assertContains(t, lifecycleRules(story), "question_answer", "a story is told it may answer for its subtasks")
	if strings.Contains(lifecycleRules(task), "question_answer") {
		t.Error("a task is offered a tool it has no subtask to point at")
	}
}

// Leaving a subtask's question alone used to be offered as a third way, and is
// not one: the story is the coordinator, Pockode nudges it for an unanswered
// one, and a story that keeps ignoring it is stopped.
func TestBuildChildQuestionMessage_DoesNotOfferToLeaveIt(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}

	msg := BuildChildQuestionMessage(story, "Write the parser", "c1", "sess-c1",
		[]session.PendingQuestion{{RequestID: "req-7", Header: "Database", Question: "Which database?"}})

	if strings.Contains(msg, "or leave it") {
		t.Error("the story is still told it may leave its subtask's question")
	}
	assertContains(t, msg, "do not leave it", "that ignoring it is not offered")
	// The rule itself is stated once, in the lifecycle section every message
	// carries. This is the message's own job: say that this question is not
	// optional, and point at the section that says what it costs.
	assertContains(t, lifecycleRules(story), "Ignoring it is not a third way", "the one place the rule lives")
	// Asking the user is the way out of a decision it cannot make, and it has to
	// read as ordinary — otherwise the only thing left is guessing.
	assertContains(t, lifecycleRules(story), "ordinary thing to do", "that asking the user is not a failure")
}

// The engine stops holding a story responsible for a subtask a person stopped
// (Engine.childrenAwaitingAnswers reads only active children), and these rules
// are the only place a story could learn that answering one anyway would set
// that subtask running again. Both halves have to say the same thing, so the
// bound is pinned here beside the engine's test for it.
func TestLifecycleRules_BoundASubtasksQuestionToARunningSubtask(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}

	rules := lifecycleRules(story)

	assertContains(t, rules, "is not yours", "that a stopped subtask's question is not the story's")
	assertContains(t, rules, "start it again with `task_start`", "the way to make it the story's again")
}

// TestBuildChildQuestionReminderMessage_QuotesEveryQuestion: the story cannot
// fetch them — they live on its subtasks' sessions — and it is being asked to
// settle each, so each arrives whole and with both halves of its identity.
func TestBuildChildQuestionReminderMessage_QuotesEveryQuestion(t *testing.T) {
	story := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}

	msg := BuildChildQuestionReminderMessage(story, []childQuestion{
		{ChildID: "c1", ChildTitle: "Write the parser", SessionID: "sess-c1", quotedQuestion: quotedQuestion{RequestID: "req-1", Header: "Database", Question: "Which database?"}},
		{ChildID: "c2", ChildTitle: "Wire the store", SessionID: "sess-c2", quotedQuestion: quotedQuestion{RequestID: "req-2", Header: "Name", Question: "What name?"}},
	})

	for _, want := range []string{
		"Write the parser", "c1", "sess-c1", "req-1", "Which database?",
		"Wire the store", "c2", "sess-c2", "req-2", "What name?",
	} {
		assertContains(t, msg, want, "a question the story has to settle")
	}
	assertContains(t, msg, "question_answer", "the way to answer it")
	assertContains(t, msg, "question_post", "the way to ask the user instead")
	// The same thing the first message says, and for the same reason: a nudge is
	// otherwise read as "your wait is over, get on with it".
	assertContains(t, msg, "if you were waiting you still are", "that the wait stands")
}

// A skill is written once, so it cannot be told the branch stories merge into:
// it has to send the agent to read it, and stop it on a detached HEAD.
func TestBuildPockodeLeadSkill_ReadsTheBranchItself(t *testing.T) {
	skill := BuildPockodeLeadSkill()
	for _, want := range []string{"git branch --show-current", "detached", "ask the user", "into the branch you read at the start"} {
		assertContains(t, skill, want, "reading the branch itself")
	}
}

// A story asks in its own chat, which the user may not be looking at, so the
// lead forwards what it cannot decide rather than leaving it there.
func TestBuildPockodeLeadSkill_ForwardsWhatNeedsTheUser(t *testing.T) {
	skill := BuildPockodeLeadSkill()
	assertContains(t, skill, "ask them here with question_post", "forwarding to the user")
	assertContains(t, skill, "pass their answer on with question_answer", "returning the answer")
}

// Being told to see the work through must not read as being told to poll:
// ending the turn while stories run is how a lead waits.
func TestBuildPockodeLeadSkill_SeesItThroughWithoutPolling(t *testing.T) {
	skill := BuildPockodeLeadSkill()
	assertContains(t, skill, "See it through to the end", "driving the work to its end")
	assertContains(t, skill, "end your turn; Pockode wakes you", "that waiting is done by ending the turn")
}

// The notice quotes only what changed, each thing as it is now, and says which
// comments the agent is meeting for the first time.
func TestBuildWorkUpdatedMessage_QuotesOnlyWhatChanged(t *testing.T) {
	w := Work{ID: "t1", StoryID: "s1", AgentRoleID: testRoleID, Title: "T"}
	msg := BuildWorkUpdatedMessage(w, PendingUpdates{
		Body: ptr("Use Postgres."),
		Comments: []PendingComment{
			{Comment: Comment{ID: "c-new", Body: "fresh"}},
			{Comment: Comment{ID: "c-old", Body: "revised"}, Edited: true},
		},
	})

	for _, want := range []string{"Use Postgres.", "New comment (ID: c-new", "Edited comment (ID: c-old", "fresh", "revised"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "### Title") {
		t.Errorf("quoted a title nothing changed:\n%s", msg)
	}
	if strings.Contains(msg, "cut short") || strings.Contains(msg, "not shown here") {
		t.Errorf("points at truncation that did not happen:\n%s", msg)
	}
	// A task has no tasks to wait for.
	if strings.Contains(msg, "waiting for your tasks") {
		t.Errorf("tells a task about a story's wait:\n%s", msg)
	}
}

// Anything too long is cut short and the notice says where the rest is, so an
// agent is never handed a partial text as if it were the whole.
func TestBuildWorkUpdatedMessage_CutsLongTextShortAndSaysWhere(t *testing.T) {
	w := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	long := strings.Repeat("é", updateTextLimit+1)
	comments := make([]PendingComment, updateCommentLimit+2)
	for i := range comments {
		comments[i] = PendingComment{Comment: Comment{ID: "c" + strconv.Itoa(i), Body: "comment " + strconv.Itoa(i)}}
	}
	msg := BuildWorkUpdatedMessage(w, PendingUpdates{Body: &long, Comments: comments})

	if strings.Contains(msg, long) || !strings.Contains(msg, strings.Repeat("é", updateTextLimit)+" "+truncationMark) {
		t.Error("the long description was not cut at the limit")
	}
	if !strings.Contains(msg, "work_get") || !strings.Contains(msg, "work_comment_list") {
		t.Errorf("no pointer to where the rest is:\n%s", msg)
	}
	// The newest are the ones quoted.
	if strings.Contains(msg, "comment 0\n") || strings.Contains(msg, "comment 1\n") || !strings.Contains(msg, "comment "+strconv.Itoa(updateCommentLimit+1)) {
		t.Errorf("quoted the wrong comments:\n%s", msg)
	}
	if !strings.Contains(msg, "2 earlier comments changed as well") {
		t.Errorf("did not count the comments left out:\n%s", msg)
	}
}

func TestBuildRestartMessage_CarriesTheChanges(t *testing.T) {
	w := Work{ID: "s1", AgentRoleID: testRoleID, Title: "S"}
	if msg := BuildRestartMessage(w, nil); strings.Contains(msg, "This work was updated") {
		t.Errorf("a restart with no changes mentions some:\n%s", msg)
	}
	if msg := BuildRestartMessage(w, &PendingUpdates{Title: ptr("Renamed")}); !strings.Contains(msg, "Renamed") {
		t.Errorf("the restart does not carry the change:\n%s", msg)
	}
}
