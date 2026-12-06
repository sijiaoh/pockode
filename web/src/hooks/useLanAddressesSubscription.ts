import type {
	LanAddresses,
	LanAddressesChangedNotification,
	LanAddressesRead,
} from "@pockode/shared";
import { useCallback, useState } from "react";
import { useWSStore } from "../lib/wsStore";
import { errorMessage } from "../utils/errorMessage";
import { useSubscription } from "./useSubscription";

export interface LanAddressesSubscription {
	read: LanAddressesRead;
	retry: () => void;
}

/**
 * Follows `lan_addresses.subscribe` while the caller is mounted: the server
 * pushes a new list whenever the machine joins or leaves a network, so a URL
 * or QR code built from it (`lanUrl`) stays one that opens.
 *
 * No global store: only the screen showing the addresses reads them, and
 * subscribing as it opens is what makes them current when it does. A reset —
 * the socket dropping — keeps what was read; the next snapshot replaces it.
 *
 * Disabled, it subscribes to nothing.
 */
export function useLanAddressesSubscription(
	enabled: boolean,
): LanAddressesSubscription {
	const lanAddressesSubscribe = useWSStore(
		(s) => s.actions.lanAddressesSubscribe,
	);
	const lanAddressesUnsubscribe = useWSStore(
		(s) => s.actions.lanAddressesUnsubscribe,
	);

	const [read, setRead] = useState<LanAddressesRead>({ kind: "reading" });

	const onSnapshot = useCallback(
		({ addresses, port }: LanAddresses) =>
			setRead({ kind: "addresses", lan: { addresses, port } }),
		[],
	);

	const { refresh } = useSubscription<
		LanAddressesChangedNotification,
		LanAddresses
	>(lanAddressesSubscribe, lanAddressesUnsubscribe, onSnapshot, {
		enabled,
		// The addresses are the machine's, not a worktree's.
		resubscribeOnWorktreeChange: false,
		onSubscribed: onSnapshot,
		onReset: () => {},
		// A failure while the socket is down says nothing about the machine's
		// addresses: a Retry pressed then stays `reading` until the reconnect's
		// subscribe answers, as with the remote URL here and in web-cluster.
		onError: (err) => {
			if (useWSStore.getState().status !== "connected") return;
			setRead({ kind: "failed", error: errorMessage(err) });
		},
	});

	return {
		read,
		retry: useCallback(() => {
			setRead({ kind: "reading" });
			void refresh();
		}, [refresh]),
	};
}
