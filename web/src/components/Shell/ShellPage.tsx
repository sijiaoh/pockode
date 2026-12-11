import { ConfirmDialog, useIsExpanded } from "@pockode/shared";
import { Ellipsis, Eraser, SquareTerminal, Trash2 } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useCurrentWorktree } from "../../hooks/useRouteState";
import { useShellSubscription } from "../../hooks/useShellSubscription";
import { shellDir } from "../../lib/shellPath";
import {
	isCommandMode,
	shellActions,
	useShellStore,
} from "../../lib/shellStore";
import { useWorktreeStore } from "../../lib/worktreeStore";
import { useWSStore } from "../../lib/wsStore";
import type { ShellLive } from "../../types/shell";
import MenuRow from "../common/MenuRow";
import PageHeader from "../Layout/PageHeader";
import { headerTitleTextClass } from "../ui/HeaderTitle";
import { headerIconButtonClass } from "../ui/headerIconButtonClass";
import PageBody from "../ui/PageBody";
import ResponsivePanel from "../ui/ResponsivePanel";
import Skeleton from "../ui/Skeleton";
import type { CommandActions } from "./ShellBlock";
import ShellHistory, { type ShellHistoryHandle } from "./ShellHistory";
import ShellInput, { type ShellInputHandle } from "./ShellInput";
import ShellNameText from "./ShellNameText";
import ShellPathText from "./ShellPathText";
import { DELETE_SHELL_TITLE, deleteShellMessage } from "./shellCopy";
import { useShellName } from "./shellName";

interface Props {
	shellId: string;
	/** Up to the chat the page was opened over. */
	onBack: () => void;
}

type Dialog = "clear" | "delete" | null;

/**
 * A Shell's page, over the chat (docs/shell-ui.md#the-shell-page): the header,
 * then the history and the input area, or the state that takes their place —
 * Windows, a Shell deleted on another device, a subscribe that failed.
 */
