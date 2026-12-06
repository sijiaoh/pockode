package cluster

import (
	"context"
	"encoding/json"
	"net/netip"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/pockode/server/internal/authsessiontest"
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/internal/restart"
	"github.com/pockode/server/internal/restarttest"
	"github.com/pockode/server/rpc"
)

// What lan_addresses.* answers is pinned against the server in packages ws
// and watch, which serve both; this pins that the cluster mounts it with its
// own port and that its Monitor's onChange reaches a subscribed connection.
func TestClusterLANAddresses(t *testing.T) {
	const clusterPort = 9871
	wifi := lanaddr.Address{IP: netip.MustParseAddr("192.168.1.5"), Interface: "en0", Kind: lanaddr.KindLAN}
	tailnet := lanaddr.Address{IP: netip.MustParseAddr("100.101.102.103"), Interface: "utun4", Kind: lanaddr.KindTailscale}
	var addrsMu sync.Mutex
	addrs := []lanaddr.Address{wifi}
	h := newTestHandler(t, authsessiontest.New(), restart.New(restarttest.Executable(t.TempDir())), nil,
		func() ([]lanaddr.Address, error) {
			addrsMu.Lock()
			defer addrsMu.Unlock()
			return addrs, nil
		}, clusterPort, noRemoteURL)
	server := serve(t, h)

	resp, conn := authenticatedCall(t, server.URL, "lan_addresses.subscribe", rpc.SubscribeParams{ID: "lan-1"})
	if resp.Error != nil {
		t.Fatalf("lan_addresses.subscribe: %v", resp.Error)
	}
	var result rpc.LANAddresses
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.Port != clusterPort || len(result.Addresses) != 1 || result.Addresses[0] != wifi {
		t.Fatalf("subscribe result = %s, want en0's address on port %d", resp.Result, clusterPort)
	}

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	// The push after the reply, so a notification that overtook the reply
	// cannot leave the client holding an older list.
	expectLANAddressesChanged(t, ctx, conn, clusterPort, wifi)

	addrsMu.Lock()
	addrs = []lanaddr.Address{wifi, tailnet}
	addrsMu.Unlock()
	h.lanAddressesChanged()
	expectLANAddressesChanged(t, ctx, conn, clusterPort, wifi, tailnet)
}

func expectLANAddressesChanged(t *testing.T, ctx context.Context, conn *websocket.Conn, port int, want ...lanaddr.Address) {
	t.Helper()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("waiting for lan_addresses.changed: %v", err)
	}
	var notif struct {
		Method string `json:"method"`
		Params struct {
			ID string `json:"id"`
			rpc.LANAddresses
		} `json:"params"`
	}
	if err := json.Unmarshal(data, &notif); err != nil {
		t.Fatalf("unmarshal notification: %v", err)
	}
	ok := notif.Method == "lan_addresses.changed" && notif.Params.ID == "lan-1" && notif.Params.Port == port &&
		len(notif.Params.Addresses) == len(want)
	for i := 0; ok && i < len(want); i++ {
		ok = notif.Params.Addresses[i] == want[i]
	}
	if !ok {
		t.Errorf("got %s, want lan_addresses.changed for lan-1 carrying %v on port %d", data, want, port)
	}
}
