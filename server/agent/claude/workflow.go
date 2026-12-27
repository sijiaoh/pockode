package claude

import (
	"encoding/json"

	"github.com/pockode/server/agent"
)

// workflowTool runs a script that orchestrates subagents, always in the
// background.
const workflowTool = "Workflow"

// workflowToolUseResult is the part of a workflow launch's tool_use_result that
// says which run it started, measured on claude 2.1.357. runId is the
// workflow's own id; the run_id on its task_started is a different one, which
// names no workflow run.
type workflowToolUseResult struct {
	WorkflowName  string `json:"workflowName"`
	Summary       string `json:"summary"`
	RunID         string `json:"runId"`
	TranscriptDir string `json:"transcriptDir"`
	ScriptPath    string `json:"scriptPath"`
}

// reportedWorkflow is the run a workflow call launched, or nil when the call is
// not a workflow's or launched none (a script that does not parse). Like
// reportedSubagent, read only from a frame holding one result.
func reportedWorkflow(toolName string, toolUseResult json.RawMessage) *agent.WorkflowReport {
	if toolName != workflowTool || len(toolUseResult) == 0 || toolUseResult[0] != '{' {
		return nil
	}
	var r workflowToolUseResult
	if err := json.Unmarshal(toolUseResult, &r); err != nil {
		return nil
	}
	report := agent.WorkflowReport{
		Name:          r.WorkflowName,
		Description:   r.Summary,
		RunID:         r.RunID,
		TranscriptDir: r.TranscriptDir,
		ScriptPath:    r.ScriptPath,
	}
	if report == (agent.WorkflowReport{}) {
		return nil
	}
	return &report
}
