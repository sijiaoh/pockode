import { useIsExpanded } from "@pockode/shared";
import { useSharedMergeHandoff } from "../../hooks/useBranchMergeHandoff";
import { useAutoFetch } from "../../hooks/useGitSync";
import { useGoToParent } from "../../hooks/useGoToParent";
import { useCurrentWorktree } from "../../hooks/useRouteState";
import type { BranchRow } from "../../lib/gitBranches";
import { useWorktreeStore } from "../../lib/worktreeStore";
import type { BranchRef, GitDetail } from "../../types/overlay";
import { branchRowKey } from "../../types/overlay";
import { detailActionsPlacement } from "../ui";
import BranchDetail from "./BranchDetail";
import CommitDiffView from "./CommitDiffView";
import CommitFileView from "./CommitFileView";
import CommitView from "./CommitView";
import DiffView from "./DiffView";
import OperationBanner from "./OperationBanner";

interface Props {
	/** The detail the route names; a list URL is the chat (`mainAreaOverlay`). */
	detail: GitDetail;
	onSelectFile: (path: string, staged: boolean) => void;
	onSelectCommit: (hash: string) => void;
	/**
	 * Replaces the detail of `from` with `to`'s, or with the Branches list —
	 * only while that detail is still the one open in `worktree`.
	 */
	onRepointBranch: (
		from: BranchRef,
		to: BranchRef | null,
		worktree: string,
	) => void;
	/**
	 * Whether the sidebar's Git list is on screen: its Git tab selected, and
	 * the column not collapsed or the drawer open. What a detail's presses
	 * report is then the list's to show
	 * (docs/git-branches-ui.md#the-pinned-area); without it the detail shows
	 * it, since nothing else on screen would.
	 */
	listShown?: boolean;
	/**
	 * Whether the chat's composer under a detail holds a soft keyboard, which
	 * takes a detail's action bar off the screen (`DetailActionsPlacement`).
	 */
	keyboardUp?: boolean;
}

/**
 * The Git workspace in the main area: the detail open from the sidebar's Git
 * tab (`GitTab`) — a diff, a commit, a branch, a commit's file — at every
 * width. The list is the tab's: the column at `expanded`, the drawer below.
 */
function GitWorkspace({
	detail,
	onSelectFile,
	onSelectCommit,
	onRepointBranch,
	listShown = false,
	keyboardUp = false,
}: Props) {
	const actionsAt = detailActionsPlacement(useIsExpanded(), keyboardUp);
	const worktree = useWorktreeStore((s) => s.current);
	// The page's own, which the store catches up with only after a switch.
	const urlWorktree = useCurrentWorktree();
	// Here as well as in the sidebar's Git tab: a detail opened from outside
	// the list — a link, the chat's review row — arrives in the workspace too.
	// The two cannot both start one: a fetch running is never started again.
	useAutoFetch();
	const mergeHandoff = useSharedMergeHandoff();

	// Whichever surface the delete was pressed in, a detail of the deleted
	// branch leaves for the list (docs/git-branches-ui.md#when-the-branch-goes-away).
	const onBranchDeleted = (row: BranchRow) =>
		onRepointBranch({ ref: row.label, remote: row.remote }, null, worktree);

	// Every ← here — a detail's to its list or branch, a gone branch's `Back
	// to branches` — goes up, not back. A list's URL shows the chat, so the
	// same press is drawn as the way back to the chat.
	const goToParent = useGoToParent();
	const goUp = () => goToParent({ worktree: urlWorktree, overlay: detail });

	const renderDetail = () => {
		switch (detail.type) {
			case "diff":
				return (
					// One instance per file: a stage answered for one file must not
					// report on, or navigate away from, the next one opened from the
					// list. Per file and not per side: switching sides is a move
					// within the file's review, and staging the file flips it.
					// The review goes up by itself: a commit made in it, or its last
					// file discarded, leaves it as its ← does.
					<DiffView
						key={detail.path}
						path={detail.path}
						staged={detail.staged}
						actionsAt={actionsAt}
					/>
				);
			case "branch":
				// Keyed like the review: an inspect or a confirm raised over one
				// branch is not the next one's.
				return (
					<BranchDetail
						key={branchRowKey(detail)}
						branch={detail}
						onBack={goUp}
						onLeave={goUp}
						holdsFailures={!listShown}
						mergeHandoff={mergeHandoff}
						onRepoint={(to) => onRepointBranch(detail, to, worktree)}
						onBranchDeleted={onBranchDeleted}
						onSelectCommit={onSelectCommit}
					/>
				);
			case "commit":
				return (
					// Keyed like the review: a sheet raised over one commit, and a
					// failed handoff from it, are not the next commit's.
					<CommitView key={detail.hash} hash={detail.hash} onBack={goUp} />
				);
			case "commit-diff":
				return (
					// Per file, like the review: a line selection, and a failed
					// handoff of it, are not the next file's.
					<CommitDiffView
						key={`${detail.hash}\0${detail.path}`}
						hash={detail.hash}
						path={detail.path}
						onBack={goUp}
						actionsAt={actionsAt}
					/>
				);
			case "commit-file":
				return (
					<CommitFileView
						hash={detail.hash}
						path={detail.path}
						onBack={goUp}
						actionsAt={actionsAt}
					/>
				);
		}
	};

	return (
		// Scrolls only where the banner does not leave the detail room — a
		// landscape phone, the soft keyboard up — so that it is not clipped.
		<div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
			{/* A detail has no room for the whole banner over its content; its
			    actions are over the list, in the sidebar, so they are never a
			    second form. */}
			<OperationBanner
				compact
				onSelectFile={(path) => onSelectFile(path, false)}
			/>
			<div className="flex min-h-0 min-w-0 flex-1 flex-col">
				{renderDetail()}
			</div>
		</div>
	);
}

export default GitWorkspace;
