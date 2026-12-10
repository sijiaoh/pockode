package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pockode/server/agent"
)

// stopAfter sends prompts, then a Stop, and returns the session's pending
// requests, the request id of the interrupt, and every line written to stdin.
func stopAfter(t *testing.T, prompts ...agent.Prompt) (*sync.Map, string, []string) {
	t.Helper()
	var buf bytes.Buffer
	pending := &sync.Map{}
	sess := &cliSession{log: testLogger(), stdin: nopWriteCloser{&buf}, pendingRequests: pending, backgroundTasks: &backgroundTaskTracker{}}
	for _, p := range prompts {
		if err := sess.SendMessage(p); err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
	}
	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var interrupt controlRequestOut
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &interrupt); err != nil {
		t.Fatalf("unparseable interrupt %q: %v", lines[len(lines)-1], err)
	}
	return pending, interrupt.RequestID, lines
}

func interruptAck(requestID, cancelled string) []byte {
	return []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + requestID + `","response":{"still_queued":[],"cancelled":` + cancelled + `}}}`)
}

// A Stop's cancel_queued drops messages the turn had not read yet. The CLI
// names them only by the uuid they were sent with, so each message carries its
// record's id, and every one of ours the interrupt cancelled is recorded as
// discarded under that id — before the ending, inside the turn that was stopped.
func TestSession_StopReportsTheMessagesItDiscarded(t *testing.T) {
	pending, requestID, lines := stopAfter(t,
		agent.Prompt{Text: "run the long build", ID: "msg-1"},
		agent.Prompt{Text: "actually,\n  do X instead", ID: "msg-2"},
	)

	for i, want := range []string{"msg-1", "msg-2"} {
		var msg userMessage
		if err := json.Unmarshal([]byte(lines[i]), &msg); err != nil {
			t.Fatalf("unparseable message %q: %v", lines[i], err)
		}
		if msg.UUID != want {
			t.Errorf("message %d sent with uuid %q, want %q", i, msg.UUID, want)
		}
	}

	// The CLI may list uuids it enqueued itself; those are not Pockode's to report.
	events := parseTestLine(testLogger(), interruptAck(requestID, `["msg-2","cli-internal"]`), pending)

	want := []agent.AgentEvent{
		agent.MessageDiscardedEvent{MessageID: "msg-2"},
		agent.InterruptedEvent{},
	}
	if !agentEventsEqual(events, want) {
		t.Errorf("got %#v, want %#v", events, want)
	}
}

func TestSession_StopThatDiscardsNothingReportsNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		ack  func(requestID string) []byte
	}{
		{"empty list", func(id string) []byte { return interruptAck(id, `[]`) }},
		// A CLI without interrupt_cancel_queued_v1 keeps the messages, and says nothing.
		{"no list", func(id string) []byte {
			return []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + id + `"}}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pending, requestID, _ := stopAfter(t, agent.Prompt{Text: "hello", ID: "msg-1"})
			events := parseTestLine(testLogger(), tc.ack(requestID), pending)
			if !agentEventsEqual(events, []agent.AgentEvent{agent.InterruptedEvent{}}) {
				t.Errorf("got %#v, want only InterruptedEvent", events)
			}
		})
	}
}

// A message whose record failed to be written has no id, and must not go out
// claiming one.
func TestSession_SendMessage_NoIDNoUUID(t *testing.T) {
	var buf bytes.Buffer
	sess := &cliSession{log: testLogger(), stdin: nopWriteCloser{&buf}}
	if err := sess.SendMessage(agent.Prompt{Text: "hello"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if strings.Contains(buf.String(), `"uuid"`) {
		t.Errorf("message without an id sent a uuid: %s", buf.String())
	}
}

// sentSession is a session that has handed the CLI the given prompts.
func sentSession(t *testing.T, prompts ...agent.Prompt) *cliSession {
	t.Helper()
	var buf bytes.Buffer
	sess := &cliSession{log: testLogger(), stdin: nopWriteCloser{&buf}, pendingRequests: &sync.Map{}, backgroundTasks: &backgroundTaskTracker{}}
	for _, p := range prompts {
		if err := sess.SendMessage(p); err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
	}
	return sess
}

// replayLine is the CLI echoing a message back under --replay-user-messages, in
// the shape claude 2.1.337 writes it: the message first, the uuid and the flag
// after it. extra goes in at the end, for the fields a replay of something not
// Pockode's carries.
func replayLine(uuid, text, extra string) string {
	return `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"` + text + `"}]},` +
		`"session_id":"s","parent_tool_use_id":null,"uuid":"` + uuid + `","timestamp":"2026-12-10T10:13:36.736Z","isReplay":true` + extra + "}\n"
}

// The CLI echoes a message back at the moment it folds it into the
// conversation, and that echo is the read point for it. Only once: the message
// is read, and a second echo of it would cut the transcript twice.
func TestSession_EchoOfOwnMessageIsItsReadPoint(t *testing.T) {
	sess := sentSession(t, agent.Prompt{Text: "first", ID: "msg-1"}, agent.Prompt{Text: "second", ID: "msg-2"})

	got := runSessionStream(t, sess, replayLine("msg-2", "second", "")+replayLine("msg-2", "second", ""))

	want := []agent.AgentEvent{agent.MessageIngestedEvent{MessageID: "msg-2"}}
	if !agentEventsEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

// Every other replay is ignored — not shown as the agent's output, and no read
// point. Pockode is the only writer to stdin and sends with neither flag, so a
// replay carrying one is somebody else's message even under one of our ids.
// (A peer's is recorded as what it is; see TestSession_PeerMessageIsRecorded.)
func TestSession_OtherReplaysAreIgnored(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prompt agent.Prompt
		line   string
	}{
		{"synthetic", agent.Prompt{Text: "hi", ID: "msg-1"}, replayLine("msg-1", "reminder", `,"isSynthetic":true`)},
		{"from a channel", agent.Prompt{Text: "hi", ID: "msg-1"}, replayLine("msg-1", "hello from a channel", `,"origin":{"kind":"channel","server":"x"}`)},
		// Among them the echo of a message sent without an id (see
		// TestSession_SendMessage_NoIDNoUUID), which the CLI mints one for.
		{"a uuid Pockode did not send", agent.Prompt{Text: "hi", ID: "msg-1"}, replayLine("cli-minted", "hi", "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := sentSession(t, tc.prompt)
			if got := runSessionStream(t, sess, tc.line); len(got) != 0 {
				t.Errorf("got %#v, want nothing", got)
			}
		})
	}
}

// What an interrupt says in the conversation is not an echo, and stays out of
// the transcript as it always has.
func TestSession_InterruptNoticeIsIgnored(t *testing.T) {
	sess := sentSession(t, agent.Prompt{Text: "hi", ID: "msg-1"})
	line := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]},"session_id":"s","parent_tool_use_id":null,"uuid":"cli-minted"}` + "\n"
	if got := runSessionStream(t, sess, line); len(got) != 0 {
		t.Errorf("got %#v, want nothing", got)
	}
}

