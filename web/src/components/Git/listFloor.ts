import { type RefObject, useLayoutEffect } from "react";
import { pinnedHeight } from "./revealRow";

/**
 * The scroll box of each list under the segment control (Changes, History,
 * Branches). Its basis is the list's floor, what stays on screen while the
 * operation banner is up and its details give way: the box under the segment
 * control is sized from its content's bases, so this is what it will not
 * shrink below, with whatever the list draws beside it (the commit bar,
 * History's header and search) on top. 160px is how Changes and Branches open
 * (56px: the padding and a group's heading, or the comparison line and a
 * group's title) and two of their rows 52px apart — about three rows; History
 * fits three and a half of its 44px rows. Above that, what the box pins to its
 * own top (`useListFloor`).
 *
 * A basis, not `flex-1`'s 0%: a percentage of a height still being worked out
 * counts as the content's height, and the floor would be the whole list.
 */
export const SEGMENT_LIST_SCROLLER =
	"min-h-0 flex-[1_1_calc(var(--list-pinned,0px)_+_160px)] overflow-y-auto";

/**
 * For a scroll box that pins rows to its own top (the Changes header, the
 * branch filter and refusals): raises its floor (`SEGMENT_LIST_SCROLLER`) by
 * what it pins, so the floor is still rows of the list and not the pinned part
 * alone. What it pins comes and goes with the data, so it is measured.
 */
export function useListFloor(scrollerRef: RefObject<HTMLElement | null>) {
	useLayoutEffect(() => {
		const scroller = scrollerRef.current;
		if (!scroller) return;
		const update = () => {
			scroller.style.setProperty(
				"--list-pinned",
				`${pinnedHeight(scroller)}px`,
			);
		};
		const resize = new ResizeObserver(update);
		const watch = () => {
			resize.disconnect();
			for (const child of scroller.children) resize.observe(child);
			update();
		};
		const children = new MutationObserver(watch);
		children.observe(scroller, { childList: true });
		watch();
		return () => {
			children.disconnect();
			resize.disconnect();
		};
	}, [scrollerRef]);
}
