import { CircleDot, SquareTerminal } from "lucide-react";
import { memo } from "react";
import type { ShellListItem } from "../../types/shell";
import DeleteButton from "../common/DeleteButton";
import SidebarListItem from "../common/SidebarListItem";
import { deleteShellMessage, deleteShellTitle } from "./shellCopy";

interface Props {
	shell: ShellListItem;
	isActive: boolean;
	onSelect: (id: string) => void;
	/** Kept up in its dialog until it settles; a rejection is shown there. */
	onDelete: (id: string) => Promise<void>;
}

/**
 * A Shell in the sidebar (docs/shell-ui.md#the-row). A busy Shell does not
 * spin: its command is often a dev server, busy for hours and silent for most
 * of them, so it gets `running`'s glyph without the animation.
 */
const ShellItem = memo(function ShellItem({
	shell,
	isActive,
	onSelect,
	onDelete,
}: Props) {
	const busy = shell.process === "busy";
	return (
		<SidebarListItem
			title={shell.name}
			leftSlot={
				<SquareTerminal
					className="size-3 shrink-0 text-th-text-muted"
					aria-hidden="true"
				/>
			}
			subtitle={
				busy && shell.command ? (
					<span className="font-mono">{shell.command}</span>
				) : shell.process === "starting" ? (
					"Starting…"
				) : undefined
			}
			isActive={isActive}
			onSelect={() => onSelect(shell.id)}
			indicator={
				busy ? (
					<CircleDot
						className="size-3 shrink-0 text-th-accent"
						aria-label="Command running"
						role="img"
					/>
				) : undefined
			}
			actions={
				<DeleteButton
					itemName={shell.name}
					itemType="shell"
					confirmTitle={deleteShellTitle(shell)}
					confirmMessage={deleteShellMessage(shell)}
					onDeleteAwaited={() => onDelete(shell.id)}
				/>
			}
		/>
	);
});

export default ShellItem;
