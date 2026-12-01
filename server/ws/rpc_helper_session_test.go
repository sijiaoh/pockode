package ws

import (
	"encoding/json"
	"testing"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
)

// A helper session takes no input from anyone: everything the reviewer
// refuses, plus stopping and forking it, is refused with a reason a client can
// act on. Reading, renaming and deleting it are a person's to do.
func TestHandler_HelperSessionIsReadOnly(t *testing.T) {
	mock := &mockAgent{}
	env := newTestEnv(t, mock)
	store := env.getMainWorktree().SessionStore
	helper, err := store.CreateHelper(bgCtx, "helper", session.HelperSpec{For: session.HelperCommitDraft})
	if err != nil {
		t.Fatalf("create helper: %v", err)
	}

	refused := []struct {
		method string
		params any
	}{
		{"chat.message", rpc.MessageParams{SessionID: helper.ID, Content: "hello"}},
		{"chat.html_action", rpc.HTMLActionParams{SessionID: helper.ID, Page: "p1", Action: "go"}},
		{"chat.permission_response", rpc.PermissionResponseParams{SessionID: helper.ID, RequestID: "r1", Choice: "allow"}},
		{"chat.interrupt", rpc.InterruptParams{SessionID: helper.ID}},
		{"session.fork", rpc.SessionForkParams{SessionID: helper.ID, AnchorSeq: 1}},
		{"session.set_agent_type", rpc.SessionSetAgentTypeParams{SessionID: helper.ID, AgentType: session.AgentTypeCodex}},
		{"session.set_mode", rpc.SessionSetModeParams{SessionID: helper.ID, Mode: session.ModeYolo}},
		{"session.set_model", rpc.SessionSetModelParams{SessionID: helper.ID, Model: "opus"}},
		{"session.set_effort", rpc.SessionSetEffortParams{SessionID: helper.ID, Effort: "high"}},
		{"session.set_html_first", rpc.SessionSetHTMLFirstParams{SessionID: helper.ID, HTMLFirst: true}},
	}
	for _, c := range refused {
		t.Run(c.method, func(t *testing.T) {
			resp := env.call(c.method, c.params)
			if resp.Error == nil {
				t.Fatal("expected the helper session to refuse")
			}
			var data rpc.ChatErrorData
			if resp.Error.Data == nil || json.Unmarshal(*resp.Error.Data, &data) != nil || data.Reason != rpc.ChatReasonHelper {
				t.Errorf("error = %q, data %v; want reason %q", resp.Error.Message, resp.Error.Data, rpc.ChatReasonHelper)
			}
		})
	}

	if got := mock.sentMessagesFor(helper.ID); len(got) != 0 {
		t.Errorf("helper session's agent was sent %q", got)
	}
	if sessions, _ := store.List(); len(sessions) != 1 {
		t.Errorf("sessions = %d, want only the helper: nothing was forked", len(sessions))
	}

	if resp := env.call("session.update_title", rpc.SessionUpdateTitleParams{SessionID: helper.ID, Title: "Mine"}); resp.Error != nil {
		t.Errorf("rename refused: %s", resp.Error.Message)
	}
	if resp := env.call("session.delete", rpc.SessionDeleteParams{SessionID: helper.ID}); resp.Error != nil {
		t.Errorf("delete refused: %s", resp.Error.Message)
	}
}
