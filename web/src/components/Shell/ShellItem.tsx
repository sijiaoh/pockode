import { CircleDot, SquareTerminal } from "lucide-react";
import { memo } from "react";
import { shellDir } from "../../lib/shellPath";
import { useWSStore } from "../../lib/wsStore";
import type { ShellListItem } from "../../types/shell";
import DeleteButton from "../common/DeleteButton";
import SidebarListItem from "../common/SidebarListItem";
import ShellNameText from "./ShellNameText";
import ShellPathText from "./ShellPathText";
import { DELETE_SHELL_TITLE, deleteShellMessage } from "./shellCopy";
import { useShellName } from "./shellName";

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
	// Never started, or ended: it has to start before it runs anything.
	const noProcess = shell.process === "none";
	const name = useShellName(shell);
	const root = useWSStore((s) => s.workDir);
	return (
		<SidebarListItem
			title={
				noProcess ? (
					<>
						<ShellNameText name={name} className="text-th-text-muted" />
						<span className="sr-only">, not running</span>
					</>
				) : (
					<ShellNameText name={name} />
				)
			}
			leftSlot={
				<SquareTerminal
					className={`size-3 shrink-0 ${noProcess ? "text-th-text-muted" : "text-th-text-secondary"}`}
					aria-hidden="true"
				/>
			}
			subtitle={
				// The title says where the Shell is, until it is a command.
				name.command ? (
					<ShellPathText
						shown={shellDir(shell.cwd, root, { withRoot: true })}
						full={shell.cwd}
					/>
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
					itemName={name.text}
					itemType="shell"
					ariaLabel={`Delete shell ${name.text}`}
					confirmTitle={DELETE_SHELL_TITLE}
					confirmMessage={deleteShellMessage(shell)}
					onDeleteAwaited={() => onDelete(shell.id)}
				/>
			}
		/>
	);
});

export default ShellItem;
