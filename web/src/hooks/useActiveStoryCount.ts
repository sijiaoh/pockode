import { formatBadgeCount } from "../components/ui/BadgeCount";
import { useWorkStore } from "../lib/workStore";

/**
 * How many stories Pockode is driving right now: the Project tab's count
 * badge.
 *
 * Stories only: the user follows what is going on story by story, so a story
 * running several tasks is one thing in progress, not several. Read off
 * `status`, not the derived activity: a turn's phase changes every few seconds,
 * and a story waiting on its tasks is still being driven. Taken over the whole
 * `Current` segment, never a page (docs/list-paging-ui.md §2.1), so it spans
 * every worktree the way the Stories list does.
 *
 * A failed refresh leaves `works` as it was, so the count goes stale rather
 * than vanishing.
 */
export function useActiveStoryCount(): number {
	return useWorkStore(
		(s) =>
			s.works.filter((w) => w.type === "story" && w.status === "active").length,
	);
}

/**
 * The count as the Project tab speaks it. "Active", not "running": `Running`
 * already names an activity, and the two must not mean different things.
 */
export function describeActiveStoryCount(count: number): string {
	return `${formatBadgeCount(count)} active ${count === 1 ? "story" : "stories"}`;
}
