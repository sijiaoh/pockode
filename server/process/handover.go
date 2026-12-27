package process

import (
	"log/slog"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// defaultHandoverLapse is how long a turn an ending handed over to
// (session.TurnInput.NextMessageID) is held open with nothing from the agent
// to show it started on it.
//
// Where the number comes from: Claude prints nothing between dequeuing a
// queued message and the model's first output, 1.3–2.5s in the sessions
// measured. The echo of the message, a thinking estimate, a retry banner or
// a compaction ends the watch early, so the budget only has to outlast a first
// output that comes with none of those, and two minutes is far past any seen.
// What it guards against is the case where the handover was wrong: the CLI
// never read the message (its echo was lost, or it dropped it), so it is idle
// under a turn nothing will end.
const defaultHandoverLapse = 2 * time.Minute

// handoverLapsedError is what the turn a lapsed handover opened, or held open
// (holdsTurn), ends with.
const handoverLapsedError = "Claude did not start on this message, so Pockode stopped waiting for it. Send it again if it still needs an answer."

// handoverWatch is one handover waiting for the agent to show it is working.
type handoverWatch struct {
	turnID string
	timer  *time.Timer
}

// watchHandover keeps a handover from leaving a session running forever.
//
// A handover opens a turn on the agent's behalf, from a message the adapter
// believes the agent holds unread — which is what the agent's own output would
// prove, seconds later. If that belief is wrong, nothing the agent says will
// ever end the turn. So the turn is watched until the agent says anything that
// shows it is working on a request; if the lapse passes first, the turn is
// ended as failed (handoverLapsed), and settles like any other failure. A turn
// held open for its own message (holdsTurn) rests on the same belief and is
// watched the same way.
//
// Called for every event handleEvent took, after its reduction.
func (p *Process) watchHandover(event agent.AgentEvent, in session.TurnInput, reduced bool, transition session.TurnTransition) {
	switch {
	case reduced && transition.HandedOver():
		p.armHandover(transition.State.TurnID)
	case reduced && !transition.State.Open, provesWork(event, in, reduced):
		p.disarmHandover()
	}
}

// provesWork reports an event that only an agent working on a request
// produces: the model's output, its thinking, the agent reading a message, or
// a frame it writes only on the way to the model (agent.SystemEvent.OnRequest:
// a retry, a compaction — either can outlast the lapse on its own). A tool
// result is not among them — one can straggle in from the turn before — and
// nor is the rest of what is noise to the turn: a background task goes on
// reporting while the CLI is idle, and so can other `system` frames (hook
// feedback, a notice), which would leave a wrong handover running for good.
func provesWork(event agent.AgentEvent, in session.TurnInput, reduced bool) bool {
	if reduced && in.Signal == session.SignalOutput {
		return true
	}
	switch e := event.(type) {
	case agent.MessageIngestedEvent, agent.ThinkingDeltaEvent:
		return true
	case agent.SystemEvent:
		return e.OnRequest
	}
	return false
}

// holdsTurn takes a done that is not the ending of the turn it arrived in: it
// hands over to the very message that opened the turn, which the agent has
// therefore not begun to answer. Claude writes one when a resumed process
// answers the notifications of background work lost with the process before it,
// ahead of the message it was sent. The turn is the message's and stays open for
// its reply, rather than ending empty into a second turn on the same message.
//
// Like a handover it goes by the adapter's belief that the message is still
// unread, so it is watched like one: a message the agent never starts on fails
// after the lapse instead of leaving the session running.
//
// Only a done, which says nothing. A failure has something to tell the user,
// so it is recorded as an ending and hands over like any other.
func (p *Process) holdsTurn(log *slog.Logger, event agent.AgentEvent) bool {
	done, ok := event.(agent.DoneEvent)
	if !ok || done.NextMessageID == "" {
		return false
	}
	p.mu.Lock()
	turnID := p.turn.TurnID
	holds := p.turn.Open && p.opener == done.NextMessageID && !p.closed.Load()
	p.mu.Unlock()
	if !holds {
		return false
	}
	log.Info("turn held open, the agent has not read its message yet", "turnId", turnID, "messageId", done.NextMessageID)
	p.armHandover(turnID)
	return true
}

func (p *Process) armHandover(turnID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handover.timer != nil {
		p.handover.timer.Stop()
	}
	p.handover = handoverWatch{turnID: turnID}
	p.handover.timer = time.AfterFunc(p.manager.handoverLapse, func() { p.handoverLapsed(turnID) })
}

func (p *Process) disarmHandover() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handover.timer != nil {
		p.handover.timer.Stop()
	}
	p.handover = handoverWatch{}
}

// handoverLapsed ends the turn a handover opened or held open, if it is still
// the one open and still unproven. Through inject, so the ending is recorded,
// reduced and announced as the agent's own would be, and not at all for a
// process that is already over — which is why a closing process leaves its timer
// to run.
func (p *Process) handoverLapsed(turnID string) {
	p.mu.Lock()
	if p.handover.turnID != turnID {
		p.mu.Unlock()
		return
	}
	p.handover = handoverWatch{}
	open := p.turn.Open && p.turn.TurnID == turnID
	p.mu.Unlock()
	if !open {
		return
	}
	slog.With("sessionId", p.sessionID).Warn("agent did not start on the message a turn was handed over to", "turnId", turnID, "lapse", p.manager.handoverLapse)
	// For this turn only: the stream goroutine is not held off meanwhile — it
	// cannot be, inject re-enters handleEvent from within it — so the agent's
	// own events may move the turn on before this lands, and then it is
	// dropped (session.TurnInput.OnlyTurnID). What is left is an event that
	// proves work reduced at this very moment but not yet watched, with this
	// turn still open: the turn then ends as failed while the CLI works on,
	// and its output opens a turn of its own, as it did before handovers.
	p.inject(agent.ErrorEvent{Error: handoverLapsedError, OnlyTurnID: turnID})
}
