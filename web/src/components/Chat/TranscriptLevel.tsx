import {
	CoverLayerContext,
	useCoverPage,
	useIsDrawnOver,
} from "@pockode/shared";
import { ArrowLeft, Bot, ChevronDown, ChevronRight } from "lucide-react";
import {
	type ComponentProps,
	type ReactNode,
	type Ref,
	useCallback,
	useEffect,
	useId,
	useImperativeHandle,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { subagentPossessive } from "../../lib/toolSummary";
import type { ContentPart } from "../../types/message";
import {
	ClampedContent,
	headerIconButtonClass,
	MarkdownContent,
	TRANSCRIPT_HEIGHT_VAR,
} from "../ui";
import { FullScreenHost } from "./FullScreenHost";
import HistoryReserve from "./HistoryReserve";
import { ContentPartItem, type ContentPartItemProps } from "./MessageItem";
import ScrollToBottomButton from "./ScrollToBottomButton";
import { anchorCandidateProps } from "./scrollAnchor";
import { SubagentTranscriptContext } from "./subagentTranscriptContext";
import { PartBlocks } from "./ToolList";
import {
	Chip,
	Detail,
	type ToolRowFirstLine,
	type ToolRowSecondLine,
} from "./ToolRow";
import { findShown, useLanding } from "./transcriptJump";
import { TranscriptViewContext } from "./transcriptViewContext";
import { useOlderPages } from "./useOlderPages";
import { type TailSignature, useTranscriptScroll } from "./useTranscriptScroll";

/** Finds the scroller of the level an element is in. */
export const SUBAGENT_LEVEL_SELECTOR = "[data-subagent-level]";

/** What the chat hands every part a level draws, as its own list does. */
export type LevelPartProps = Omit<
	ContentPartItemProps,
	"part" | "depth" | "asker" | "wideCards"
>;

/**
 * What the chat asks of the layer from outside it: the attention strip's jump
 * to a permission card lands in the level on screen when the card is there
 * (docs/subagent-transcript-ui.md#a-step-that-asks-the-user).
 */
export interface SubagentTranscriptHandle {
	/** Whether the card is drawn in the level on screen. */
	hasRequest: (requestId: string) => boolean;
	jumpToRequest: (requestId: string) => void;
}

/** Where a level is in the layer, which the layer hands to each. */
export interface LevelPlace {
	/** Its place in the stack: 0 is the one opened from the chat. */
	index: number;
	/** Whether this is the level on screen, the last of the stack. */
	onTop: boolean;
	/** Given to the level on screen only. */
	handleRef?: Ref<SubagentTranscriptHandle>;
	/** Every level's title down to this one: its breadcrumb. */
	titles: string[];
	/** Leaves this many levels up; 0 closes the layer. */
	onGoUp: (depth: number) => void;
	escapeHeld: boolean;
	partProps: LevelPartProps;
}

/** The row a level stands for, in the parts its header draws. */
export interface LevelRow {
	glyph: ReactNode;
	detail: { detail: string; detailTail?: string; mono?: boolean };
	firstLine: Pick<
		ComponentProps<typeof ToolRowFirstLine>,
		"background" | "afterStop" | "error" | "meta"
	>;
	secondLine: ComponentProps<typeof ToolRowSecondLine>;
}

/** What a level read in parts has beyond the parts it shows. */
export interface OlderParts {
	hasMore: boolean;
	isLoading: boolean;
	error?: { message: string; canRetry: boolean };
	/** Bumped once per part landing above. */
	loadedPages: number;
	/** Bumped when all of them are replaced. */
	generation: number;
	onLoad: () => void;
}

interface Props extends LevelPlace {
	row: LevelRow;
	/** Goes down from this level; without it nothing in the level opens. */
	onDescend?: (from: number, levelId: string, opener: HTMLElement) => void;
	prompt?: string;
	/** The agent's own parts, in order. */
	parts: ContentPart[];
	/** What the end shows; see `TailSignature`. */
	tail: TailSignature;
	/**
	 * Whether the end goes on moving. Once it does not, a reader following it is
	 * taken to the top of the end block (`children`).
	 */
	live: boolean;
	startAt: "end" | "top";
	/** For a level whose parts are not all loaded. */
	older?: OlderParts;
	/** The end block, under the parts: how the agent ended. */
	children: ReactNode;
}

/**
 * One level of the transcript layer (docs/subagent-transcript-ui.md): an
 * agent's work as a conversation, under the path to it. Where the work comes
 * from is the caller's (`SubagentLevel`, `WorkflowAgentLevel`).
 */
export function TranscriptLevel({
	index,
	onTop,
	handleRef,
	titles,
	onGoUp,
	escapeHeld,
	partProps,
	row,
	onDescend,
	prompt,
	parts: ownParts,
	tail,
	live,
	startAt,
	older,
	children,
}: Props) {
	const title = titles[index];
	const goUp = useCallback(() => onGoUp(index), [onGoUp, index]);
	// One layer per level: each holds a history entry of its own, so Back goes
	// up one level (docs/project-ui.md#52-back-closes-the-topmost-layer).
	const layer = useCoverPage(true, { onBack: goUp });
	// Over a level below the top is the level above it, and over the top one a
	// sheet or a dialog opened from it — a block's full screen, the media
	// viewer — which takes Escape first: this listener may have been added
	// before theirs and so would run first.
	const drawnOver = useIsDrawnOver(layer);
	useEffect(() => {
		// Not left to `drawnOver` alone for a level below the top: opened as a
		// path in one commit, it runs this before the level above registers.
		if (!onTop || escapeHeld || drawnOver) return;
		const handleEscape = (e: KeyboardEvent) => {
			if (e.key !== "Escape" || e.defaultPrevented) return;
			e.preventDefault();
			goUp();
		};
		document.addEventListener("keydown", handleEscape);
		return () => document.removeEventListener("keydown", handleEscape);
	}, [onTop, escapeHeld, drawnOver, goUp]);
	const descend = useCallback(
		(toolUseId: string, opener: HTMLElement) =>
			onDescend?.(index, toolUseId, opener),
		[onDescend, index],
	);

	const scrollRef = useRef<HTMLElement>(null);
	const trackRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const conclusionRef = useRef<HTMLDivElement>(null);
	const reserveRef = useRef<HTMLDivElement>(null);
	const generationRef = useRef(older?.generation);
	// The chat's own scroll machinery, on the level's parts
	// (docs/subagent-transcript-ui.md#following-the-live-tail).
	const scroll = useTranscriptScroll({
		scrollRef,
		trackRef,
		contentRef,
		tail,
		startAt,
		loadedHistoryPages: older?.loadedPages,
		hasMoreHistory: older?.hasMore,
		// Another record in this one's place is read as on opening.
		returnsToTail: () => {
			const changed = generationRef.current !== older?.generation;
			generationRef.current = older?.generation;
			return changed;
		},
	});
	const {
		view,
		isFollowing,
		isAtEnd,
		jumpTo,
		readFrom,
		scrollToBottom,
		stopFollowing,
	} = scroll;

	// A level under the top one is off the screen and follows nothing: coming
	// back up finds it where it was left, with the dot if it grew — and one
	// left following that is still at its end follows on.
	const followsOnRef = useRef(false);
	useLayoutEffect(() => {
		if (!onTop) {
			followsOnRef.current = isFollowing();
			stopFollowing();
		} else if (followsOnRef.current) {
			followsOnRef.current = false;
			if (isAtEnd()) scrollToBottom();
		}
	}, [onTop, isFollowing, isAtEnd, stopFollowing, scrollToBottom]);

	// Settling while followed goes to the report's top, under the header, rather
	// than the end of a report that may be screens long, and follows no more;
	// a reader who scrolled away is not moved. Resumed, a view at the end follows
	// again — once back on top, for a level under another. After the hook's own
	// placing of this commit, which it declared first.
	const wasLiveRef = useRef(live);
	useLayoutEffect(() => {
		const wasLive = wasLiveRef.current;
		wasLiveRef.current = live;
		if (wasLive && !live) {
			const conclusion = conclusionRef.current;
			if (conclusion && isFollowing()) readFrom(conclusion);
		} else if (!wasLive && live && isAtEnd()) {
			if (onTop) scrollToBottom();
			else followsOnRef.current = true;
		}
	}, [live, onTop, isFollowing, isAtEnd, readFrom, scrollToBottom]);

	// After the placing above: what it measures is where the view now is.
	const requestOlder = useOlderPages({
		scrollRef,
		contentRef,
		reserveRef,
		hasContainer: true,
		hasMore: older?.hasMore ?? false,
		isLoading: older?.isLoading ?? false,
		failed: older?.error !== undefined,
		onLoad: older?.onLoad,
	});
	// One that was read in parts sits on the view's bottom edge while it is
	// short, as a short chat does, so that a part landing above moves nothing.
	const inParts =
		older !== undefined && (older.hasMore || older.loadedPages > 0);

	// The view's height, for the blocks whose budget is a share of it, as the
	// chat's list publishes its own: the level is not inside that list.
	useLayoutEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		const publish = () =>
			el.style.setProperty(TRANSCRIPT_HEIGHT_VAR, `${el.clientHeight}px`);
		publish();
		const observer = new ResizeObserver(publish);
		observer.observe(el);
		return () => observer.disconnect();
	}, []);

	// The keyboard scrolls the level at once. Without scrolling: a settled
	// subagent opens on its prompt.
	useEffect(() => {
		scrollRef.current?.focus({ preventScroll: true });
	}, []);

	const land = useLanding(jumpTo);
	useImperativeHandle(handleRef, () => {
		const find = (requestId: string) =>
			scrollRef.current
				? findShown(scrollRef.current, "permissionRequestId", requestId)
				: null;
		return {
			hasRequest: (requestId) => find(requestId) !== null,
			jumpToRequest: (requestId) => {
				const card = find(requestId);
				if (card) land(card);
			},
		};
	}, [land]);

	const parts = ownParts.map((part) => ({ part }));

	// A level below the top stays mounted, so coming back up to it finds it as
	// it was left. Invisible rather than `hidden`: a scroller taken out of
	// layout can lose its scroll position.
	return (
		<div
			inert={!onTop}
			className={`absolute inset-0 flex flex-col bg-th-bg-primary ${onTop ? "" : "invisible"}`}
		>
			<CoverLayerContext value={layer}>
				{/* A level is a transcript, so it has a viewer of its own: a block's
				    key is derived from its run, and the same run is drawn in the
				    chat under the layer too. */}
				<FullScreenHost>
					<LevelHeader row={row} titles={titles} onGoUp={onGoUp} />
					{/* A ⤢ in the level goes down from it. */}
					<SubagentTranscriptContext value={onDescend ? descend : null}>
						<TranscriptViewContext value={view}>
							{/* Browser scroll anchoring off, and the rows on the track's
							    bottom edge, as in the chat's list: the anchoring is
							    `useTranscriptScroll`'s. */}
							<section
								ref={scrollRef}
								data-subagent-level={index}
								// biome-ignore lint/a11y/noNoninteractiveTabindex: a scroller the keyboard has to reach, and the focus target on open
								tabIndex={0}
								aria-label={`${subagentPossessive(title)} work`}
								className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-y-contain [overflow-anchor:none] focus:outline-none"
							>
								<div
									ref={trackRef}
									className="mx-auto flex min-h-full w-full max-w-3xl flex-col justify-end px-3 sm:px-4"
								>
									{older?.hasMore && (
										<HistoryReserve
											ref={reserveRef}
											error={older.error?.message ?? null}
											onRetry={
												older.error?.canRetry
													? () => {
															// The button goes with the failure.
															scrollRef.current?.focus({ preventScroll: true });
															requestOlder();
														}
													: undefined
											}
										/>
									)}
									{/* At least the view's height, so a short level reads from
									    the top rather than sitting on the bottom as a short chat
									    does. The padding is on this column, not the scroller: an
									    open row's bar pins to the scroller's padding edge. */}
									<div
										ref={contentRef}
										className={`shrink-0 space-y-3 py-3 text-th-text-primary ${inParts ? "" : "min-h-(--transcript-height)"}`}
									>
										{prompt && (
											<div {...anchorCandidateProps} className="text-xs">
												<p className="pb-1 text-th-text-muted">Prompt</p>
												<div className="rounded-lg bg-th-bg-secondary p-2">
													<ClampedContent name="prompt" view={view}>
														<MarkdownContent content={prompt} variant="note" />
													</ClampedContent>
												</div>
											</div>
										)}
										{parts.length > 0 && (
											<div
												className="space-y-2"
												// What a part landing above is held by: like a
												// reply's bubble, it stays when parts join at its top.
												{...(older ? anchorCandidateProps : undefined)}
											>
												{/* Drawn as the chat draws its top level: the
												    subagent's text as a message, no rail, and a nested
												    subagent's pending card in its row's slot by the
												    chat's own rule. */}
												<PartBlocks
													items={parts}
													wrapperProps={anchorCandidateProps}
													renderPart={({ part }) => (
														<ContentPartItem part={part} {...partProps} />
													)}
												/>
											</div>
										)}
										<div
											ref={conclusionRef}
											{...anchorCandidateProps}
											className="text-xs"
										>
											{children}
										</div>
									</div>
									{scroll.showScrollButton && (
										<ScrollToBottomButton
											onClick={scrollToBottom}
											hasUnseen={scroll.hasUnseen}
											unseen="new steps"
										/>
									)}
								</div>
							</section>
						</TranscriptViewContext>
					</SubagentTranscriptContext>
				</FullScreenHost>
			</CoverLayerContext>
		</div>
	);
}

