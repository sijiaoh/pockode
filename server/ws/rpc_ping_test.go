package ws

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/pockode/server/rpc"
)

// The clients' liveness probe; the contract is the one cluster mode already
// answers with.
func TestPing_RepliesPong(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("ping", nil)
	if resp.Error != nil {
		t.Fatalf("ping failed: %s", resp.Error.Message)
	}
	var got string
	if err := json.Unmarshal(resp.Result, &got); err != nil {
		t.Fatalf("unmarshal result %s: %v", resp.Result, err)
	}
	if got != "pong" {
		t.Fatalf("result = %q, want %q", got, "pong")
	}
}

// A client that goes silent without ever being written to again has to be
// closed by the ping, all the way down to cleanup: nothing else would release
// its worktree reference and subscriptions.
func TestConnection_ReleasesResourcesWhenClientStopsAnsweringPings(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	wt := env.getMainWorktree()
	defer env.worktreeManager.Release(wt)
	baseRefs := env.worktreeManager.RefCount(wt)

	env.handler.streamLimits.pingInterval = 20 * time.Millisecond
	env.handler.streamLimits.pongTimeout = 200 * time.Millisecond

	// killedClient reads only while waiting for a reply, so once this call
	// returns it answers no more pings: the network is gone, as far as the
	// server can tell, but the socket is not.
	client := newKilledClient(t, env)
	if resp := client.call("work.list.subscribe", rpc.SubscribeParams{ID: "client-1"}); resp.Error != nil {
		t.Fatalf("work.list.subscribe failed: %s", resp.Error.Message)
	}
	if got := env.worktreeManager.RefCount(wt); got != baseRefs+1 {
		t.Fatalf("connection did not take a worktree reference: refs=%d, want %d", got, baseRefs+1)
	}

	if !waitForCleanup(func() bool { return !env.handler.workListWatcher.HasSubscriptions() }) {
		t.Fatal("the watcher subscription outlived a client that stopped answering pings")
	}
	if !waitForCleanup(func() bool { return env.worktreeManager.RefCount(wt) == baseRefs }) {
		t.Fatalf("worktree still has %d references, want %d", env.worktreeManager.RefCount(wt), baseRefs)
	}
}
