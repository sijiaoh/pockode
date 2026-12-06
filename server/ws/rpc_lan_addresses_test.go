package ws

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/pockode/server/authsession"
	"github.com/pockode/server/internal/authsessiontest"
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/rpc"
)

// A connection hears this machine's addresses change without asking again:
// the subscription is routed, carries the port the handler was built with,
// and LANAddressesChanged — the lanaddr.Monitor's onChange — reaches it. The
// wire shape of each notification is pinned in the watch package.
func TestHandler_LANAddressesSubscribe_ReachesAConnectedClient(t *testing.T) {
	wifi := lanaddr.Address{IP: netip.MustParseAddr("192.168.1.5"), Interface: "en0", Kind: lanaddr.KindLAN}
	ethernet := lanaddr.Address{IP: netip.MustParseAddr("10.0.0.7"), Interface: "en7", Kind: lanaddr.KindLAN}
	var addrsMu sync.Mutex
	addrs := []lanaddr.Address{wifi}
	h := newMinimalTestHandlerWithLAN(t, testPassword, func() string { return "" }, func() ([]lanaddr.Address, error) {
		addrsMu.Lock()
		defer addrsMu.Unlock()
		return addrs, nil
	}, 9870, authsessiontest.New(), authsession.NewTickets(), authsession.NewTickets())
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	conn, err := dialTestClient(ctx, server.URL)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	if resp := exchange(t, ctx, conn, 1, "auth", rpc.AuthParams{Password: testPassword}); resp.Error != nil {
		t.Fatalf("auth failed: %v", resp.Error)
	}
	resp := exchange(t, ctx, conn, 2, "lan_addresses.subscribe", rpc.SubscribeParams{ID: "lan-1"})
	if resp.Error != nil {
		t.Fatalf("lan_addresses.subscribe failed: %v", resp.Error)
	}
	var result rpc.LANAddresses
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.Port != 9870 || len(result.Addresses) != 1 || result.Addresses[0] != wifi {
		t.Errorf("subscribe result = %s, want en0's address on port 9870", resp.Result)
	}

	// Pushed again after the reply, so a notification that overtook the reply
	// cannot leave the client holding an older list.
	expectLANAddressesChanged(t, ctx, conn, "lan-1", wifi)

	addrsMu.Lock()
	addrs = []lanaddr.Address{ethernet, wifi}
	addrsMu.Unlock()
	h.LANAddressesChanged()
	expectLANAddressesChanged(t, ctx, conn, "lan-1", ethernet, wifi)
}

func expectLANAddressesChanged(t *testing.T, ctx context.Context, conn *websocket.Conn, id string, want ...lanaddr.Address) {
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
	ok := notif.Method == "lan_addresses.changed" && notif.Params.ID == id && notif.Params.Port == 9870 &&
		len(notif.Params.Addresses) == len(want)
	for i := 0; ok && i < len(want); i++ {
		ok = notif.Params.Addresses[i] == want[i]
	}
	if !ok {
		t.Errorf("got %s, want lan_addresses.changed for %s carrying %v on port 9870", data, id, want)
	}
}
