import { InPlaceFullScreen } from "@pockode/shared";
import { AppWindow, Code, Maximize2, TriangleAlert, X } from "lucide-react";
import {
	useCallback,
	useEffect,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useHtmlPage } from "../../hooks/useHtmlPage";
import { useInView } from "../../hooks/useInView";
import {
	htmlEditInput,
	htmlRenderInput,
	isHtmlEditTool,
	readsStoredPage,
} from "../../lib/htmlRender";
import { formatCount } from "../../lib/hugeContent";
import { outputLineCount, outputLines } from "../../lib/textLines";
import type { ToolRun } from "../../types/message";
import { errorMessage } from "../../utils/errorMessage";
import {
	BlockHeader,
	ClampedContent,
	HeaderCopyButton,
	headerButtonClass,
	TEXT_BUTTON,
	TRANSCRIPT_HEIGHT_VAR,
	WrapLinesToggle,
} from "../ui";
import { CodeBlock } from "../ui/CodeBlock";
import {
	FindBar,
	FindButton,
	type FindModel,
	useFindBar,
} from "./FullScreenFind";
import { CodeLines, FULL_SCREEN_SCROLLER_CLASS } from "./FullScreenLines";
import { HtmlFrame } from "./HtmlFrame";
import { useTranscriptView } from "./transcriptViewContext";
import { WIDE_BLOCK_STYLE } from "./transcriptWidth";
import type { VirtualLinesHandle } from "./VirtualLines";

/**
 * Inline, a page takes at most this share of the transcript and scrolls inside
 * itself past it; full screen is the way to read the rest. A frame cannot be
 * clipped and opened in place as other blocks are: opening it would put a page
 * of any height into the transcript.
 */
const CAP = `calc(var(${TRANSCRIPT_HEIGHT_VAR}, 100svh) * 0.7)`;
const MIN_HEIGHT = 48;
const PLACEHOLDER_HEIGHT = 160;

/**
 * Each page's last measured height, kept across remounts — a session left and
 * reopened — so its placeholder holds the page's place and the transcript does
 * not jump as frames mount.
 */
const measuredHeights = new Map<string, number>();

/**
 * A successful `html_render` or `html_edit` call: the page the agent wrote for
 * the user, drawn as part of the reply rather than as a row
 * (docs/tool-call-ui.md).
 *
 * An inline render's input is its page. An edit's holds only the edits, and a
 * render by `path` names a file the server read at the call, so their page is
 * read from the server by the id the result carries — once, since a page never
 * changes — and the card that drew the page an edit started from stays as it
 * was. A page drawn from a file resolves its relative URLs from the file's
 * directory, as do the pages edited from it.
 *
 * Full screen is the card itself drawn over the viewport (`InPlaceFullScreen`)
 * rather than a second frame: the page is the one the reader was using, its
 * video playing on, its form still filled in, and what they do there is still
 * there when it closes. So the card's header and its switch to the source are
 * the full screen view's too, and everything the card hides — the page under
 * the source — is hidden inside it, never around it, since hiding an ancestor
 * hides the full screen view with it.
 */