/**
 * The path back and the row the level stands for, without its title — the
 * title is the last crumb (docs/subagent-transcript-ui.md#the-header).
 */
function LevelHeader({
	row,
	titles,
	onGoUp,
}: {
	row: LevelRow;
	titles: string[];
	onGoUp: (depth: number) => void;
}) {
	const { glyph, detail, firstLine, secondLine } = row;
	const line = secondLine.richSecondLine;
	const plainLine = secondLine.secondLine;
	const title = titles[titles.length - 1];
	const [isCut, setIsCut] = useState(false);
	const [unfolded, setUnfolded] = useState(false);
	const fullTitleId = useId();
	const showsFull = isCut && unfolded;

	return (
		<header className="shrink-0 border-b border-th-border bg-th-bg-primary text-xs">
			<div className="mx-auto w-full max-w-3xl px-3 pb-1.5 sm:px-4">
				<div className="-ml-3 flex items-center gap-2">
					<button
						type="button"
						onClick={() => onGoUp(titles.length - 1)}
						className={headerIconButtonClass}
						aria-label={`Back to ${titles.length > 1 ? titles[titles.length - 2] : "chat"}`}
					>
						<ArrowLeft className="size-5" aria-hidden="true" />
					</button>
					<Breadcrumb titles={titles} onGoUp={onGoUp} onCutChange={setIsCut}>
						{isCut && (
							<button
								type="button"
								onClick={() => setUnfolded(!unfolded)}
								aria-label={unfolded ? "Hide full name" : "Show full name"}
								aria-expanded={unfolded}
								aria-controls={fullTitleId}
								className="touch-target flex size-6 shrink-0 items-center justify-center rounded text-th-text-muted pointer-fine:hover:text-th-text-primary"
							>
								<ChevronDown
									className={`size-4 transition-transform ${unfolded ? "rotate-180" : ""}`}
									aria-hidden="true"
								/>
							</button>
						)}
					</Breadcrumb>
				</div>
				{/* In the header, which is on screen wherever the reader is. */}
				<p
					id={fullTitleId}
					hidden={!showsFull}
					className="mb-1.5 max-h-32 overflow-y-auto text-sm text-th-text-primary [overflow-wrap:anywhere]"
				>
					{showsFull && title}
				</p>
				{/* The row's own columns: the glyph, then a text column holding
				    line 2 and line 3, so line 3 sits under the detail as it does
				    on the row. */}
				<div className="flex items-start gap-1.5">
					{glyph}
					<div className="min-w-0 flex-1">
						<div className="flex items-baseline gap-1.5">
							{firstLine.background && <Chip>background</Chip>}
							{firstLine.afterStop && <Chip tone="warning">after Stop</Chip>}
							<Detail
								detail={detail.detail}
								detailTail={detail.detailTail}
								mono={detail.mono}
								error={firstLine.error}
							/>
							{firstLine.meta}
						</div>
						{line ? (
							<span
								aria-hidden={line.live}
								className="flex min-w-0 items-baseline gap-1.5 text-th-text-muted"
							>
								{line.content}
							</span>
						) : (
							plainLine && (
								<span
									aria-hidden={plainLine.live}
									className={`block truncate text-th-text-muted ${plainLine.mono ? "font-mono" : ""}`}
								>
									{plainLine.text}
								</span>
							)
						)}
					</div>
				</div>
			</div>
		</header>
	);
}

