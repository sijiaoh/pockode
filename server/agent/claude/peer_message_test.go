package claude

import (
	"strings"
	"testing"

	"github.com/pockode/server/agent"
)

// peerReplayLine is a message another agent sent, as claude 2.1.337 replays it
// under --replay-user-messages: string content, both flags, and a peer origin.
func peerReplayLine(content, origin string) string {
	return `{"type":"user","message":{"role":"user","content":` + content + `},` +
		`"session_id":"s","parent_tool_use_id":null,"uuid":"cli-minted","timestamp":"2026-12-10T10:13:36.736Z",` +
		`"isReplay":true,"isSynthetic":true,"origin":` + origin + "}\n"
}

// A peer's message is recorded as reported speech: the sender's name and the
// body the CLI decoded, never the envelope around it. Without a body — several
// messages coalesced into one delivery — the content goes in as delivered,
// unparsed.
func TestSession_PeerMessageIsRecorded(t *testing.T) {
	delivered := `Another Claude session sent a message:\n<agent-message from=\"a\">hi</agent-message>`
	for _, tc := range []struct {
		name string
		line string
		want agent.PeerMessageEvent
	}{
		{
			"from a subagent, with a body",
			peerReplayLine(`"`+delivered+`"`, `{"kind":"peer","from":"agent-1","name":"researcher","body":"hi","senderTaskId":"task-7"}`),
			agent.PeerMessageEvent{Name: "researcher", From: "agent-1", Body: "hi", SenderTaskID: "task-7"},
		},
		{
			"coalesced, no body",
			peerReplayLine(`"`+delivered+`"`, `{"kind":"peer","from":"uds:/tmp/x","name":"other"}`),
			agent.PeerMessageEvent{Name: "other", From: "uds:/tmp/x", Content: "Another Claude session sent a message:\n<agent-message from=\"a\">hi</agent-message>"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runSessionStream(t, sentSession(t), tc.line)
			if want := []agent.AgentEvent{tc.want}; !agentEventsEqual(got, want) {
				t.Errorf("got %#v, want %#v", got, want)
			}
		})
	}
}

// A peer message is not a read point, even if it arrives under an id Pockode
// is waiting on: that message is still unread, and its own echo marks it.
func TestSession_PeerMessageIsNotAReadPoint(t *testing.T) {
	sess := sentSession(t, agent.Prompt{Text: "hi", ID: "msg-1"})
	line := replayLine("msg-1", "hello", `,"origin":{"kind":"peer","from":"f","body":"hello"}`)

	got := runSessionStream(t, sess, line+replayLine("msg-1", "hi", ""))

	want := []agent.AgentEvent{
		agent.PeerMessageEvent{From: "f", Body: "hello"},
		agent.MessageIngestedEvent{MessageID: "msg-1"},
	}
	if !agentEventsEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

// A peer replay inside a subagent's thread is not the main conversation's: read
// as such it would open a main turn the CLI never runs.
func TestSession_PeerMessageInsideASubagentIsIgnored(t *testing.T) {
	line := strings.Replace(peerReplayLine(`"hi"`, `{"kind":"peer","from":"f","body":"hi"}`),
		`"parent_tool_use_id":null`, `"parent_tool_use_id":"task-1"`, 1)
	if got := runSessionStream(t, sentSession(t), line); len(got) != 0 {
		t.Errorf("got %#v, want nothing", got)
	}
}

// Another agent's message too large to buffer cannot be recorded, and unlike
// an echo of Pockode's own it is in no other record: the user is told.
func TestSession_OversizedPeerMessageIsReported(t *testing.T) {
	head := `{"type":"user","message":{"role":"user","content":"`
	rest := `"},"session_id":"s","parent_tool_use_id":null,"uuid":"cli-minted","timestamp":"2026-12-10T10:13:36.736Z",` +
		`"isReplay":true,"isSynthetic":true,"origin":{"kind":"peer","from":"f"}}`
	data := strings.Repeat("A", agent.MaxLineBytes+10-len(head)-len(rest))
	got := runSessionStream(t, sentSession(t), head+data+rest+"\n")
	if len(got) != 1 {
		t.Fatalf("got %#v, want one warning", got)
	}
	if w, ok := got[0].(agent.WarningEvent); !ok || w.Code != "scanner_buffer_overflow" {
		t.Errorf("got %#v, want a scanner_buffer_overflow warning", got[0])
	}
}
