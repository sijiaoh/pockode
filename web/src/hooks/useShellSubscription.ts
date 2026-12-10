import { useCallback, useEffect } from "react";
import { shellRefusedReason } from "../lib/rpc";
import { shellActions } from "../lib/shellStore";
import { useWSStore } from "../lib/wsStore";
import type { ShellNotification, ShellSubscribeResult } from "../types/shell";
import { useSubscription } from "./useSubscription";

/**
 * Subscribes to the Shell on screen and keeps `useShellStore`'s view on it:
 * the snapshot, then its records, live state and output. While the connection
 * is down what is held stays; the resubscribe's snapshot replaces it
 * (docs/shell-ui.md#several-clients-and-reconnecting).
 *
 * @returns `refresh`, the Retry of a failed subscribe.
 */
export function useShellSubscription(shellId: string, enabled: boolean) {
	const shellSubscribe = useWSStore((s) => s.actions.shellSubscribe);
	const unsubscribe = useWSStore((s) => s.actions.shellUnsubscribe);

	useEffect(() => {
		shellActions.viewOpen(shellId);
		return () => shellActions.viewClose(shellId);
	}, [shellId]);

	const subscribe = useCallback(
		(onNotification: (n: ShellNotification) => void) =>
			shellSubscribe(shellId, onNotification),
		[shellSubscribe, shellId],
	);
	const onNotification = useCallback(
		(n: ShellNotification) => shellActions.viewNotified(shellId, n),
		[shellId],
	);
	const onSubscribed = useCallback(
		(initial: ShellSubscribeResult) =>
			shellActions.viewSubscribed(shellId, initial, Date.now()),
		[shellId],
	);
	const onError = useCallback(
		(error: unknown) =>
			shellActions.viewFailed(
				shellId,
				error,
				shellRefusedReason(error) === "unsupported_platform",
			),
		[shellId],
	);

	return useSubscription<ShellNotification, ShellSubscribeResult>(
		subscribe,
		unsubscribe,
		onNotification,
		{
			enabled,
			onSubscribed,
			onError,
			// A Shell belongs to its worktree: a switch takes the page away.
			resubscribeOnWorktreeChange: false,
		},
	);
}
