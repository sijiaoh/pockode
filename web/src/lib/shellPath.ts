import {
	isSameNativePath,
	relativeToWorkDir,
	splitNativePath,
} from "../utils/path";

/**
 * A Shell's directory as the user thinks of it (docs/shell-ui.md#paths):
 * relative to the worktree's root, and absolute outside it.
 *
 * `withRoot` names the root's own folder in front — `pockode/web/src`, as the
 * page's header shows it; without it the root itself is `.` and anything
 * below it is `web/src`, as a block's meta line shows it.
 */
export function shellDir(
	cwd: string,
	root: string,
	{ withRoot }: { withRoot: boolean },
): string {
	const rootName = splitNativePath(root).at(-1);
	if (rootName === undefined) return cwd;
	if (isSameNativePath(cwd, root)) return withRoot ? rootName : ".";
	const below = relativeToWorkDir(cwd, root);
	if (below === null) return cwd;
	return withRoot ? `${rootName}/${below}` : below;
}
