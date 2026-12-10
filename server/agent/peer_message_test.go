package agent

import (
	"testing"

	"github.com/pockode/server/session"
)

// A peer message is content of the agent's side of the conversation, unlike the
// message records it resembles: the CLI starts a turn for one sent to an idle
// session by itself, so it has to be able to open that turn (as output — it
// came through no prompt), end a background wait (a subagent messaging its
// parent is the CLI coming back), and start the session.
func TestPeerMessage_IsAgentOutput(t *testing.T) {
	rec := PeerMessageEvent{Name: "researcher", Body: "hi"}.Encode()
	if _, ok := rec.(Record); !ok {
		t.Fatal("a peer message is not recorded, so a reload loses it")
	}
	in, ok := TurnInputOf(rec)
	if !ok || in.Signal != session.SignalOutput {
		t.Errorf("signal = %q (ok=%v), want %q", in.Signal, ok, session.SignalOutput)
	}
	if !EventTypePeerMessage.ActivatesSession() {
		t.Error("a peer message is in the agent's conversation and starts the session")
	}
}
