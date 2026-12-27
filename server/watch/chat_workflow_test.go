package watch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
)

// These run in a synctest bubble, so the time between two pushes is fake time
// and exact.

func workflowLive(id string, agents ...agent.WorkflowAgent) agent.ToolActivityLiveEvent {
	return agent.ToolActivityLiveEvent{ToolUseID: id, WorkflowProgress: &agent.WorkflowProgress{Agents: agents}}
}

func inState(index int, state agent.WorkflowAgentState) agent.WorkflowAgent {
	return agent.WorkflowAgent{Index: index, Phase: 1, State: state}
}

func progressShape(p *agent.WorkflowProgress) string {
	if p == nil {
		return "none"
	}
	var out []string
	for _, a := range p.Agents {
		out = append(out, fmt.Sprintf("%d:%s", a.Index, a.State))
	}
	return strings.Join(out, " ")
}

// sent is what a subscriber received: a workflow delta as "call: agents", a
// whole one marked "whole", an update as the kinds of its items and the streams
// it ended.
func sent(t *testing.T, got []Notification) []string {
	t.Helper()
	var out []string
	for _, n := range got {
		if n.Method == ChatDeltaMethod {
			d := deltaOf(t, n).Tool
			shape := d.ToolUseID + ": " + progressShape(d.WorkflowProgress)
			if d.Replace {
				shape = "whole " + shape
			}
			out = append(out, shape)
			continue
		}
		u := updateOf(t, n)
		shape := "update"
		for _, it := range u.Items {
			shape += " " + string(it.Item.Kind)
		}
		if u.StreamsEnded != nil {
			shape += " ended " + strings.Join(u.StreamsEnded.Tools, " ")
		}
		out = append(out, shape)
	}
	return out
}

func assertSent(t *testing.T, got []Notification, want ...string) {
	t.Helper()
	if shapes := sent(t, got); !slices.Equal(shapes, want) {
		t.Errorf("sent\n  %s\nwant\n  %s", strings.Join(shapes, "\n  "), strings.Join(want, "\n  "))
	}
}

func launchWorkflow(e *chatEnv, id string) {
	e.write("T1", agent.ToolCallRecord{ToolUseID: id, ToolName: "Workflow"})
	e.write("T1", agent.ToolResultRecord{ToolUseID: id, Subtype: agent.ToolResultBackgroundStarted})
}

// A run's agents are pushed at most once a second, each push holding only those
// that changed, as they last stood; the last change before a quiet stretch is
// not left waiting for the next one. Another run is held to its own second.
func TestChatMessagesWatcher_WorkflowProgressIsPacedPerRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newChatEnv(t)
		e.write("T1", agent.TurnStartedRecord{TurnID: "T1", Origin: agent.TurnOriginOutput})
		launchWorkflow(e, "w1")
		launchWorkflow(e, "w2")
		n := newGatedNotifier(true)
		e.subscribe("sub", n)

		e.live(workflowLive("w1", inState(1, agent.WorkflowAgentQueued), inState(2, agent.WorkflowAgentQueued), inState(3, agent.WorkflowAgentQueued)))
		for range 20 {
			e.live(workflowLive("w1", inState(1, agent.WorkflowAgentRunning)))
			time.Sleep(20 * time.Millisecond)
		}
		e.live(workflowLive("w1", inState(1, agent.WorkflowAgentDone)))
		e.live(workflowLive("w1", inState(2, agent.WorkflowAgentRunning)))
		e.live(workflowLive("w2", inState(1, agent.WorkflowAgentRunning)))
		synctest.Wait()
		assertSent(t, n.received(), "w1: 1:queued 2:queued 3:queued", "w2: 1:running")

		time.Sleep(workflowPushInterval)
		synctest.Wait()
		assertSent(t, n.received()[2:], "w1: 1:done 2:running")

		time.Sleep(time.Minute)
		synctest.Wait()
		if extra := n.received()[3:]; len(extra) != 0 {
			t.Errorf("sent %q with nothing changed", sent(t, extra))
		}
	})
}

