import type { RemoteUrlChangedNotification } from "@pockode/shared";
import { useCallback, useEffect } from "react";
import { useWSStore } from "../lib/wsStore";
import { errorMessage } from "../utils/errorMessage";
import { useSubscription } from "./useSubscription";

function setRemoteUrl(remoteUrl: string) {
	useWSStore.setState({ remoteUrl });
}

function forgetFailure() {
	useWSStore.setState({ remoteUrlRead: { kind: "following" } });
}

function setFollowing(remoteUrl: string) {
	useWSStore.setState({ remoteUrl, remoteUrlRead: { kind: "following" } });
}

// The URL stays: it was right a moment ago, and the Connect card says it may
// have changed since (docs/connect-ui.md). A failure while the socket is down
// says nothing about the relay — a Retry pressed then stays `reading` until
// the reconnect's subscribe answers, as in web-cluster.
function setFailed(err: unknown) {
	if (useWSStore.getState().status !== "connected") return;
	useWSStore.setState({
		remoteUrlRead: { kind: "failed", error: errorMessage(err) },
	});
}

/**
 * Keeps `remoteUrl` current while connected. Auth only reports the URL as of
 * the connection, and renewing the relay credentials can move the server to a
 * new subdomain mid-run — or end remote access, leaving it empty — after which
 * everything built on the old URL (port previews) would point at a dead host.
 *
 * A reset keeps what the store has, for the reason `remoteUrl` survives a
 * disconnect; the next snapshot replaces it. A failed subscribe keeps it too,
 * and is put in `remoteUrlRead` for the Connect card, with a retry in
 * `retryRemoteUrl`.
 */
export function useRemoteUrlSubscription(enabled: boolean): void {
	const remoteUrlSubscribe = useWSStore((s) => s.actions.remoteUrlSubscribe);
	const remoteUrlUnsubscribe = useWSStore(
		(s) => s.actions.remoteUrlUnsubscribe,
	);

	const handleNotification = useCallback(
		(params: RemoteUrlChangedNotification) => setRemoteUrl(params.remote_url),
		[],
	);

	const { refresh } = useSubscription<RemoteUrlChangedNotification, string>(
		remoteUrlSubscribe,
		remoteUrlUnsubscribe,
		handleNotification,
		{
			enabled,
			resubscribeOnWorktreeChange: false,
			onSubscribed: setFollowing,
			// Disabled or signed out: the next sign-in subscribes again, and an
			// old failure must not greet it. The URL itself stays.
			onReset: forgetFailure,
			onError: setFailed,
		},
	);

	// `reading` the moment Retry is pressed, so a retry that fails the same way
	// reads as one that failed rather than as a button that does nothing.
	const retry = useCallback(() => {
		useWSStore.setState({ remoteUrlRead: { kind: "reading" } });
		void refresh();
	}, [refresh]);

	useEffect(() => {
		useWSStore.setState({ retryRemoteUrl: retry });
		return () => useWSStore.setState({ retryRemoteUrl: null });
	}, [retry]);
}