export default function ShellPage({ shellId, onBack }: Props) {
	const list = useShellStore((s) => s.list);
	const view = useShellStore((s) =>
		s.view?.shellId === shellId ? s.view : null,
	);
	const deletingHere = useShellStore((s) => s.deleting.has(shellId));
	const deletedHere = useShellStore((s) => s.deletedHere.has(shellId));
	const workDir = useWSStore((s) => s.workDir);

	// The connection answers for the worktree it is bound to, which lags the
	// URL across a switch — and Back across one reaches a Shell URL of the
	// worktree left. The list is subscribed again only once the connection is
	// bound to the current worktree (a settled switch, or a reconnect's auth),
	// so a list answered for the URL's worktree is the proof the two agree;
	// nothing is judged or asked before it.
	const urlWorktree = useCurrentWorktree();
	const storeWorktree = useWorktreeStore((s) => s.current);
	const listForUrl =
		storeWorktree === urlWorktree &&
		list.answered &&
		list.worktree === urlWorktree &&
		!list.reloading;
	const listSettled = listForUrl && list.error === null;

	const unsupportedByList = list.answered && !list.supported;
	const listItem = list.shells.find((s) => s.id === shellId);
	// A snapshot has shown the Shell existed, so its absence from the list is
	// a deletion, not a URL naming nothing. The two arrive over separate
	// subscriptions, so either is enough.
	const known = view?.shell != null;
	const deletedElsewhere =
		!deletingHere &&
		!deletedHere &&
		(view?.deleted === true || (known && listSettled && !listItem));

	// Not subscribed once the list says Windows — before it has answered, the
	// subscribe's own refusal says so — nor once the Shell is gone, where a
	// resubscribe could only fail. A Shell marked as deleted here stays
	// subscribed: the mark may stand for a delete that never happened, and
	// its subscribe error is held back until the list says which.
	const { refresh } = useShellSubscription(
		shellId,
		listForUrl && !unsupportedByList && !deletedElsewhere,
	);
	const unsupported = unsupportedByList || view?.unsupported === true;

	// Decided from the list, never from an error's words
	// (docs/shell-ui.md#the-shell-or-its-worktree-was-deleted). A Shell this
	// client deleted — or may have, its reply lost with the connection — is
	// left as a deletion from its own page is.
	const missing =
		!unsupported &&
		listSettled &&
		!listItem &&
		!deletingHere &&
		(!known || deletedHere);

	const onBackRef = useRef(onBack);
	onBackRef.current = onBack;
	useEffect(() => {
		if (missing) onBackRef.current();
	}, [missing]);

	const shell = listItem ?? view?.shell ?? null;
	// A skeleton says the name is on its way; after a failure it is not.
	const failed = unsupported || view?.status === "error";
	const name = useShellName(shell);
	const title = name ? (
		<ShellNameText name={name} className={headerTitleTextClass} />
	) : failed ? (
		"Shell"
	) : null;
	const isExpanded = useIsExpanded();
	const [menuOpen, setMenuOpen] = useState(false);
	const [dialog, setDialog] = useState<Dialog>(null);
	const menuTriggerRef = useRef<HTMLButtonElement>(null);

	const historyRef = useRef<ShellHistoryHandle>(null);
	const inputRef = useRef<ShellInputHandle>(null);
	// The press says where the user is looking: the end.
	const runCommand = useCallback(
		(command: string, fromBox: boolean) => {
			void shellActions.run(shellId, command, fromBox);
			historyRef.current?.scrollToEnd();
		},
		[shellId],
	);
	const runFromBox = useCallback(
		(command: string) => runCommand(command, true),
		[runCommand],
	);
	const scrollToEnd = useCallback(() => historyRef.current?.scrollToEnd(), []);
	const connected = useWSStore((s) => s.status === "connected");
	const submitting = useShellStore((s) => s.submitting.has(shellId));
	// Offered only in command mode, so Edit replaces a command draft, never
	// input to a program — and never once the input area is gone, where both
	// would fail with nothing to say so. Run again waits, as ➤ does, for the
	// connection and for a command still being sent. Changes only with those:
	// a new object draws every finished block again.
	const commandMode = !deletedElsewhere && isCommandMode(view?.live ?? null);
	const commandActions = useMemo<CommandActions | null>(
		() =>
			commandMode
				? {
						runAgain:
							connected && !submitting
								? (command) => runCommand(command, false)
								: null,
						edit: (command) => {
							shellActions.setDraft(shellId, command);
							inputRef.current?.focus();
						},
					}
				: null,
		[commandMode, connected, submitting, runCommand, shellId],
	);

	const openDialog = (which: Dialog) => {
		setMenuOpen(false);
		setDialog(which);
	};

	const menu =
		shell && !unsupported && !deletedElsewhere ? (
			<div className="relative">
				<button
					ref={menuTriggerRef}
					type="button"
					onClick={() => setMenuOpen((open) => !open)}
					aria-label="Shell actions"
					aria-expanded={menuOpen}
					className={headerIconButtonClass}
				>
					<Ellipsis className="h-5 w-5" aria-hidden="true" />
				</button>
				<ResponsivePanel
					isOpen={menuOpen}
					onClose={() => setMenuOpen(false)}
					title="Shell"
					triggerRef={menuTriggerRef}
					isExpanded={isExpanded}
					desktopPosition="right"
					desktopWidth="w-56"
				>
					<div className="py-1">
						<MenuRow
							icon={Eraser}
							label="Clear history…"
							onClick={() => openDialog("clear")}
						/>
						<MenuRow
							icon={Trash2}
							label="Delete shell…"
							danger
							onClick={() => openDialog("delete")}
						/>
					</div>
				</ResponsivePanel>
			</div>
		) : undefined;

	return (
		<div className="flex min-h-0 flex-1 flex-col">
			<PageHeader
				back={{ to: "chat", onClick: onBack }}
				title={title}
				subtitle={
					view?.live && !unsupported && !deletedElsewhere ? (
						<ShellSubtitle live={view.live} root={workDir} />
					) : failed || deletedElsewhere ? undefined : null
				}
				actions={menu}
			/>
			{unsupported ? (
				<NotSupported onBack={onBack} />
			) : (
				<>
					{deletedHere ? (
						<PageBody>{null}</PageBody>
					) : view?.status === "ready" ||
						(deletedElsewhere && view !== null && view.snapshots > 0) ? (
						// Deleted elsewhere too: what the reader was looking at stays,
						// even when a resubscribe failed before the list said why.
						<ShellHistory
							ref={historyRef}
							view={view}
							root={workDir}
							commandActions={commandActions}
						/>
					) : (
						<PageBody>
							<div className="mx-auto w-full max-w-4xl px-4 py-3">
								{deletedElsewhere ? null : view?.status === "error" ? (
									<SubscribeError message={view.error} onRetry={refresh} />
								) : (
									<HistorySkeleton />
								)}
							</div>
						</PageBody>
					)}
					{deletedElsewhere ? (
						<DeletedNotice onBack={onBack} />
					) : deletedHere ? null : (
						// Drawn at once, disabled until the snapshot lands.
						<ShellInput
							ref={inputRef}
							shellId={shellId}
							onRun={runFromBox}
							onInput={scrollToEnd}
						/>
					)}
				</>
			)}
			{dialog === "clear" && shell && (
				<ConfirmDialog
					title="Clear this shell's history?"
					message={
						"Every command and its output shown here is deleted from the server. Your shell's own history file (such as ~/.zsh_history) is not touched. What is running now is kept, and is added when it finishes."
					}
					confirmLabel="Clear"
					variant="danger"
					// The history on screen is cleared when the `cleared` record
					// arrives, the path a clear from another device takes too.
					onConfirm={() =>
						shellActions.clear(shellId).then(() => setDialog(null))
					}
					onCancel={() => setDialog(null)}
				/>
			)}
			{dialog === "delete" && shell && (
				<ConfirmDialog
					title={DELETE_SHELL_TITLE}
					message={deleteShellMessage(shell)}
					confirmLabel="Delete"
					variant="danger"
					onConfirm={() =>
						shellActions.delete(shellId).then(() => {
							setDialog(null);
							onBack();
						})
					}
					onCancel={() => setDialog(null)}
				/>
			)}
		</div>
	);
}

