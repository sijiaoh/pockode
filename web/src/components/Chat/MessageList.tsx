import {
	type ReactNode,
	type Ref,
	useCallback,
	useImperativeHandle,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useChatUIConfig } from "../../lib/registries/chatUIRegistry";
import type { TurnTail } from "../../lib/thinking";
import { openAssistantIndex } from "../../lib/transcript";
import { isTurnOpen, openTurnReplyIds } from "../../lib/turnOverview";
import type {
	Message,
	PermissionRequest,
	UserMessage,
} from "../../types/message";
import { TRANSCRIPT_HEIGHT_VAR } from "../ui";
import {
	DiscardedMessagesContext,
	useDiscardedMessagesValue,
} from "./discardedMessagesContext";
import ForkOriginBanner from "./ForkOriginBanner";
import HistoryReserve from "./HistoryReserve";
import MessageItem, {
	type MessageItemProps,
	type PermissionChoice,
	type PromptError,
} from "./MessageItem";
import { OpenWorkDetailContext } from "./openWorkDetailContext";
import ScrollToBottomButton from "./ScrollToBottomButton";
import { anchorCandidateProps } from "./scrollAnchor";
import {
	StepWindowFoldContext,
	useStepWindowFoldValue,
} from "./stepWindowContext";
import { StopTargetsContext, useStopTargetsValue } from "./stopTargetsContext";
import {
	SubagentResumesContext,
	useSubagentResumesValue,
} from "./subagentResumesContext";
import {
	type PhaseTarget,
	ToolJumpContext,
	type ToolReveal,
} from "./toolJumpContext";
import { findRevealed, findShown, useLanding } from "./transcriptJump";
import { TranscriptViewContext } from "./transcriptViewContext";
import { TRANSCRIPT_SPAN_VAR } from "./transcriptWidth";
import {
	IDLE_TAIL,
	OpenedThoughtsContext,
	TurnTailContext,
} from "./turnTailContext";
import {
	UnfoldedPhasesContext,
	useUnfoldedPhasesValue,
} from "./unfoldedPhasesContext";
import { useOlderPages } from "./useOlderPages";
import { useMessagesTail, useTranscriptScroll } from "./useTranscriptScroll";

/**
 * What the transcript can be asked to do from outside it.
 *
 * Jumping to a card or a row is scroll work, and the scroll container lives
 * here — so the attention strip, which sits below the list, asks rather than
 * reimplements. It is the only caller, and it reaches the two things that hold a
 * turn up: a permission card, by request id, and a background task, by its row's
 * `tool_use_id` or, for a workflow's agents, by their phase's card — the same
 * jump the transcript's own callers make through `ToolJumpContext`, which the
 * strip is outside of. A posted question is reached by the answer panel instead,
 * which is where answering happens — there is deliberately no jump to a question
 * card (docs/answering-ui.md §8).
 */
export interface MessageListHandle {
	jumpToRequest: (requestId: string) => void;
	jumpToCall: (toolUseId: string) => void;
	jumpToPhase: (target: PhaseTarget) => void;
}

interface Props {
	ref?: Ref<MessageListHandle>;
	messages: Message[];
	/** The session this transcript belongs to; see `MessageItem`. */
	sessionId: string;
	/** Whether the server still holds records older than `messages[0]`. */
	hasMoreHistory?: boolean;
	isLoadingMoreHistory?: boolean;
	historyError?: string | null;
	/** Bumped once per older page loaded; see `useChatMessages`. */
	loadedHistoryPages?: number;
	onLoadMoreHistory?: () => void;
	isCodex?: boolean;
	onPermissionRespond?: (
		request: PermissionRequest,
		choice: PermissionChoice,
	) => void;
	/** Sends a message; used by the empty state's hints. */
	onHintClick?: (hint: string) => void;
	/** Opens the answer panel on one question; see `QuestionRecordItem`. */
	onAnswerQuestion?: (requestId: string) => void;
	promptError?: PromptError;
	onOpenWorkDetail?: (workId: string) => void;
	/** Opens a work-directory file in the Files viewer. Must be stable. */
	onOpenFile?: (path: string) => void;
	/** The session this one was forked from, if it was. */
	forkedFromSessionId?: string;
	onOpenSession?: (sessionId: string) => void;
	/** Must be stable: it reaches the memoized `MessageItem`. */
	onForkMessage?: (messageId: string) => void;
	/** Must be stable: it reaches the memoized `MessageItem`. */
	onSignIn?: MessageItemProps["onSignIn"];
	/** Must be stable: it reaches the memoized `MessageItem`. */
	onSwitchAccount?: MessageItemProps["onSwitchAccount"];
	/** Must be stable: it reaches the memoized `MessageItem`. */
	onRestoreMessages?: (messages: UserMessage[]) => void;
	/**
	 * The transcript belongs to another worktree and can only be read. Only the
	 * empty state needs telling: everything else here already goes quiet when
	 * the handler it would call is withheld.
	 */
	isReadOnly?: boolean;
	/** What a read-only empty transcript says, where the default does not fit. */
	readOnlyEmptyText?: string;
	/**
	 * Drawn at the top of the empty state, in place of its invitation: the new
	 * session's Chat / HTML first switch, when the session offers one
	 * (docs/html-first-session-ui.md §2.1).
	 */
	emptyStateSwitch?: ReactNode;
	/** What the reply being written ends on; see `TurnTail`. */
	tail?: TurnTail;
	/** See `useChatMessages`. */
	openedThoughtIds?: ReadonlySet<string>;
}

