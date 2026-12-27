package claude

import (
	"encoding/json"
	"log/slog"
	"math"
	"slices"
	"sync"

	"github.com/pockode/server/agent"
)

// unreadMessages remembers the messages handed to the CLI that it has not yet
// read, by the uuid each was sent with. Both ways a message stops being unread
// name it by that uuid and nothing else, so only a sender that stamped them can
// tell whose they are:
//
//   - The CLI reads it: under --replay-user-messages it echoes the message back
//     the moment it folds it into the conversation (readPoint).
//   - A Stop discards it: the interrupt carries cancel_queued, which drops
//     every message the CLI has taken in but not yet folded into the turn it
//     stops — typically one sent while a long foreground tool runs — and the
//     interrupt's response lists their uuids under `cancelled`
//     (discardedMessages). A cancelled message is never echoed.
//
// Each message leaves the set one of those two ways, so it holds no more than
// what the CLI is still holding; what is left when the process ends goes with
// the session.
//
// What is left when a turn ends is also what the CLI does next: it dequeues a
// message queued behind its turn within milliseconds of the turn's result, and
// starts on it, but prints nothing — not even the echo — until the model's
// first output, seconds later. So an ending with messages still unread hands
// over to the turn the earliest of them opens (handOver), rather than leaving
// the session to look idle in that silence. Measured from claude's own
// transcripts, which log each dequeue: it follows a result flagged is_error
// as it follows a finished one, so a failed turn hands over too. A Stop does
// not — its cancel_queued throws them away.
//
// The CLI also ends turns nobody opened. A process resumed after its
// predecessor died with background work running — or was stopped with some —
// first answers the notifications of what was lost with an empty result, and
// only then reads the message it was sent (measured on claude 2.1.357). Such a
// result names what it answers (answersNotification), so it is no ending of a
// message still unread, the turn's opener included.
type unreadMessages struct {
	// sendMu is held from remembering a message to the end of its write, so
	// that ids are in the order the CLI is given them, which is the order it
	// dequeues them in. Only senders take it; the reader never does.
	sendMu sync.Mutex
	// idsMu guards ids and busy, and is never held across a write: the stdout
	// reader takes it for every echo, and a reader waiting on a stdin write —
	// a message of several MB of base64 blocked on a full pipe — would stop
	// draining the CLI's stdout, which is what that write is waiting on.
	idsMu sync.Mutex
	ids   []unreadMessage
	// busy says the CLI is in a turn, as far as this set can tell: from a
	// message sent while it was not, or a handover, until a turn's ending
	// leaves nothing to hand over to. A message sent while not busy opens a
	// turn of its own rather than queueing behind one. Also set when the CLI
	// writes content, since it can start a turn by itself — on a message from
	// another agent, or work it left in the background.
	busy bool
	// sent numbers the messages sent, which is how a Stop knows what came
	// after it (stopped).
	sent uint64
	// stopAt is sent as of the Stop asked for last, and stopEndings how many
	// of the endings it brings — the interrupt's acknowledgement, then the
	// aborted turn's result — are still to come: those are about what was sent
	// before it, whatever comes in between them.
	stopAt      uint64
	stopEndings int
}

// unwritten is the number of a message still being prepared. It is after every
// Stop and every ending: the CLI has not been given the message, so neither can
// be about it.
const unwritten = math.MaxUint64

type unreadMessage struct {
	id string
	// n is the message's place among those sent; unwritten until its write.
	n uint64
	// opensTurn is set on the message the CLI's current turn was opened by:
	// one sent while it was idle, or one an ending handed over to. Its echo
	// comes before anything of that turn, so one still unread when the turn
	// ends is never coming — a turn that failed before reaching the model, an
	// echo that was lost — and the ending lets it go rather than hand over to
	// the very message the turn just answered. A result that answers a
	// notification is not that turn's ending, and keeps it.
	opensTurn bool
}

