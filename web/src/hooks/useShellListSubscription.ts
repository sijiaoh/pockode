import { useCallback } from "react";
import { shellActions } from "../lib/shellStore";
import { worktreeActions } from "../lib/worktreeStore";
import { isWorktreeSwitchInFlight, useWSStore } from "../lib/wsStore";
import type {
	ShellListChangedNotification,
	ShellListSubscribeResult,
} from "../types/shell";
import { useSubscription } from "./useSubscription";

/**
 * Keeps `useShellStore`'s list on the current worktree's Shells. Mounted once,
 * by the app shell: the sidebar draws the list and the Shell page judges its
 * URL by it. A worktree switch resubscribes it with the session list, keeping
 * the old one on screen meanwhile (docs/shell-ui.md#the-shells-group).
 *
 * @returns `refresh`, the Retry of a failed list.
 */
export function useShellListSubscription(enabled: boolean) {
	const subscribe = useWSStore((s) => s.actions.shellListSubscribe);
	const unsubscribe = useWSStore((s) => s.actions.shellListUnsubscribe);

	// The current worktree is the one the answer is for: a switch drops the
	// subscription before it starts and subscribes again once it has landed.
	// Except for an answer landing while a switch is still in flight — one
	// begun before this connection's auth replied, which this subscription
	// never heard start — when the binding is unknown; its settling (or the
	// reconnect a failed switch makes) subscribes again.
	const onSubscribed = useCallback((initial: ShellListSubscribeResult) => {
		shellActions.listSubscribed(initial, answeredFor());
	}, []);
	const onError = useCallback((error: unknown) => {
		shellActions.listFailed(error, answeredFor());
	}, []);

	return useSubscription<
		ShellListChangedNotification,
		ShellListSubscribeResult
	>(subscribe, unsubscribe, shellActions.listChanged, {
		enabled,
		onSubscribed,
		onReset: shellActions.listReset,
		onWorktreeSwitch: shellActions.listReloading,
		onError,
	});
}

function answeredFor(): string | null {
	return isWorktreeSwitchInFlight() ? null : worktreeActions.getCurrent();
}
