package agent

import (
	"cmp"
	"slices"
	"time"
)

// EventTypeWorkflowPhase is one phase of a workflow run and the agents in it;
// see WorkflowPhaseEvent.
const EventTypeWorkflowPhase EventType = "workflow_phase"

// WorkflowAgentState is where one agent of a workflow run stands.
type WorkflowAgentState string

const (
	WorkflowAgentQueued  WorkflowAgentState = "queued"
	WorkflowAgentRunning WorkflowAgentState = "running"
	WorkflowAgentDone    WorkflowAgentState = "done"
	// WorkflowAgentFailed is an agent that failed by itself.
	WorkflowAgentFailed WorkflowAgentState = "failed"
	// WorkflowAgentInterrupted is an agent cut short because its run ended;
	// WorkflowAgent.EndedWithRun says how the run did.
	WorkflowAgentInterrupted WorkflowAgentState = "interrupted"
	// WorkflowAgentNotStarted is an agent still queued when its run ended.
	WorkflowAgentNotStarted WorkflowAgentState = "not_started"
)

// Ended reports whether the agent has nothing left to do. A state nobody has
// reported yet has not ended.
func (s WorkflowAgentState) Ended() bool {
	switch s {
	case WorkflowAgentDone, WorkflowAgentFailed, WorkflowAgentInterrupted, WorkflowAgentNotStarted:
		return true
	}
	return false
}

// WorkflowRunEnding is how a workflow run ended, as it bears on the agents it
// took with it.
type WorkflowRunEnding string

const (
	// WorkflowRunCompleted is a script that returned without waiting for them.
	WorkflowRunCompleted WorkflowRunEnding = "completed"
	WorkflowRunFailed    WorkflowRunEnding = "failed"
	WorkflowRunStopped   WorkflowRunEnding = "stopped"
	// WorkflowRunProcessEnded is the CLI process going away under the run.
	WorkflowRunProcessEnded WorkflowRunEnding = "process_ended"
)

// WorkflowAgent is one agent of a workflow run as it stood at one moment: what
// a row draws of it, and no more, since a run can have a thousand.
type WorkflowAgent struct {
	// Index names the agent within its run, from its queueing on and through
	// every retry.
	Index int    `json:"index"`
	Label string `json:"label,omitempty"`
	// AgentID is the CLI's id for the agent, which names the record it keeps of
	// the agent's work: with one, workflow_agent.read can be asked for that work.
	// Absent until the agent has started, on a record that only names it, and
	// on every record written before this was kept. A retry or a resumed run may
	// give the agent another one, and a resumed run may go on under the same.
	AgentID string `json:"agent_id,omitempty"`
	// Phase is the index of the agent's phase; absent for an agent outside any.
	Phase int `json:"phase,omitempty"`
	// State is absent when only the agent's name is known: a record written as
	// its phase began, which leaves the state to the live stream.
	State WorkflowAgentState `json:"state,omitempty"`
	// Attempt is which try this is, present from the second on.
	Attempt   int        `json:"attempt,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	// DurationMs is the CLI's own measure of an agent that ended by itself.
	DurationMs int64 `json:"duration_ms,omitempty"`
	SubagentCounts
	// ToolName and ToolSummary are the call a running agent is making now.
	// Present only while they are known to be current: the CLI counts calls
	// more often than it names them, and an older name would misstate what the
	// agent is doing.
	ToolName    string `json:"tool_name,omitempty"`
	ToolSummary string `json:"tool_summary,omitempty"`
	// Cached says the result was reused from the run this one resumes.
	Cached bool `json:"cached,omitempty"`
	// EndedWithRun is how the run ended, on an interrupted agent. Absent there
	// when the CLI did not say how the agent ended.
	EndedWithRun WorkflowRunEnding `json:"ended_with_run,omitempty"`
	// Error is what a failed agent reported, which can be several lines.
	Error string `json:"error,omitempty"`
	// ResultPreview is the beginning of what an agent that finished returned,
	// as the CLI cut it: what is left to show once its record is gone.
	ResultPreview string `json:"result_preview,omitempty"`
}

// EndWithRun is the agent once its run has ended as ending: unchanged if it
// had ended already, otherwise cut short or never started.
func (a WorkflowAgent) EndWithRun(ending WorkflowRunEnding) WorkflowAgent {
	if a.State.Ended() {
		return a
	}
	a.ToolName, a.ToolSummary = "", ""
	if a.State == WorkflowAgentQueued {
		a.State = WorkflowAgentNotStarted
		return a
	}
	a.State, a.EndedWithRun = WorkflowAgentInterrupted, ending
	return a
}

// FindWorkflowAgent is where the agent of index is in agents, which are in index
// order, or where it would go.
func FindWorkflowAgent(agents []WorkflowAgent, index int) (int, bool) {
	return slices.BinarySearchFunc(agents, index, func(a WorkflowAgent, index int) int {
		return cmp.Compare(a.Index, index)
	})
}

// MergeWorkflowAgents is held with each agent of newer in place of the one of
// its index, in index order. An agent newer does not name stays: a list can be
// cut. held is not changed.
func MergeWorkflowAgents(held, newer []WorkflowAgent) []WorkflowAgent {
	merged := slices.Clone(held)
	for _, a := range newer {
		i, found := FindWorkflowAgent(merged, a.Index)
		if found {
			merged[i] = a
		} else {
			merged = slices.Insert(merged, i, a)
		}
	}
	return merged
}

// WorkflowProgress is how the agents of a running workflow stand. Live state:
// it travels on tool_activity, which is never recorded, and each agent in it
// replaces the last one of its index.
type WorkflowProgress struct {
	Agents []WorkflowAgent `json:"agents"`
}

// WorkflowPhaseEvent is one phase of a workflow run and its agents, as they
// stood when it was written. The first one for a phase is written when the
// phase's first agent appears and names the agents known then, without a
// state; it is what gives the phase its place in the transcript. Later ones
// carry how its agents ended, and what each says of an agent replaces what the
// one before said.
//
// How the agents stand meanwhile is live state (WorkflowProgress), and is never
// read back out of one of these. It is Pockode's account of a run going on in
// the background, not output of the agent's, so it moves no turn and does not
// end a background wait (TurnInputOf).
type WorkflowPhaseEvent struct {
	// ToolUseID is the call that launched the run. Not the run's own id, which
	// a resumed run shares with the one it resumes.
	ToolUseID string
	// Phase is the phase's index in the run, 0 for the agents outside any.
	Phase int
	// Title is the phase's; empty for the agents outside any.
	Title string
	// Workflow is the workflow's name.
	Workflow string
	Agents   []WorkflowAgent
}

func (WorkflowPhaseEvent) EventType() EventType { return EventTypeWorkflowPhase }
func (WorkflowPhaseEvent) isAgentEvent()        {}

func (e WorkflowPhaseEvent) ToRecord() WorkflowPhaseRecord {
	return WorkflowPhaseRecord{
		ToolUseID: e.ToolUseID,
		Phase:     e.Phase,
		Title:     e.Title,
		Workflow:  e.Workflow,
		Agents:    e.Agents,
	}
}

func (e WorkflowPhaseEvent) Encode() Wire { return e.ToRecord() }
