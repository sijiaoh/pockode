import { useCallback, useEffect } from "react";
import { useWSStore } from "../lib/wsStore";
import { errorMessage } from "../utils/errorMessage";
import { useConnectionSubscription } from "./useConnectionSubscription";

function setRemoteUrl(remoteUrl: string) {
	useWSStore.setState({ remoteUrl });
}

/**
 * Keeps `wsStore.remoteUrl` current while connected. Auth only reports the URL
 * as of the connection, and renewing the relay credentials can move the
 * cluster to a new subdomain mid-run — or end remote access, leaving it
 * empty — after which a URL or QR code built from the old one points at a
 * dead host. The same contract as the web client's hook of the same name;
 * mounted once, by App.
 *
 * A dropped socket keeps what the store has; the reconnect's auth and
 * snapshot replace it. A failed subscribe keeps it too, and is put in
 * `remoteUrlRead` for the Connect sheet, with a retry in `retryRemoteUrl`.
 */
export function useRemoteUrlSubscription(): void {
	const subscribe = useWSStore((s) => s.actions.remoteUrlSubscribe);
	const unsubscribe = useWSStore((s) => s.actions.remoteUrlUnsubscribe);

	const resubscribe = useConnectionSubscription(subscribe, unsubscribe, {
		onSnapshot: ({ remoteUrl }) =>
			useWSStore.setState({ remoteUrl, remoteUrlRead: { kind: "following" } }),
		onChange: ({ remote_url }) => setRemoteUrl(remote_url),
		// The URL stays: it was right a moment ago, and the Connect sheet says
		// it may have changed since (docs/connect-ui.md).
		onError: (err) => {
			console.error("remote_url.subscribe failed:", err);
			useWSStore.setState({
				remoteUrlRead: { kind: "failed", error: errorMessage(err) },
			});
		},
	});

	// `reading` the moment Retry is pressed, so a retry that fails the same way
	// reads as one that failed rather than as a button that does nothing.
	// Pressed while disconnected, it stays `reading` until the reconnect's
	// subscribe answers: a failure then is not reported.
	const retry = useCallback(() => {
		useWSStore.setState({ remoteUrlRead: { kind: "reading" } });
		resubscribe();
	}, [resubscribe]);

	useEffect(() => {
		useWSStore.setState({ retryRemoteUrl: retry });
		return () => useWSStore.setState({ retryRemoteUrl: null });
	}, [retry]);
}
