package cluster

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/pockode/server/internal/authsessiontest"
	"github.com/pockode/server/internal/restart"
	"github.com/pockode/server/internal/restarttest"
	"github.com/pockode/server/rpc"
)

// What remote_url.* answers is pinned against the server in packages ws and
// watch, which serve both; this pins that the cluster reports its own URL at
// auth and mounts the subscription, and that its relay's OnRemoteURLChange —
// remoteURLChanged — reaches a subscribed connection, including the end of
// remote access.
func TestClusterRemoteURL(t *testing.T) {
	const (
		oldURL = "https://abc123.cloud.pockode.com"
		newURL = "https://def456.cloud.pockode.com"
	)
	var remoteURLMu sync.Mutex
	remoteURL := oldURL
	setRemoteURL := func(url string) {
		remoteURLMu.Lock()
		defer remoteURLMu.Unlock()
		remoteURL = url
	}
	h := newTestHandler(t, authsessiontest.New(), restart.New(restarttest.Executable(t.TempDir())), nil, noLANAddresses, 0,
		func() string {
			remoteURLMu.Lock()
			defer remoteURLMu.Unlock()
			return remoteURL
		})
	server := serve(t, h)

	var auth AuthResult
	if err := json.Unmarshal(callOnce(t, server.URL, "auth", AuthParams{Password: testPassword}).Result, &auth); err != nil {
		t.Fatalf("unmarshal auth: %v", err)
	}
	if auth.RemoteURL != oldURL {
		t.Errorf("auth remote_url = %q, want %q", auth.RemoteURL, oldURL)
	}

	resp, conn := authenticatedCall(t, server.URL, "remote_url.subscribe", rpc.SubscribeParams{ID: "remote-1"})
	if resp.Error != nil {
		t.Fatalf("remote_url.subscribe: %v", resp.Error)
	}
	var result rpc.RemoteURLSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.RemoteURL != oldURL {
		t.Errorf("subscribe remote_url = %q, want %q", result.RemoteURL, oldURL)
	}

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	// The push after the reply, so a notification that overtook the reply
	// cannot leave the client holding an older URL.
	expectRemoteURLChanged(t, ctx, conn, oldURL)

	setRemoteURL(newURL)
	h.remoteURLChanged()
	expectRemoteURLChanged(t, ctx, conn, newURL)

	setRemoteURL("")
	h.remoteURLChanged()
	expectRemoteURLChanged(t, ctx, conn, "")
}

func expectRemoteURLChanged(t *testing.T, ctx context.Context, conn *websocket.Conn, url string) {
	t.Helper()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("waiting for remote_url.changed: %v", err)
	}
	var notif struct {
		Method string `json:"method"`
		Params struct {
			ID        string  `json:"id"`
			RemoteURL *string `json:"remote_url"`
		} `json:"params"`
	}
	if err := json.Unmarshal(data, &notif); err != nil {
		t.Fatalf("unmarshal notification: %v", err)
	}
	// A pointer, so an omitted field is not taken for "": the contract never
	// omits it.
	if notif.Method != "remote_url.changed" || notif.Params.ID != "remote-1" || notif.Params.RemoteURL == nil || *notif.Params.RemoteURL != url {
		t.Errorf("got %s, want remote_url.changed for remote-1 carrying %q", data, url)
	}
}
