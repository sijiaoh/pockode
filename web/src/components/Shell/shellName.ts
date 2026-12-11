import { useEffect, useState } from "react";
import { useShellStore } from "../../lib/shellStore";
import type { ShellListItem } from "../../types/shell";
import { splitNativePath } from "../../utils/path";

/**
 * How long a Shell has to be busy before it is named after its command: the
 * running block's own grace before it says it is waiting (`ShellBlock`).
 */
const COMMAND_NAME_DELAY_MS = 1000;

export interface ShellName {
	text: string;
	/** `text` is the running command, drawn in `font-mono`. */
	command: boolean;
}

/**
 * A Shell's name, read from its live state (docs/shell-ui.md#a-shells-name):
 * its command while busy and `showCommand`, otherwise its directory's last
 * component — which at the worktree root is the root's own folder name — and
 * `/` for `/`.
 */
export function shellName(
	item: Pick<ShellListItem, "process" | "command" | "cwd">,
	showCommand: boolean,
): ShellName {
	if (showCommand && item.process === "busy" && item.command !== undefined) {
		return { text: item.command, command: true };
	}
	return { text: splitNativePath(item.cwd).at(-1) ?? "/", command: false };
}

/**
 * `shellName` of `item`, switching to its command once the store's
 * busy-since for it is a second old, so every place naming it agrees.
 */
export function useShellName(item: ShellListItem): ShellName;
export function useShellName(item: ShellListItem | null): ShellName | null;
export function useShellName(item: ShellListItem | null): ShellName | null {
	const since = useShellStore((s) => (item ? s.busySince[item.id] : undefined));
	// No entry is a Shell known only from a snapshot, busy before the list
	// said so: named at once, as one the list first reported busy is.
	const due =
		since === undefined || since.command !== item?.command
			? 0
			: since.at + COMMAND_NAME_DELAY_MS;
	const shown = due <= Date.now();
	// Drawn again once the second is up; the store does not change then.
	const [, setTick] = useState(0);
	useEffect(() => {
		if (shown) return;
		const timer = setTimeout(
			() => setTick((n) => n + 1),
			Math.max(0, due - Date.now()),
		);
		return () => clearTimeout(timer);
	}, [shown, due]);
	if (!item) return null;
	return shellName(item, shown);
}
