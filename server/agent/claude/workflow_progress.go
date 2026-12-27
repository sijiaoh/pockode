package claude

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pockode/server/agent"
)

// Limits on the text kept of an agent, in characters: a run can have a thousand
// agents, all of which a subscriber arriving mid-run is sent. A row shows one
// line of each; the label, the error and the result are whole only in the
// agent's transcript, which shows them from here. The CLI has cut the result
// already (the longest measured was 401 characters).
const (
	maxAgentLabel         = 1000
	maxAgentToolSummary   = 160
	maxAgentError         = 2000
	maxAgentResultPreview = 1000
)

// The entry types of a workflow_progress list, and the states of an agent in it.
const (
	progressTypePhase = "workflow_phase"
	progressTypeAgent = "workflow_agent"

	agentStateStart    = "start"
	agentStateProgress = "progress"
	agentStateDone     = "done"
	agentStateError    = "error"
)

// workflowProgressEntry is one entry of a workflow_progress list: a phase
// (Index, Title) or an agent, as measured on claude 2.1.357. The CLI sends the
// whole list when an agent is queued, starts or ends, and otherwise at the
// first activity about 10s after the last one.
type workflowProgressEntry struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Title string `json:"title"`

	Label      string `json:"label"`
	AgentID    string `json:"agentId"`
	PhaseIndex int    `json:"phaseIndex"`
	PhaseTitle string `json:"phaseTitle"`
	State      string `json:"state"`
	// StartedAt is absent while the agent is queued.
	StartedAt       int64  `json:"startedAt"`
	Attempt         int    `json:"attempt"`
	LastToolName    string `json:"lastToolName"`
	LastToolSummary string `json:"lastToolSummary"`
	Tokens          *int64 `json:"tokens"`
	ToolCalls       *int64 `json:"toolCalls"`
	DurationMs      int64  `json:"durationMs"`
	Cached          bool   `json:"cached"`
	Error           string `json:"error"`
	ResultPreview   string `json:"resultPreview"`
	// EndedWithRun is how the run ended, on an agent the CLI reports as an
	// error only because of that.
	EndedWithRun string `json:"endedWithRun"`
}

// workflowToolCalls is an agent's call count, sent between two lists as its
// calls happen. Absolute, not an increment.
type workflowToolCalls struct {
	Index     int   `json:"index"`
	ToolCalls int64 `json:"toolCalls"`
}

func (e workflowProgressEntry) agent() agent.WorkflowAgent {
	a := agent.WorkflowAgent{
		Index:          e.Index,
		Label:          clip(e.Label, maxAgentLabel),
		AgentID:        e.AgentID,
		Phase:          e.PhaseIndex,
		DurationMs:     e.DurationMs,
		SubagentCounts: agent.SubagentCounts{ToolUses: e.ToolCalls, TotalTokens: e.Tokens},
		Cached:         e.Cached,
	}
	if e.Attempt > 1 {
		a.Attempt = e.Attempt
	}
	if e.StartedAt > 0 {
		at := time.UnixMilli(e.StartedAt).UTC()
		a.StartedAt = &at
	}
	switch e.State {
	case agentStateStart, agentStateProgress:
		a.State = agent.WorkflowAgentRunning
		if e.StartedAt == 0 {
			a.State = agent.WorkflowAgentQueued
		}
	case agentStateDone:
		a.State = agent.WorkflowAgentDone
	case agentStateError:
		a.State = agent.WorkflowAgentFailed
		if e.EndedWithRun != "" {
			a.State, a.EndedWithRun = agent.WorkflowAgentInterrupted, agent.WorkflowRunEnding(e.EndedWithRun)
		}
	}
	switch a.State {
	case agent.WorkflowAgentRunning:
		a.ToolName, a.ToolSummary = e.LastToolName, clip(e.LastToolSummary, maxAgentToolSummary)
	case agent.WorkflowAgentFailed:
		a.Error = clipLines(e.Error, maxAgentError)
	case agent.WorkflowAgentDone:
		a.ResultPreview = clipLines(e.ResultPreview, maxAgentResultPreview)
	}
	return a
}

// clip is the first line of s, cut to limit characters.
func clip(s string, limit int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return clipLines(s, limit)
}

// clipLines is s with its lines kept, cut to limit characters.
func clipLines(s string, limit int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + "…"
}

// workflowRuns are the workflow runs of one CLI process that have not ended, in
// the order they were first heard of. Owned by the goroutine reading the CLI's
// output.
type workflowRuns struct {
	runs []*workflowRun
}

