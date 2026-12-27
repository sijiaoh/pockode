package claude

import (
	"slices"
	"strings"
	"testing"

	"github.com/pockode/server/agent"
)

// Frames measured on claude 2.1.357, trimmed of the fields this code does not
// read, with paths and ids replaced.
const (
	wfStarted = `{"type":"system","subtype":"task_started","task_id":"wf1","tool_use_id":"toolu_wf","run_id":"0my5","description":"Runs one tiny agent","task_type":"local_workflow","workflow_name":"inline-probe"}`
	wfReceipt = `{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_wf","type":"tool_result","content":"Workflow launched in background. Task ID: wf1\nSummary: Runs one tiny agent","is_error":false}]},"parent_tool_use_id":null,"tool_use_result":{"status":"async_launched","taskId":"wf1","taskType":"local_workflow","workflowName":"inline-probe","runId":"wf_bb6e65e4-77f","summary":"Runs one tiny agent","transcriptDir":"/p/s/subagents/workflows/wf_bb6e65e4-77f","scriptPath":"/p/s/workflows/scripts/inline-probe-wf_bb6e65e4-77f.js"}}`

	wfCompleted = `{"type":"system","subtype":"task_notification","task_id":"wf1","tool_use_id":"toolu_wf","status":"completed","output_file":"/tmp/tasks/wf1.output","summary":"Dynamic workflow \"Runs one tiny agent\" completed","usage":{"total_tokens":11196,"tool_uses":2,"duration_ms":1694}}`
	wfFailed    = `{"type":"system","subtype":"task_notification","task_id":"wf1","tool_use_id":"toolu_wf","status":"failed","output_file":"/tmp/tasks/wf1.output","summary":"Dynamic workflow \"Runs one tiny agent\" failed: Error: boom from probe\n    at <anonymous> (workflow.js:2:7)","usage":{"total_tokens":0,"tool_uses":0,"duration_ms":5}}`
	wfStopped   = `{"type":"system","subtype":"task_notification","task_id":"wf1","tool_use_id":"toolu_wf","status":"stopped","output_file":"/tmp/tasks/wf1.output","summary":"Runs one tiny agent"}`

	// A background and a foreground command run by an agent inside the workflow:
	// their tool calls are never on stdout.
	wfInnerBgStarted = `{"type":"system","subtype":"task_started","task_id":"b1","owned_by_subagent":true,"tool_use_id":"toolu_inner","description":"Sleep 5 seconds then echo bg","is_backgrounded":true,"task_type":"local_bash"}`
	wfInnerBgStopped = `{"type":"system","subtype":"task_notification","task_id":"b1","owned_by_subagent":true,"tool_use_id":"toolu_inner","status":"stopped","output_file":"/tmp/tasks/b1.output","summary":"Sleep 5 seconds then echo bg","duration_ms":466}`
	wfInnerFgStarted = `{"type":"system","subtype":"task_started","task_id":"b3","owned_by_subagent":true,"tool_use_id":"toolu_inner_fg","description":"Sleep","is_backgrounded":false,"task_type":"local_bash"}`
	wfInnerFgStopped = `{"type":"system","subtype":"task_notification","task_id":"b3","owned_by_subagent":true,"tool_use_id":"toolu_inner_fg","status":"stopped","summary":"Sleep"}`

	wfAndInnerLive = `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"wf1","task_type":"local_workflow"},{"task_id":"b1","task_type":"local_bash"}]}`
)

// The launch receipt says the run started; how it ended arrives later. A run
// recorded as over at its launch hid every failure.
func TestWorkflow_OutcomeFollowsTheReceipt(t *testing.T) {
	for _, tt := range []struct {
		name     string
		notified string
		isError  bool
		text     string
		// A run that did not complete leaves its output file empty.
		namesOutput bool
	}{
		{"completed", wfCompleted, false, `Dynamic workflow "Runs one tiny agent" completed`, true},
		{"failed", wfFailed, true, "Error: boom from probe", false},
		{"stopped", wfStopped, true, "The workflow was stopped before it finished.", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tracker := &backgroundTaskTracker{}
			results := toolResults(parseTestTurnsWithTracker(t, tracker,
				toolUseLine("toolu_wf", "Workflow"), wfStarted, wfReceipt, tt.notified))
			if len(results) != 2 {
				t.Fatalf("results = %#v, want the receipt and the outcome", results)
			}

			receipt, outcome := results[0], results[1]
			if receipt.Subtype != agent.ToolResultBackgroundStarted {
				t.Errorf("receipt subtype = %q, want a placeholder", receipt.Subtype)
			}
			want := agent.WorkflowReport{
				Name: "inline-probe", Description: "Runs one tiny agent", RunID: "wf_bb6e65e4-77f",
				TranscriptDir: "/p/s/subagents/workflows/wf_bb6e65e4-77f",
				ScriptPath:    "/p/s/workflows/scripts/inline-probe-wf_bb6e65e4-77f.js",
			}
			if receipt.Workflow == nil || *receipt.Workflow != want {
				t.Errorf("receipt workflow = %#v, want %#v", receipt.Workflow, want)
			}

			if outcome.ToolUseID != "toolu_wf" || outcome.Subtype != agent.ToolResultBackgroundResult || outcome.IsError != tt.isError {
				t.Errorf("outcome = %#v", outcome)
			}
			text := outcome.ToolResult
			if len(outcome.Contents) > 0 {
				text = outcome.Contents[0].Text
			}
			if !strings.Contains(text, tt.text) {
				t.Errorf("outcome text = %q, want it to say %q", text, tt.text)
			}
			if named := len(outcome.Contents) == 2; named != tt.namesOutput {
				t.Errorf("contents = %#v, names the output file = %v, want %v", outcome.Contents, named, tt.namesOutput)
			}
			if lost := tracker.loss().LostCalls; len(lost) != 0 {
				t.Errorf("calls still owed an outcome = %v", lost)
			}
		})
	}
}

