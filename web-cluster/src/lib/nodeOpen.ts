import {
	type ConnectPanelLan,
	connectTargetTitle,
	lanUrl,
	preferredLanAddress,
} from "@pockode/shared";
import type { NodeStatusInfo } from "../types/node";

/** The parts of the page's `location` that decide where Open goes. */
export interface PageLocation {
	protocol: string;
	hostname: string;
}

/**
 * What a running node's card offers to open it with:
 * - `open`: Open goes to `url`; `lan`, on a relay page only, is the direct
 *   link drawn beside it.
 * - `reading`: nothing to draw yet — the only address there could be is a LAN
 *   one, and the list is still on its way.
 * - `unreachable`: this device has no address to open the node at.
 */
export type NodeOpen =
	| { kind: "open"; url: string; lan?: { url: string; title: string } }
	| { kind: "reading" }
	| { kind: "unreachable" };

/**
 * Where a running node's Open goes from the page this panel is on.
 *
 * No Pockode server speaks TLS, so an `http:` page reached the machine itself,
 * at a name that leads to it, and a node — a process on that machine listening
 * on every interface — is that same name at its own port. An `https:` page came
 * through the relay (or a proxy), which cannot say whether this device reaches
 * the machine directly: the node's relay URL first, its LAN URL beside it.
 * The table and its reasons: docs/connect-ui.md#opening-a-node-from-where-the-page-is.
 */
export function nodeOpen(
	status: Pick<NodeStatusInfo, "port" | "remote_url">,
	lan: ConnectPanelLan,
	page: PageLocation,
): NodeOpen {
	const { remote_url: remoteUrl } = status;
	// 0 is an absent port, as the card's meta line reads it.
	const port = status.port || undefined;

	if (page.protocol === "http:") {
		if (port === undefined) return { kind: "unreachable" };
		// Through URL, so an IPv6 literal keeps its brackets.
		const url = new URL(`http://${page.hostname}`);
		url.port = String(port);
		return { kind: "open", url: url.origin };
	}

	const preferred =
		lan.kind === "addresses"
			? preferredLanAddress(lan.lan.addresses, page.hostname)
			: undefined;
	const lanLink =
		preferred && port !== undefined
			? {
					url: lanUrl(preferred, port),
					title: connectTargetTitle(preferred.kind),
				}
			: undefined;

	if (remoteUrl) return { kind: "open", url: remoteUrl, lan: lanLink };
	if (lanLink) return { kind: "open", url: lanLink.url };
	if (lan.kind === "reading" && port !== undefined) return { kind: "reading" };
	return { kind: "unreachable" };
}