// send remembers a message, encodes it and writes it. Remembered before either,
// so that the echo can never arrive before its id is known, nor a result be
// read as though no message were on its way: encoding reads the attachments,
// slow enough for one to come in meanwhile. Forgotten again if either fails, as
// nothing reached the CLI. A message with no id cannot be recognised when it
// comes back, so it has no record for a read point or a discard to name; it is
// remembered all the same, as a place in the queue, because the CLI still
// answers it in a turn of its own and the messages behind it wait for that.
func (u *unreadMessages) send(id string, encode func() ([]byte, error), write func([]byte) error) error {
	u.sendMu.Lock()
	defer u.sendMu.Unlock()
	u.idsMu.Lock()
	u.ids = append(u.ids, unreadMessage{id: id, n: unwritten, opensTurn: !u.busy})
	u.busy = true
	u.idsMu.Unlock()

	forget := func(n uint64) {
		u.idsMu.Lock()
		defer u.idsMu.Unlock()
		u.ids = slices.DeleteFunc(u.ids, func(m unreadMessage) bool {
			if m.n != n {
				return false
			}
			// The opener by now, not when it was sent: the turn it was to
			// queue behind may have ended meanwhile and handed over to it.
			if m.opensTurn {
				u.busy = false
			}
			return true
		})
	}
	data, err := encode()
	if err != nil {
		forget(unwritten)
		return err
	}
	n := u.number()
	if err := write(data); err != nil {
		forget(n)
		return err
	}
	return nil
}

// number gives the message about to be written its place. There is only the
// one unwritten: sendMu is held.
func (u *unreadMessages) number() uint64 {
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	u.sent++
	for i := range u.ids {
		if u.ids[i].n == unwritten {
			u.ids[i].n = u.sent
		}
	}
	return u.sent
}

// take forgets id and reports whether it was one of ours still unread. Nil-safe
// for an interrupt marker made without a set.
func (u *unreadMessages) take(id string) bool {
	if u == nil || id == "" {
		return false
	}
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	i := slices.IndexFunc(u.ids, func(m unreadMessage) bool { return m.id == id })
	if i < 0 {
		return false
	}
	u.ids = slices.Delete(u.ids, i, i+1)
	return true
}

// handOver is what a turn's ending leaves the CLI to do: the id of the
// earliest message still unread, which it is starting on now, or "" when
// nothing is left. The message that opened the turn just ended is let go
// first, so a stale entry costs one turn at most, never a session that keeps
// handing over to it. A message with no id is started on too but cannot be
// named, so the ending hands over to nothing; the set still counts the CLI
// busy, so the message after it queues behind it rather than opening a turn.
//
// ofNotification says the result answered a notification rather than a
// message. It then says nothing about any message still unread, so the opener
// is kept and may be what is named: the CLI starts on it now. Nor is it one of
// the endings of a Stop it races, which are still to come.
func (u *unreadMessages) handOver(log *slog.Logger, ofNotification bool) string {
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	if !ofNotification {
		u.stopEndings = 0
		u.dropOpenersLocked(log, u.sent)
	}
	u.busy = len(u.ids) > 0
	if !u.busy {
		return ""
	}
	u.ids[0].opensTurn = true
	return u.ids[0].id
}

// stopRequested marks the point a Stop is asked for, before it is written so
// that its acknowledgement cannot be read first; the returned func takes the
// mark back if the write fails.
func (u *unreadMessages) stopRequested() (undo func()) {
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	at, endings := u.stopAt, u.stopEndings
	u.stopAt, u.stopEndings = u.sent, 2
	return func() {
		u.idsMu.Lock()
		defer u.idsMu.Unlock()
		u.stopAt, u.stopEndings = at, endings
	}
}

// stopped is a Stop ending the turn. What it threw away it reports itself
// (discardedMessages), and the message that opened the turn goes with it: if
// its echo has not come, it is not coming now. Only what was sent before the
// Stop: a Stop ends a turn twice over (stopRequested), and a message sent
// between the two endings opens a turn of its own, which the second must not
// touch. A Stop that brings one ending only leaves the mark until the next
// turn ends. An abort no Stop asked for — a denial that interrupts — ends
// everything sent so far.
func (u *unreadMessages) stopped(log *slog.Logger) {
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	cut := u.sent
	if u.stopEndings > 0 {
		cut = u.stopAt
		u.stopEndings--
	}
	u.dropOpenersLocked(log, cut)
	// One with no id cannot be named by the Stop's list, so whether it was
	// thrown away is unknown; let go of it as the Stop's, as it most likely is.
	u.ids = slices.DeleteFunc(u.ids, func(m unreadMessage) bool { return m.id == "" && m.n <= cut })
	u.busy = slices.ContainsFunc(u.ids, func(m unreadMessage) bool { return m.n > cut })
}