// A message a Stop discarded is never read — the CLI does not echo it — and
// must not be claimed read if anything named it later. One the Stop did not
// discard is still waiting, and gets its read point when it comes.
func TestSession_StopLeavesOnlyTheSurvivorsUnread(t *testing.T) {
	sess := sentSession(t, agent.Prompt{Text: "first", ID: "msg-1"}, agent.Prompt{Text: "second", ID: "msg-2"})
	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt: %v", err)
	}
	var requestID string
	sess.pendingRequests.Range(func(k, _ any) bool { requestID = k.(string); return false })

	got := runSessionStream(t, sess,
		string(interruptAck(requestID, `["msg-2"]`))+"\n"+replayLine("msg-2", "second", "")+replayLine("msg-1", "first", ""))

	want := []agent.AgentEvent{
		agent.MessageDiscardedEvent{MessageID: "msg-2"},
		agent.InterruptedEvent{},
		agent.MessageIngestedEvent{MessageID: "msg-1"},
	}
	if !agentEventsEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

// A message carrying images is echoed with their base64, which can run past
// the line buffer and take the uuid at the end of the frame with it. The echo
// is still the read point, and nothing is lost the user is owed a warning for:
// the message is already in the transcript.
func TestSession_OversizedEchoIsStillItsReadPoint(t *testing.T) {
	head := `{"type":"user","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`
	rest := `"}},{"type":"text","text":"look"}]},` +
		`"session_id":"s","parent_tool_use_id":null,"uuid":"msg-1","timestamp":"2026-12-10T10:13:36.736Z","isReplay":true}`
	for _, tc := range []struct {
		name string
		over int // how far past the ceiling the line runs
	}{
		{"far over the ceiling", agent.MaxLineBytes},
		// The uuid is then in the head, and the tail has to reach back for it.
		{"just over the ceiling", 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := sentSession(t, agent.Prompt{Text: "look", ID: "msg-1"})
			data := strings.Repeat("A", agent.MaxLineBytes+tc.over-len(head)-len(rest))
			got := runSessionStream(t, sess, head+data+rest+"\n")

			want := []agent.AgentEvent{agent.MessageIngestedEvent{MessageID: "msg-1"}}
			if !agentEventsEqual(got, want) {
				t.Errorf("got %#v, want %#v", got, want)
			}
		})
	}
}

// Without the flag the CLI echoes nothing, and no message is ever read.
func TestBuildArgs_AsksForEchoes(t *testing.T) {
	if args := buildArgs(agent.StartOptions{}, claudeLaunch{}); !slices.Contains(args, "--replay-user-messages") {
		t.Errorf("args = %q, want --replay-user-messages", args)
	}
}
