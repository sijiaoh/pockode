package claude

import (
	"log/slog"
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
type unreadMessages struct {
	// idsMu guards ids alone and is never held across a write: the stdout
	// reader takes it for every echo, and a reader waiting on a stdin write —
	// a message of several MB of base64 blocked on a full pipe — would stop
	// draining the CLI's stdout, which is what that write is waiting on.
	idsMu sync.Mutex
	ids   map[string]struct{}
}

// send remembers a message and writes it. Remembered first, so that the echo
// can never arrive before its id is known; forgotten again if the write fails,
// as nothing reached the CLI. A message with no id cannot be recognised when it
// comes back, so it is written and forgotten: it has no record for a read point
// or a discard to name.
func (u *unreadMessages) send(id string, write func() error) error {
	if id == "" {
		return write()
	}
	u.idsMu.Lock()
	if u.ids == nil {
		u.ids = make(map[string]struct{})
	}
	u.ids[id] = struct{}{}
	u.idsMu.Unlock()
	if err := write(); err != nil {
		u.take(id)
		return err
	}
	return nil
}

// take forgets id and reports whether it was one of ours still unread. Nil-safe
// for an interrupt marker made without a set.
func (u *unreadMessages) take(id string) bool {
	if u == nil || id == "" {
		return false
	}
	u.idsMu.Lock()
	defer u.idsMu.Unlock()
	if _, ok := u.ids[id]; !ok {
		return false
	}
	delete(u.ids, id)
	return true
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