// working is the model writing something, which only a turn does. It leaves
// a Stop's endings to come alone: the aborted stream can still write between
// them.
func (u *unreadMessages) working() {
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	u.busy = true
}

// dropOpenersLocked lets go of the turn openers sent up to message n.
func (u *unreadMessages) dropOpenersLocked(log *slog.Logger, n uint64) {
	u.ids = slices.DeleteFunc(u.ids, func(m unreadMessage) bool {
		drop := m.opensTurn && m.n <= n
		if drop && m.id != "" {
			log.Warn("CLI never echoed the message that opened the turn it ended", "messageId", m.id)
		}
		return drop
	})
}

// queuedHandover stamps a turn's ending with the message it hands over to,
// if any (agent.DoneEvent.NextMessageID). A turn parked on background work is
// not an ending, and leaves the set alone. frame is the one event was parsed
// from.
func queuedHandover(log *slog.Logger, unread *unreadMessages, frame cliEvent, event agent.AgentEvent) agent.AgentEvent {
	switch e := event.(type) {
	case agent.DoneEvent:
		e.NextMessageID = unread.handOver(log, answersNotification(frame))
		return e
	case agent.ErrorEvent:
		e.NextMessageID = unread.handOver(log, answersNotification(frame))
		return e
	case agent.InterruptedEvent:
		unread.stopped(log)
	default:
		// Not a tool result: one can come in for a task that ran in the
		// background, while the CLI itself is idle.
		if t := event.EventType(); t.ActivatesSession() && t != agent.EventTypeToolResult {
			unread.working()
		}
	}
	return event
}

// answersNotification reports a result whose turn was the CLI's own, on a
// background task's notification rather than on a message. Told by origin and
// not by the result being empty: a local command such as /context ends with
// num_turns 0 too, and that is its message's ending. CLIs that put no origin on
// results are read as always answering a message.
func answersNotification(frame cliEvent) bool {
	if frame.Type != "result" || !hasOrigin(frame.Origin) {
		return false
	}
	var origin struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal(frame.Origin, &origin) == nil && origin.Kind == "task-notification"
}

// discardedMessages records each message of ours among the uuids an interrupt
// cancelled. Anything else in the list is not a message Pockode sent — the CLI
// says the list may include uuids it enqueued itself — so it is only logged.
//
// The uuid a message went out with is its record's id (agent.Prompt.ID), so the
// record written for it names that message and nothing needs translating.
func discardedMessages(log *slog.Logger, unread *unreadMessages, cancelled []string) []agent.AgentEvent {
	var events []agent.AgentEvent
	for _, id := range cancelled {
		if !unread.take(id) {
			log.Debug("interrupt cancelled a command Pockode did not send", "uuid", id)
			continue
		}
		log.Info("interrupt discarded an unread message", "messageId", id)
		events = append(events, agent.MessageDiscardedEvent{MessageID: id})
	}
	return events
}

// readPoint turns the CLI echoing a message back into the read point for it
// (agent.MessageIngestedEvent).
//
// Under --replay-user-messages the CLI echoes every message on stdin at the
// moment it folds it into the conversation: at once for one sent while it is
// idle, and for one sent while a foreground tool runs, right after that tool's
// result (measured on claude 2.1.337). So the echo lands between what answers
// the message before and what answers this one, which is exactly where the
// boundary goes.
//
// Only a replay of one of Pockode's own messages counts. The CLI replays other
// things too — its own reminders (isSynthetic), messages that reached it from
// elsewhere (an origin: another agent, a task notification) — and Pockode, the
// only writer to stdin, sends with neither; the uuid must also be one this
// session sent and has not yet seen read. The message that opened the turn is
// echoed like any other and is reported like any other: whether it opened the
// turn is process.Process's to know, and it drops that one by id.
func readPoint(log *slog.Logger, unread *unreadMessages, uuid string, synthetic, hasOrigin bool) []agent.AgentEvent {
	if synthetic || hasOrigin {
		return nil
	}
	if !unread.take(uuid) {
		log.Debug("CLI echoed a message Pockode is not waiting on", "uuid", uuid)
		return nil
	}
	return []agent.AgentEvent{agent.MessageIngestedEvent{MessageID: uuid}}
}
