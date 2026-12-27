import {
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
} from "react";

/**
 * How far above the view, in views, the top of the loaded history may be before
 * an older page is asked for. One: a page asked for then has a screen of reading
 * to arrive in before the reader is shown the skeleton in its place.
 */
const PAGE_AHEAD_VIEWS = 1;

interface Options {
	scrollRef: RefObject<HTMLElement | null>;
	/** The box holding the rows. */
	contentRef: RefObject<HTMLElement | null>;
	/** The `HistoryReserve` over them, mounted while there is more. */
	reserveRef: RefObject<HTMLElement | null>;
	/** Whether the scroller is in the document. */
	hasContainer: boolean;
	hasMore: boolean;
	isLoading: boolean;
	/** The last page asked for failed: nothing more is asked for until Retry. */
	failed: boolean;
	onLoad?: () => void;
}

/**
 * Asks for older pages of a transcript as the reader nears its top. Called
 * after `useTranscriptScroll`, whose placing of a commit it measures; returns
 * the request itself, for Retry. Stable while `onLoad` is.
 */
export function useOlderPages({
	scrollRef,
	contentRef,
	reserveRef,
	hasContainer,
	hasMore,
	isLoading,
	failed,
	onLoad,
}: Options): () => void {
	// Mirrors the prop rather than closing over it: `requestOlderPage` must keep
	// its identity, or the reserve's observer below would re-observe every time a
	// page starts or finishes loading — and a fresh observer reports a reserve
	// that is still in range straight away.
	const isLoadingRef = useRef(isLoading);
	useLayoutEffect(() => {
		isLoadingRef.current = isLoading;
	}, [isLoading]);

	// A page in flight is the only thing a request is refused for. Nothing judges
	// how much the last page added: every request moves the cursor further back
	// and history is finite, so the most an unhelpful page can cost is one more
	// request.
	const requestOlderPage = useCallback(() => {
		if (isLoadingRef.current) return;
		onLoad?.();
	}, [onLoad]);

	// The top of the loaded history coming within `PAGE_AHEAD_VIEWS` of the view
	// is what asks for a page — ahead of the reader, so that on a steady read up
	// the next page is usually in before they get there. Landing mid-flick costs
	// nothing: the page goes into the reserve and nothing is written
	// (`useTranscriptScroll`).
	//
	// Watched through the reserve, whose bottom edge is the rows' top wherever
	// the track puts them, with the observer's root stretched upwards by that
	// much: the browser then reports the crossing off the scroll itself, with no
	// work of ours on every frame of a flick. The reserve's own top can never be
	// below the view's bottom edge, so its bottom edge is the whole of the
	// question.
	//
	// One observer for as long as the reserve is mounted — except while a failure
	// stands, when there is nothing to ask until Retry — never rebuilt per page:
	// rebuilding it is what produced the paging loop, because a new observer
	// reports a target already in range immediately and a page that moved nothing
	// leaves it exactly there.
	//
	// The report is acted on as given, and it is the only thing that can say the
	// reader has read up towards the top: scrolling commits nothing, so there is
	// no frame in which the list could have measured that for itself. Nor is it
	// the remembered visibility the effect below deliberately does without — a
	// delivered entry was computed at the most recent layout, which is one this
	// commit's own writes have already gone into.
	// biome-ignore lint/correctness/useExhaustiveDependencies: hasContainer triggers re-observe when the scroll container mounts
	useEffect(() => {
		const reserve = reserveRef.current;
		const scrollEl = scrollRef.current;
		if (!reserve || !scrollEl || !hasMore || failed) return;

		const observer = new IntersectionObserver(
			(entries) => {
				if (entries[entries.length - 1].isIntersecting) requestOlderPage();
			},
			{
				root: scrollEl,
				rootMargin: `${PAGE_AHEAD_VIEWS * 100}% 0px 0px 0px`,
				threshold: 0,
			},
		);
		observer.observe(reserve);
		return () => observer.disconnect();
	}, [hasContainer, hasMore, failed, requestOlderPage]);

	// The other half of the paging trigger, and the reason paging keeps going
	// until the reader is a view ahead again: an observer reports a *crossing*,
	// so a page that lands without taking the rows' top out of range is never
	// reported again — and a page landing goes into the reserve and moves nothing
	// the reader can see. A short page, or a view taller than a page, is exactly
	// that. So the rows' top is measured here as well, on every commit, after the
	// invariant above has placed the view.
	//
	// A state ("the top of history is within reach") rather than an event ("a
	// page landed"): asking is idempotent — a request in flight is refused, and
	// each one that does go out moves the cursor further back, so this settles at
	// the rows' top out of range or `hasMore` being false. Keyed on a page
	// landing instead, the whole continuation would hang on the loading flag and
	// the page count reaching this in the same commit.
	useLayoutEffect(() => {
		if (!hasMore || failed) return;
		const rows = contentRef.current;
		const scrollEl = scrollRef.current;
		if (!rows || !scrollEl) return;

		// A container with no height shows nothing, so nothing is in view — it has
		// not been laid out yet, and answering "is the top of history near?" from
		// that would ask for history nobody has come near.
		if (scrollEl.clientHeight === 0) return;
		const viewTop = scrollEl.getBoundingClientRect().top + scrollEl.clientTop;
		const ahead = PAGE_AHEAD_VIEWS * scrollEl.clientHeight;
		if (rows.getBoundingClientRect().top >= viewTop - ahead) {
			requestOlderPage();
		}
	});

	return requestOlderPage;
}
