import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import SidebarListItem from "./SidebarListItem";

// What jsdom cannot say: whether text hidden for a screen reader after a
// truncated title stays inside the row. `sr-only` is absolutely positioned at
// the end of the line as if it were not cut, and a session list's scroller
// grew a horizontal scrollbar when that text was laid out against the row.
it("keeps screen-reader text after a cut title out of the scroller's width", () => {
	const long = "A session title far too long for the narrowest sidebar column";
	render(
		// 280px is the narrowest the sidebar column goes (Layout/Sidebar.tsx).
		<div data-testid="scroller" className="w-70 overflow-y-auto">
			<SidebarListItem
				title={
					<>
						{long}
						<span className="sr-only">, forked from {long}</span>
					</>
				}
				subtitle={
					<>
						{long}
						<span className="sr-only">, deleted worktree</span>
					</>
				}
				isActive={false}
				onSelect={() => {}}
			/>
		</div>,
	);

	const scroller = screen.getByTestId("scroller");
	expect(scroller.scrollWidth).toBe(scroller.clientWidth);
});
