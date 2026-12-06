package watch

import (
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/rpc"
)

// LANAddressWatcher pushes the addresses other devices on the network can
// reach this server at, for a client to offer as a LAN URL and QR code. They
// move with DHCP leases, Wi-Fi networks and VPNs coming and going, and a client
// that holds a dead one shows a link that does not open. Notifications are
// lan_addresses.changed.
type LANAddressWatcher struct {
	*latestWatcher[rpc.LANAddresses]
}

// NewLANAddressWatcher sends read's addresses beside port, the one this server
// listens on: a URL needs both, and a client reached through the relay cannot
// learn the port from its own location. read is a lanaddr.Monitor's
// Addresses, whose onChange is Changed.
func NewLANAddressWatcher(read func() ([]lanaddr.Address, error), port int) *LANAddressWatcher {
	return &LANAddressWatcher{newLatestWatcher("lan addresses", "lan_addresses.changed",
		func() (rpc.LANAddresses, error) {
			addrs, err := read()
			if err != nil {
				return rpc.LANAddresses{}, err
			}
			return rpc.NewLANAddresses(addrs, port), nil
		},
		func(id string, v rpc.LANAddresses) any { return lanAddressesChangedParams{ID: id, LANAddresses: v} })}
}

// Changed tells the watcher the addresses have changed; it never blocks.
func (w *LANAddressWatcher) Changed() { w.changed() }

type lanAddressesChangedParams struct {
	ID string `json:"id"`
	rpc.LANAddresses
}
