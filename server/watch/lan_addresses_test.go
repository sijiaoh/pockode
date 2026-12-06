package watch

import (
	"net/netip"
	"sync"
	"testing"

	"github.com/pockode/server/internal/lanaddr"
)

// fakeLANAddresses stands in for lanaddr.Monitor.Addresses.
type fakeLANAddresses struct {
	addrsMu sync.Mutex
	addrs   []lanaddr.Address
}

func (f *fakeLANAddresses) set(addrs []lanaddr.Address) {
	f.addrsMu.Lock()
	defer f.addrsMu.Unlock()
	f.addrs = addrs
}

func (f *fakeLANAddresses) read() ([]lanaddr.Address, error) {
	f.addrsMu.Lock()
	defer f.addrsMu.Unlock()
	return f.addrs, nil
}

// A subscriber hears the addresses as they are now, beside the port, in the
// wire shape both frontends read — including leaving every network, which is
// an empty list and not a missing one.
func TestLANAddressWatcher_NotifiesChanges(t *testing.T) {
	wifi := lanaddr.Address{IP: netip.MustParseAddr("192.168.1.5"), Interface: "en0", Kind: lanaddr.KindLAN}
	source := &fakeLANAddresses{addrs: []lanaddr.Address{wifi}}
	w := NewLANAddressWatcher(source.read, 9870)
	w.Start()
	defer w.Stop()

	notifier := &captureNotifier{}
	got, err := w.Subscribe("client-1", notifier)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if got.Port != 9870 || len(got.Addresses) != 1 || got.Addresses[0] != wifi {
		t.Errorf("Subscribe = %+v, want en0's address on port 9870", got)
	}

	steps := []struct {
		addrs []lanaddr.Address
		want  string
	}{
		{
			[]lanaddr.Address{
				wifi,
				{IP: netip.MustParseAddr("100.101.102.103"), Interface: "utun4", Kind: lanaddr.KindTailscale},
			},
			`{"id":"client-1","addresses":[{"ip":"192.168.1.5","interface":"en0","kind":"lan"},{"ip":"100.101.102.103","interface":"utun4","kind":"tailscale"}],"port":9870}`,
		},
		{nil, `{"id":"client-1","addresses":[],"port":9870}`},
	}
	for _, step := range steps {
		source.set(step.addrs)
		w.Changed()
		waitFor(t, func() bool { return string(notifier.last()) == step.want })
	}

	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	for i, method := range notifier.methods {
		if method != "lan_addresses.changed" {
			t.Errorf("notification %d method = %q, want lan_addresses.changed", i, method)
		}
	}
}
