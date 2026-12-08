import { hasCoarsePointer } from "@pockode/shared";
import { Check, Plus } from "lucide-react";
import { useId, useMemo, useRef, useState } from "react";
import {
	type BranchRow,
	branchCreateBlocked,
	branchStateWord,
	branchSwitchUnavailableReason,
	FILTER_THRESHOLD,
	groupBranches,
} from "../../lib/gitBranches";
import { branchSwitchPausedReason } from "../../lib/gitOperation";
import type { GitBranches, GitOperationKind } from "../../types/git";
import { Sheet, Spinner } from "../ui";
import { inputClass } from "../ui/inputClass";
import type { BranchCheckout } from "./BranchActions";
import BranchName from "./BranchName";

interface Props {
	branches: GitBranches;
	checkout: BranchCheckout;
	operation: GitOperationKind | null;
	/** Whether a merge handoff is waiting for its new chat. */
	handingOff: boolean;
	onClose: () => void;
	/** `New branch…` was pressed: this sheet closes, and the caller opens it. */
	onNewBranch: () => void;
}

/** A row of the sheet, with why it cannot be switched to, if it cannot. */
interface SwitchRow {
	row: BranchRow;
	available: boolean;
	/** The sentence from branchSwitchUnavailableReason; the current row has none. */
	reason: string | null;
	/**
	 * A reason of this row's own that its state word does not say — today only
	 * that it is being deleted — shown under its name. The reasons that hold
	 * for every row are the status line's.
	 */
	note: string | null;
}

/**
 * The top bar's quick switcher: the branches as the list groups them, and a
 * press on one switches to it at once and closes the sheet. Opening a sheet
 * titled `Switch branch` was the deliberate step, which is why a row here acts
 * while a Branches list row only selects.
 *
 * The switch goes through gitCheckoutStore like every other: its progress is
 * the bar's spinner, its success the bar's name, and its failure is drawn
 * where branch failures go. The sheet draws none of them — it is closed by
 * then.
 */
function BranchSwitchSheet({
	branches,
	checkout,
	operation,
	handingOff,
	onClose,
	onNewBranch,
}: Props) {
	const [filter, setFilter] = useState("");
	const filterId = useId();
	const statusId = useId();
	const filterRef = useRef<HTMLInputElement>(null);

	const groups = useMemo(
		() => groupBranches(branches, filter),
		[branches, filter],
	);
	const showFilter =
		branches.local.length + branches.remote_only.length > FILTER_THRESHOLD;
	// Read once at open, on the primary pointer as InputBar does: on a phone a
	// focused field raises the keyboard over the Recent rows most switches are
	// made from.
	const [focusFilter] = useState(() => !hasCoarsePointer());

	const switching = checkout.switchingTo !== null;
	const status = operation ? (
		branchSwitchPausedReason(operation)
	) : switching ? (
		<>
			<Spinner variant="current" srText={null} />
			{`Switching to ${checkout.switchingTo}…`}
		</>
	) : handingOff ? (
		"Wait for the new chat to open."
	) : null;

	const toSwitchRow = (row: BranchRow): SwitchRow => {
		const deleting = !row.remote && checkout.deleting === row.name;
		const reason = branchSwitchUnavailableReason(row, {
			operation,
			switching,
			deleting,
			handingOff,
		});
		const note = deleting
			? branchSwitchUnavailableReason(row, {
					operation: null,
					switching: false,
					deleting,
					handingOff: false,
				})
			: null;
		return { row, available: !row.current && reason === null, reason, note };
	};
	const switchGroups = groups.map((group) => ({
		...group,
		rows: group.rows.map(toSwitchRow),
	}));

	const switchTo = (row: BranchRow) => {
		// Closed in the same handler, before the request settles: what follows
		// is reported by the bar, as after a `⋯`'s switch.
		onClose();
		checkout.checkout(row.name);
	};

	const onFilterKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
		// An Enter that ends an IME composition confirms a candidate; it must
		// never move HEAD.
		if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
		if (!filter.trim()) return;
		e.preventDefault();
		const first = switchGroups
			.flatMap((group) => group.rows)
			.find((r) => r.available);
		if (first) switchTo(first.row);
	};

	const allRows = groups.flatMap((group) => group.rows);
	const empty = filter.trim()
		? allRows.length === 0 && "No branches match."
		: allRows.length === 0
			? "No branches yet."
			: allRows.every((row) => row.current) && "No other branches yet.";

	return (
		<Sheet
			title="Switch branch"
			onClose={onClose}
			initialFocusRef={showFilter && focusFilter ? filterRef : undefined}
			footer={
				<button
					type="button"
					onClick={onNewBranch}
					disabled={branchCreateBlocked({ operation, switching, handingOff })}
					aria-describedby={status ? statusId : undefined}
					className="flex min-h-[44px] flex-1 items-center justify-center gap-2 rounded-lg bg-th-bg-tertiary px-4 text-sm text-th-text-primary transition-opacity hover:opacity-90 focus:outline-none focus-visible:ring-2 focus-visible:ring-th-accent disabled:cursor-not-allowed disabled:opacity-50"
				>
					<Plus className="h-4 w-4" aria-hidden="true" />
					New branch…
				</button>
			}
		>
			{(showFilter || status) && (
				// Opaque over the rows scrolling under it, in the sheet's own
				// background.
				<div className="sticky top-0 z-10 bg-th-bg-secondary">
					{showFilter && (
						<div className="p-3">
							<label htmlFor={filterId} className="sr-only">
								Filter branches
							</label>
							<input
								ref={filterRef}
								id={filterId}
								type="text"
								value={filter}
								onChange={(e) => setFilter(e.target.value)}
								onKeyDown={onFilterKeyDown}
								placeholder="Filter branches…"
								className={`w-full rounded-lg bg-th-bg-primary px-3 py-2 text-sm text-th-text-primary placeholder:text-th-text-muted ${inputClass}`}
								autoComplete="off"
							/>
						</div>
					)}
					{/* Said once, for every row it holds, as the list's pinned line. */}
					{status && (
						<p
							id={statusId}
							className="flex items-center gap-2 px-4 py-3 text-sm text-th-text-muted"
						>
							{status}
						</p>
					)}
				</div>
			)}

			<div className="pb-1">
				{switchGroups.map((group, i) => (
					<SwitchGroup
						key={group.title ?? "all"}
						title={group.title}
						first={i === 0}
						rows={group.rows}
						onSwitch={switchTo}
					/>
				))}
				{empty && (
					<p className="px-4 py-3 text-sm text-th-text-muted">{empty}</p>
				)}
			</div>
		</Sheet>
	);
}

