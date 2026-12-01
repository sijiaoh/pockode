import { Archive, Bot, FolderGit2, GitBranch, Sparkles } from "lucide-react";
import { memo } from "react";
import { isWorkActive, sessionActivity } from "../../lib/activity";
import type { SessionOrigin } from "../../lib/sessionFilter";
import {
	selectSessionTitle,
	UNLISTED_SESSION_NAME,
	useSessionStore,
} from "../../lib/sessionStore";
import { getSessionStyleInfo } from "../../lib/sessionStyle";
import { useWorkStore } from "../../lib/workStore";
import type { SessionListItem } from "../../types/message";
import { formatCompactDateTime } from "../../utils/dateTime";
import DeleteButton from "../common/DeleteButton";
import SidebarListItem from "../common/SidebarListItem";

interface Props {
	session: SessionListItem;
	/**
	 * The worktree the session is read out of, and null when that is the one the
	 * user is standing in — which is every row until the filter spans worktrees.
	 *
	 * The handlers take it back rather than looking it up: what opening and
	 * deleting this row mean depend on it, and a row of a worktree that is gone
	 * goes through a different call than a row of this one.
	 */
	origin?: SessionOrigin | null;
	isActive: boolean;
	onSelect: (id: string, worktree: string | null) => void;
	onDelete: (id: string, worktree: string | null) => void;
}

const HTML_FIRST = getSessionStyleInfo("html_first");

const SessionItem = memo(function SessionItem({
	session,
	origin = null,
	isActive,
	onSelect,
	onDelete,
}: Props) {
	const forkedFrom = session.forked_from?.session_id;
	const htmlFirst = session.html_first === true;
	// Resolved against the list rather than copied onto the fork, so a rename
	// shows through. A parent with no row is not necessarily gone — what may be
	// said about it is `UNLISTED_SESSION_NAME`'s call, not this row's.
	const parentTitle = useSessionStore((s) =>
		forkedFrom ? selectSessionTitle(forkedFrom)(s) : null,
	);
	// Every reviewer is titled "Permission reviewer", so the subtitle is what
	// tells two apart. Read live from the list, never fetched: the main session
	// often has no row here — a work session with task sessions hidden, or one on
	// a page not loaded yet (docs/unattended-mode-ui.md §4).
	const reviewerOf = session.permission_reviewer_of;
	// The title is already the feature's (the server names every helper after
	// it), so the row adds only the kind — what tells a helper apart from a chat
	// that happens to carry the same title (docs/helper-sessions-ui.md §2.2).
	const isHelper = !!session.helper_for;
	const mainTitle = useSessionStore((s) =>
		reviewerOf ? selectSessionTitle(reviewerOf)(s) : null,
	);

	// The row names its own work, so this looks the item up by id rather than
	// scanning the list for one that names this session: which sessions belong to
	// work is the server's answer now, and the list is only asked what the item
	// is waiting for (docs/code/subscription-system.md#which-sessions-belong-to-work).
	const workId = session.work_id;
	const work = useWorkStore((s) =>
		workId ? s.works.find((w) => w.id === workId) : undefined,
	);
	const activity = sessionActivity(session.turn, work, session.watching);
	// Only a work the engine is still driving has anything to lose by this.
	const stoppedWorkTitle =
		work && isWorkActive(work.status) ? work.title : undefined;

	return (
		<SidebarListItem
			// A glyph, not a tree: the list is sorted by recency and scanned
			// top-down, and nesting would fight that sort while having to answer for
			// forks of forks and for parents that are gone. It answers the only
			// question the list is asked — why two rows look alike.
			title={
				htmlFirst || forkedFrom || isHelper ? (
					<>
						{session.title}
						{/* Said in words for a screen reader, next to the title rather
						    than as the row's aria-label, which would replace the whole
						    name and take the row's own state indicator down with it. */}
						{htmlFirst && <span className="sr-only">, {HTML_FIRST.label}</span>}
						{isHelper && <span className="sr-only">, helper session</span>}
						{forkedFrom && (
							<span className="sr-only">
								, forked from {parentTitle ?? UNLISTED_SESSION_NAME}
							</span>
						)}
					</>
				) : (
					session.title
				)
			}
			// The style first, then the fork: the style is what the session is, the
			// fork where it came from. A Chat row gets no glyph — the default needs
			// no mark (docs/html-first-session-ui.md §3).
			leftSlot={
				htmlFirst || forkedFrom ? (
					<span className="flex shrink-0 items-center gap-1">
						{htmlFirst && (
							<HTML_FIRST.icon
								className="size-3 shrink-0 text-th-text-muted"
								aria-hidden="true"
							/>
						)}
						{forkedFrom && (
							<GitBranch
								className="size-3 shrink-0 text-th-text-muted"
								aria-hidden="true"
							/>
						)}
					</span>
				) : undefined
			}
			// The worktree goes in the subtitle rather than a second left slot: the
			// left slot is the fork glyph's, and a fork read out of another
			// worktree would need two of them. The name is the only thing here
			// allowed to truncate — a row that ate its own timestamp to fit a
			// worktree name would lose the one thing the list is sorted by.
			subtitle={
				origin || reviewerOf || isHelper ? (
					<span className="flex min-w-0 items-center gap-1">
						{origin && <OriginLabel origin={origin} />}
						{origin && (reviewerOf || isHelper) && (
							<span className="shrink-0">·</span>
						)}
						{isHelper && (
							<>
								<Sparkles
									className="size-3 shrink-0 text-th-text-muted"
									aria-hidden="true"
								/>
								<span className="shrink-0">Helper</span>
							</>
						)}
						{reviewerOf && (
							<>
								<Bot
									className="size-3 shrink-0 text-th-text-muted"
									aria-hidden="true"
								/>
								<span className="truncate">
									for {mainTitle ?? "another session"}
								</span>
							</>
						)}
						<span className="shrink-0">
							· {formatCompactDateTime(session.updated_at)}
						</span>
					</span>
				) : (
					formatCompactDateTime(session.updated_at)
				)
			}
			isActive={isActive}
			unread={session.unread}
			activity={activity}
			unansweredQuestions={session.unanswered_questions}
			watchingCount={session.watching}
			onSelect={() => onSelect(session.id, origin?.worktree ?? null)}
			actions={
				<DeleteButton
					itemName={session.title}
					itemType="session"
					onDelete={() => onDelete(session.id, origin?.worktree ?? null)}
					// A session delete stops the work bound to it — the place an
					// answer would have gone is the thing being removed. Saying so
					// is the difference between a destructive action and a silent
					// one (docs/lifecycle-ui.md §8).
					confirmMessage={
						stoppedWorkTitle
							? `Are you sure you want to delete "${session.title}"? The work "${stoppedWorkTitle}" will stop. This action cannot be undone.`
							: `Are you sure you want to delete "${session.title}"? This action cannot be undone.`
					}
				/>
			}
		/>
	);
});

function OriginLabel({ origin }: { origin: SessionOrigin }) {
	const Icon = origin.exists ? FolderGit2 : Archive;
	return (
		<>
			<Icon className="size-3 shrink-0 text-th-text-muted" aria-hidden="true" />
			<span className="truncate">{origin.label}</span>
			{!origin.exists && <span className="sr-only">, deleted worktree</span>}
		</>
	);
}

export default SessionItem;
