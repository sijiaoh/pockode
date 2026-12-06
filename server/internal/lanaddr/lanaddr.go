// Package lanaddr finds the addresses other devices can use to reach this
// machine — what a phone on the same Wi-Fi, or the same tailnet, types or
// scans to open a server listening on all interfaces — and notices when they
// change.
//
// Only IPv4 is offered. A LAN that reaches this machine over IPv6 alone is
// rare; a global IPv6 address is usually a privacy address the OS rotates
// every few hours, which would read as a change each time; and a bracketed
// IPv6 URL is something nobody types. Link-local addresses (169.254/16,
// fe80::/10) are dropped for the same reachability reason: browsers cannot
// open a zoned address, and APIPA means DHCP failed.
//
// No mDNS name (hostname.local) is offered either: nothing here can tell
// whether one is being advertised (Linux needs avahi; macOS advertises its
// LocalHostName, which is not os.Hostname), and Android browsers do not
// reliably resolve .local, so a link built from one fails exactly on the phone
// it was for. An IP address works everywhere; the Monitor keeps it current.
package lanaddr

import (
	"cmp"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Kind is how another device reaches an address, for a client to label it and
// to choose which one to offer first.
type Kind string

const (
	// KindLAN is a physical network — Wi-Fi or Ethernet — that devices next
	// to this machine share.
	KindLAN Kind = "lan"
	// KindTailscale is a tailnet address, reachable from the user's other
	// devices wherever they are.
	KindTailscale Kind = "tailscale"
	// KindVPN is any other tunnel. Whether its peers can reach this machine
	// depends on the VPN, so it comes last.
	KindVPN Kind = "vpn"
)

// Address is one address of this machine another device may connect to.
type Address struct {
	IP netip.Addr `json:"ip"`
	// Interface is the OS's name for the interface holding IP (en0, eth0,
	// "Wi-Fi"), for telling two addresses of one kind apart.
	Interface string `json:"interface"`
	Kind      Kind   `json:"kind"`
}

// List returns this machine's reachable addresses, best first: see
// selectAddresses for the rules.
func List() ([]Address, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	snapshots := make([]ifaceSnapshot, 0, len(ifaces))
	for _, ifi := range ifaces {
		addrs, err := ifi.Addrs()
		if err != nil {
			return nil, fmt.Errorf("list addresses of interface %q: %w", ifi.Name, err)
		}
		snap := ifaceSnapshot{Name: ifi.Name, Flags: ifi.Flags}
		for _, a := range addrs {
			if ip, ok := addrIP(a); ok {
				snap.IPs = append(snap.IPs, ip)
			}
		}
		snapshots = append(snapshots, snap)
	}
	return selectAddresses(snapshots, primaryIP()), nil
}

func addrIP(a net.Addr) (netip.Addr, bool) {
	var ip net.IP
	switch v := a.(type) {
	case *net.IPNet:
		ip = v.IP
	case *net.IPAddr:
		ip = v.IP
	default:
		return netip.Addr{}, false
	}
	addr, ok := netip.AddrFromSlice(ip)
	return addr.Unmap(), ok
}

// primaryIP is the address the OS would send from to reach the internet — the
// one on the interface holding the default route — or the zero Addr when
// there is no such route. Connecting a UDP socket only consults the routing
// table; nothing is sent. 192.0.2.1 is TEST-NET-1 (RFC 5737): routed like any
// public address, never anyone's actual host.
func primaryIP() netip.Addr {
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}
	}
	ip, _ := netip.AddrFromSlice(addr.IP)
	return ip.Unmap()
}

// ifaceSnapshot is what selectAddresses needs of an interface, apart from the
// system calls that produce it.
type ifaceSnapshot struct {
	Name  string
	Flags net.Flags
	IPs   []netip.Addr
}

