import { useCallback, useEffect, useRef } from "react";
import { useWSStore } from "../lib/wsStore";

export interface ConnectionSubscriptionHandlers<N, R> {
	/** The reply: what is true now, replacing whatever was held. */
	onSnapshot: (result: R) => void;
	/** A `<namespace>.changed` after the snapshot, in order. */
	onChange: (notification: N) => void;
	/**
	 * The subscribe failed while connected. A drop that took the request with
	 * it is not reported: the reconnect subscribes again.
	 */
	onError: (err: unknown) => void;
	/** Subscribe again when the tab comes back into view. */
	resubscribeOnVisible?: boolean;
	/** False subscribes to nothing; true by default. */
	enabled?: boolean;
}

/**
 * Follows a `<namespace>.subscribe` from wsStore for as long as the caller is
 * mounted and connected. The subscription dies with the connection, so every
 * connect subscribes again, and the snapshot that answers replaces what the
 * caller holds; while the socket is down, what was read stays.
 *
 * A change can be notified before the reply arrives (the server reads the
 * snapshot after registering). Applied then, the older snapshot would land on
 * top of it; held, it is applied after the snapshot in order, as web's
 * useSubscription does.
 *
 * Returns `resubscribe`, for a retry.
 */
export function useConnectionSubscription<N, R extends { id: string }>(
	subscribe: (callback: (notification: N) => void) => Promise<R>,
	unsubscribe: (id: string) => Promise<void>,
	handlers: ConnectionSubscriptionHandlers<N, R>,
): () => void {
	const connected = useWSStore((s) => s.status === "connected");
	const handlersRef = useRef(handlers);
	handlersRef.current = handlers;
	const resubscribeOnVisible = handlers.resubscribeOnVisible ?? false;
	const enabled = handlers.enabled ?? true;

	// The latest subscribe this hook sent; an older one's reply or
	// notifications are dropped, and its subscription closed.
	const attempt = useRef(0);
	const subscriptionId = useRef<string | null>(null);

	const close = useCallback(() => {
		attempt.current++;
		const id = subscriptionId.current;
		subscriptionId.current = null;
		if (id !== null) void unsubscribe(id);
	}, [unsubscribe]);

	const resubscribe = useCallback(() => {
		close();
		const mine = attempt.current;
		let early: N[] | null = [];
		subscribe((notification) => {
			if (mine !== attempt.current) return;
			if (early) early.push(notification);
			else handlersRef.current.onChange(notification);
		}).then(
			(result) => {
				if (mine !== attempt.current) {
					void unsubscribe(result.id);
					return;
				}
				subscriptionId.current = result.id;
				handlersRef.current.onSnapshot(result);
				const held = early;
				early = null;
				for (const next of held ?? []) handlersRef.current.onChange(next);
			},
			(err) => {
				if (mine !== attempt.current) return;
				if (useWSStore.getState().status !== "connected") return;
				handlersRef.current.onError(err);
			},
		);
	}, [close, subscribe, unsubscribe]);

	useEffect(() => {
		if (!connected || !enabled) return;
		resubscribe();
		if (!resubscribeOnVisible) return close;
		const onVisible = () => {
			if (document.visibilityState === "visible") resubscribe();
		};
		document.addEventListener("visibilitychange", onVisible);
		return () => {
			document.removeEventListener("visibilitychange", onVisible);
			close();
		};
	}, [connected, enabled, resubscribe, close, resubscribeOnVisible]);

	return resubscribe;
}
