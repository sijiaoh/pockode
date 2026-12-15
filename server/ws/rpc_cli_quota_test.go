package ws

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/pockode/server/cliauth"
	"github.com/pockode/server/cliauth/cliauthtest"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
	"github.com/sourcegraph/jsonrpc2"
)

func TestCLIQuotaRead(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	env.cliAuth.Set(cliauthtest.State{Quota: cliauth.Quota{
		State:   cliauth.QuotaOK,
		Windows: []cliauth.QuotaWindow{{DurationMins: 10080, UsedPercent: 48.1}},
	}})
	defaultProfile := ""

	resp := env.call("cli_quota.read", rpc.CLIQuotaReadParams{Agent: session.AgentTypeClaude, CLIProfileParam: rpc.CLIProfileParam{ProfileID: &defaultProfile}})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	var result rpc.CLIQuotaReadResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := result.Quota; got.State != cliauth.QuotaOK || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 48.1 {
		t.Errorf("got %+v", got)
	}
}

// A read that failed is an answer the client draws as "couldn't read", not a
// failed request.
func TestCLIQuotaRead_ReadFailureIsUnavailable(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	env.cliAuth.Set(cliauthtest.State{QuotaErr: errors.New("claude refused get_usage")})

	resp := env.call("cli_quota.read", rpc.CLIQuotaReadParams{Agent: session.AgentTypeClaude})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	var result rpc.CLIQuotaReadResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := result.Quota; got.State != cliauth.QuotaUnavailable || got.Error != "claude refused get_usage" {
		t.Errorf("got %+v, want unavailable with the reason", got)
	}
}

func TestCLIQuotaRead_InvalidParams(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	unknownProfile := "no-such-profile"

	for name, params := range map[string]any{
		"no agent":        rpc.CLIQuotaReadParams{},
		"unknown agent":   rpc.CLIQuotaReadParams{Agent: "gemini"},
		"unknown profile": rpc.CLIQuotaReadParams{Agent: session.AgentTypeClaude, CLIProfileParam: rpc.CLIProfileParam{ProfileID: &unknownProfile}},
	} {
		resp := env.call("cli_quota.read", params)
		if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
			t.Errorf("%s: got %+v, want invalid params", name, resp.Error)
		}
	}
}
