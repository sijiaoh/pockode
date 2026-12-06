/**
 * The `lan_addresses` namespace, as the pockode server and the cluster each
 * serve it for their own machine. Shared so that both frontends read the same
 * shapes and build URLs the same way. The other side is server/rpc's
 * LANAddresses (which addresses are offered, and in what order, is
 * server/internal/lanaddr); the contract is
 * docs/code/websocket-rpc.md#lan-addresses.
 */

/**
 * How another device reaches an address: `lan` is the Wi-Fi or Ethernet
 * network devices next to this machine share, `tailscale` the user's tailnet,
 * `vpn` any other tunnel, which its peers may or may not get through.
 */
export type LanAddressKind = "lan" | "tailscale" | "vpn";

export interface LanAddress {
	/** Always IPv4, dotted: "192.168.1.5". */
	ip: string;
	/** The OS's name for the interface — en0, eth0, "Wi-Fi", utun4. */
	interface: string;
	kind: LanAddressKind;
}

/**
 * What `lan_addresses.subscribe` answers with. `addresses` is best first — the
 * one to offer when only one fits — and empty, never absent, when the machine
 * is on no network. `port` is the one the answering process listens on, which
 * a page reached through the relay cannot read off its own location.
 */
export interface LanAddresses {
	addresses: LanAddress[];
	port: number;
}

/**
 * What reading a machine's LAN addresses came to, as each frontend's
 * `useLanAddressesSubscription` follows it and `ConnectPanel` draws it.
 */
export type LanAddressesRead =
	| { kind: "reading" }
	| { kind: "addresses"; lan: LanAddresses }
	| { kind: "failed"; error: string };

/** The addresses as they are now, never a delta. */
export interface LanAddressesChangedNotification extends LanAddresses {
	id: string;
}

/**
 * The URL another device opens the server at `port` on this address with.
 * Plain HTTP: the server terminates no TLS itself (the relay is what serves
 * HTTPS). A cluster's node runs on the cluster's machine, so its URL is a
 * cluster address with the node's own port.
 */
export function lanUrl(address: LanAddress, port: number): string {
	return `http://${address.ip}:${port}`;
}

/**
 * The address to offer first. When this page was itself opened on one of
 * them (`pageHostname` is `location.hostname`), that one: the device showing it
 * has just reached the machine there, which the list's own first — the
 * machine's default route — does not promise from where the user stands. The
 * list's first otherwise; undefined when it is empty.
 */
export function preferredLanAddress(
	addresses: LanAddress[],
	pageHostname: string,
): LanAddress | undefined {
	return addresses.find((a) => a.ip === pageHostname) ?? addresses[0];
}
