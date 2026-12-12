//go:build !windows

package ws

import (
	"encoding/json"
	"os/exec"
	"slices"
	"testing"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/shell"
	"github.com/sourcegraph/jsonrpc2"
)

// newShellTestEnv is a test env whose Shells run bash with no startup files
// of the user's.
func newShellTestEnv(t *testing.T) *testEnv {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", bash)
	return newTestEnv(t, &mockAgent{})
}

func (e *testEnv) createShell() rpc.ShellListItem {
	e.t.Helper()
	var item rpc.ShellListItem
	e.mustCall("shell.create", struct{}{}, &item)
	return item
}

func (e *testEnv) subscribeShell(shellID string, limit int) (string, rpc.ShellSubscribeResult) {
	e.t.Helper()
	id := e.nextSubID()
	var result rpc.ShellSubscribeResult
	e.mustCall("shell.subscribe", rpc.ShellSubscribeParams{ID: id, ShellID: shellID, Limit: limit}, &result)
	return id, result
}

func (e *testEnv) runShell(shellID, command string) rpc.ShellRunResult {
	e.t.Helper()
	var result rpc.ShellRunResult
	e.mustCall("shell.run", rpc.ShellRunParams{ShellID: shellID, Command: command}, &result)
	return result
}

func (e *testEnv) mustCall(method string, params, result any) {
	e.t.Helper()
	resp := e.call(method, params)
	if resp.Error != nil {
		e.t.Fatalf("%s: %s", method, resp.Error.Message)
	}
	if result != nil {
		if err := json.Unmarshal(resp.Result, result); err != nil {
			e.t.Fatalf("unmarshal %s result: %v", method, err)
		}
	}
}

// shellRefusal is the reason of a CodeShellRefused reply, failing on any other.
func shellRefusal(t *testing.T, resp rpcResponse) string {
	t.Helper()
	if resp.Error == nil || resp.Error.Code != rpc.CodeShellRefused || resp.Error.Data == nil {
		t.Fatalf("expected a shell refusal, got %+v", resp)
	}
	var data rpc.ShellRefusedData
	if err := json.Unmarshal(*resp.Error.Data, &data); err != nil {
		t.Fatalf("unmarshal refusal data: %v", err)
	}
	return data.Reason
}

// shellNotif is a notification of one Shell subscription, decoded loosely.
type shellNotif struct {
	method string
	record shell.Record
	live   rpc.ShellLive
	output rpc.ShellOutputParams
	raw    json.RawMessage
}

// awaitShell reads the notifications of subscription id until ok accepts
// one, returning every one read for it on the way, that one included.
func (e *testEnv) awaitShell(id string, ok func(shellNotif) bool) []shellNotif {
	e.t.Helper()
	var seen []shellNotif
	for {
		n := e.readNotification()
		var head struct {
			ID     string           `json:"id"`
			Record shell.Record     `json:"record"`
			Live   rpc.ShellLive    `json:"live"`
			Shells []map[string]any `json:"shells"`
		}
		if err := json.Unmarshal(n.Params, &head); err != nil || head.ID != id {
			continue
		}
		sn := shellNotif{method: n.Method, record: head.Record, live: head.Live, raw: n.Params}
		if n.Method == "shell.output" {
			json.Unmarshal(n.Params, &sn.output)
		}
		seen = append(seen, sn)
		if ok(sn) {
			return seen
		}
	}
}

func isBlockRecord(n shellNotif) bool {
	return n.method == "shell.record" && n.record.Type == shell.RecordBlock
}

