import { ChevronRight, CircleDot, SquareTerminal } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useMemo, useRef } from "react";
import {
	isSectionOpen,
	shellActions,
	useShellStore,
} from "../../lib/shellStore";
import type { ShellListItem } from "../../types/shell";
import { NewShellButton, NewShellError, useNewShell } from "./NewShell";
import ShellItem from "./ShellItem";

interface Props {
	shells: ShellListItem[];
	/** Why the list failed, said under the header. */
	error: string | null;
	/** The Shell whose page is open, null off a Shell page. */
	currentShellId: string | null;
	/** The list belongs to a worktree being left; see `SessionsTab`. */
	isStale: boolean;
	onRetry: () => void;
	onSelect: (id: string) => void;
	/** Settles once the new Shell is open, or rejects with why it is not. */
	onCreate: () => Promise<void>;
	onDelete: (id: string) => Promise<void>;
}

/**
 * The current worktree's Shells, pinned under the session list and collapsed
 * until wanted (docs/shell-ui.md#in-the-sidebar). Its own height, so however
 * many Shells pile up they never push the sessions down.
 */
export default function ShellSection({
	shells,
	error,
	currentShellId,
	isStale,
	onRetry,
	onSelect,
	onCreate,
	onDelete,
}: Props) {
	const newShell = useNewShell(onCreate);
	const open = useShellStore((s) => isSectionOpen(s, currentShellId));
	const bodyId = useId();
	const bodyRef = useRef<HTMLDivElement>(null);
	const toggleRef = useRef<HTMLButtonElement>(null);
	const hasShells = shells.length > 0;
	const running = shells.filter((shell) => shell.process === "busy").length;
	// Parsed, not compared as strings: the server's RFC3339Nano trims trailing
	// zeros, so the strings vary in length and would misorder.
	const ordered = useMemo(
		() =>
			[...shells].sort(
				(a, b) =>
					Date.parse(b.created_at) - Date.parse(a.created_at) ||
					b.id.localeCompare(a.id),
			),
		[shells],
	);

	// On the page's arrival and whenever the body is drawn open — by its toggle,
	// or by the drawer or the tab it is in being shown — never on a list
	// update. A hidden body has no layout to scroll, so "drawn open" is its
	// size going from nothing to something, which an observer reports on any
	// of those, and once on observing.
	useEffect(() => {
		const body = bodyRef.current;
		if (!body || currentShellId === null) return;
		let laidOut = false;
		const observer = new ResizeObserver(() => {
			const wasLaidOut = laidOut;
			laidOut = body.clientHeight > 0;
			if (laidOut && !wasLaidOut) revealRow(body, currentShellId);
		});
		observer.observe(body);
		return () => observer.disconnect();
	}, [currentShellId]);

	// Before the browser's own focus fixup drops focus on the body element.
	useLayoutEffect(() => {
		if (open) return;
		if (bodyRef.current?.contains(document.activeElement)) {
			toggleRef.current?.focus();
		}
	}, [open]);

	return (
		<section
			aria-label="Shells"
			// For New Chat's reason: a Shell opened or created now belongs to
			// whichever worktree the connection happens to be bound to. Kept
			// drawn, so nothing under the thumb moves when the switch lands.
			inert={isStale}
			className="shrink-0 border-t border-th-border"
		>
			<div className="flex min-h-[32px] items-center gap-1 px-2">
				<h2 className="flex min-w-0 flex-1 text-xs font-normal">
					{hasShells ? (
						<button
							ref={toggleRef}
							type="button"
							aria-expanded={open}
							aria-controls={bodyId}
							onClick={() => shellActions.toggleSection(currentShellId)}
							title="Shells"
							className="flex min-h-[36px] min-w-0 flex-1 items-center gap-1.5 rounded-md px-1 text-left text-th-text-muted pointer-coarse:min-h-11 hover:text-th-text-secondary focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-th-accent"
						>
							<ChevronRight
								className={`size-3.5 shrink-0 ${open ? "rotate-90" : ""}`}
								aria-hidden="true"
							/>
							<SquareTerminal
								className="size-3.5 shrink-0"
								aria-hidden="true"
							/>
							<span className="sr-only">Shells</span>
							{running > 0 && (
								<>
									<span
										className="flex items-center gap-1 text-th-accent"
										aria-hidden="true"
									>
										<CircleDot className="size-3 shrink-0" />
										<span className="text-xs tabular-nums">{running}</span>
									</span>
									<span className="sr-only">, {running} running</span>
								</>
							)}
						</button>
					) : (
						// pl-6 is the toggle's px-1, the chevron and gap-1.5: the icon
						// stays put when a first Shell makes the toggle appear.
						<span
							className="flex items-center pl-6 text-th-text-muted"
							title="Shells"
						>
							<SquareTerminal className="size-3.5" aria-hidden="true" />
							<span className="sr-only">Shells</span>
						</span>
					)}
				</h2>
				<NewShellButton
					pending={newShell.pending}
					disabled={isStale || newShell.pending}
					onPress={newShell.start}
				/>
			</div>
			{newShell.error && (
				<NewShellError message={newShell.error} onDismiss={newShell.dismiss} />
			)}
			{error && (
				<div
					role="alert"
					className="flex items-center gap-2 px-3 pb-2 text-xs text-th-error"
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
			)}
			{/* Always in the document, so the toggle's `aria-controls` names an
			    element and the observer above keeps one body to watch. 10.5rem
			    is three rows, their gaps and half a fourth: the half row is
			    what says the body scrolls. */}
			<div
				id={bodyId}
				ref={bodyRef}
				hidden={!open || !hasShells}
				className="max-h-[min(10.5rem,30dvh)] overflow-y-auto px-2 pb-2"
			>
				<div className="flex flex-col gap-1">
					{ordered.map((shell) => (
						<div key={shell.id} data-shell-id={shell.id}>
							<ShellItem
								shell={shell}
								isActive={shell.id === currentShellId}
								onSelect={onSelect}
								onDelete={onDelete}
							/>
						</div>
					))}
				</div>
			</div>
		</section>
	);
}

/**
 * Scrolls `body` alone so `shellId`'s row is in view, as `block: "nearest"`
 * would. Not `scrollIntoView`, which also scrolls every ancestor — the
 * sidebar's `overflow-hidden` columns included — and would shift a drawer
 * still sliding in.
 */
function revealRow(body: HTMLElement, shellId: string) {
	const row = [...body.querySelectorAll<HTMLElement>("[data-shell-id]")].find(
		(element) => element.dataset.shellId === shellId,
	);
	if (!row) return;
	const view = body.getBoundingClientRect();
	const { top, bottom } = row.getBoundingClientRect();
	if (top < view.top) body.scrollTop -= view.top - top;
	else if (bottom > view.bottom) body.scrollTop += bottom - view.bottom;
}
