import { Spinner } from "@pockode/shared";
import { SquareTerminal, X } from "lucide-react";
import { useRef, useState } from "react";
import { shellRefusedReason } from "../../lib/rpc";
import { useWorktreeStore } from "../../lib/worktreeStore";
import { errorMessage } from "../../utils/errorMessage";
import { newChatRowButtonClass } from "../Session/SessionFilterButton";
import { WORKTREE_DELETING_MESSAGE } from "./shellCopy";

/**
 * The New shell press: in flight, and its failure, which is said under the
 * New Chat row where the press was made (docs/shell-ui.md#creating).
 */
export function useNewShell(create: () => Promise<void>) {
	const worktree = useWorktreeStore((s) => s.current);
	const [pending, setPending] = useState(false);
	// Held with the worktree it was pressed in: a failure there is not one to
	// report against the worktree the user has since moved to.
	const [failure, setFailure] = useState<{
		worktree: string;
		message: string;
	} | null>(null);
	// The state lags a render behind: two presses in one frame would both read
	// `pending` as false.
	const pendingRef = useRef(false);

	const start = () => {
		if (pendingRef.current) return;
		pendingRef.current = true;
		setPending(true);
		setFailure(null);
		create()
			.catch((err: unknown) => {
				setFailure({
					worktree,
					message:
						shellRefusedReason(err) === "worktree_deleting"
							? WORKTREE_DELETING_MESSAGE
							: errorMessage(err),
				});
			})
			.finally(() => {
				pendingRef.current = false;
				setPending(false);
			});
	};

	return {
		pending,
		error: failure?.worktree === worktree ? failure.message : null,
		start,
		dismiss: () => setFailure(null),
	};
}

/** An L5 round icon button, as the session filter is. */
export function NewShellButton({
	pending,
	disabled,
	onPress,
}: {
	pending: boolean;
	disabled: boolean;
	onPress: () => void;
}) {
	return (
		<button
			type="button"
			onClick={onPress}
			disabled={disabled}
			aria-label="New shell"
			aria-busy={pending}
			className={newChatRowButtonClass}
		>
			{pending ? (
				<Spinner variant="current" srText={null} />
			) : (
				<SquareTerminal className="h-4 w-4" aria-hidden="true" />
			)}
		</button>
	);
}

export function NewShellError({
	message,
	onDismiss,
}: {
	message: string;
	onDismiss: () => void;
}) {
	return (
		<div
			role="alert"
			className="flex items-start gap-1 px-3 pb-2 text-xs text-th-error"
		>
			<span className="min-w-0 flex-1 break-words pt-2.5">{message}</span>
			<button
				type="button"
				onClick={onDismiss}
				aria-label="Dismiss"
				className="flex size-9 shrink-0 items-center justify-center rounded-full text-th-text-muted pointer-coarse:size-11 hover:bg-th-bg-tertiary"
			>
				<X className="h-4 w-4" aria-hidden="true" />
			</button>
		</div>
	);
}
