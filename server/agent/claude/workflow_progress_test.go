package claude

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/cliprofile/cliprofiletest"
)

// Entries and frames measured on claude 2.1.357, trimmed of what this code does
// not read, with ids replaced.
const (
	entrySlowStart = `{"type":"workflow_agent","index":1,"label":"slow","phaseIndex":1,"phaseTitle":"First","agentId":"a01","state":"start","startedAt":1798383868096,"queuedAt":1798383868095,"attempt":1,"lastProgressAt":1798383868096}`
	entrySlowDone  = `{"type":"workflow_agent","index":1,"label":"slow","phaseIndex":1,"phaseTitle":"First","agentId":"a01","state":"done","startedAt":1798383868096,"queuedAt":1798383868095,"attempt":1,"lastToolName":"Bash","lastToolSummary":"sleep 12; echo a","tokens":14601,"toolCalls":1,"durationMs":13733,"resultPreview":"done"}`
	entryXStart    = `{"type":"workflow_agent","index":2,"label":"x","phaseIndex":2,"phaseTitle":"Second","agentId":"a02","state":"start","startedAt":1798383881833,"queuedAt":1798383881832,"attempt":1}`
	entryXDone     = `{"type":"workflow_agent","index":2,"label":"x","phaseIndex":2,"phaseTitle":"Second","agentId":"a02","state":"done","startedAt":1798383881833,"queuedAt":1798383881832,"attempt":1,"tokens":14457,"toolCalls":0,"durationMs":582,"resultPreview":"hi"}`
	entryYQueued   = `{"type":"workflow_agent","index":3,"label":"y","phaseIndex":2,"phaseTitle":"Second","state":"start","queuedAt":1798383881832}`
	entryYRunning  = `{"type":"workflow_agent","index":3,"label":"y","phaseIndex":2,"phaseTitle":"Second","agentId":"a03","state":"progress","startedAt":1798383881833,"queuedAt":1798383881832,"attempt":1,"lastToolName":"Bash","lastToolSummary":"sleep 3; echo b","tokens":14462,"toolCalls":1}`
	entryYStopped  = `{"type":"workflow_agent","index":3,"label":"y","phaseIndex":2,"phaseTitle":"Second","agentId":"a03","state":"error","startedAt":1798383881833,"queuedAt":1798383881832,"attempt":1,"lastToolName":"Bash","lastToolSummary":"sleep 3; echo b","tokens":14462,"toolCalls":1,"error":"Stopped because the workflow was stopped","endedWithRun":"stopped"}`
	entryOutside   = `{"type":"workflow_agent","index":4,"label":"outside","agentId":"a04","state":"error","startedAt":1798383881833,"attempt":2,"error":"There's an issue with the selected model\nsecond line","tokens":0,"toolCalls":0,"durationMs":946}`
)

// wfList is a run's frame carrying the whole list, after its declared phases.
func wfList(entries ...string) string {
	return `{"type":"system","subtype":"task_progress","task_id":"wf1","tool_use_id":"toolu_wf","description":"First: slow","last_tool_name":"slow","summary":"Second phase starts late","workflow_progress":[` +
		strings.Join(append([]string{`{"type":"workflow_phase","index":1,"title":"First"}`, `{"type":"workflow_phase","index":2,"title":"Second"}`}, entries...), ",") + `]}`
}

// wfCounts is a run's frame between two lists: call counts and no agents.
func wfCounts(index, calls int) string {
	return fmt.Sprintf(`{"type":"system","subtype":"task_progress","task_id":"wf1","tool_use_id":"toolu_wf","description":"Second: y","last_tool_name":"y","summary":"Second phase starts late","usage":{"total_tokens":43553,"tool_uses":2,"duration_ms":14592},"workflow_agent_tool_calls":[{"index":%d,"toolCalls":%d}]}`, index, calls)
}

