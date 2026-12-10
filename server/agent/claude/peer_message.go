package claude

import (
	"encoding/json"
	"log/slog"

	"github.com/pockode/server/agent"
)

// cliPeerOrigin is the `origin` of a replayed user frame, read as far as a peer
// message needs (SDKMessageOrigin in the Agent SDK's typings). Every field but
// Kind is the sender's own assertion.
type cliPeerOrigin struct {
	Kind         string `json:"kind"`
	From         string `json:"from"`
	Name         string `json:"name"`
	Body         string `json:"body"`
	SenderTaskID string `json:"senderTaskId"`
}

// peerMessage reads a replayed user frame as a message another agent sent this
// session, and reports false for every other replay.
//
// The CLI injects such a message into the conversation itself — from a
// subagent's or teammate's SendMessage, or from another session — and only
// shows it on stdout as a replay with an origin of kind "peer" (measured on
// claude 2.1.337). For an idle session the CLI then starts a turn by itself,
// and the replay arrives ahead of that turn's output, so the record lands where
// the turn opens.
//
// The other origins are not peer messages and stay ignored: a task
// notification, for one, is already reported through the system frames. So is
// a peer replay inside a subagent's thread (parent_tool_use_id set), which has
// not been seen: recorded as the main conversation's it would open a main turn
// the CLI never runs, and nothing nests it under its subagent yet.
func peerMessage(log *slog.Logger, event cliEvent) (agent.PeerMessageEvent, bool) {
	if !hasOrigin(event.Origin) {
		return agent.PeerMessageEvent{}, false
	}
	var origin cliPeerOrigin
	if err := json.Unmarshal(event.Origin, &origin); err != nil || origin.Kind != "peer" {
		return agent.PeerMessageEvent{}, false
	}
	if event.ParentToolUseID != "" {
		log.Warn("ignoring a peer message replayed inside a subagent", "parentToolUseId", event.ParentToolUseID)
		return agent.PeerMessageEvent{}, false
	}
	msg := agent.PeerMessageEvent{
		Name:         origin.Name,
		From:         origin.From,
		Body:         origin.Body,
		SenderTaskID: origin.SenderTaskID,
	}
	if msg.Body == "" {
		msg.Content = deliveredContent(event.Message)
	}
	return msg, true
}

// deliveredContent is a user frame's message as the model was handed it, for a
// peer message the CLI gave no body for. The CLI sends it as a string; anything
// else is kept raw rather than dropped.
func deliveredContent(message json.RawMessage) string {
	var asString cliMessageString
	if err := json.Unmarshal(message, &asString); err == nil {
		return asString.Content
	}
	return string(message)
}
