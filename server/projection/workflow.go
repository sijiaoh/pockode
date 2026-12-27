package projection

import (
	"reflect"
	"slices"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// WorkflowPhase is one phase of a workflow run and its agents, folded from the
// records of that phase (agent.WorkflowPhaseRecord) and from what became of the
// call that launched the run.
//
// How the agents of a run still going stand is not here: it is live state, and
// follows the launching call's stream (rpc.ToolStream.WorkflowProgress).
type WorkflowPhase struct {
	// ToolUseID is the call that launched the run.
	ToolUseID string
	// Phase is the phase's index in the run, 0 for the agents outside any.
	Phase    int
	Title    string
	Workflow string
	// Agents are in index order. The slice is replaced, never edited.
	Agents []agent.WorkflowAgent
	// Seq is where the phase began.
	Seq session.HistorySeq
}

type phaseStated struct{ phase agent.WorkflowPhaseRecord }

func (phaseStated) isFact() {}

// phaseStated folds a phase record in. One whose launching call is not in the
// history says nothing: nothing could ever settle its agents.
func (p *Projection) phaseStated(rec agent.WorkflowPhaseRecord, line agent.InferredLine) {
	launch, ok := p.item(rec.ToolUseID)
	if !ok {
		return
	}
	i, known := p.workflowPhase(rec.ToolUseID, rec.Phase)
	if !known {
		i = len(p.state.WorkflowPhases)
		p.state.WorkflowPhases = append(p.state.WorkflowPhases, WorkflowPhase{
			ToolUseID: rec.ToolUseID, Phase: rec.Phase, Seq: line.Seq,
		})
		p.phases[rec.ToolUseID] = append(p.phases[rec.ToolUseID], i)
		turn := p.t.turnOf(line.Turn.ID())
		if turn < 0 {
			// Begun with no turn open. It goes with the newest one, since an
			// item in none would stand as a reply of its own.
			turn = len(p.state.Turns) - 1
		}
		p.t.phaseEntry = append(p.t.phaseEntry, p.t.add(entry{
			kind: KindWorkflowPhase, turn: turn, parent: launch.ParentToolUseID, ref: i,
		}))
	}
	p.t.touch(p.t.phaseEntry[i])

	phase := &p.state.WorkflowPhases[i]
	phase.Title, phase.Workflow = rec.Title, rec.Workflow
	phase.Agents = agent.MergeWorkflowAgents(phase.Agents, rec.Agents)
	if ending, over := runEnding(launch); over {
		p.endPhase(i, ending)
	}
}

func (p *Projection) workflowPhase(toolUseID string, phase int) (int, bool) {
	for _, i := range p.phases[toolUseID] {
		if p.state.WorkflowPhases[i].Phase == phase {
			return i, true
		}
	}
	return 0, false
}

// endRun settles the agents of the run item launched, once item is settled:
// whatever settled it, nothing will report on them any more. The records written
// ahead of an outcome have usually said how each ended, and it then changes
// nothing.
func (p *Projection) endRun(item *Item) {
	ending, over := runEnding(item)
	if !over {
		return
	}
	for _, i := range p.phases[item.ToolUseID] {
		if p.endPhase(i, ending) {
			p.t.mark(p.t.phaseEntry[i])
		}
	}
}

func (p *Projection) endPhase(i int, ending agent.WorkflowRunEnding) (changed bool) {
	phase := &p.state.WorkflowPhases[i]
	agents := slices.Clone(phase.Agents)
	for n := range agents {
		agents[n] = agents[n].EndWithRun(ending)
	}
	if reflect.DeepEqual(agents, phase.Agents) {
		return false
	}
	phase.Agents = agents
	return true
}

// runEnding is how the run item launched ended, as far as the item says; over is
// false while it goes on. A stopped run's outcome is recorded as a failure, but
// its agents' endings were recorded ahead of it.
func runEnding(item *Item) (ending agent.WorkflowRunEnding, over bool) {
	switch item.Status {
	case ItemRunning, ItemBackground, ItemAwaitingPermission:
		return "", false
	case ItemSucceeded:
		return agent.WorkflowRunCompleted, true
	case ItemInterrupted:
		if item.LostWithProcess {
			return agent.WorkflowRunProcessEnded, true
		}
		return agent.WorkflowRunStopped, true
	}
	if item.LostWithProcess {
		return agent.WorkflowRunProcessEnded, true
	}
	return agent.WorkflowRunFailed, true
}

// WorkflowAgent is agent index of the run toolUseID launched, as recorded, and
// what the launch reported of the run: nil before its receipt. ok is false when
// no record names the agent; run is still the launch's then.
func (p *Projection) WorkflowAgent(toolUseID string, index int) (a agent.WorkflowAgent, run *agent.WorkflowReport, ok bool) {
	launch, ok := p.item(toolUseID)
	if !ok {
		return agent.WorkflowAgent{}, nil, false
	}
	if launch.Result != nil {
		run = launch.Result.Workflow
	}
	for _, i := range p.phases[toolUseID] {
		agents := p.state.WorkflowPhases[i].Agents
		if n, found := agent.FindWorkflowAgent(agents, index); found {
			return agents[n], run, true
		}
	}
	return agent.WorkflowAgent{}, run, false
}