// workflowRun is one run's agents as the CLI last reported them, and what has
// been recorded of them.
type workflowRun struct {
	// toolUseID is the call that launched it, which is what keeps two runs
	// apart: a resumed run has the run id of the one it resumes.
	toolUseID string
	name      string
	// agents are in index order. The slice is replaced, never edited, so what
	// was handed out stays as it was.
	agents []agent.WorkflowAgent
	titles map[int]string
	// recorded holds, by phase, the agents of its newest record that says how
	// they ended; an empty entry is a phase only announced.
	recorded map[int][]agent.WorkflowAgent
}

func (r *workflowRuns) run(call taskCall) *workflowRun {
	for _, run := range r.runs {
		if run.toolUseID == call.toolUseID {
			return run
		}
	}
	run := &workflowRun{
		toolUseID: call.toolUseID,
		name:      call.workflowName,
		titles:    map[int]string{},
		recorded:  map[int][]agent.WorkflowAgent{},
	}
	r.runs = append(r.runs, run)
	return run
}

// progress is what a task_progress frame of a run says: the agents it changed,
// live, and then the record of any phase it began or finished.
//
// Nothing else of the frame is forwarded. Its last_tool_name is an agent's
// label and its description the phase and that label, or the workflow's own
// description, which the launch receipt already gave.
func (r *workflowRuns) progress(log *slog.Logger, frame taskFrame, call taskCall) []agent.AgentEvent {
	run := r.run(call)
	changed := run.applyList(run.readList(log, frame))
	changed = agent.MergeWorkflowAgents(changed, run.applyCounts(readToolCalls(log, frame)))
	if len(changed) == 0 {
		return nil
	}
	events := []agent.AgentEvent{agent.ToolActivityEvent{
		ToolUseID: run.toolUseID,
		Workflow:  &agent.WorkflowProgress{Agents: changed},
	}}
	return append(events, run.phasesReached(changed)...)
}

// end is the last word on a run whose task_notification has arrived: a record
// of every phase whose newest one does not already say it. For the caller to
// put ahead of the run's outcome, which is what ends the live stream the agents
// were followed on.
func (r *workflowRuns) end(log *slog.Logger, frame taskFrame, call taskCall) []agent.AgentEvent {
	run := r.run(call)
	r.forget(run)

	last := run.readList(log, frame)
	run.applyList(last)
	listed := make(map[int]bool, len(last))
	for _, a := range last {
		listed[a.Index] = true
	}
	settled := make([]agent.WorkflowAgent, 0, len(run.agents))
	for _, a := range run.agents {
		if frame.WorkflowProgressOmitted > 0 && !listed[a.Index] && !a.State.Ended() {
			// Cut from the list, so it may well have finished: what became of
			// it is not known, and nothing is claimed.
			a.State = agent.WorkflowAgentRunning
			a = a.EndWithRun("")
		}
		settled = append(settled, a.EndWithRun(agent.WorkflowRunEnding(frame.Status)))
	}
	run.agents = settled

	var events []agent.AgentEvent
	for _, phase := range run.phases(run.agents) {
		if agents := run.inPhase(phase); !reflect.DeepEqual(agents, run.recorded[phase]) {
			events = append(events, run.phaseEvent(phase, agents))
		}
	}
	return events
}

// processGone is the last word on every run the CLI process took with it. Every
// phase is written, whatever was before: an event sent while the process was
// being killed may not have been taken.
func (r *workflowRuns) processGone() []agent.AgentEvent {
	var events []agent.AgentEvent
	for _, run := range r.runs {
		for _, phase := range run.phases(run.agents) {
			agents := run.inPhase(phase)
			for i := range agents {
				agents[i] = agents[i].EndWithRun(agent.WorkflowRunProcessEnded)
			}
			events = append(events, run.phaseEvent(phase, agents))
		}
	}
	r.runs = nil
	return events
}

func (r *workflowRuns) forget(ended *workflowRun) {
	kept := r.runs[:0]
	for _, run := range r.runs {
		if run != ended {
			kept = append(kept, run)
		}
	}
	clear(r.runs[len(kept):])
	r.runs = kept
}

// readList is the agents of a frame's workflow_progress, none when it carries
// no list or one that cannot be read. It takes in the phases' titles on the way.
func (run *workflowRun) readList(log *slog.Logger, frame taskFrame) []agent.WorkflowAgent {
	if len(frame.WorkflowProgress) == 0 {
		return nil
	}
	var entries []workflowProgressEntry
	if err := json.Unmarshal(frame.WorkflowProgress, &entries); err != nil {
		log.Warn("could not read a workflow's progress list; its agents are left as they were", "error", err)
		return nil
	}
	var agents []agent.WorkflowAgent
	for _, e := range entries {
		switch e.Type {
		case progressTypePhase:
			run.titles[e.Index] = e.Title
		case progressTypeAgent:
			agents = append(agents, e.agent())
			if e.PhaseTitle != "" {
				run.titles[e.PhaseIndex] = e.PhaseTitle
			}
		}
	}
	return agents
}