/**
 * The path from the chat to the shown subagent. Too wide for the line, it
 * scrolls sideways and is kept at its end, so the shown subagent is always in
 * view; the way up is always ← (docs/subagent-transcript-ui.md#the-header).
 */
function Breadcrumb({
	titles,
	onGoUp,
	onCutChange,
	children,
}: {
	titles: string[];
	onGoUp: (depth: number) => void;
	/** Told whether the shown subagent's name is cut. */
	onCutChange: (isCut: boolean) => void;
	/** Drawn after the name, in its crumb. */
	children?: ReactNode;
}) {
	const ref = useRef<HTMLElement>(null);
	const nameRef = useRef<HTMLSpanElement>(null);
	const [cutAtStart, setCutAtStart] = useState(false);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		const check = () => setCutAtStart(el.scrollLeft > 0);
		// A level's path never changes, so its end is pinned when it is drawn
		// and when the line's width does.
		const pin = () => {
			el.scrollLeft = el.scrollWidth;
			check();
		};
		pin();
		el.addEventListener("scroll", check, { passive: true });
		const observer = new ResizeObserver(pin);
		observer.observe(el);
		return () => {
			el.removeEventListener("scroll", check);
			observer.disconnect();
		};
	}, []);

	const current = titles[titles.length - 1];
	// biome-ignore lint/correctness/useExhaustiveDependencies: another name is cut elsewhere
	useLayoutEffect(() => {
		const el = nameRef.current;
		if (!el) return;
		const check = () => onCutChange(el.scrollWidth > el.clientWidth);
		check();
		const observer = new ResizeObserver(check);
		observer.observe(el);
		return () => observer.disconnect();
	}, [current, onCutChange]);

	return (
		<nav
			ref={ref}
			aria-label="Subagent path"
			className={`min-w-0 flex-1 overflow-x-auto overflow-y-hidden [scrollbar-width:none] ${cutAtStart ? "[mask-image:linear-gradient(to_right,transparent,black_16px)]" : ""}`}
		>
			{/* As tall as the line, so a crumb's hit area is inside the
			    scroller rather than cut by it. */}
			<ol className="flex h-11 items-center gap-1 text-sm">
				<li className="flex shrink-0 items-center">
					<button
						type="button"
						onClick={() => onGoUp(0)}
						className="touch-target rounded text-th-text-secondary pointer-fine:hover:underline"
					>
						Chat
					</button>
				</li>
				{titles.slice(0, -1).map((title, index) => (
					<li
						// A path's crumbs are its levels, in place.
						// biome-ignore lint/suspicious/noArrayIndexKey: the index is the level
						key={index}
						className="flex max-w-[40%] shrink-0 items-center gap-1"
					>
						<CrumbSeparator />
						<button
							type="button"
							onClick={() => onGoUp(index + 1)}
							className="touch-target min-w-0 truncate rounded text-th-text-secondary pointer-fine:hover:underline"
						>
							{title}
						</button>
					</li>
				))}
				<li className="flex max-w-[60%] shrink-0 items-center gap-1">
					<CrumbSeparator />
					<span
						aria-current="page"
						className="flex min-w-0 items-center gap-1 font-medium text-th-text-primary"
					>
						<Bot aria-hidden className="size-3 shrink-0" />
						<span ref={nameRef} className="truncate">
							{current}
						</span>
					</span>
					{children}
				</li>
			</ol>
		</nav>
	);
}

function CrumbSeparator() {
	return (
		<ChevronRight
			className="size-3 shrink-0 text-th-text-muted"
			aria-hidden="true"
		/>
	);
}