// A script that does not parse starts no task: an ordinary failed call.
func TestWorkflow_LaunchThatFailedIsAnOrdinaryFailure(t *testing.T) {
	results := toolResults(parseTestTurns(t, toolUseLine("toolu_wf", "Workflow"),
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_wf","content":"<tool_use_error>Invalid workflow script: Unexpected token</tool_use_error>","is_error":true}]},"tool_use_result":"Error: Invalid workflow script: Unexpected token"}`))
	if len(results) != 1 || results[0].Subtype != "" || !results[0].IsError || results[0].Workflow != nil {
		t.Errorf("results = %#v, want one ordinary failure", results)
	}
}

// Nothing the agents inside a workflow start has a row, so none of it may reach
// the transcript, live or as a loss. Stop still has to be able to stop it.
func TestWorkflow_InnerTasksStayOutOfTheTranscript(t *testing.T) {
	tracker := &backgroundTaskTracker{}
	parseTestTurnsWithTracker(t, tracker, toolUseLine("toolu_wf", "Workflow"), wfStarted, wfReceipt)

	events := parseTestTurnsWithTracker(t, tracker, wfInnerBgStarted, wfInnerFgStarted, wfAndInnerLive,
		`{"type":"system","subtype":"task_progress","task_id":"b1","owned_by_subagent":true,"tool_use_id":"toolu_inner","description":"Running sleep"}`)
	if len(events) != 0 {
		t.Errorf("inner tasks produced %#v", events)
	}
	if got := tracker.loss().LostCalls; !slices.Equal(got, []string{"toolu_wf"}) {
		t.Errorf("lost calls = %v, want the workflow's alone", got)
	}
	if got := tracker.liveIDs(); !slices.Equal(got, []string{"wf1", "b1"}) {
		t.Errorf("tasks a Stop would stop = %v, want the inner one too", got)
	}

	// Pockode's Stop, in the order the CLI reports it.
	results := toolResults(parseTestTurnsWithTracker(t, tracker, wfStopped, wfInnerBgStopped, wfInnerFgStopped))
	if len(results) != 1 || results[0].ToolUseID != "toolu_wf" || !results[0].IsError {
		t.Errorf("results = %#v, want the workflow's stop alone", results)
	}
}

// An ordinary subagent's task is owned_by_subagent as well, but its call is in
// the transcript, and stays there after its result: a task started for it again
// still owes it an outcome.
func TestWorkflow_OrdinarySubagentsTasksAreKept(t *testing.T) {
	const (
		call     = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_sub_bash","name":"Bash","input":{}}]},"parent_tool_use_id":"toolu_agent"}`
		started  = `{"type":"system","subtype":"task_started","task_id":"b2","owned_by_subagent":true,"tool_use_id":"toolu_sub_bash","description":"Print bg","is_backgrounded":true,"parent_task_id":"a1","task_type":"local_bash"}`
		notified = `{"type":"system","subtype":"task_notification","task_id":"b2","owned_by_subagent":true,"tool_use_id":"toolu_sub_bash","status":"completed","summary":"done"}`
	)
	results := toolResults(parseTestTurns(t, call, started, bgPlaceholderFor("toolu_sub_bash"), notified, started, notified))
	var subtypes []agent.ToolResultSubtype
	for _, r := range results {
		subtypes = append(subtypes, r.Subtype)
	}
	want := []agent.ToolResultSubtype{agent.ToolResultBackgroundStarted, agent.ToolResultBackgroundResult, agent.ToolResultBackgroundResult}
	if !slices.Equal(subtypes, want) {
		t.Errorf("subtypes = %q, want %q", subtypes, want)
	}
}

// Resuming a run is a launch of its own: a new call and task, the same run id.
// The stopped call keeps its ending.
func TestWorkflow_ResumedRunIsItsOwnCall(t *testing.T) {
	again := strings.NewReplacer("toolu_wf", "toolu_wf2", "wf1", "wf2")
	results := toolResults(parseTestTurns(t,
		toolUseLine("toolu_wf", "Workflow"), wfStarted, wfReceipt, wfStopped,
		toolUseLine("toolu_wf2", "Workflow"), again.Replace(wfStarted), again.Replace(wfReceipt), again.Replace(wfCompleted)))
	if len(results) != 4 {
		t.Fatalf("results = %#v, want two receipts and two outcomes", results)
	}
	if results[1].ToolUseID != "toolu_wf" || !results[1].IsError || results[3].ToolUseID != "toolu_wf2" || results[3].IsError {
		t.Errorf("outcomes = %#v and %#v", results[1], results[3])
	}
	if results[2].Workflow == nil || results[2].Workflow.RunID != results[0].Workflow.RunID {
		t.Errorf("resumed run = %#v, want the run id of the first", results[2].Workflow)
	}
}

// The CLI also reports an unfinished run when a new process resumes the
// session. background_lost already records that ending, so it is not recorded
// twice.
func TestWorkflow_UnfinishedAtResumeAddsNoSecondEnding(t *testing.T) {
	events := parseTestTurns(t, `{"type":"system","subtype":"task_notification","task_id":"wf1","tool_use_id":"toolu_wf","status":"stopped","reason":"unfinished_at_resume","task_type":"local_workflow","output_file":"","summary":"Background workflow \"inline-probe\" (run wf_bb6e65e4-77f) didn't finish before the previous session ended"}`)
	if len(events) != 0 {
		t.Errorf("events = %#v, want none", events)
	}
}