func TestShell_ListFollowsCreateAndDelete(t *testing.T) {
	env := newShellTestEnv(t)
	listID := env.nextSubID()
	var list rpc.ShellListSubscribeResult
	env.mustCall("shell.list.subscribe", rpc.SubscribeParams{ID: listID}, &list)
	if !list.Supported || len(list.Shells) != 0 {
		t.Fatalf("list = %+v, want supported and empty", list)
	}

	created := env.createShell()
	if created.Process != shell.None || created.Ended || created.Cwd == "" {
		t.Errorf("created = %+v, want no process, not ended, with a cwd", created)
	}
	changed := env.awaitShell(listID, func(shellNotif) bool { return true })[0]
	var params rpc.ShellListChangedParams
	json.Unmarshal(changed.raw, &params)
	if changed.method != "shell.list.changed" || params.Operation != rpc.ShellListCreate || params.Shell == nil || params.Shell.ID != created.ID {
		t.Errorf("after create: %s %s", changed.method, changed.raw)
	}

	subID, _ := env.subscribeShell(created.ID, 0)
	env.mustCall("shell.delete", rpc.ShellParams{ShellID: created.ID}, nil)
	// The two subscriptions are told by different goroutines, in either order.
	var sawDeleted bool
	var listDelete *rpc.ShellListChangedParams
	for !sawDeleted || listDelete == nil {
		n := env.readNotification()
		var p rpc.ShellListChangedParams
		json.Unmarshal(n.Params, &p)
		switch {
		case n.Method == "shell.deleted" && p.ID == subID:
			sawDeleted = true
		case n.Method == "shell.list.changed" && p.ID == listID && p.Operation == rpc.ShellListDelete:
			listDelete = &p
		}
	}
	if listDelete.ShellID != created.ID {
		t.Errorf("delete names %q, want %q", listDelete.ShellID, created.ID)
	}

	if resp := env.call("shell.subscribe", rpc.ShellSubscribeParams{ID: env.nextSubID(), ShellID: created.ID}); resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
		t.Errorf("subscribe to a deleted shell: %+v, want invalid params", resp)
	}
}

// A command's block arrives as a record, before the live state that no
// longer shows it running; its output arrives while it runs.
func TestShell_RunSendsOutputThenRecordThenLive(t *testing.T) {
	env := newShellTestEnv(t)
	s := env.createShell()
	subID, snap := env.subscribeShell(s.ID, 0)
	if snap.Live.Process != shell.None || len(snap.Records) != 0 || snap.Output != nil || snap.ServerTime.IsZero() {
		t.Fatalf("snapshot = %+v, want an idle Shell with no history", snap)
	}

	run := env.runShell(s.ID, "echo one; sleep 0.3; echo two")
	// Queued: the first command waits for the process it starts.
	if run.RunID == "" || !run.Queued {
		t.Errorf("run = %+v, want a run id, queued", run)
	}
	seen := env.awaitShell(subID, isBlockRecord)
	block := seen[len(seen)-1].record
	if block.RunID != run.RunID || block.Outcome != shell.OutcomeExited || !slices.Equal(block.Output, []string{"one", "two"}) {
		t.Errorf("block = %+v", block)
	}
	if !slices.ContainsFunc(seen, func(n shellNotif) bool {
		return n.method == "shell.output" && n.output.RunID == run.RunID && slices.Contains(n.output.Lines, "one")
	}) {
		t.Error("no shell.output carried the running block's first line")
	}
	if !slices.ContainsFunc(seen, func(n shellNotif) bool { return n.method == "shell.live" && n.live.Process == shell.Busy }) {
		t.Error("no shell.live showed the Shell busy")
	}

	// The process is busy, with no block running, until the shell's next
	// prompt: a flush may land in between.
	after := env.awaitShell(subID, func(n shellNotif) bool { return n.method == "shell.live" && n.live.Process == shell.Ready })
	if live := after[len(after)-1].live; live.Running != nil {
		t.Errorf("live after the block = %+v, want no running block", live)
	}
}

// A subscriber that arrives while a command runs gets its output so far in
// the snapshot, and the rest as updates.
func TestShell_SubscribeMidRun(t *testing.T) {
	env := newShellTestEnv(t)
	s := env.createShell()
	firstID, _ := env.subscribeShell(s.ID, 0)
	run := env.runShell(s.ID, "echo ready; read line; echo got $line")
	env.awaitShell(firstID, func(n shellNotif) bool {
		return n.method == "shell.output" && slices.Contains(n.output.Lines, "ready")
	})

	subID, snap := env.subscribeShell(s.ID, 0)
	if snap.Live.Process != shell.Busy || snap.Live.Running == nil || snap.Live.Running.RunID != run.RunID {
		t.Fatalf("live = %+v, want busy with the run", snap.Live)
	}
	if snap.Output == nil || snap.Output.RunID != run.RunID || !slices.Contains(snap.Output.Lines, "ready") {
		t.Fatalf("output = %+v, want the running block's lines", snap.Output)
	}

	env.mustCall("shell.input", rpc.ShellInputParams{ShellID: s.ID, Text: "hello"}, nil)
	seen := env.awaitShell(subID, isBlockRecord)
	if out := seen[len(seen)-1].record.Output; !slices.Contains(out, "got hello") {
		t.Errorf("block output = %q", out)
	}
}