// A subscriber arriving mid-run, or again after losing its connection, starts
// from every agent as it stands, and is not sent again what it started from.
func TestChatMessagesWatcher_WorkflowProgressSurvivesAReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newChatEnv(t)
		e.write("T1", agent.TurnStartedRecord{TurnID: "T1", Origin: agent.TurnOriginOutput})
		launchWorkflow(e, "w1")
		// The run goes on past the turn that launched it.
		e.write("T1", agent.DoneRecord{})
		e.live(workflowLive("w1", inState(1, agent.WorkflowAgentRunning), inState(2, agent.WorkflowAgentRunning)))
		e.live(workflowLive("w1", inState(1, agent.WorkflowAgentDone)))

		n := newGatedNotifier(true)
		_, streams := e.subscribe("sub", n)
		if got := progressShape(streams.Tools["w1"].WorkflowProgress); got != "1:done 2:running" {
			t.Errorf("the run in the snapshot = %q", got)
		}
		time.Sleep(2 * workflowPushInterval)
		synctest.Wait()
		assertSent(t, n.received())
		e.live(workflowLive("w1", inState(2, agent.WorkflowAgentDone)))
		synctest.Wait()
		assertSent(t, n.received(), "w1: 2:done")
		if got := progressShape(streams.Tools["w1"].WorkflowProgress); got != "1:done 2:running" {
			t.Errorf("the snapshot already handed out became %q", got)
		}
	})
}

// A phase's record is preceded by what is pending of its run, so that neither is
// seen without the other; the run's outcome ends the stream, and nothing
// pending follows it.
func TestChatMessagesWatcher_WorkflowRecordsAndProgressKeepTheirOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newChatEnv(t)
		e.write("T1", agent.TurnStartedRecord{TurnID: "T1", Origin: agent.TurnOriginOutput})
		n := newGatedNotifier(true)
		e.subscribe("sub", n)
		launchWorkflow(e, "w1")

		e.live(workflowLive("w1", inState(1, agent.WorkflowAgentRunning)))
		e.live(workflowLive("w1", inState(2, agent.WorkflowAgentRunning)))
		e.write("T1", agent.WorkflowPhaseRecord{ToolUseID: "w1", Phase: 1, Agents: []agent.WorkflowAgent{{Index: 1, Phase: 1}, {Index: 2, Phase: 1}}})
		e.live(workflowLive("w1", inState(2, agent.WorkflowAgentDone)))
		e.write("T1", agent.ToolResultRecord{ToolUseID: "w1", Subtype: agent.ToolResultBackgroundResult})
		time.Sleep(time.Minute)
		synctest.Wait()
		assertSent(t, n.received()[2:],
			"w1: 1:running", "w1: 2:running", "update "+string(projection.KindWorkflowPhase),
			"w1: 2:done", "update tool workflow_phase ended w1")
	})
}

// A subscriber that was turned away a piece is sent the whole run instead.
func TestChatMessagesWatcher_ALostPieceOfAWorkflowIsMadeUpFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newChatEnv(t)
		e.write("T1", agent.TurnStartedRecord{TurnID: "T1", Origin: agent.TurnOriginOutput})
		launchWorkflow(e, "w1")
		n := newGatedNotifier(false)
		if _, err := e.w.Subscribe(t.Context(), "sub", n, "sess", 0, session.NoHistorySeq); err != nil {
			t.Fatal(err)
		}
		e.writeTexts(chatQueueSize/2 + 5)
		e.live(workflowLive("w1", inState(1, agent.WorkflowAgentRunning)))
		n.open()
		synctest.Wait()
		before := len(n.received())
		time.Sleep(workflowPushInterval)
		e.live(workflowLive("w1", inState(2, agent.WorkflowAgentRunning)))
		synctest.Wait()
		assertSent(t, n.received()[before:], "whole w1: 1:running 2:running")
	})
}
