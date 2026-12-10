package agent

import "time"

// EventTypePeerMessage is a message another agent sent this session; see
// PeerMessageEvent.
const EventTypePeerMessage EventType = "peer_message"

// PeerMessageEvent is a message another agent put into this session's
// conversation by itself: a background subagent or a teammate calling
// SendMessage, or another session reaching this one through cross-session
// messaging. Only Claude reports one, from the CLI's replay of the message
// (an `origin` of kind "peer").
//
// It is not a MessageEvent. A message record is something sent *to* the agent
// through Pockode: it opens or joins a turn on the send path, waits to be read
// (message_ingested), can be thrown away by a Stop (message_discarded), and
// carries resend and fork actions. None of that is true of this one — the CLI
// took it in before Pockode heard of it, so it is already read, nothing can
// discard it and resending it would forge it. It is something the agent's side
// of the conversation received, and is recorded as that: content, which opens a
// turn when the session is idle like any other agent output (the CLI starts a
// turn for it by itself) and never through the prompt path.
//
// Everything on it is what the sender asserted, carried as reported speech.
type PeerMessageEvent struct {
	// Name is the sender's display name, as the CLI normalized it. Empty when
	// the CLI gave none.
	Name string
	// From is the address the sender gave for replies. Sender-authored and
	// forgeable by any process of the same user: never an identity to trust.
	From string
	// Body is the message with the CLI's envelope stripped, byte-exact with
	// what the model read. Empty when the CLI gave none — several messages
	// coalesced into one delivery, or a sender too old to declare one — and
	// then Content is set instead.
	Body string
	// Content is the message as it was delivered, envelope and all, when there
	// is no Body. Kept unparsed on purpose: the envelope's format is the CLI's,
	// and its own Body is the only faithful reading of it.
	Content string
	// SenderTaskID is the CLI's task id of the subagent or teammate that sent
	// it; empty for a message from another session.
	SenderTaskID string
	// ObservedAt is when the message reached Pockode; see ObserveAt.
	ObservedAt time.Time
}

func (PeerMessageEvent) EventType() EventType { return EventTypePeerMessage }
func (PeerMessageEvent) isAgentEvent()        {}

func (e PeerMessageEvent) ToRecord() PeerMessageRecord {
	return PeerMessageRecord{
		Name:         e.Name,
		From:         e.From,
		Body:         e.Body,
		Content:      e.Content,
		SenderTaskID: e.SenderTaskID,
		ObservedAt:   optionalTime(e.ObservedAt),
	}
}

func (e PeerMessageEvent) Encode() Wire { return e.ToRecord() }
