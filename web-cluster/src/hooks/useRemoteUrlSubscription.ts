import { useWSStore } from "../lib/wsStore";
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
 * snapshot replace it.
 */
export function useRemoteUrlSubscription(): void {
	const subscribe = useWSStore((s) => s.actions.remoteUrlSubscribe);
	const unsubscribe = useWSStore((s) => s.actions.remoteUrlUnsubscribe);

	useConnectionSubscription(subscribe, unsubscribe, {
		onSnapshot: ({ remoteUrl }) => setRemoteUrl(remoteUrl),
		onChange: ({ remote_url }) => setRemoteUrl(remote_url),
		// Nothing on screen to put it in: the URL auth reported stays, and the
		// next connect subscribes again.
		onError: (err) => console.error("remote_url.subscribe failed:", err),
	});
}
