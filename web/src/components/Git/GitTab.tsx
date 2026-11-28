import { useIsExpanded } from "@pockode/shared";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { invalidateGitQueries } from "../../hooks/gitQueries";
import { useSharedMergeHandoff } from "../../hooks/useBranchMergeHandoff";
import { useAutoFetch } from "../../hooks/useGitSync";
import type { BranchRow } from "../../lib/gitBranches";
import { useWorktreeStore } from "../../lib/worktreeStore";
import {
	type BranchRef,
	branchRowKey,
	type CommitOrigin,
	commitOriginOf,
	DEFAULT_HISTORY_QUERY,
	type GitLayer,
	type GitSegment,
	gitSegmentOf,
	type HistoryQuery,
	historyQueryOf,
} from "../../types/overlay";
import { useSidebarRefresh } from "../Layout";
import BranchBar from "./BranchBar";
import GitSegmentList, { activeRowsOf } from "./GitSegmentList";
import OperationBanner from "./OperationBanner";

/** The Git routes' navigations, as the app shell makes them. */
export interface GitNavigation {
	/** Opens a segment's list. */
	onSelectSegment: (segment: GitSegment) => void;
	onSelectFile: (path: string, staged: boolean) => void;
	/** Moves the review off a file just discarded from the list. */
	onCloseFile: (
		path: string,
		worktree: string,
		next: { path: string; staged: boolean } | null,
	) => void;
	/**
	 * Opens a commit carrying `origin`, the list it was picked from; the open
	 * layer's when left out.
	 */
	onSelectCommit: (hash: string, origin?: CommitOrigin) => void;
	onSelectBranch: (branch: BranchRef) => void;
	/**
	 * Replaces the detail of `from` with `to`'s, or with the Branches list —
	 * only while that detail is still the one open in `worktree`.
	 */
	onRepointBranch: (
		from: BranchRef,
		to: BranchRef | null,
		worktree: string,
	) => void;
}

interface Props {
	/** The sidebar is on screen: the drawer open, or the column not collapsed. */
	isOpen: boolean;
	/** The Git layer the route names, and null when it names none. */
	layer: GitLayer | null;
	navigation: GitNavigation;
	/**
	 * Called once a press here has put something new in the main area — a
	 * row's detail, a conflicted file, `Open file` — so the drawer can come down
	 * behind it. Left out where the list stays beside what it opens (the column
	 * at `expanded`).
	 */
	onOpenInMainArea?: () => void;
	/**
	 * Told whether the list is on screen — this tab selected, the sidebar
	 * open — for the detail beside it, which shows its own failures while it
	 * is not. Must be stable.
	 */
	onListShownChange?: (shown: boolean) => void;
}

/**
 * The sidebar's Git tab: the Git workspace's list — the branch bar, the
 * operation banner, the segments and the list under them — at every width
 * (docs/sidebar-ui.md). The main area shows what a row opens, or the chat:
 * beside the column at `expanded`, under the drawer below it.
 */
function GitTab({
	isOpen,
	layer,
	navigation,
	onOpenInMainArea,
	onListShownChange,
}: Props) {
	const queryClient = useQueryClient();
	const refreshAll = useCallback(
		() => invalidateGitQueries(queryClient),
		[queryClient],
	);
	const { isActive } = useSidebarRefresh("git", refreshAll);
	const listShown = isActive && isOpen;
	useEffect(() => {
		onListShownChange?.(listShown);
		return () => onListShownChange?.(false);
	}, [listShown, onListShownChange]);

	return (
		<div className={isActive ? "flex min-h-0 flex-1 flex-col" : "hidden"}>
			{listShown && <AutoFetch />}
			<GitTabLists
				layer={layer}
				navigation={navigation}
				listShown={listShown}
				onOpenInMainArea={onOpenInMainArea}
			/>
		</div>
	);
}

/**
 * Arriving at the list is arriving in the workspace, as the `/git` page is
 * (`GitWorkspace`): the tab coming on screen — the drawer opening on it, or
 * the tab turned to while the sidebar is up — decides once whether to fetch.
 */
function AutoFetch() {
	useAutoFetch();
	return null;
}

/** Which list the tab stands at, and with which History query. */
interface ListPlace {
	worktree: string;
	segment: GitSegment;
	history: HistoryQuery;
}

