import {
	type LanAddresses,
	type LanAddressKind,
	lanUrl,
	preferredLanAddress,
} from "./lanAddresses.ts";

/** How another device reaches a target: through the relay, or one of the LAN kinds. */
export type ConnectTargetKind = "remote" | LanAddressKind;

/** One address another device can open this Pockode at. */
export interface ConnectTarget {
	/**
	 * `"remote"` or the IP: stable across pushes, so what is held by key — the
	 * row a QR code shows — survives a reorder.
	 */
	key: string;
	kind: ConnectTargetKind;
	url: string;
	/** The OS's name for the interface; absent for the remote URL. */
	interface?: string;
}

export interface ConnectTargetsInput {
	/** The relay's URL; empty when remote access is off. */
	remoteUrl: string;
	/** The addresses as last read; null while there are none to show. */
	lan: LanAddresses | null;
	/** `location.hostname` of the page drawing the list. */
	pageHostname: string;
}

/**
 * The addresses to offer, in the order docs/connect-ui.md#the-rules gives:
 * the remote URL first — HTTPS, and it opens from any network — then the LAN
 * address this page was opened on, then the rest in the server's order.
 */
export function connectTargets({
	remoteUrl,
	lan,
	pageHostname,
}: ConnectTargetsInput): ConnectTarget[] {
	const targets: ConnectTarget[] = [];
	if (remoteUrl)
		targets.push({ key: "remote", kind: "remote", url: remoteUrl });
	if (!lan) return targets;
	const preferred = preferredLanAddress(lan.addresses, pageHostname);
	const ordered = preferred
		? [preferred, ...lan.addresses.filter((a) => a !== preferred)]
		: [];
	for (const address of ordered) {
		targets.push({
			key: address.ip,
			kind: address.kind,
			url: lanUrl(address, lan.port),
			interface: address.interface,
		});
	}
	return targets;
}

const TITLES: Record<ConnectTargetKind, string> = {
	remote: "Remote",
	lan: "Local network",
	tailscale: "Tailscale",
	vpn: "VPN",
};

export function connectTargetTitle(kind: ConnectTargetKind): string {
	return TITLES[kind];
}