function SwitchGroup({
	title,
	first,
	rows,
	onSwitch,
}: {
	title: string | null;
	first: boolean;
	rows: SwitchRow[];
	onSwitch: (row: BranchRow) => void;
}) {
	const titleId = useId();
	const items = rows.map((r) => (
		<SwitchRowItem key={r.row.key} item={r} onSwitch={onSwitch} />
	));
	if (!title) return <div>{items}</div>;
	return (
		// biome-ignore lint/a11y/useSemanticElements: a fieldset is a form's; these are a list's rows under their header
		<div role="group" aria-labelledby={titleId}>
			<div
				id={titleId}
				className={`px-4 pt-2 pb-1 text-xs uppercase text-th-text-muted ${
					first ? "" : "mt-2 border-t border-th-border"
				}`}
			>
				{title}
			</div>
			{items}
		</div>
	);
}

/**
 * One branch on one line. `aria-disabled` rather than `disabled`, as
 * MenuRow: an unavailable row stays focusable, so its reason can be read.
 */
function SwitchRowItem({
	item,
	onSwitch,
}: {
	item: SwitchRow;
	onSwitch: (row: BranchRow) => void;
}) {
	const { row, available, reason, note } = item;
	const word = branchStateWord(row);
	const label = [
		row.label,
		word,
		// The detail says this visibly; nothing on this sheet does.
		row.remote ? `creates a local ${row.name} that tracks it` : null,
		reason,
	]
		.filter(Boolean)
		.join(", ");

	return (
		<button
			type="button"
			aria-disabled={available ? undefined : true}
			aria-label={label}
			onClick={() => {
				if (available) onSwitch(row);
			}}
			className={`flex min-h-[40px] w-full items-center gap-2 px-4 py-1 text-left text-th-text-primary pointer-coarse:min-h-11 focus:outline-none focus-visible:ring-2 focus-visible:ring-th-accent focus-visible:ring-inset ${
				available ? "hover:bg-th-bg-tertiary" : "cursor-default"
			}`}
		>
			{row.current ? (
				<Check
					className="h-4 w-4 shrink-0 text-th-success"
					aria-hidden="true"
				/>
			) : (
				<span className="h-4 w-4 shrink-0" />
			)}
			<span className="flex min-w-0 flex-1 flex-col">
				<span className="flex min-w-0">
					<BranchName name={row.label} />
				</span>
				{note && <span className="text-xs text-th-text-muted">{note}</span>}
			</span>
			{word && (
				<span
					className="max-w-[45%] shrink-0 truncate text-xs text-th-text-muted"
					title={word}
				>
					{word}
				</span>
			)}
		</button>
	);
}

export default BranchSwitchSheet;
