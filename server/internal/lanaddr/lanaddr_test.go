package lanaddr

import (
	"net"
	"net/netip"
	"slices"
	"testing"
)

const upRunning = net.FlagUp | net.FlagRunning

func ips(s ...string) []netip.Addr {
	out := make([]netip.Addr, len(s))
	for i, v := range s {
		out[i] = netip.MustParseAddr(v)
	}
	return out
}

func TestSelectAddressesFilters(t *testing.T) {
	tests := []struct {
		name  string
		iface ifaceSnapshot
		want  []Address
	}{
		{"wifi", ifaceSnapshot{"en0", upRunning, ips("192.168.1.5")},
			[]Address{{netip.MustParseAddr("192.168.1.5"), "en0", KindLAN}}},
		{"windows ethernet", ifaceSnapshot{"Ethernet", upRunning, ips("10.0.0.7")},
			[]Address{{netip.MustParseAddr("10.0.0.7"), "Ethernet", KindLAN}}},
		{"down", ifaceSnapshot{"en0", net.FlagUp, ips("192.168.1.5")}, nil},
		{"loopback", ifaceSnapshot{"lo0", upRunning | net.FlagLoopback, ips("127.0.0.1")}, nil},
		{"loopback address on a plain interface", ifaceSnapshot{"en0", upRunning, ips("127.0.0.2")}, nil},
		{"link-local", ifaceSnapshot{"en0", upRunning, ips("169.254.3.4", "fe80::1")}, nil},
		{"ipv6 global", ifaceSnapshot{"en0", upRunning, ips("2001:db8::1")}, nil},
		{"docker", ifaceSnapshot{"docker0", upRunning, ips("172.17.0.1")}, nil},
		{"docker user network", ifaceSnapshot{"br-0a1b2c", upRunning, ips("172.18.0.1")}, nil},
		{"container veth", ifaceSnapshot{"veth1a2b3c", upRunning, ips("172.18.0.5")}, nil},
		{"mac vm bridge", ifaceSnapshot{"bridge100", upRunning, ips("192.168.64.1")}, nil},
		{"wsl", ifaceSnapshot{"vEthernet (WSL (Hyper-V firewall))", upRunning, ips("172.20.0.1")}, nil},
		{"thunderbolt bridge", ifaceSnapshot{"bridge0", upRunning, ips("169.254.9.9", "10.1.1.1")},
			[]Address{{netip.MustParseAddr("10.1.1.1"), "bridge0", KindLAN}}},
		{"hyper-v external switch", ifaceSnapshot{"vEthernet (External)", upRunning, ips("192.168.1.9")},
			[]Address{{netip.MustParseAddr("192.168.1.9"), "vEthernet (External)", KindLAN}}},
		{"tailscale on mac", ifaceSnapshot{"utun4", upRunning | net.FlagPointToPoint, ips("100.101.102.103")},
			[]Address{{netip.MustParseAddr("100.101.102.103"), "utun4", KindTailscale}}},
		{"tailscale on windows", ifaceSnapshot{"Tailscale", upRunning, ips("100.80.1.2")},
			[]Address{{netip.MustParseAddr("100.80.1.2"), "Tailscale", KindTailscale}}},
		{"wireguard", ifaceSnapshot{"wg0", upRunning, ips("10.8.0.2")},
			[]Address{{netip.MustParseAddr("10.8.0.2"), "wg0", KindVPN}}},
		{"point-to-point by flag", ifaceSnapshot{"corp", upRunning | net.FlagPointToPoint, ips("10.9.0.2")},
			[]Address{{netip.MustParseAddr("10.9.0.2"), "corp", KindVPN}}},
		// A CGNAT address handed out by a carrier is not a tailnet.
		{"cgnat on ethernet", ifaceSnapshot{"eth0", upRunning, ips("100.64.5.6")},
			[]Address{{netip.MustParseAddr("100.64.5.6"), "eth0", KindLAN}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectAddresses([]ifaceSnapshot{tt.iface}, netip.Addr{})
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSelectAddressesOrder(t *testing.T) {
	ifaces := []ifaceSnapshot{
		{"wg0", upRunning, ips("10.8.0.2")},
		{"utun4", upRunning | net.FlagPointToPoint, ips("100.101.102.103")},
		{"en1", upRunning, ips("192.168.1.20", "192.168.1.10")},
		{"en0", upRunning, ips("10.0.0.5")},
		{"eth9", upRunning, ips("192.168.50.2")},
	}
	got := ipStrings(selectAddresses(ifaces, netip.MustParseAddr("192.168.50.2")))
	want := []string{
		"192.168.50.2", // primary: holds the default route
		"10.0.0.5",     // then by interface name
		"192.168.1.10", // then by address
		"192.168.1.20",
		"100.101.102.103", // Tailscale after every LAN
		"10.8.0.2",        // other VPNs last
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestSelectAddressesPrimaryDoesNotOutrankKind(t *testing.T) {
	// A full-tunnel VPN holds the default route, but a phone next to the
	// machine still reaches it over the LAN.
	ifaces := []ifaceSnapshot{
		{"utun3", upRunning | net.FlagPointToPoint, ips("10.9.0.2")},
		{"en0", upRunning, ips("192.168.1.5")},
	}
	got := ipStrings(selectAddresses(ifaces, netip.MustParseAddr("10.9.0.2")))
	if want := []string{"192.168.1.5", "10.9.0.2"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestSelectAddressesDeduplicates(t *testing.T) {
	ifaces := []ifaceSnapshot{
		{"en0", upRunning, ips("192.168.1.5")},
		{"en1", upRunning, ips("192.168.1.5")},
	}
	if got := selectAddresses(ifaces, netip.Addr{}); len(got) != 1 {
		t.Errorf("got %v, want one address", got)
	}
}

func TestListReadsThisMachine(t *testing.T) {
	got, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, a := range got {
		if !reachable(a.IP) {
			t.Errorf("unreachable address listed: %v", a)
		}
	}
}

func ipStrings(addrs []Address) []string {
	out := make([]string, len(addrs))
	for i, a := range addrs {
		out[i] = a.IP.String()
	}
	return out
}