function GitTabLists({
	layer,
	navigation,
	listShown,
	onOpenInMainArea,
}: {
	layer: GitLayer | null;
	navigation: GitNavigation;
	listShown: boolean;
	onOpenInMainArea?: () => void;
}) {
	const worktree = useWorktreeStore((s) => s.current);
	const mergeHandoff = useSharedMergeHandoff();
	const isExpanded = useIsExpanded();

	// The route says which list when it arrives somewhere — another list or
	// query, or a detail opened from outside one — and the tab stands there;
	// between arrivals the list is the sidebar's own, so turning it beside an
	// open detail, a session or a file leaves the main area alone
	// (docs/git-ui.md#routes-segments-and-back). A detail stepping on to the
	// next file, or going back to its list's URL, arrives nowhere. Once the
	// route names something else the tab stays at the list it was left at
	// rather than jumping back to Changes; in another worktree, without the
	// search and file filter, which may name nothing there (as a worktree
	// switch from the workspace does, `useWorktree`).
	const routed: ListPlace | null = layer && {
		worktree,
		segment: gitSegmentOf(layer) ?? "changes",
		history: historyQueryOf(layer),
	};
	const [shown, setShown] = useState<ListPlace>(
		() =>
			routed ?? {
				worktree,
				segment: "changes",
				history: DEFAULT_HISTORY_QUERY,
			},
	);
	// A detail opened from a list URL names the same place as the list, and
	// still arrives: its row is lit, so its list is the one to show.
	const routedDetail = layer !== null && layer.type !== "git";
	const [seen, setSeen] = useState({ place: routed, detail: routedDetail });
	if (!samePlaceOrNone(routed, seen.place) || routedDetail !== seen.detail) {
		setSeen({ place: routed, detail: routedDetail });
		if (routed && (routedDetail || !samePlaceOrNone(routed, seen.place))) {
			setShown(routed);
		}
	}
	const place: ListPlace =
		shown.worktree === worktree
			? shown
			: {
					worktree,
					segment: shown.segment,
					history: { scope: shown.history.scope },
				};
	// While the route is the bare list beside the column — the chat — the URL
	// follows the segment, so Back walks the segments; beside anything else
	// the tab turns on its own. Below `expanded` a bare list route is the
	// `/git` page under the drawer, and a push from the drawer would take the
	// drawer down with it (a navigation unwinds every layer), so the drawer's
	// list turns on its own there too.
	// TODO: Drop the width test once the `/git` list page is retired.
	const routeIsList = layer?.type === "git" && isExpanded;
	// The route carries exactly the list on screen, query and all.
	const routeNamesPlace = routed !== null && samePlaceOrNone(routed, place);
	const onSelectSegment = (segment: GitSegment) => {
		if (segment === place.segment) return;
		// Back at the route's own list, at the route's own query.
		setShown(
			routed?.segment === segment
				? routed
				: { worktree, segment, history: DEFAULT_HISTORY_QUERY },
		);
		if (routeIsList) navigation.onSelectSegment(segment);
	};
	const { activeFile, activeHash, activeBranchKey } = activeRowsOf(layer);
	const litId =
		place.segment === "changes"
			? activeFile?.path
			: place.segment === "history"
				? activeHash
				: activeBranchKey;
	const lit = litId ? litRowKey(place.segment, litId) : null;
	const { reveal, onPress, listRef } = useLitRowReveal(lit, listShown);

	// A commit carries the list it was picked from, which is the one the tab
	// shows even when the route names another or none.
	const listLayer: GitLayer =
		layer && routeNamesPlace
			? layer
			: { type: "git", segment: place.segment, history: place.history };
	// The row of the file already under review opens nothing new, and still
	// takes the drawer down: it is how the reader gets back to that file.
	const onSelectFile = (path: string, staged: boolean) => {
		onPress(litRowKey("changes", path));
		navigation.onSelectFile(path, staged);
		onOpenInMainArea?.();
	};
	const onSelectCommit = (hash: string) => {
		onPress(litRowKey("history", hash));
		navigation.onSelectCommit(hash, commitOriginOf(listLayer));
		onOpenInMainArea?.();
	};
	const onSelectBranch = (branch: BranchRef) => {
		onPress(litRowKey("branches", branchRowKey(branch)));
		navigation.onSelectBranch(branch);
		onOpenInMainArea?.();
	};
	// Where the route is the bare list, or the History layer whose query is
	// on screen, the lists write the URL as the page's do; beside anything
	// else a new range, search or file filter is the sidebar's, as the segment
	// is, and must not replace the page the main area has open.
	const showHistory = (history: HistoryQuery) =>
		setShown({ worktree, segment: "history", history });
	const onShowHistory =
		routeIsList || routeNamesPlace ? undefined : showHistory;
	const onShowFileHistory = routeIsList
		? undefined
		: (path: string) => showHistory({ ...DEFAULT_HISTORY_QUERY, file: path });
	const onBranchDeleted = (row: BranchRow) =>
		navigation.onRepointBranch(
			{ ref: row.label, remote: row.remote },
			null,
			worktree,
		);

	return (
		// Scrolls only where even the banner's header and actions and the list's
		// floor (`SEGMENT_LIST_SCROLLER`) do not fit — a landscape phone, the
		// soft keyboard up — so that none of them is clipped.
		<div ref={listRef} className="flex min-h-0 flex-1 flex-col overflow-y-auto">
			<BranchBar
				branchFailureSurface={place.segment === "branches"}
				mergeHandoff={mergeHandoff}
			/>
			<OperationBanner
				compact={false}
				onSelectFile={(path) => {
					navigation.onSelectFile(path, false);
					onOpenInMainArea?.();
				}}
			/>
			<GitSegmentList
				segment={place.segment}
				history={place.history}
				activeFile={activeFile}
				activeHash={activeHash}
				activeBranchKey={activeBranchKey}
				reveal={reveal}
				mergeHandoff={mergeHandoff}
				onSelectSegment={onSelectSegment}
				onSelectFile={onSelectFile}
				onCloseFile={navigation.onCloseFile}
				onSelectCommit={onSelectCommit}
				onShowFileHistory={onShowFileHistory}
				onOpenedFile={onOpenInMainArea}
				onShowHistory={onShowHistory}
				onSelectBranch={onSelectBranch}
				onBranchDeleted={onBranchDeleted}
			/>
		</div>
	);
}