func wfEnded(status string, omitted int, entries ...string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"task_notification","task_id":"wf1","tool_use_id":"toolu_wf","status":%q,"output_file":"","summary":"s","workflow_progress":[%s],"workflow_progress_omitted":%d}`,
		status, strings.Join(entries, ","), omitted)
}

func launched(t *testing.T) *backgroundTaskTracker {
	t.Helper()
	tracker := &backgroundTaskTracker{}
	parseTestTurnsWithTracker(t, tracker, toolUseLine("toolu_wf", "Workflow"), wfStarted, wfReceipt)
	return tracker
}

// agentShape is "index:state", with what the agent is known by beyond it.
func agentShape(a agent.WorkflowAgent) string {
	s := fmt.Sprintf("%d:%s", a.Index, a.State)
	if a.EndedWithRun != "" {
		s += "(" + string(a.EndedWithRun) + ")"
	}
	if a.ToolUses != nil {
		s += fmt.Sprintf(" %d", *a.ToolUses)
	}
	if a.ToolName != "" {
		s += " " + a.ToolName
	}
	return s
}

// workflowShape is what a run's events say, in order: "live: agents" and
// "title: agents" for a phase record, and the subtype of a result.
func workflowShape(events []agent.AgentEvent) []string {
	var out []string
	for _, ev := range events {
		var agents []agent.WorkflowAgent
		head := ""
		switch e := ev.(type) {
		case agent.ToolActivityEvent:
			if e.Workflow == nil || e.Activity != "" {
				out = append(out, fmt.Sprintf("%+v", e))
				continue
			}
			head, agents = "live", e.Workflow.Agents
		case agent.WorkflowPhaseEvent:
			head, agents = e.Title, e.Agents
		case agent.ToolResultEvent:
			out = append(out, string(e.Subtype))
			continue
		}
		var shapes []string
		for _, a := range agents {
			shapes = append(shapes, agentShape(a))
		}
		out = append(out, head+": "+strings.Join(shapes, ", "))
	}
	return out
}

func assertShape(t *testing.T, events []agent.AgentEvent, want ...string) {
	t.Helper()
	if got := workflowShape(events); !slices.Equal(got, want) {
		t.Errorf("events:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// The measured run whose second phase began 13s after the launching turn had
// ended: a phase is recorded when its first agent appears, not when it is
// declared, and again once its agents have ended; only what changed is live; and
// the run's end repeats no record that already says it.
func TestWorkflowProgress_PhasesAsTheyBeginAndEnd(t *testing.T) {
	tracker := launched(t)
	for _, step := range []struct {
		line string
		want []string
	}{
		{wfList(entrySlowStart), []string{"live: 1:running", "First: 1:"}},
		{wfCounts(1, 1), []string{"live: 1:running 1"}},
		{doneResultFrame, nil},
		{wfList(entrySlowDone), []string{"live: 1:done 1", "First: 1:done 1"}},
		{wfList(entrySlowDone, entryXStart, entryYQueued), []string{"live: 2:running, 3:queued", "Second: 2:, 3:"}},
		{wfList(entrySlowDone, entryXDone, entryYRunning), []string{"live: 2:done 0, 3:running 1 Bash"}},
		{wfCounts(3, 1), nil},
		{wfEnded("stopped", 0, entrySlowDone, entryXDone, entryYStopped), []string{"Second: 2:done 0, 3:interrupted(stopped) 1", "background_result"}},
	} {
		events := parseTestTurnsWithTracker(t, tracker, step.line)
		if step.line == doneResultFrame {
			continue
		}
		assertShape(t, events, step.want...)
	}
	if len(tracker.workflows.runs) != 0 {
		t.Error("the ended run is still held")
	}
}

// The name of a tool is said only while it is known to be the newest call.
func TestWorkflowProgress_ToolIsNamedOnlyWhileCurrent(t *testing.T) {
	tracker := launched(t)
	assertShape(t, parseTestTurnsWithTracker(t, tracker,
		wfList(entryYRunning), wfCounts(3, 2), wfCounts(3, 2),
		// A list from before the count.
		wfList(entryYRunning),
		wfList(strings.Replace(entryYRunning, `"toolCalls":1`, `"toolCalls":2`, 1)),
	),
		"live: 3:running 1 Bash", "Second: 3:",
		"live: 3:running 2",
		"live: 3:running 2 Bash")
}

func TestWorkflowProgress_AgentFields(t *testing.T) {
	events := parseTestTurnsWithTracker(t, launched(t), wfList(entrySlowDone, entryOutside,
		`{"type":"workflow_agent","index":5,"label":"`+strings.Repeat("é", 1300)+`","phaseIndex":3,"phaseTitle":"▸ child","state":"done","startedAt":1,"cached":true}`))
	var phases []agent.WorkflowPhaseEvent
	for _, ev := range events {
		if p, ok := ev.(agent.WorkflowPhaseEvent); ok {
			phases = append(phases, p)
		}
	}
	if len(phases) != 3 {
		t.Fatalf("phases = %+v, want three", phases)
	}

	first := phases[0].Agents[0]
	if phases[0].Workflow != "inline-probe" || phases[0].ToolUseID != "toolu_wf" || phases[0].Phase != 1 {
		t.Errorf("phase = %+v", phases[0])
	}
	if first.Label != "slow" || first.DurationMs != 13733 || *first.TotalTokens != 14601 || first.StartedAt.UnixMilli() != 1798383868096 || first.ToolName != "" || first.AgentID != "a01" || first.ResultPreview != "done" || first.Attempt != 0 {
		t.Errorf("a finished agent = %+v", first)
	}
	failed := phases[1].Agents[0]
	if phases[1].Phase != 0 || phases[1].Title != "" {
		t.Errorf("the agents outside any phase are filed as %+v", phases[1])
	}
	if failed.State != agent.WorkflowAgentFailed || failed.Error != "There's an issue with the selected model\nsecond line" || failed.AgentID != "a04" || failed.Attempt != 2 {
		t.Errorf("a failed agent = %+v", failed)
	}
	cached := phases[2].Agents[0]
	if phases[2].Title != "▸ child" || !cached.Cached || len([]rune(cached.Label)) != maxAgentLabel {
		t.Errorf("a cached agent of a child workflow = %+v in %q", cached, phases[2].Title)
	}
}

// However a run ends, no agent is left queued or running, and the records say so
// before the outcome does.
func TestWorkflowProgress_ARunsEndSettlesItsAgents(t *testing.T) {
	for _, status := range []string{"completed", "failed", "stopped"} {
		t.Run(status, func(t *testing.T) {
			tracker := launched(t)
			parseTestTurnsWithTracker(t, tracker, wfList(entryXDone, entryYRunning, strings.Replace(entryYQueued, `"index":3`, `"index":4`, 1)))
			// No list on the last frame: what was held is settled.
			events := parseTestTurnsWithTracker(t, tracker, fmt.Sprintf(
				`{"type":"system","subtype":"task_notification","task_id":"wf1","tool_use_id":"toolu_wf","status":%q,"summary":"s"}`, status))
			assertShape(t, events,
				"Second: 2:done 0, 3:interrupted("+status+") 1, 4:not_started",
				"background_result")
		})
	}
}

// A cut list says nothing about the agents it leaves out: they are kept, and one
// not known to have ended is not claimed to have been stopped by the run's end.
func TestWorkflowProgress_ACutListIsNotTheWholeRun(t *testing.T) {
	tracker := launched(t)
	assertShape(t, parseTestTurnsWithTracker(t, tracker,
		wfList(entrySlowDone, entryXStart, entryYRunning),
		wfList(entryXDone),
		wfEnded("completed", 2, entryXDone),
	),
		"live: 1:done 1, 2:running, 3:running 1 Bash", "First: 1:done 1", "Second: 2:, 3:",
		"live: 2:done 0",
		"Second: 2:done 0, 3:interrupted 1", "background_result")
}

// A list this build cannot read costs neither the agents held nor the run's
// outcome.
func TestWorkflowProgress_AnUnreadableListIsPassedOver(t *testing.T) {
	assertShape(t, parseTestTurnsWithTracker(t, launched(t),
		wfList(entryXDone),
		wfList(`{"type":"workflow_agent","index":"two"}`),
		wfEnded("completed", 0, `{"type":"workflow_agent","index":"two"}`),
	), "live: 2:done 0", "Second: 2:done 0", "background_result")
}

// A process that goes away says how every agent it took with it stood.
func TestWorkflowProgress_ProcessGone(t *testing.T) {
	tracker := launched(t)
	parseTestTurnsWithTracker(t, tracker, wfList(entrySlowDone, entryYRunning))
	assertShape(t, tracker.workflows.processGone(), "First: 1:done 1", "Second: 3:interrupted(process_ended) 1")
	assertShape(t, tracker.workflows.processGone())
}

// Two runs at once, and a run resumed under the run id of an earlier one, are
// kept apart by the call that launched each.
func TestWorkflowProgress_RunsDoNotMix(t *testing.T) {
	again := strings.NewReplacer("toolu_wf", "toolu_wf2", "wf1", "wf2")
	tracker := launched(t)
	parseTestTurnsWithTracker(t, tracker, toolUseLine("toolu_wf2", "Workflow"), again.Replace(wfStarted), again.Replace(wfReceipt))

	first := parseTestTurnsWithTracker(t, tracker, wfList(entrySlowStart))
	second := parseTestTurnsWithTracker(t, tracker, again.Replace(wfList(strings.Replace(entrySlowDone, `"attempt":1`, `"cached":true`, 1))))
	assertShape(t, first, "live: 1:running", "First: 1:")
	assertShape(t, second, "live: 1:done 1", "First: 1:done 1")
	if id := second[1].(agent.WorkflowPhaseEvent).ToolUseID; id != "toolu_wf2" {
		t.Errorf("the second run's phase is filed on %q", id)
	}

	assertShape(t, parseTestTurnsWithTracker(t, tracker, wfEnded("stopped", 0, entrySlowStart)),
		"First: 1:interrupted(stopped)", "background_result")
	if len(tracker.workflows.runs) != 1 || tracker.workflows.runs[0].toolUseID != "toolu_wf2" {
		t.Errorf("runs held = %+v, want the second alone", tracker.workflows.runs)
	}
}

// A script that puts one agent after another into the same phase ends the phase
// with each: the records grow with the logarithm of the agents, not with them.
func TestWorkflowProgress_ALoopInOnePhaseIsRecordedSparingly(t *testing.T) {
	const agents = 500
	tracker := launched(t)
	var entries []string
	records := 0
	var last []agent.AgentEvent
	for i := 1; i <= agents; i++ {
		entry := func(state string) string {
			return fmt.Sprintf(`{"type":"workflow_agent","index":%d,"label":"n","phaseIndex":1,"phaseTitle":"First","state":%q,"startedAt":1}`, i, state)
		}
		for _, line := range []string{wfList(append(slices.Clone(entries), entry("start"))...), wfList(append(slices.Clone(entries), entry("done"))...)} {
			for _, ev := range parseTestTurnsWithTracker(t, tracker, line) {
				switch e := ev.(type) {
				case agent.WorkflowPhaseEvent:
					records++
				case agent.ToolActivityEvent:
					if len(e.Workflow.Agents) != 1 {
						t.Fatalf("agent %d: %d agents live, want the one that changed", i, len(e.Workflow.Agents))
					}
				}
			}
		}
		entries = append(entries, entry("done"))
	}
	if records > 12 {
		t.Errorf("%d agents one by one made %d records", agents, records)
	}
	last = parseTestTurnsWithTracker(t, tracker, wfEnded("completed", 0, entries...))
	if got := len(last[0].(agent.WorkflowPhaseEvent).Agents); got != agents {
		t.Errorf("the last record holds %d agents, want all %d", got, agents)
	}
}

// What was handed out is written out later, by other goroutines: the run going
// on must not change it.
func TestWorkflowProgress_EventsAreNotChangedAfterwards(t *testing.T) {
	tracker := launched(t)
	events := parseTestTurnsWithTracker(t, tracker, wfList(entrySlowDone, entryYRunning))
	before := workflowShape(events)
	parseTestTurnsWithTracker(t, tracker, wfCounts(3, 9), wfEnded("stopped", 0, entryYStopped))
	if after := workflowShape(events); !reflect.DeepEqual(before, after) {
		t.Errorf("events became %q, were %q", after, before)
	}
}

// A process closed under a running workflow still says how its agents stood, as
// recorded phases ahead of its process_ended.
func TestSession_CloseRecordsTheAgentsItTakesDown(t *testing.T) {
	f := cliprofiletest.New(t)
	cliprofiletest.FakeOnPath(t, Binary)
	t.Setenv(fakeClaudeRoleEnv, fakeSession)
	t.Setenv(fakeClaudeDirEnv, t.TempDir())
	t.Setenv(fakeSessionOutputEnv, strings.Join([]string{
		toolUseLine("toolu_wf", "Workflow"), wfStarted, wfReceipt, wfList(entrySlowDone, entryYRunning),
	}, "\n")+"\n")
	sess, err := New(f.Store).Start(context.Background(), agent.StartOptions{WorkDir: t.TempDir(), DataDir: t.TempDir(), SessionID: "s", DisableMCP: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	var events []agent.AgentEvent
	timeout := time.After(20 * time.Second)
	closed := false
	for open := true; open; {
		select {
		case ev, ok := <-sess.Events():
			if open = ok; !ok {
				continue
			}
			events = append(events, ev)
			// The last thing the fake's output makes.
			if p, ok := ev.(agent.WorkflowPhaseEvent); ok && p.Phase == 2 && !closed {
				closed, events = true, nil
				sess.Close()
			}
		case <-timeout:
			t.Fatal("the session did not end")
		}
	}
	assertShape(t, events, "First: 1:done 1", "Second: 3:interrupted(process_ended) 1", ": ")
	if _, ok := events[len(events)-1].(agent.ProcessEndedEvent); !ok {
		t.Errorf("last event = %T, want process_ended", events[len(events)-1])
	}
}