// selectAddresses keeps the addresses another device can plausibly reach and
// orders them best first: by kind (LAN, then Tailscale, then other VPNs); then
// the primary address — the one holding the default route, which on a machine
// with both Wi-Fi and Ethernet up is the network the user thinks of as
// "theirs" — then by interface name and address, so that an unchanged machine
// lists the same order every time and the order changing means something did.
func selectAddresses(ifaces []ifaceSnapshot, primary netip.Addr) []Address {
	var out []Address
	seen := map[netip.Addr]bool{}
	for _, ifi := range ifaces {
		kind, ok := classify(ifi.Name, ifi.Flags)
		if !ok {
			continue
		}
		for _, ip := range ifi.IPs {
			if !reachable(ip) || seen[ip] {
				continue
			}
			seen[ip] = true
			k := kind
			if k == KindVPN && tailscaleRange.Contains(ip) {
				k = KindTailscale
			}
			out = append(out, Address{IP: ip, Interface: ifi.Name, Kind: k})
		}
	}
	slices.SortFunc(out, func(a, b Address) int {
		return cmp.Or(
			cmp.Compare(kindRank[a.Kind], kindRank[b.Kind]),
			boolRank(a.IP != primary, b.IP != primary),
			strings.Compare(a.Interface, b.Interface),
			a.IP.Compare(b.IP),
		)
	})
	return out
}

var kindRank = map[Kind]int{KindLAN: 0, KindTailscale: 1, KindVPN: 2}

func boolRank(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// tailscaleRange is the CGNAT block Tailscale assigns tailnet addresses from.
// Carriers use it too, which is why only a tunnel interface's address in it is
// taken for Tailscale.
var tailscaleRange = netip.MustParsePrefix("100.64.0.0/10")

func reachable(ip netip.Addr) bool {
	return ip.Is4() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() &&
		!ip.IsMulticast() && !ip.IsUnspecified()
}

// classify says what kind of network an interface is on, and false for one no
// other device can reach this machine through.
//
// Container and VM bridges are recognised by name: they look like any
// Ethernet interface, and their address (docker0's 172.17.0.1, a VM bridge's
// 192.168.64.1) is private like a real LAN's, but only this machine's own
// guests sit behind them. Tunnels are recognised by the point-to-point flag
// where the OS sets it (utun, tun, ppp, wg on Linux) and by name where it does
// not — Windows sets it only for PPP and IP-in-IP tunnels, not for the Wintun
// adapters Tailscale and WireGuard create. Windows names are user-editable, so
// a renamed adapter is taken for a LAN; it is still listed, only ranked as one.
func classify(name string, flags net.Flags) (Kind, bool) {
	if flags&net.FlagUp == 0 || flags&net.FlagRunning == 0 || flags&net.FlagLoopback != 0 {
		return "", false
	}
	lower := strings.ToLower(name)
	if isVirtualBridge(lower) {
		return "", false
	}
	if strings.Contains(lower, "tailscale") {
		return KindTailscale, true
	}
	if flags&net.FlagPointToPoint != 0 || hasAnyPrefix(lower, vpnPrefixes) {
		return KindVPN, true
	}
	return KindLAN, true
}

var virtualPrefixes = []string{
	"docker", "br-", "veth", "virbr", "vboxnet", "vmnet", "vmenet", "lxcbr", "lxdbr",
	"cni", "flannel", "cali", "vxlan", "podman", "kube", "weave", "cilium",
	"virtualbox", "vmware", "vnic",
}

var vpnPrefixes = []string{
	"utun", "tun", "tap", "ppp", "ipsec", "wg", "wireguard", "zt", "zerotier",
	"feth", "nordlynx", "proton", "openvpn", "gpd", "cscotun",
}

func isVirtualBridge(lower string) bool {
	// Windows names every Hyper-V switch "vEthernet (…)". WSL's and the NAT
	// Default Switch are internal; an external switch is the host's real LAN
	// path. Checked before the prefixes, which would take it for a veth.
	if rest, ok := strings.CutPrefix(lower, "vethernet ("); ok {
		return strings.HasPrefix(rest, "wsl") || strings.HasPrefix(rest, "default switch")
	}
	if hasAnyPrefix(lower, virtualPrefixes) {
		return true
	}
	// macOS creates bridge100 and up for Internet Sharing and for VMs
	// (Virtualization.framework, vmnet); bridge0 is the Thunderbolt Bridge, a
	// real link to another machine.
	if n, ok := strings.CutPrefix(lower, "bridge"); ok {
		if i, err := strconv.Atoi(n); err == nil && i >= 100 {
			return true
		}
	}
	return false
}

func hasAnyPrefix(s string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}
