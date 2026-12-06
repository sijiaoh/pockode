import type { LanAddresses } from "@pockode/shared";
import { useCallback, useState } from "react";
import { useWSStore } from "../lib/wsStore";
import { errorMessage } from "../utils/errorMessage";
import { useConnectionSubscription } from "./useConnectionSubscription";

/** What reading the cluster machine's LAN addresses came to. */
export type LanAddressesRead =
	| { kind: "reading" }
	| { kind: "addresses"; lan: LanAddresses }
	| { kind: "failed"; error: string };

export interface LanAddressesSubscription {
	read: LanAddressesRead;
	retry: () => void;
}

/**
 * Follows `lan_addresses.subscribe` while the caller is mounted: the cluster
 * pushes a new list whenever its machine joins or leaves a network, so a URL
 * or QR code built from it stays one that opens. `lan.port` is the cluster's;
 * a node's URL is the same address with the node's `status.port`
 * (`lanUrl(address, port)` — docs/cluster.md#lan-urls). The same contract as
 * the web client's hook of the same name.
 */
export function useLanAddressesSubscription(): LanAddressesSubscription {
	const subscribe = useWSStore((s) => s.actions.lanAddressesSubscribe);
	const unsubscribe = useWSStore((s) => s.actions.lanAddressesUnsubscribe);

	const [read, setRead] = useState<LanAddressesRead>({ kind: "reading" });

	const resubscribe = useConnectionSubscription(subscribe, unsubscribe, {
		onSnapshot: ({ lan }) => setRead({ kind: "addresses", lan }),
		onChange: ({ addresses, port }) =>
			setRead({ kind: "addresses", lan: { addresses, port } }),
		onError: (err) => setRead({ kind: "failed", error: errorMessage(err) }),
	});

	return {
		read,
		retry: useCallback(() => {
			setRead({ kind: "reading" });
			resubscribe();
		}, [resubscribe]),
	};
}
