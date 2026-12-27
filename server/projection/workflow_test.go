package projection

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

const (
	wfCall     = `T1|{"type":"tool_call","tool_use_id":"w1","tool_name":"Workflow"}`
	wfLaunched = `T1|{"type":"tool_result","tool_use_id":"w1","tool_result":"launched","subtype":"background_started"}`
	wfScan     = `T1|{"type":"workflow_phase","tool_use_id":"w1","phase":1,"title":"Scan","workflow":"review","agents":[{"index":1,"label":"a","phase":1},{"index":2,"label":"b","phase":1}]}`
	wfScanDone = `T1|{"type":"workflow_phase","tool_use_id":"w1","phase":1,"title":"Scan","workflow":"review","agents":[{"index":1,"label":"a","phase":1,"state":"done"},{"index":2,"label":"b","phase":1,"state":"failed"},{"index":4,"label":"d","phase":1,"state":"done"}]}`
	wfVerify   = `T1|{"type":"workflow_phase","tool_use_id":"w1","phase":2,"title":"Verify","workflow":"review","agents":[{"index":3,"label":"c","phase":2}]}`
)

// phasesShape is "title@seq: index:state…" per phase.
func phasesShape(s State) []string {
	var out []string
	for _, phase := range s.WorkflowPhases {
		var agents []string
		for _, a := range phase.Agents {
			shape := fmt.Sprintf("%d:%s", a.Index, a.State)
			if a.EndedWithRun != "" {
				shape += "(" + string(a.EndedWithRun) + ")"
			}
			agents = append(agents, shape)
		}
		out = append(out, fmt.Sprintf("%s@%d: %s", phase.Title, phase.Seq, strings.Join(agents, " ")))
	}
	return out
}

// A phase keeps the place it began at, whatever is written after it, and each
// record of it replaces the agents it names.
func TestWorkflowPhases_KeepTheirPlace(t *testing.T) {
	p := foldLines(prompt1, started1, wfCall, wfLaunched, wfScan,
		`T1|{"type":"text","content":"meanwhile"}`, wfVerify, wfScanDone)
	assertStrings(t, "phases", phasesShape(p.State()), []string{"Scan@5: 1:done 2:failed 4:done", "Verify@7: 3:"})
	assertStrings(t, "page", pageShape(newestPage(t, p)), []string{
		"T1: message@1-1 w1:Workflow:background@3-4 workflow_phase@5-8 text@6-6 workflow_phase@7-7",
	})
}

// Whatever settles the run settles the agents nothing was recorded of, and a run
// that goes on past its turn keeps its own.
func TestWorkflowPhases_SettleWithTheRun(t *testing.T) {
	for _, tt := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"its turn over", []string{`T1|{"type":"done"}`}, "3:"},
		{"its turn stopped", []string{`T1|{"type":"interrupted"}`}, "3:"},
		{"completed", []string{`T1|{"type":"tool_result","tool_use_id":"w1","subtype":"background_result"}`}, "3:interrupted(completed)"},
		{"failed", []string{`T1|{"type":"tool_result","tool_use_id":"w1","subtype":"background_result","is_error":true}`}, "3:interrupted(failed)"},
		{"its process gone", []string{`null|{"type":"process_ended"}`}, "3:interrupted(process_ended)"},
		{"lost, with no process_ended", []string{`T1|{"type":"tool_result","tool_use_id":"w1","subtype":"background_lost","is_error":true}`}, "3:interrupted(process_ended)"},
		{"recorded ahead of the outcome", []string{
			`T1|{"type":"workflow_phase","tool_use_id":"w1","phase":2,"title":"Verify","agents":[{"index":3,"phase":2,"state":"interrupted","ended_with_run":"stopped"}]}`,
			`T1|{"type":"tool_result","tool_use_id":"w1","subtype":"background_result","is_error":true}`,
		}, "3:interrupted(stopped)"},
		{"recorded once it is over", []string{
			`null|{"type":"process_ended"}`,
			`null|{"type":"workflow_phase","tool_use_id":"w1","phase":2,"title":"Verify","agents":[{"index":4,"phase":2}]}`,
		}, "3:interrupted(process_ended) 4:interrupted(process_ended)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := fold(append([]string{prompt1, started1, wfCall, wfLaunched, wfVerify}, tt.lines...)...)
			assertStrings(t, "phases", phasesShape(s), []string{"Verify@5: " + tt.want})
		})
	}
}

// A phase that begins with no turn open goes at the end of the newest reply and
// opens none, and its record moves no turn.
func TestWorkflowPhases_BegunWithNoTurnOpen(t *testing.T) {
	p := foldLines(prompt1, started1, wfCall, wfLaunched, `T1|{"type":"text","content":"started"}`, `T1|{"type":"done"}`,
		strings.Replace(wfVerify, "T1|", "null|", 1))
	assertStrings(t, "turns", turnsShape(p.State()), []string{"T1:completed"})
	assertStrings(t, "page", pageShape(newestPage(t, p)), []string{
		"T1: message@1-1 w1:Workflow:background@3-4 text@5-5 workflow_phase@7-7",
	})
}

// A run launched by a subagent is that subagent's work; one whose launch is not
// in the history is nobody's.
func TestWorkflowPhases_FollowTheirLaunch(t *testing.T) {
	p := foldLines(prompt1, started1,
		`T1|{"type":"tool_call","tool_use_id":"s1","tool_name":"Task"}`,
		strings.Replace(wfCall, `"tool_name"`, `"parent_tool_use_id":"s1","tool_name"`, 1), wfLaunched, wfScan,
		strings.Replace(wfScan, `"w1"`, `"gone"`, 1))
	assertStrings(t, "page", pageShape(newestPage(t, p)), []string{
		"T1: message@1-1 s1:Task:running[w1:Workflow:background@4-5 workflow_phase@6-6]@3-6",
	})
}

// Phase indexes are the run's own: another run's, a resumed one's included, are
// other phases.
func TestWorkflowPhases_RunsDoNotMix(t *testing.T) {
	second := strings.NewReplacer(`"w1"`, `"w2"`)
	s := fold(prompt1, started1, wfCall, wfLaunched, wfScan, second.Replace(wfCall), second.Replace(wfLaunched), second.Replace(wfScan),
		`T1|{"type":"tool_result","tool_use_id":"w1","subtype":"background_result"}`)
	assertStrings(t, "phases", phasesShape(s), []string{"Scan@5: 1:interrupted(completed) 2:interrupted(completed)", "Scan@8: 1: 2:"})
}

// The update of the record that settles a run carries the phases it settled.
func TestWorkflowPhases_AreSentWhenTheRunSettlesThem(t *testing.T) {
	records := history(prompt1, started1, wfCall, wfLaunched, wfVerify, `null|{"type":"process_ended"}`)
	p := Fold(records[:5], session.AgentTypeClaude)
	p.TrackChanges()
	p.AppendWritten(records[5])
	var got []agent.WorkflowAgentState
	for _, it := range p.TakeUpdate().Items {
		if phase := it.Item.WorkflowPhase; phase != nil {
			got = append(got, phase.Agents[0].State)
		}
	}
	if len(got) != 1 || got[0] != agent.WorkflowAgentInterrupted {
		t.Errorf("phases in the update = %q, want the one it settled", got)
	}
}