function litRowKey(segment: GitSegment, id: string): string {
	return `${segment}\0${id}`;
}

/**
 * When the list scrolls its lit row (`lit`, null for none) into view: when
 * the row lit changes for a reason other than the user pressing it here — a
 * detail opened from the chat, a link, the detail stepping to the next file —
 * and when the list comes back on screen, having lost its scroll position
 * while hidden. A request waits for the list to be shown and for the row to
 * be listed, and is dropped once the user reaches for the list, so they are
 * never pulled back to it.
 */
function useLitRowReveal(lit: string | null, shown: boolean) {
	const [pending, setPending] = useState(false);
	// The row the user just pressed here, which is on screen already.
	const [pressed, setPressed] = useState<string | null>(null);
	const [seen, setSeen] = useState<{ lit: string | null; shown: boolean }>({
		lit: null,
		shown: false,
	});
	if (lit !== seen.lit || shown !== seen.shown) {
		setSeen({ lit, shown });
		const moved = lit !== seen.lit;
		if (moved) setPressed(null);
		if (lit === null) setPending(false);
		else if ((moved && lit !== pressed) || (shown && !seen.shown)) {
			setPending(true);
		}
	}
	const revealed = useCallback(() => setPending(false), []);

	// The user reaching for the list — a wheel, a finger, the scrollbar, a
	// key — takes over from a reveal still waiting for its row. Not `scroll`:
	// the reveal's own scrolling, and the list keeping its top row, fire it too.
	const listRef = useRef<HTMLDivElement>(null);
	useEffect(() => {
		const el = listRef.current;
		if (!el || !pending) return;
		const events = ["wheel", "touchmove", "pointerdown", "keydown"] as const;
		for (const type of events) {
			el.addEventListener(type, revealed, { capture: true, passive: true });
		}
		return () => {
			for (const type of events) {
				el.removeEventListener(type, revealed, { capture: true });
			}
		};
	}, [pending, revealed]);

	return {
		reveal: pending && shown ? revealed : undefined,
		onPress: setPressed,
		listRef,
	};
}

function samePlaceOrNone(a: ListPlace | null, b: ListPlace | null): boolean {
	if (!a || !b) return a === b;
	return (
		a.worktree === b.worktree &&
		a.segment === b.segment &&
		a.history.scope === b.history.scope &&
		a.history.q === b.history.q &&
		a.history.file === b.history.file
	);
}

export default GitTab;
