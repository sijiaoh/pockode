import { formatBadgeCount } from "../components/ui/BadgeCount";
import { useWorkStore } from "../lib/workStore";

/**
 * How many stories and tasks Pockode is driving right now: the Project tab's
 * count badge.
 *
 * Read off `status`, not the derived activity: a turn's phase changes every few
 * seconds, and a story waiting on its tasks is still being driven. Taken over
 * the whole `Current` segment, never a page (docs/list-paging-ui.md §2.1), so it
 * spans every worktree the way the Stories list does. Jobs are not in it — the
 * work list never carries them, and a count the list cannot show is one the
 * user cannot follow up on.
 *
 * A failed refresh leaves `works` as it was, so the count goes stale rather
 * than vanishing.
 */
export function useActiveWorkCount(): number {
	return useWorkStore(
		(s) => s.works.filter((w) => w.status === "active").length,
	);
}

/**
 * The count as the Project tab speaks it. "Active", not "running": `Running`
 * already names an activity, and the two must not mean different things.
 */
export function describeActiveWorkCount(count: number): string {
	return `${formatBadgeCount(count)} active ${count === 1 ? "work" : "works"}`;
}