/** The live directory, then which shell runs while a process exists. */
function ShellSubtitle({ live, root }: { live: ShellLive; root: string }) {
	const shown = shellDir(live.cwd, root, { withRoot: true });
	return (
		<span className="flex min-w-0 items-baseline">
			<ShellPathText shown={shown} full={live.cwd} />
			{live.process !== "none" && live.shell && (
				<span className="shrink-0">&nbsp;· {live.shell}</span>
			)}
		</span>
	);
}

function HistorySkeleton() {
	return (
		<div className="space-y-4" role="status" aria-label="Loading history">
			{[0, 1, 2].map((block) => (
				<div key={block} className="space-y-1.5">
					<Skeleton className="h-4 w-2/5 rounded" />
					<Skeleton className="h-3 w-1/4 rounded" />
					<Skeleton className="h-3 w-4/5 rounded" />
				</div>
			))}
		</div>
	);
}

function SubscribeError({
	message,
	onRetry,
}: {
	message: string | null;
	onRetry: () => void;
}) {
	return (
		<div
			role="alert"
			className="flex flex-col items-center gap-2 py-8 text-center text-sm"
		>
			<span className="break-words text-th-error">
				Couldn't open this Shell: {message ?? "Unknown error"}
			</span>
			<button
				type="button"
				onClick={onRetry}
				className="min-h-9 rounded-lg border border-th-border bg-th-bg-tertiary px-3 text-xs text-th-text-primary pointer-coarse:min-h-11 hover:border-th-border-focus"
			>
				Retry
			</button>
		</div>
	);
}

const backToChatClass =
	"min-h-9 rounded-lg border border-th-border bg-th-bg-tertiary px-3 text-sm text-th-text-primary pointer-coarse:min-h-11 hover:border-th-border-focus";

function NotSupported({ onBack }: { onBack: () => void }) {
	return (
		<PageBody>
			<div className="mx-auto flex max-w-md flex-col items-center gap-3 px-6 py-12 text-center">
				<SquareTerminal
					className="size-6 text-th-text-muted"
					aria-hidden="true"
				/>
				<p className="text-sm font-semibold text-th-text-primary">
					Shells aren't available on Windows yet.
				</p>
				<p className="text-sm text-th-text-secondary">
					Pockode's Shell needs bash or zsh in a terminal, which Windows doesn't
					have by default. Ask the agent to run commands instead.
				</p>
				<button type="button" onClick={onBack} className={backToChatClass}>
					Back to chat
				</button>
			</div>
		</PageBody>
	);
}

/**
 * In the input area's place: the history stays readable until the user
 * leaves, since a page vanishing under the reader is a silent failure.
 */
function DeletedNotice({ onBack }: { onBack: () => void }) {
	return (
		<div
			role="status"
			className="flex shrink-0 flex-wrap items-center justify-center gap-3 border-t border-th-border px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] text-sm text-th-text-secondary"
		>
			<span>This Shell was deleted on another device.</span>
			<button type="button" onClick={onBack} className={backToChatClass}>
				Back to chat
			</button>
		</div>
	);
}
