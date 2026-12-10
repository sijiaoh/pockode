import type { ShellListItem } from "../../types/shell";
import ShellItem from "./ShellItem";

/** An L3 group header (docs/sidebar-ui.md#visual-weight). */
export function SidebarGroupHeader({ children }: { children: string }) {
	return (
		<h2 className="flex min-h-[32px] items-center px-3 text-xs font-normal uppercase tracking-wide text-th-text-muted">
			{children}
		</h2>
	);
}

interface Props {
	shells: ShellListItem[];
	currentShellId: string | null;
	error: string | null;
	onRetry: () => void;
	onSelect: (id: string) => void;
	onDelete: (id: string) => Promise<void>;
}

/**
 * The current worktree's Shells above its sessions, oldest first
 * (docs/shell-ui.md#the-shells-group). Draws nothing while there is no Shell,
 * so the tab then looks exactly as it does without the feature; the caller
 * draws the Sessions header under it only when this draws something.
 */
export default function ShellGroup({
	shells,
	currentShellId,
	error,
	onRetry,
	onSelect,
	onDelete,
}: Props) {
	if (error) {
		return (
			<div
				role="alert"
				className="flex items-center gap-2 px-3 py-2 text-xs text-th-error"
			>
				<span className="min-w-0 flex-1 break-words">
					Couldn't load Shells: {error}
				</span>
				<button
					type="button"
					onClick={onRetry}
					className="min-h-9 shrink-0 rounded-lg border border-th-border bg-th-bg-tertiary px-3 text-xs text-th-text-primary pointer-coarse:min-h-11 hover:border-th-border-focus"
				>
					Retry
				</button>
			</div>
		);
	}
	if (shells.length === 0) return null;
	return (
		<section aria-label="Shells">
			<SidebarGroupHeader>Shells</SidebarGroupHeader>
			<div className="flex flex-col gap-1 px-2 pb-1">
				{shells.map((shell) => (
					<ShellItem
						key={shell.id}
						shell={shell}
						isActive={shell.id === currentShellId}
						onSelect={onSelect}
						onDelete={onDelete}
					/>
				))}
			</div>
		</section>
	);
}

/** Whether `ShellGroup` draws anything, and so whether Sessions gets a header. */
export function shellGroupShows(shells: ShellListItem[], error: string | null) {
	return error !== null || shells.length > 0;
}
