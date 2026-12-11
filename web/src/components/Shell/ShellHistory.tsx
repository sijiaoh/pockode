import {
	Eraser,
	type LucideIcon,
	RotateCcw,
	SquareTerminal,
} from "lucide-react";
import {
	memo,
	type ReactNode,
	type Ref,
	useCallback,
	useEffect,
	useImperativeHandle,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { shellDir } from "../../lib/shellPath";
import { type ShellView, shellActions } from "../../lib/shellStore";
import type {
	ClearedRecord,
	RestartRecord,
	RunningOutput,
	ShellRecord,
	StartFailedRecord,
} from "../../types/shell";
import { formatCompactDateTime } from "../../utils/dateTime";
import { FullScreenHost } from "../Chat/FullScreenHost";
import HistoryReserve from "../Chat/HistoryReserve";
import ScrollToBottomButton from "../Chat/ScrollToBottomButton";
import { anchorCandidateProps } from "../Chat/scrollAnchor";
import { useTranscriptScroll } from "../Chat/useTranscriptScroll";
import { TRANSCRIPT_HEIGHT_VAR } from "../ui";
import {
	type BlockContext,
	type CommandActions,
	outputPanelClass,
	QueuedBlock,
	RunBlock,
} from "./ShellBlock";
import ShellOutput from "./ShellOutput";
import { recordOutput, spokenFinish } from "./shellBlocks";

/**
 * How many views ahead of the reader older records are asked for: the chat's
 * reading of "near the top" (`MessageList`).
 */
const PAGE_AHEAD_VIEWS = 1;

/**
 * How long after the running block's last output the scroll button still
 * says output is arriving: long enough to bridge a build's pauses between
 * steps, short enough that a server gone quiet stops animating soon after.
 */
const ARRIVING_MS = 2000;

/** What the input area does to the history. */
export interface ShellHistoryHandle {
	/**
	 * Back to following: a command was just submitted, or input sent to one.
	 * Following goes to the end, past the current row's top only if that is
	 * already above the view there (docs/shell-ui.md#scrolling-and-following).
	 */
	scrollToEnd: () => void;
}

interface Props {
	view: ShellView;
	/** The worktree's root, which directories are shown relative to. */
	root: string;
	/** See `CommandActions`; null while the box is not in command mode. */
	commandActions?: CommandActions | null;
	ref?: Ref<ShellHistoryHandle>;
}

/** A hairline with words centred on it: the restart and cleared records. */
function Divider({
	icon: Icon,
	children,
}: {
	icon: LucideIcon;
	children: ReactNode;
}) {
	return (
		<div className="flex items-center gap-3 text-xs text-th-text-muted">
			<span className="h-px flex-1 bg-th-border" aria-hidden="true" />
			<span className="inline-flex items-center gap-1 text-center">
				<Icon className="size-3 shrink-0" aria-hidden="true" />
				{children}
			</span>
			<span className="h-px flex-1 bg-th-border" aria-hidden="true" />
		</div>
	);
}

function RestartDivider({
	record,
	root,
}: {
	record: RestartRecord;
	root: string;
}) {
	return (
		<div className="space-y-1">
			<Divider icon={RotateCcw}>
				New shell · {formatCompactDateTime(record.at)}
			</Divider>
			{record.cwd_missing && (
				<p className="text-center text-xs text-th-text-muted">
					Started in{" "}
					<span className="font-mono" title={record.cwd}>
						{shellDir(record.cwd, root, { withRoot: true })}
					</span>{" "}
					— the previous directory no longer exists.
				</p>
			)}
		</div>
	);
}

function ClearedDivider({ record }: { record: ClearedRecord }) {
	return (
		<div>
			<Divider icon={Eraser}>
				History cleared · {formatCompactDateTime(record.at)}
			</Divider>
		</div>
	);
}

function StartFailed({ record }: { record: StartFailedRecord }) {
	const output = useMemo(() => recordOutput(record), [record]);
	const why =
		record.reason === "no_ready"
			? "No prompt after 20 seconds."
			: `It exited during startup${record.exit_code === undefined ? "" : ` (exit ${record.exit_code})`}.`;
	return (
		<div className="space-y-1 border-l-2 border-th-error pl-3 text-sm text-th-text-secondary">
			<p>
				<span className="font-semibold text-th-error">
					The shell didn't start.
				</span>{" "}
				{why}
			</p>
			{output.lines.length > 0 && (
				<div className={outputPanelClass}>
					<ShellOutput output={output} />
				</div>
			)}
			<p>
				A startup file — <code>.zshrc</code>, <code>.zprofile</code>,{" "}
				<code>.bash_profile</code> — may be waiting for input or exiting. The
				next command tries again.
			</p>
		</div>
	);
}

/**
 * A record that is not a run. Memoised: the running block's output re-renders
 * the history every flush, and a finished record has nothing new to draw.
 */
const OtherRecord = memo(function OtherRecord({
	record,
	root,
}: {
	record: Exclude<ShellRecord, { type: "block" }>;
	root: string;
}) {
	switch (record.type) {
		case "restart":
			return <RestartDivider record={record} root={root} />;
		case "start_failed":
			return <StartFailed record={record} />;
		case "cleared":
			return <ClearedDivider record={record} />;
	}
});

/** A history with nothing in it (docs/shell-ui.md#loading-paging-and-the-empty-shell). */
function EmptyShell({ dir }: { dir: string }) {
	return (
		<div className="flex min-h-0 flex-1 overflow-y-auto">
			<div className="m-auto flex max-w-md flex-col items-center gap-3 px-6 py-8 text-center text-sm text-th-text-secondary">
				<p className="flex items-center gap-2 font-semibold text-th-text-primary">
					<SquareTerminal className="size-4" aria-hidden="true" />
					New shell
				</p>
				<p>
					Commands run in <span className="font-mono">{dir}</span>.{" "}
					<code>cd</code>, <code>export</code> and an activated virtualenv carry
					over to the next command.
				</p>
				<p>Anything running here stops when Pockode stops or restarts.</p>
			</div>
		</div>
	);
}

/**
 * The newest finished block that is in the history: drawn whole
 * (docs/shell-ui.md#long-output).
 */
function newestBlockSeq(records: ShellRecord[]): number | null {
	for (let i = records.length - 1; i >= 0; i--) {
		if (records[i].type === "block") return records[i].seq;
	}
	return null;
}

/**
 * Each block that finishes while the Shell is on screen, said once: a block
 * record put at the end by a notification, whether or not this client saw it
 * running — a quick command starts and ends inside one flush. Not the blocks
 * of a snapshot or a page, which are history rather than news.
 *
 * The text is cleared and set again a frame later, so the same words twice —
 * the same command run again — are still a change the live region reads.
 */
function useFinishAnnouncement(
	records: ShellRecord[],
	snapshots: number,
): string {
	const [said, setSaid] = useState("");
	const lastRef = useRef({ snapshots, seq: records.at(-1)?.seq ?? -1 });
	// The words waiting for the next frame. A later change in the same frame
	// that says nothing new leaves them waiting, rather than cancelling them.
	const pendingRef = useRef<string | null>(null);
	const frameRef = useRef(0);
	useEffect(() => {
		const before = lastRef.current;
		const last = records.at(-1);
		lastRef.current = { snapshots, seq: last?.seq ?? -1 };
		if (
			snapshots !== before.snapshots ||
			last?.type !== "block" ||
			last.seq <= before.seq
		) {
			return;
		}
		pendingRef.current = spokenFinish(last);
		setSaid("");
		if (frameRef.current) return;
		frameRef.current = requestAnimationFrame(() => {
			frameRef.current = 0;
			setSaid(pendingRef.current ?? "");
			pendingRef.current = null;
		});
	}, [records, snapshots]);
	useEffect(
		() => () => {
			cancelAnimationFrame(frameRef.current);
			// StrictMode remounts: a frame id left behind would block every
			// later announcement.
			frameRef.current = 0;
		},
		[],
	);
	return said;
}

/**
 * Whether the running block's output changed within the last `ARRIVING_MS`
 * — output that actually arrived, never merely "running" (the spinner rule,
 * docs/lifecycle-ui.md#15-the-spinner-rule). A snapshot's output is what was
 * already there, not an arrival. One timer, restarted on each flush.
 */
function useOutputArriving(
	output: RunningOutput | null,
	runningId: string | undefined,
	snapshots: number,
): boolean {
	const [arriving, setArriving] = useState(false);
	const lastRef = useRef({ output, snapshots });
	const timerRef = useRef<ReturnType<typeof setTimeout>>(undefined);
	useEffect(() => {
		const before = lastRef.current;
		lastRef.current = { output, snapshots };
		if (
			snapshots !== before.snapshots ||
			output === before.output ||
			!output ||
			output.run_id !== runningId
		) {
			return;
		}
		setArriving(true);
		clearTimeout(timerRef.current);
		timerRef.current = setTimeout(() => setArriving(false), ARRIVING_MS);
	}, [output, runningId, snapshots]);
	useEffect(() => () => clearTimeout(timerRef.current), []);
	// The block ending ends its arriving at once, not up to 2 s later.
	return arriving && runningId !== undefined && output?.run_id === runningId;
}

/** The run ids the records have ended. */
function endedRuns(records: ShellRecord[]): Set<string> {
	const ended = new Set<string>();
	for (const r of records) if (r.type === "block") ended.add(r.run_id);
	return ended;
}

/**
 * The Shell's history (docs/shell-ui.md#the-history): the records in seq
 * order, then the running block and the queue. It is the page's one vertical
 * scroller, and keeps the reader where the chat's transcript keeps them —
 * following the end while they are at it, still everywhere else — through the
 * same `useTranscriptScroll`, except that following stops at the current
 * row's top, so long output is read from its start.
 */
export default function ShellHistory({
	view,
	root,
	commandActions = null,
	ref,
}: Props) {
	const scrollRef = useRef<HTMLDivElement>(null);
	const trackRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const reserveRef = useRef<HTMLDivElement>(null);

	const { records, live, output, hasMore, pages, olderError, olderLoading } =
		view;
	// A `block` record ends the running or queued block with its run id. The
	// record and the live state that drops the run come in separate messages,
	// so for a moment both are held: the record is drawn, never both.
	const ended = useMemo(() => endedRuns(records), [records]);
	const running =
		live?.running && !ended.has(live.running.run_id) ? live.running : undefined;
	const queued = (live?.queued ?? []).filter((q) => !ended.has(q.run_id));
	const empty = records.length === 0 && !running && queued.length === 0;

	// Following stops at the current row's top: the running block's, else the
	// last record's. Queued blocks never are.
	const currentRowRef = useRef<HTMLDivElement>(null);
	const stopAt = useCallback(() => currentRowRef.current, []);

	// Pages only ever add to the count; a snapshot resets it, and that history
	// was replaced, which is the one change that puts the reader back to
	// following, landing as on opening.
	const pagesRef = useRef(pages);
	const returnsToTail = () => {
		const replaced = pages < pagesRef.current;
		pagesRef.current = pages;
		return replaced;
	};

	const {
		showScrollButton,
		hasUnseen,
		scrollToBottom,
		view: clampView,
	} = useTranscriptScroll({
		scrollRef,
		trackRef,
		contentRef,
		tail: [records.at(-1), running, output, live?.queued, live?.full_screen],
		returnsToTail,
		hasContainer: !empty,
		loadedHistoryPages: pages,
		hasMoreHistory: hasMore,
		stopAt,
	});

	useImperativeHandle(ref, () => ({ scrollToEnd: scrollToBottom }), [
		scrollToBottom,
	]);

	// The view's height, which a block's clamp budget is a share of.
	// biome-ignore lint/correctness/useExhaustiveDependencies: `empty` re-observes when the scroller mounts
	useLayoutEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		const publish = () =>
			el.style.setProperty(TRANSCRIPT_HEIGHT_VAR, `${el.clientHeight}px`);
		publish();
		const observer = new ResizeObserver(publish);
		observer.observe(el);
		return () => observer.disconnect();
	}, [empty]);

	const shellId = view.shellId;
	const loadingRef = useRef(olderLoading);
	loadingRef.current = olderLoading;
	const requestOlder = useCallback(() => {
		if (!loadingRef.current) void shellActions.loadOlder(shellId);
	}, [shellId]);

	// The chat's paging trigger (`MessageList`): the reserve coming within a
	// view of the reader asks, and so does every commit that leaves the top
	// of the history still that near.
	// biome-ignore lint/correctness/useExhaustiveDependencies: `empty` re-observes when the scroller mounts
	useEffect(() => {
		const reserve = reserveRef.current;
		const scrollEl = scrollRef.current;
		if (!reserve || !scrollEl || !hasMore || olderError) return;
		const observer = new IntersectionObserver(
			(entries) => {
				if (entries[entries.length - 1].isIntersecting) requestOlder();
			},
			{
				root: scrollEl,
				rootMargin: `${PAGE_AHEAD_VIEWS * 100}% 0px 0px 0px`,
				threshold: 0,
			},
		);
		observer.observe(reserve);
		return () => observer.disconnect();
	}, [empty, hasMore, olderError, requestOlder]);

	useLayoutEffect(() => {
		if (!hasMore || olderError) return;
		const rows = contentRef.current;
		const scrollEl = scrollRef.current;
		if (!rows || !scrollEl || scrollEl.clientHeight === 0) return;
		const viewTop = scrollEl.getBoundingClientRect().top + scrollEl.clientTop;
		if (
			rows.getBoundingClientRect().top >=
			viewTop - PAGE_AHEAD_VIEWS * scrollEl.clientHeight
		) {
			requestOlder();
		}
	});

	const announcement = useFinishAnnouncement(records, view.snapshots);
	const arriving = useOutputArriving(output, running?.run_id, view.snapshots);

	const context = useMemo<BlockContext>(
		() => ({ root, view: clampView, commandActions }),
		[root, clampView, commandActions],
	);
	const newest = newestBlockSeq(records);

	if (empty) {
		return (
			<EmptyShell dir={shellDir(live?.cwd ?? root, root, { withRoot: true })} />
		);
	}

	return (
		<FullScreenHost>
			<div className="relative min-h-0 flex-1 overflow-hidden">
				{/* Browser scroll anchoring is off: `useTranscriptScroll` anchors by
				    hand, as the chat's transcript does. */}
				<div
					ref={scrollRef}
					role="log"
					aria-label="Shell history"
					aria-live="off"
					className="h-full overflow-x-hidden overflow-y-auto overscroll-y-contain [overflow-anchor:none]"
				>
					<div
						ref={trackRef}
						className="mx-auto flex min-h-full w-full max-w-4xl flex-col justify-end px-4"
					>
						{hasMore && (
							<HistoryReserve
								ref={reserveRef}
								error={
									olderError && `Couldn't load earlier commands: ${olderError}`
								}
								onRetry={requestOlder}
							/>
						)}
						<div ref={contentRef} className="flex shrink-0 flex-col py-3">
							{/* One list, so a run keeps its row as its record takes over
							    from its running block: keys only match among siblings. */}
							{[
								...records.map((record, i) => (
									<HistoryRow
										ref={
											!running && i === records.length - 1
												? currentRowRef
												: undefined
										}
										key={
											record.type === "block"
												? `run:${record.run_id}`
												: `seq:${record.seq}`
										}
									>
										{record.type === "block" ? (
											// The same component as the running block, so the
											// record takes over its elements.
											<RunBlock
												record={record}
												newest={record.seq === newest}
												context={context}
											/>
										) : (
											<OtherRecord record={record} root={root} />
										)}
									</HistoryRow>
								)),
								running && live && (
									<HistoryRow key={`run:${running.run_id}`} ref={currentRowRef}>
										<RunBlock
											running={{
												head: running,
												live,
												output,
												seenAt: view.runningSeenAt,
											}}
											context={context}
										/>
									</HistoryRow>
								),
								...queued.map((q) => (
									<HistoryRow key={`run:${q.run_id}`}>
										<QueuedBlock command={q.command} />
									</HistoryRow>
								)),
							]}
						</div>
						{showScrollButton && (
							<ScrollToBottomButton
								onClick={scrollToBottom}
								hasUnseen={hasUnseen}
								unseen="new output"
								arriving={arriving}
							/>
						)}
					</div>
				</div>
				<p className="sr-only" aria-live="polite">
					{announcement}
				</p>
			</div>
		</FullScreenHost>
	);
}

/**
 * One row: something the view can be held still over, laid out on its own so
 * a growing running block does not send layout through the whole history.
 * Rows are separated by space: the restart and cleared dividers are the only
 * hairlines, so they read as events between runs.
 */
function HistoryRow({
	children,
	ref,
}: {
	children: ReactNode;
	ref?: Ref<HTMLDivElement>;
}) {
	return (
		<div
			ref={ref}
			{...anchorCandidateProps}
			// Layout containment makes each row a stacking context, so a block's
			// `⋯` menu, drawn in place at wide widths, would go under the next
			// row: the row is lifted while its menu is open.
			className="[contain:layout_style] not-first:mt-5 has-data-menu-open:z-10"
		>
			{children}
		</div>
	);
}