const NO_OPENED_THOUGHTS: ReadonlySet<string> = new Set();

function MessageList({
	ref,
	messages,
	sessionId,
	hasMoreHistory = false,
	isLoadingMoreHistory = false,
	historyError = null,
	loadedHistoryPages = 0,
	onLoadMoreHistory,
	isCodex,
	onPermissionRespond,
	onAnswerQuestion,
	onHintClick,
	promptError,
	onOpenWorkDetail,
	onOpenFile,
	forkedFromSessionId,
	onOpenSession,
	onForkMessage,
	onSignIn,
	onSwitchAccount,
	onRestoreMessages,
	isReadOnly = false,
	readOnlyEmptyText = "Nothing was said in this conversation.",
	emptyStateSwitch,
	tail,
	openedThoughtIds = NO_OPENED_THOUGHTS,
}: Props) {
	const { EmptyState: CustomEmptyState } = useChatUIConfig();
	const scrollRef = useRef<HTMLDivElement>(null);
	const trackRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const reserveRef = useRef<HTMLDivElement>(null);
	const messagesTail = useMessagesTail(messages, loadedHistoryPages);
	// Everything about where the view sits lives in there: two states, one
	// action. Called first so that the invariant for this commit is applied before
	// anything below reads a position back out of the container.
	const { showScrollButton, hasUnseen, scrollToBottom, jumpTo, view } =
		useTranscriptScroll({
			scrollRef,
			trackRef,
			contentRef,
			...messagesTail,
			hasContainer: messages.length > 0,
			loadedHistoryPages,
			hasMoreHistory,
		});

	// The view's height, for the blocks inside it whose budget is a share of it
	// (`ClampedContent`) — a share of the window would be most of a transcript
	// squeezed under the software keyboard, or between a header and an input —
	// and its width, for the blocks drawn wider than the reading column.
	const hasContainer = messages.length > 0;
	// biome-ignore lint/correctness/useExhaustiveDependencies: hasContainer triggers re-observe when the scroll container mounts
	useLayoutEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		const publish = () => {
			el.style.setProperty(TRANSCRIPT_HEIGHT_VAR, `${el.clientHeight}px`);
			// Inside the track's gutters, read off the track so they are written
			// once. Floored: `clientWidth` is rounded, and a span half a pixel
			// past the pane would let the scroller be scrolled sideways by it.
			const track = trackRef.current;
			if (!track) return;
			const gutters = getComputedStyle(track);
			const scrollbar = el.offsetWidth - el.clientWidth;
			const span =
				Math.floor(el.getBoundingClientRect().width) -
				scrollbar -
				Number.parseFloat(gutters.paddingLeft) -
				Number.parseFloat(gutters.paddingRight);
			el.style.setProperty(TRANSCRIPT_SPAN_VAR, `${span}px`);
		};
		// At once as well as on resize: the first observation arrives after the
		// sections have already measured themselves against the fallback.
		publish();
		const observer = new ResizeObserver(publish);
		observer.observe(el);
		// The gutters follow the window's breakpoint, which a pane of a fixed
		// width can cross without resizing.
		window.addEventListener("resize", publish);
		return () => {
			observer.disconnect();
			window.removeEventListener("resize", publish);
		};
	}, [hasContainer]);

	const requestOlderPage = useOlderPages({
		scrollRef,
		contentRef,
		reserveRef,
		hasContainer,
		hasMore: hasMoreHistory,
		isLoading: isLoadingMoreHistory,
		failed: historyError !== null,
		onLoad: onLoadMoreHistory,
	});

	// Which bubble the open turn is writing into, so a reply can say it is still
	// being written wherever it sits. Position stopped answering that when a
	// message sent mid-reply began landing *below* the reply it went into
	// (docs/lifecycle-ui.md §2.3): the last row is then the message, not the turn.
	const openIndex = openAssistantIndex(messages);
	const resumes = useSubagentResumesValue(messages);
	const stopTargets = useStopTargetsValue(messages);
	const discardedContext = useDiscardedMessagesValue(messages, hasMoreHistory);
	const turnOpen = isTurnOpen(messages, tail?.phase ?? "idle");
	const openTurnIds = openTurnReplyIds(messages, turnOpen);
	const unfoldedPhases = useUnfoldedPhasesValue();
	const stepWindowFold = useStepWindowFoldValue(turnOpen, scrollRef);

	// Where the view is meant to be now, so the target becomes the anchor: the
	// output that goes on landing below it must not push it away again, which is
	// the same promise reading anywhere else gets.
	const land = useLanding(jumpTo);

	const scrollToRequest = useCallback(
		(requestId: string) => {
			const scrollEl = scrollRef.current;
			if (!scrollEl) return;
			const card = findShown(scrollEl, "permissionRequestId", requestId);
			if (card) land(card);
		},
		[land],
	);

	// The jump to a tool row is two-phase: the request opens whatever on its
	// path hides the row (`useRevealRequest`), and once that commit has landed —
	// child layout effects run before this one — the row is there to move to.
	const [reveal, setReveal] = useState<ToolReveal | null>(null);
	const goToCall = useCallback(
		(toolUseId: string) => setReveal({ toolUseId }),
		[],
	);
	const goToPhase = useCallback(
		(target: PhaseTarget) => setReveal({ ...target }),
		[],
	);
	useLayoutEffect(() => {
		if (!reveal) return;
		const scrollEl = scrollRef.current;
		const row = scrollEl && findRevealed(scrollEl, reveal);
		if (row) land(row);
		setReveal(null);
	}, [reveal, land]);
	const toolJump = useMemo(
		() => ({ reveal, goToCall, goToPhase }),
		[reveal, goToCall, goToPhase],
	);

	useImperativeHandle(
		ref,
		() => ({
			jumpToRequest: scrollToRequest,
			jumpToCall: goToCall,
			jumpToPhase: goToPhase,
		}),
		[scrollToRequest, goToCall, goToPhase],
	);

	// Only once the whole transcript is loaded: pinned above a page that is still
	// the middle of a conversation, the banner would claim a position it does not
	// have.
	const forkBanner =
		!hasMoreHistory && forkedFromSessionId && onOpenSession ? (
			<ForkOriginBanner
				parentSessionId={forkedFromSessionId}
				onOpenParent={onOpenSession}
			/>
		) : null;

	if (messages.length === 0) {
		// An invitation on a screen with no composer is worse than no line at
		// all: the bar below has just said this conversation cannot be added to.
		if (isReadOnly) {
			return (
				<div className="flex min-h-0 flex-1 items-center justify-center text-th-text-muted">
					<p>{readOnlyEmptyText}</p>
				</div>
			);
		}
		// One centred column holding the switch and then the extension's content,
		// rather than two blocks each centring itself. `m-auto` rather than
		// `justify-center`: an auto margin collapses when the column is taller
		// than the area, so a short view scrolls to its top instead of cutting
		// it off.
		if (emptyStateSwitch) {
			return (
				<div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
					<div className="m-auto flex w-full flex-col items-center gap-6 px-4 py-6">
						<div className="w-full max-w-sm">{emptyStateSwitch}</div>
						{CustomEmptyState && <CustomEmptyState onHintClick={onHintClick} />}
					</div>
				</div>
			);
		}
		if (CustomEmptyState) {
			return <CustomEmptyState onHintClick={onHintClick} />;
		}
		return (
			<div className="flex min-h-0 flex-1 items-center justify-center text-th-text-muted">
				<p>Start a conversation...</p>
			</div>
		);
	}

	return (
		<div className="relative min-h-0 flex-1 overflow-hidden">
			{/* Browser scroll anchoring is off because the anchoring here is written
			    by hand (see `useTranscriptScroll`): left on, it rewrites scrollTop
			    under the invariant, and Safari before 27 does not implement it at
			    all, so the two would not even disagree the same way on each
			    platform. */}
			<div
				ref={scrollRef}
				className="h-full overflow-x-hidden overflow-y-auto overscroll-y-contain [overflow-anchor:none]"
			>
				{/* The track: its height is `useTranscriptScroll`'s to write, and the
				    rows sit on its bottom edge, so growth above the reader goes up
				    into the reserve without moving them. `min-h-full` only until the
				    first write, which never goes below it either.

				    The reading width is on the track, not the scroller: the scrollbar
				    stays at the pane's edge and the wheel works over the margins. */}
				<div
					ref={trackRef}
					className="mx-auto flex min-h-full w-full max-w-3xl flex-col justify-end px-3 sm:px-4"
				>
					{hasMoreHistory && (
						<HistoryReserve
							ref={reserveRef}
							error={historyError}
							onRetry={requestOlderPage}
						/>
					)}
					{/* `shrink-0`: the rows keep their height when the track is shorter
					    than they are, and go past its top instead, which is out of reach
					    until the view is at rest and the track is put right. */}
					<div ref={contentRef} className="flex shrink-0 flex-col">
						{forkBanner}
						{/* Only after the user has actually paged back — on a conversation
					    that never needed a second page, saying where it starts states
					    the obvious — and only where the fork banner is not already
					    saying the same thing in more detail. */}
						{!hasMoreHistory && loadedHistoryPages > 0 && !forkBanner && (
							<p className="py-2 text-center text-th-text-muted text-xs">
								Beginning of conversation
							</p>
						)}
						<TurnTailContext value={tail ?? IDLE_TAIL}>
							<OpenedThoughtsContext value={openedThoughtIds}>
								<SubagentResumesContext value={resumes}>
									<StopTargetsContext value={stopTargets}>
										<DiscardedMessagesContext value={discardedContext}>
											<TranscriptViewContext value={view}>
												<ToolJumpContext value={toolJump}>
													<StepWindowFoldContext value={stepWindowFold}>
														<UnfoldedPhasesContext value={unfoldedPhases}>
															<OpenWorkDetailContext value={onOpenWorkDetail}>
																{messages.map((message, index) => {
																	return (
																		<div
																			key={message.id}
																			data-message-id={message.id}
																			// This wrapper is the row the view can be held still over
																			// (see `scrollAnchor`).
																			{...anchorCandidateProps}
																			// Layout containment: without a boundary per row, output growing
																			// the newest row sends Chromium's pre-paint through every box in
																			// the transcript — ~30 ms a record at 300 turns, measured by the
																			// streaming bench's trace. Not paint containment, which would
																			// clip the outward focus rings of controls flush with a row's
																			// sides.
																			className="py-1.5 [contain:layout_style] sm:py-2"
																		>
																			<MessageItem
																				message={message}
																				sessionId={sessionId}
																				// Top of the loaded transcript is the session's own start
																				// only once there are no older pages left above it.
																				isFirst={index === 0 && !hasMoreHistory}
																				isOpenTurn={index === openIndex}
																				inOpenTurn={openTurnIds.has(message.id)}
																				isCodex={isCodex}
																				onPermissionRespond={
																					onPermissionRespond
																				}
																				onAnswerQuestion={onAnswerQuestion}
																				promptError={promptError}
																				onOpenWorkDetail={onOpenWorkDetail}
																				onOpenFile={onOpenFile}
																				onForkMessage={onForkMessage}
																				onSignIn={onSignIn}
																				onSwitchAccount={onSwitchAccount}
																				onRestoreMessages={onRestoreMessages}
																			/>
																		</div>
																	);
																})}
															</OpenWorkDetailContext>
														</UnfoldedPhasesContext>
													</StepWindowFoldContext>
												</ToolJumpContext>
											</TranscriptViewContext>
										</DiscardedMessagesContext>
									</StopTargetsContext>
								</SubagentResumesContext>
							</OpenedThoughtsContext>
						</TurnTailContext>
					</div>
					{showScrollButton && (
						<ScrollToBottomButton
							onClick={scrollToBottom}
							hasUnseen={hasUnseen}
							unseen="new messages"
						/>
					)}
				</div>
			</div>
		</div>
	);
}

export default MessageList;