func readToolCalls(log *slog.Logger, frame taskFrame) []workflowToolCalls {
	if len(frame.WorkflowAgentToolCalls) == 0 {
		return nil
	}
	var counts []workflowToolCalls
	if err := json.Unmarshal(frame.WorkflowAgentToolCalls, &counts); err != nil {
		log.Warn("could not read a workflow's tool call counts", "error", err)
		return nil
	}
	return counts
}

// applyList takes in a list and reports the agents it changed. An agent held
// and not listed is left alone: the CLI can cut a list
// (workflow_progress_omitted), and says nothing about the ones it leaves out.
func (run *workflowRun) applyList(listed []agent.WorkflowAgent) []agent.WorkflowAgent {
	var changed []agent.WorkflowAgent
	for _, a := range listed {
		held, known := run.agent(a.Index)
		if known && held.Attempt == a.Attempt && held.ToolUses != nil && (a.ToolUses == nil || *a.ToolUses < *held.ToolUses) {
			// The counts sent since the last list were ahead of this one, so
			// the call it names is not the newest.
			a.ToolUses = held.ToolUses
			a.ToolName, a.ToolSummary = "", ""
		}
		if !known || !reflect.DeepEqual(held, a) {
			changed = append(changed, a)
		}
	}
	run.agents = agent.MergeWorkflowAgents(run.agents, changed)
	return agent.MergeWorkflowAgents(nil, changed)
}

// applyCounts takes in the counts sent between two lists. A count that moved
// means a call newer than the one the last list named.
func (run *workflowRun) applyCounts(counts []workflowToolCalls) []agent.WorkflowAgent {
	var changed []agent.WorkflowAgent
	for _, c := range counts {
		a, known := run.agent(c.Index)
		if !known || a.State.Ended() || (a.ToolUses != nil && *a.ToolUses >= c.ToolCalls) {
			continue
		}
		calls := c.ToolCalls
		a.ToolUses = &calls
		a.ToolName, a.ToolSummary = "", ""
		changed = append(changed, a)
	}
	run.agents = agent.MergeWorkflowAgents(run.agents, changed)
	return agent.MergeWorkflowAgents(nil, changed)
}

func (run *workflowRun) agent(index int) (agent.WorkflowAgent, bool) {
	i, found := agent.FindWorkflowAgent(run.agents, index)
	if !found {
		return agent.WorkflowAgent{}, false
	}
	return run.agents[i], true
}

// phases are the phases of agents, in the order their first agents were queued.
func (run *workflowRun) phases(agents []agent.WorkflowAgent) []int {
	var phases []int
	seen := map[int]bool{}
	for _, a := range agents {
		if !seen[a.Phase] {
			seen[a.Phase] = true
			phases = append(phases, a.Phase)
		}
	}
	return phases
}

// inPhase is a copy of the agents of one phase.
func (run *workflowRun) inPhase(phase int) []agent.WorkflowAgent {
	var agents []agent.WorkflowAgent
	for _, a := range run.agents {
		if a.Phase == phase {
			agents = append(agents, a)
		}
	}
	return agents
}

// phasesReached are the records the agents just changed call for: a phase's
// first, naming its agents, and one saying how they ended once all of them
// have.
//
// A script can put one agent after another into the same phase, which then
// ends with each of them, and every record carries the whole phase. So the next
// one waits until the phase has twice the agents of the last: a phase of n
// agents is recorded about log n times, and the run's end records whatever is
// left. What is not recorded meanwhile is still live state.
func (run *workflowRun) phasesReached(changed []agent.WorkflowAgent) []agent.AgentEvent {
	var events []agent.AgentEvent
	for _, phase := range run.phases(changed) {
		agents := run.inPhase(phase)
		recorded, announced := run.recorded[phase]
		if allEnded(agents) && len(agents) >= 2*len(recorded) {
			run.recorded[phase] = agents
			events = append(events, run.phaseEvent(phase, agents))
			continue
		}
		if announced {
			continue
		}
		run.recorded[phase] = nil
		named := make([]agent.WorkflowAgent, 0, len(agents))
		for _, a := range agents {
			named = append(named, agent.WorkflowAgent{Index: a.Index, Label: a.Label, Phase: a.Phase})
		}
		events = append(events, run.phaseEvent(phase, named))
	}
	return events
}

func allEnded(agents []agent.WorkflowAgent) bool {
	for _, a := range agents {
		if !a.State.Ended() {
			return false
		}
	}
	return true
}

func (run *workflowRun) phaseEvent(phase int, agents []agent.WorkflowAgent) agent.WorkflowPhaseEvent {
	return agent.WorkflowPhaseEvent{
		ToolUseID: run.toolUseID,
		Phase:     phase,
		Title:     run.titles[phase],
		Workflow:  run.name,
		Agents:    agents,
	}
}
