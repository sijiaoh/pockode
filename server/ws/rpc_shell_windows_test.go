package ws

import (
	"encoding/json"
	"testing"

	"github.com/pockode/server/rpc"
)

// Windows has no Shells: the list says so, and everything else is refused
// with a reason rather than failing (docs/shell.md, "Platforms").
func TestShell_UnsupportedPlatform(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	resp := env.call("shell.list.subscribe", rpc.SubscribeParams{ID: env.nextSubID()})
	if resp.Error != nil {
		t.Fatalf("shell.list.subscribe: %s", resp.Error.Message)
	}
	var list rpc.ShellListSubscribeResult
	json.Unmarshal(resp.Result, &list)
	if list.Supported || len(list.Shells) != 0 {
		t.Errorf("list = %+v, want unsupported and empty", list)
	}

	for _, method := range []string{"shell.create", "shell.delete", "shell.subscribe", "shell.unsubscribe", "shell.records.page", "shell.run", "shell.input", "shell.control", "shell.kill", "shell.clear"} {
		resp := env.call(method, map[string]string{"id": "x", "shell_id": "x"})
		if resp.Error == nil || resp.Error.Code != rpc.CodeShellRefused || resp.Error.Data == nil {
			t.Errorf("%s: %+v, want a shell refusal", method, resp)
			continue
		}
		var data rpc.ShellRefusedData
		json.Unmarshal(*resp.Error.Data, &data)
		if data.Reason != rpc.ShellRefusedUnsupportedPlatform {
			t.Errorf("%s: reason %q, want unsupported_platform", method, data.Reason)
		}
	}
	if got := serverVersion(t, env).RunningShellCommands; got != 0 {
		t.Errorf("running_shell_commands = %d, want 0", got)
	}
}
