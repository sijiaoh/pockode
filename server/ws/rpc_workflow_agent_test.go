package ws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/attachments"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
)

const (
	wfRun    = "wf_00000000-000"
	wfPrompt = `{"type":"user","message":{"role":"user","content":"go"}}` + "\n"
	wfSaid   = `{"type":"assistant","message":{"id":"m1","model":"claude-x","content":[{"type":"text","text":"hi"}]}}` + "\n"
)

func TestHandler_WorkflowAgentRead(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "-work", "sess", "subagents", "workflows", wfRun)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(id, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "agent-"+id+".jsonl"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a1", wfPrompt+wfSaid)
	write("a2", "")
	write("a3", `{"new":"format"}`+"\n")

	env := newTestEnv(t, &mockAgent{})
	_, created := env.createSession()
	wt := env.getMainWorktree()
	for _, rec := range []agent.Record{
		agent.ToolCallRecord{ToolUseID: "w", ToolName: "Workflow"},
		agent.ToolResultRecord{ToolUseID: "w", Subtype: agent.ToolResultBackgroundStarted, Workflow: &agent.WorkflowReport{RunID: wfRun, TranscriptDir: dir}},
		agent.WorkflowPhaseRecord{ToolUseID: "w", Phase: 1, Agents: []agent.WorkflowAgent{
			{Index: 1, State: agent.WorkflowAgentDone, AgentID: "a1"},
			{Index: 2, State: agent.WorkflowAgentDone, AgentID: "a2"},
			{Index: 3, State: agent.WorkflowAgentDone, AgentID: "a3"},
			{Index: 4, State: agent.WorkflowAgentDone, AgentID: "a4"},
			{Index: 5, State: agent.WorkflowAgentDone},
			{Index: 6, State: agent.WorkflowAgentDone, AgentID: "../a1"},
			{Index: 7},
		}},
	} {
		if _, err := wt.SessionStore.AppendToHistory(context.Background(), created.ID, rec, session.NoTurn); err != nil {
			t.Fatal(err)
		}
	}
	// Agent 7 is known only live, and has written nothing.
	wt.ChatMessagesWatcher.Enqueue(created.ID, agent.ToolActivityLiveEvent{ToolUseID: "w", WorkflowProgress: &agent.WorkflowProgress{
		Agents: []agent.WorkflowAgent{{Index: 7, State: agent.WorkflowAgentRunning, AgentID: "a7"}},
	}}, session.NoHistorySeq)

	read := func(params rpc.WorkflowAgentReadParams) rpc.WorkflowAgentReadResult {
		t.Helper()
		params.SessionID, params.ToolUseID = created.ID, "w"
		resp := env.call("workflow_agent.read", params)
		if resp.Error != nil {
			t.Fatalf("read %+v: %s", params, resp.Error.Message)
		}
		var result rpc.WorkflowAgentReadResult
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			t.Fatal(err)
		}
		if result.Items == nil {
			t.Errorf("agent %d: items are null", params.Index)
		}
		return result
	}

	first := read(rpc.WorkflowAgentReadParams{Index: 1})
	if first.Status != rpc.WorkflowAgentRecordOK || first.RecordID != "a1" || !first.Ended || first.Prompt != "go" || len(first.Items) != 1 || first.After == nil || first.HasMore {
		t.Fatalf("newest part = %+v", first)
	}
	write("a1", wfPrompt+wfSaid+wfSaid)
	if next := read(rpc.WorkflowAgentReadParams{Index: 1, RecordID: "a1", After: first.After}); len(next.Items) != 1 || next.Before != nil {
		t.Errorf("the part after it = %+v", next)
	}
	if other := read(rpc.WorkflowAgentReadParams{Index: 1, RecordID: "a0", After: first.After}); other.Status != rpc.WorkflowAgentRecordSuperseded || other.RecordID != "a1" || len(other.Items) != 0 {
		t.Errorf("a cursor of another record = %+v", other)
	}

	for index, want := range map[int]rpc.WorkflowAgentRecordStatus{
		2: rpc.WorkflowAgentRecordEmpty,
		3: rpc.WorkflowAgentRecordUnknownFormat,
		4: rpc.WorkflowAgentRecordGone,
		5: rpc.WorkflowAgentRecordNone,
		6: rpc.WorkflowAgentRecordUnreadable,
		7: rpc.WorkflowAgentRecordPending,
	} {
		got := read(rpc.WorkflowAgentReadParams{Index: index})
		if got.Status != want || (got.Reason != "") != (want == rpc.WorkflowAgentRecordUnreadable) {
			t.Errorf("agent %d: %q (%q), want %q", index, got.Status, got.Reason, want)
		}
	}

	if lost := read(rpc.WorkflowAgentReadParams{Index: 7, RecordID: "a7", After: first.After}); lost.Status != rpc.WorkflowAgentRecordGone {
		t.Errorf("a record that went away while followed = %q, want gone", lost.Status)
	}

	t.Run("an image", func(t *testing.T) {
		image := func(b string) string {
			return `{"type":"tool_result","tool_use_id":"t","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + base64.StdEncoding.EncodeToString([]byte(b)) + `"}}]}`
		}
		const png = "\x89PNG\r\n\x1a\n and the rest"
		record := wfPrompt + `{"type":"user","message":{"role":"user","content":[` + image(png) + "," + image("<html>") + "]}}\n"
		write("a1", record)
		name := func(n int) string { return fmt.Sprintf("%d-%d", len(wfPrompt), n) }
		load := func(index int, record, image string) rpc.WorkflowAgentImageResult {
			t.Helper()
			resp := env.call("workflow_agent.image", rpc.WorkflowAgentImageParams{SessionID: created.ID, ToolUseID: "w", Index: index, RecordID: record, Image: image})
			if resp.Error != nil {
				t.Fatalf("image %s of agent %d: %s", image, index, resp.Error.Message)
			}
			var result rpc.WorkflowAgentImageResult
			if err := json.Unmarshal(resp.Result, &result); err != nil {
				t.Fatal(err)
			}
			return result
		}

		got := load(1, "a1", name(0))
		if got.Status != rpc.WorkflowAgentRecordOK || got.File == nil || got.File.MIME != "image/png" || got.File.RawPath == "" {
			t.Fatalf("the image = %+v", got)
		}
		path, err := attachments.Resolve(wt.DataDir, created.ID, got.AttachmentID)
		if err != nil {
			t.Fatal(err)
		}
		if kept, err := os.ReadFile(path); err != nil || string(kept) != png {
			t.Errorf("kept %q, %v", kept, err)
		}

		if got := load(1, "a1", name(1)); got.Status != rpc.WorkflowAgentRecordNotImage || got.AttachmentID != "" {
			t.Errorf("bytes that are no image = %+v", got)
		}
		if got := load(1, "a0", name(0)); got.Status != rpc.WorkflowAgentRecordSuperseded {
			t.Errorf("an image of another record = %+v", got)
		}
		if got := load(4, "a4", name(0)); got.Status != rpc.WorkflowAgentRecordGone {
			t.Errorf("an image of a record that is gone = %+v", got)
		}
		if got := load(6, "../a1", name(0)); got.Status != rpc.WorkflowAgentRecordUnreadable || got.Reason == "" {
			t.Errorf("an image of a refused record = %+v", got)
		}
		if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 2 {
			t.Errorf("the store holds %v (%v), want the one image and its spool directory", entries, err)
		}

		for what, params := range map[string]rpc.WorkflowAgentImageParams{
			"another session": {SessionID: "../" + created.ID, ToolUseID: "w", Index: 1, RecordID: "a1", Image: name(0)},
			"no record":       {SessionID: created.ID, ToolUseID: "w", Index: 1, Image: name(0)},
			"no such image":   {SessionID: created.ID, ToolUseID: "w", Index: 1, RecordID: "a1", Image: name(2)},
		} {
			if resp := env.call("workflow_agent.image", params); resp.Error == nil {
				t.Errorf("%s was answered: %s", what, resp.Result)
			}
		}
	})

	at := int64(3)
	for name, params := range map[string]rpc.WorkflowAgentReadParams{
		"another session":       {SessionID: "../" + created.ID, ToolUseID: "w", Index: 1},
		"another call":          {SessionID: created.ID, ToolUseID: "x", Index: 1},
		"an agent not in it":    {SessionID: created.ID, ToolUseID: "w", Index: 99},
		"the zero agent":        {SessionID: created.ID, ToolUseID: "w"},
		"a cursor of no record": {SessionID: created.ID, ToolUseID: "w", Index: 1, After: first.After},
		"both cursors":          {SessionID: created.ID, ToolUseID: "w", Index: 1, RecordID: "a1", After: first.After, Before: first.After},
		"a cursor in a line":    {SessionID: created.ID, ToolUseID: "w", Index: 1, RecordID: "a1", After: &at},
	} {
		if resp := env.call("workflow_agent.read", params); resp.Error == nil {
			t.Errorf("%s was answered: %s", name, resp.Result)
		}
	}
}