export function HtmlRenderCard({
	run,
	sessionId,
	wide = false,
}: {
	run: ToolRun;
	/** The session the page was stored under, for a stored page to be read. */
	sessionId: string;
	/**
	 * Drawn to the transcript's width rather than the reading column's: a page
	 * is laid out, not read line by line, and one drawn wide scrolls sideways
	 * inside its own frame past it.
	 */
	wide?: boolean;
}) {
	const edit = isHtmlEditTool(run.name);
	const stores = readsStoredPage(edit ? "html_edit" : "html_render", run.input);
	const pageId = run.htmlPage;
	const view = useTranscriptView();
	const [showSource, setShowSource] = useState(false);
	// Mounted once near the viewport and never unmounted after: a long session
	// does not run every old page at once, and a page the user has used keeps
	// its state. A stored page is not even read before then.
	const { ref: inViewRef, inView } = useInView<HTMLDivElement>();
	const stored = useHtmlPage(
		sessionId,
		pageId ?? "",
		stores && !!pageId && inView,
	);
	const { title, html, base, dir } = useMemo(() => {
		const asked = edit
			? htmlEditInput(run.input)
			: { ...htmlRenderInput(run.input), base: undefined };
		if (!stores) return { ...asked, dir: undefined };
		// Undefined html is a page not here yet: an empty page is still a page.
		return stored.data
			? {
					title: stored.data.title,
					html: stored.data.html,
					base: stored.data.base ?? asked.base,
					dir: stored.data.dir,
				}
			: {
					title: asked.title,
					html: undefined,
					base: asked.base,
					dir: undefined,
				};
	}, [edit, stores, run.input, stored.data]);
	// A retry in flight is loading again, not still failed.
	const failed = stores && !stored.data && stored.isError && !stored.isFetching;
	const name =
		title ||
		(html !== undefined
			? "Untitled page"
			: failed
				? "Page not loaded"
				: "Loading page…");
	const [height, setHeight] = useState(() => measuredHeights.get(run.id));
	const [cut, setCut] = useState(false);
	const [fullScreen, setFullScreen] = useState(false);
	const boxRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const toggleRef = useRef<HTMLButtonElement>(null);
	const cutLineRef = useRef<HTMLButtonElement>(null);
	const openedFromCutRef = useRef(false);
	const sourceScrollerRef = useRef<HTMLElement>(null);
	const linesRef = useRef<VirtualLinesHandle>(null);
	const [wrapSource, setWrapSource] = useState(false);
	const find = useFindBar(fullScreen && showSource);
	const setFindOpen = find.setOpen;
	const findBarId = useId();

	// What the card is drawn as now, which the browser may have changed ahead
	// of `fullScreen` — closing the dialog on Escape — and reports and
	// measurements arrive in between.
	const drawnFullScreen = useCallback(
		() => contentRef.current?.closest("dialog")?.matches(":modal") ?? false,
		[],
	);

	const onHeight = useCallback(
		(reported: number) => {
			// Zero is a frame not laid out — hidden under the source view — or a
			// page blank for a moment; neither is the page's height. Full screen,
			// the page is laid out to the screen's width, a height the card does
			// not have: the card keeps its own, and hears the page's at its width
			// again when it is drawn back (the frame reports on every resize).
			if (reported <= 0 || drawnFullScreen()) return;
			const next = Math.max(MIN_HEIGHT, reported);
			measuredHeights.set(run.id, next);
			setHeight(next);
		},
		[run.id, drawnFullScreen],
	);

	// Cut when the cap holds the box below the page's height. Watched rather
	// than computed, because the cap moves with the transcript's height.
	// biome-ignore lint/correctness/useExhaustiveDependencies: inView mounts the box to watch
	useLayoutEffect(() => {
		const box = boxRef.current;
		if (!box || height === undefined) {
			setCut(false);
			return;
		}
		// Full screen the box is the screen, which cuts nothing; the card's cut
		// is kept for when it comes back, so its *Full screen* line holds its
		// place meanwhile.
		const measure = () => {
			if (!drawnFullScreen()) setCut(box.clientHeight + 1 < height);
		};
		measure();
		const observer = new ResizeObserver(measure);
		observer.observe(box);
		return () => observer.disconnect();
	}, [height, inView, drawnFullScreen]);

	const boxHeight = `min(${height ?? PLACEHOLDER_HEIGHT}px, ${CAP})`;

	// Read full screen by the line, as any code is, and searched.
	const sourceLines = useMemo(
		() => (html === undefined ? [] : outputLines(html)),
		[html],
	);
	const findModel = useMemo<FindModel>(
		() => ({ kind: "lines", lines: sourceLines }),
		[sourceLines],
	);

	// Closing hands focus back to what had it before going full screen, which
	// may be nothing — the *Full screen* line is not drawn while full screen,
	// and Safari does not focus a clicked button — and then leaves it on the
	// dialog it was in, or in the page if the reader was in it (closed by
	// Back). The line takes it back once it is drawn again, and the header's
	// toggle if it is not, so focus never falls to the body or stays in the
	// page.
	const wasFullScreenRef = useRef(false);
	useEffect(() => {
		if (fullScreen) {
			wasFullScreenRef.current = true;
			return;
		}
		const fromCut = openedFromCutRef.current;
		openedFromCutRef.current = false;
		if (!wasFullScreenRef.current) return;
		wasFullScreenRef.current = false;
		setFindOpen(false);
		const active = document.activeElement;
		const content = contentRef.current;
		if (
			!active ||
			active === document.body ||
			active === content?.closest("dialog") ||
			(active instanceof HTMLIFrameElement && content?.contains(active))
		) {
			const back = fromCut ? cutLineRef.current : null;
			(back ?? toggleRef.current)?.focus({ preventScroll: true });
		}
	}, [fullScreen, setFindOpen]);

	const toggleSource = () => {
		// Put away with the source it searched, or the next Escape would close
		// a bar no longer drawn.
		if (showSource) find.setOpen(false);
		setShowSource(!showSource);
	};
	const sourceButton = (size: "sm" | "lg") => (
		<button
			type="button"
			aria-label="Show source"
			aria-pressed={showSource}
			onClick={toggleSource}
			className={headerButtonClass(size, showSource)}
		>
			<Code size={size === "sm" ? 14 : 16} aria-hidden="true" />
		</button>
	);

	return (
		<section
			aria-label={name}
			className="overflow-clip rounded-lg border border-th-border text-xs"
			style={wide ? WIDE_BLOCK_STYLE : undefined}
		>
			<InPlaceFullScreen
				fullScreen={fullScreen}
				onClose={() => setFullScreen(false)}
				label={name}
				initialFocusRef={sourceScrollerRef}
			>
				{/* biome-ignore lint/a11y/noStaticElementInteractions: claims Escape for the find bar inside it */}
				<div
					ref={contentRef}
					className={fullScreen ? "flex h-full flex-col text-xs" : undefined}
					onKeyDown={find.onColumnKeyDown}
				>
					<div
						className={
							fullScreen
								? "flex shrink-0 items-center gap-2 border-b border-th-border px-4 py-3"
								: "flex min-h-9 items-center gap-1.5 border-b border-th-border px-2 py-1.5 pointer-coarse:min-h-11 pointer-coarse:gap-2 sm:px-2.5"
						}
					>
						<AppWindow
							className={`shrink-0 text-th-text-muted ${fullScreen ? "size-4" : "size-3"}`}
							aria-hidden="true"
						/>
						<div className="min-w-0 flex-1">
							<BlockHeader
								label={
									<>
										{/* Full screen, the view's heading, as a sheet's title is. */}
										{fullScreen ? (
											<h2 className="truncate text-base font-bold text-th-text-primary">
												{name}
											</h2>
										) : (
											<span className="truncate font-medium text-th-text-primary">
												{name}
											</span>
										)}
										{/* The id is how the agent is asked about a page — "change
										    p3" — so it is shown where the reader can read it off. */}
										{pageId && (
											<span className="ml-1.5 shrink-0 font-mono">
												{base ? `${pageId} · from ${base}` : pageId}
											</span>
										)}
									</>
								}
								actions={
									html !== undefined && (
										<>
											{!fullScreen && sourceButton("sm")}
											{/* Always offered, and last: a card is never the best
											    place to read a page. The same button closes, so
											    focus has it to come back to. */}
											<button
												ref={toggleRef}
												type="button"
												aria-label={
													fullScreen ? "Close" : "Open page in full screen"
												}
												aria-haspopup={fullScreen ? undefined : "dialog"}
												onClick={() => {
													openedFromCutRef.current = false;
													setFullScreen(!fullScreen);
												}}
												// Full screen, eating into the header's padding as a
												// sheet's ✕ does, so the header is a sheet's height.
												className={
													fullScreen
														? `${headerButtonClass("lg")} -my-1.5 -mr-1`
														: headerButtonClass("sm")
												}
											>
												{fullScreen ? (
													<X size={20} aria-hidden="true" />
												) : (
													<Maximize2 size={14} aria-hidden="true" />
												)}
											</button>
										</>
									)
								}
							/>
						</div>
					</div>
					{/* The full screen view's toolbar, as every block's is. */}
					{fullScreen && html !== undefined && (
						<div className="flex min-h-10 shrink-0 items-center gap-2 border-b border-th-border px-3 pointer-coarse:min-h-11 sm:px-4">
							<div className="flex min-w-0 flex-1 items-center gap-2 text-th-text-muted">
								<span className="min-w-[3ch] shrink-[1000] truncate">Page</span>
								{showSource && (
									<span className="shrink-0 tabular-nums">
										{formatCount(outputLineCount(html), "line")}
									</span>
								)}
							</div>
							<div className="flex shrink-0 items-center gap-1 pointer-coarse:gap-2">
								{sourceButton("lg")}
								{showSource && (
									<WrapLinesToggle
										pressed={wrapSource}
										onToggle={() => setWrapSource(!wrapSource)}
										size="lg"
									/>
								)}
								<HeaderCopyButton text={html} label="Copy page" size="lg" />
								{/* Rendered, the page is out of find's reach — the
								    browser's and this one's alike. */}
								{showSource && <FindButton find={find} barId={findBarId} />}
							</div>
						</div>
					)}
					{fullScreen && showSource && find.open && (
						<FindBar
							id={findBarId}
							noun="page"
							model={findModel}
							query={find.query}
							onQueryChange={find.setQuery}
							onClose={find.closeFind}
							inputRef={find.inputRef}
							scrollerRef={sourceScrollerRef}
							linesRef={linesRef}
						/>
					)}
					{/* Hidden rather than unmounted under the source, so the page keeps
					    its state and its scripts do not run again. The strip of hosts
					    it was refused goes with it: the source has nothing to load. */}
					<div
						ref={inViewRef}
						hidden={showSource}
						className={fullScreen ? "flex min-h-0 flex-1 flex-col" : undefined}
					>
						{failed ? (
							<div
								role="alert"
								className="flex items-center gap-2 px-2 py-2 sm:px-2.5"
							>
								<TriangleAlert
									className="size-3.5 shrink-0 text-th-error"
									aria-hidden="true"
								/>
								<span className="min-w-0 flex-1 break-words text-th-text-secondary">
									Couldn't load page {pageId}: {errorMessage(stored.error)}
								</span>
								<button
									type="button"
									onClick={() => stored.refetch()}
									className={TEXT_BUTTON}
								>
									Retry
								</button>
							</div>
						) : inView && html !== undefined ? (
							<HtmlFrame
								html={html}
								dir={dir}
								title={name}
								pageKey={run.id}
								page={pageId}
								// Passed full screen too, where its reports are not taken:
								// whether a frame is sized is part of its document, and
								// another document would lose the page's state.
								onHeight={onHeight}
								shown={!showSource}
								className={
									fullScreen ? "flex min-h-0 flex-1 flex-col" : undefined
								}
								boxRef={boxRef}
								boxClassName={fullScreen ? "min-h-0 flex-1" : undefined}
								boxStyle={fullScreen ? undefined : { height: boxHeight }}
							/>
						) : (
							// Grey rather than white: an unloaded white block glares in the
							// dark theme, where grey reads as "not here yet".
							<div
								aria-busy="true"
								className={`flex items-center justify-center bg-th-bg-secondary ${
									fullScreen ? "min-h-0 flex-1" : ""
								}`}
								style={fullScreen ? undefined : { height: boxHeight }}
							>
								<AppWindow
									className="size-5 text-th-text-muted"
									aria-hidden="true"
								/>
							</div>
						)}
						{/* The frame's own scrollbar is invisible on a phone, so the cut
						    says itself here. */}
						{cut && !fullScreen && html !== undefined && (
							<div className="flex border-t border-th-border px-1 py-1 pointer-coarse:py-1.5">
								<button
									ref={cutLineRef}
									type="button"
									aria-haspopup="dialog"
									onClick={() => {
										openedFromCutRef.current = true;
										setFullScreen(true);
									}}
									className={`flex items-center gap-1 ${TEXT_BUTTON}`}
								>
									<Maximize2 className="size-3" aria-hidden="true" />
									Full screen
								</button>
							</div>
						)}
					</div>
					{showSource &&
						html !== undefined &&
						(fullScreen ? (
							// Focused on open, so the keys scroll it at once.
							<section
								ref={sourceScrollerRef}
								// biome-ignore lint/a11y/noNoninteractiveTabindex: a scroller the keyboard has to reach
								tabIndex={0}
								aria-label="page"
								className={FULL_SCREEN_SCROLLER_CLASS}
							>
								<div>
									<CodeLines
										content={{ kind: "code", text: html, language: "html" }}
										lines={sourceLines}
										wrap={wrapSource}
										scrollerRef={sourceScrollerRef}
										ref={linesRef}
									/>
								</div>
							</section>
						) : (
							<div className="p-2 sm:p-2.5">
								<ClampedContent
									budget="main"
									name="source"
									view={view}
									count={{ noun: "line", total: outputLineCount(html) }}
								>
									<CodeBlock code={html} language="html" />
								</ClampedContent>
							</div>
						))}
				</div>
			</InPlaceFullScreen>
		</section>
	);
}
