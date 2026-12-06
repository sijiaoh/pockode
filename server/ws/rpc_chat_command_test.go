package ws

import (
	"context"
	"strings"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/rpc"
	"github.com/sourcegraph/jsonrpc2"
)

// newGitTestEnv is a project that is a git repository, which /pockode-lead
// needs.
func newGitTestEnv(t *testing.T, mock *mockAgent) *testEnv {
	t.Helper()
	return newTestEnvWithWorkDir(t, mock, setupGitRepo(t))
}

func messageRecords(t *testing.T, env *testEnv, sessionID string) []agent.MessageRecord {
	t.Helper()
	raws, err := env.getMainWorktree().SessionStore.GetHistory(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	var out []agent.MessageRecord
	for _, raw := range raws {
		rec, err := agent.DecodeRecord(raw)
		if err != nil {
			t.Fatalf("decode record: %v", err)
		}
		if message, ok := rec.(agent.MessageRecord); ok {
			out = append(out, message)
		}
	}
	return out
}

// A Pockode command is an ordinary user message: the record and the agent
// both get exactly what was typed, and the CLI expands the skill.
func TestHandler_MessagePockodeCommandIsSentAsTyped(t *testing.T) {
	mock := &mockAgent{}
	env := newGitTestEnv(t, mock)
	row, _ := env.createSession()

	const typed = "/pockode-lead  API first"
	env.sendMessage(row.ID, typed)

	records := messageRecords(t, env, row.ID)
	if len(records) != 1 || records[0].Content != typed || records[0].Origin != "" {
		t.Fatalf("message records = %+v, want one user message as typed", records)
	}
	if sent := mock.sentMessagesFor(row.ID); len(sent) != 1 || sent[0] != typed {
		t.Errorf("agent was sent %q, want the message as typed", sent)
	}
	if first := env.handler.commandStore.List(true)[0]; first.Name != "pockode-lead" {
		t.Errorf("most recent command = %q, want the delivered pockode-lead", first.Name)
	}
}

// Use is recorded only once the agent has the message, so a slash command
// whose send failed does not rise to the top of the palette.
func TestHandler_MessageSlashCommandUnrecordedWhenSendFails(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	if _, err := env.handler.commandStore.Use("earlier"); err != nil {
		t.Fatalf("Use: %v", err)
	}

	resp := env.call("chat.message", rpc.MessageParams{SessionID: "no-such-session", Content: "/review"})
	if resp.Error == nil {
		t.Fatal("send to a missing session succeeded")
	}

	if first := env.handler.commandStore.List(true)[0]; first.Name != "earlier" {
		t.Errorf("most recent command = %q, want the failed one unrecorded", first.Name)
	}
}

func TestHandler_MessagePockodeCommandRefusals(t *testing.T) {
	tests := []struct {
		name    string
		env     func(t *testing.T, mock *mockAgent) *testEnv
		content string
		answer  bool
		want    string
	}{
		{
			name:    "unknown command lists the available ones",
			env:     func(t *testing.T, mock *mockAgent) *testEnv { return newGitTestEnv(t, mock) },
			content: "/pockode-nope",
			want:    "/pockode-lead",
		},
		{
			name:    "not a git repository",
			env:     func(t *testing.T, mock *mockAgent) *testEnv { return newTestEnv(t, mock) },
			content: "/pockode-lead",
			want:    "needs a git repository",
		},
		{
			name:    "sent as an answer",
			env:     func(t *testing.T, mock *mockAgent) *testEnv { return newGitTestEnv(t, mock) },
			content: "/pockode-lead",
			answer:  true,
			want:    "on their own",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockAgent{}
			env := tt.env(t, mock)
			row, _ := env.createSession()

			if _, err := env.handler.commandStore.Use("earlier"); err != nil {
				t.Fatalf("Use: %v", err)
			}

			params := rpc.MessageParams{SessionID: row.ID, Content: tt.content}
			if tt.answer {
				id := post(t, env, row.ID, "Database")
				params.Answering = []rpc.QuestionAnswerParams{{RequestID: id, Answers: []string{"Postgres"}}}
			}

			resp := env.call("chat.message", params)
			if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
				t.Fatalf("error = %+v, want CodeInvalidParams", resp.Error)
			}
			if !strings.Contains(resp.Error.Message, tt.want) {
				t.Errorf("error = %q, want it to mention %q", resp.Error.Message, tt.want)
			}

			if sent := mock.sentMessagesFor(row.ID); len(sent) != 0 {
				t.Errorf("agent was sent %q, want nothing", sent)
			}
			if records := messageRecords(t, env, row.ID); len(records) != 0 {
				t.Errorf("message records = %+v, want none", records)
			}
			// Recorded usage would put the refused command ahead of this one.
			if first := env.handler.commandStore.List(true)[0]; first.Name != "earlier" {
				t.Errorf("most recent command = %q, want the refused one unrecorded", first.Name)
			}
			if tt.answer && len(unanswered(t, env, row.ID)) != 1 {
				t.Error("the question was resolved by a refused message")
			}
		})
	}
}