func TestShell_RecordsPageAndClear(t *testing.T) {
	env := newShellTestEnv(t)
	s := env.createShell()
	subID, _ := env.subscribeShell(s.ID, 0)
	for _, cmd := range []string{"echo a", "echo b", "echo c"} {
		env.runShell(s.ID, cmd)
		env.awaitShell(subID, isBlockRecord)
	}

	_, snap := env.subscribeShell(s.ID, 2)
	if len(snap.Records) != 2 || !snap.HasMore || snap.Records[1].Command != "echo c" {
		t.Fatalf("snapshot records = %+v, has_more %v", snap.Records, snap.HasMore)
	}
	var page rpc.ShellRecordsPageResult
	env.mustCall("shell.records.page", rpc.ShellRecordsPageParams{ShellID: s.ID, BeforeSeq: snap.Records[0].Seq}, &page)
	if page.HasMore || len(page.Records) == 0 || page.Records[len(page.Records)-1].Seq >= snap.Records[0].Seq {
		t.Errorf("page = %+v", page)
	}

	env.mustCall("shell.clear", rpc.ShellParams{ShellID: s.ID}, nil)
	seen := env.awaitShell(subID, func(n shellNotif) bool { return n.method == "shell.record" })
	if r := seen[len(seen)-1].record; r.Type != shell.RecordCleared || r.Seq <= snap.Records[1].Seq {
		t.Errorf("record after clear = %+v", r)
	}
}

func TestShell_Refusals(t *testing.T) {
	env := newShellTestEnv(t)
	s := env.createShell()

	invalid := []struct {
		method string
		params any
	}{
		{"shell.run", rpc.ShellRunParams{ShellID: "nope", Command: "true"}},
		{"shell.run", rpc.ShellRunParams{ShellID: s.ID, Command: ""}},
		{"shell.run", rpc.ShellRunParams{ShellID: s.ID, Command: "a\tb"}},
		{"shell.input", rpc.ShellInputParams{ShellID: s.ID, Text: "\x1b"}},
		{"shell.control", rpc.ShellControlParams{ShellID: s.ID, Key: "suspend"}},
		{"shell.delete", rpc.ShellParams{ShellID: "nope"}},
		{"shell.subscribe", rpc.ShellSubscribeParams{ID: "x", ShellID: s.ID, Limit: -1}},
		{"shell.records.page", rpc.ShellRecordsPageParams{ShellID: s.ID}},
	}
	for _, tt := range invalid {
		if resp := env.call(tt.method, tt.params); resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
			t.Errorf("%s %+v: %+v, want invalid params", tt.method, tt.params, resp)
		}
	}

	for _, method := range []string{"shell.input", "shell.control", "shell.kill"} {
		params := map[string]string{"shell_id": s.ID, "key": "interrupt"}
		if reason := shellRefusal(t, env.call(method, params)); reason != rpc.ShellRefusedNotRunning {
			t.Errorf("%s with no process: %q, want not_running", method, reason)
		}
	}

	subID, _ := env.subscribeShell(s.ID, 0)
	// The command's S comes before the shell hands the terminal to the
	// command's group, and a Kill until then ends the shell (docs/shell.md,
	// "Kill"): the command says once it holds the terminal.
	env.runShell(s.ID, `sh -c 'echo started; exec sleep 30'`)
	env.awaitShell(subID, func(n shellNotif) bool {
		return n.method == "shell.output" && slices.Contains(n.output.Lines, "started")
	})
	if reason := shellRefusal(t, env.call("shell.run", rpc.ShellRunParams{ShellID: s.ID, Command: "true"})); reason != rpc.ShellRefusedBusy {
		t.Errorf("run while busy: %q, want busy", reason)
	}
	if got := serverVersion(t, env).RunningShellCommands; got != 1 {
		t.Errorf("running_shell_commands = %d, want 1", got)
	}
	env.mustCall("shell.kill", rpc.ShellParams{ShellID: s.ID}, nil)
	seen := env.awaitShell(subID, isBlockRecord)
	if code := seen[len(seen)-1].record.ExitCode; code == nil || *code != 137 {
		t.Errorf("killed block = %+v, want exit code 137", seen[len(seen)-1].record)
	}
}
