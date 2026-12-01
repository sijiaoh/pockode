import { InPlaceFullScreen, Sheet, useIsDrawnOver } from "@pockode/shared";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

// Lives here for the reason `pageCover.test.tsx` gives. Only the inline state:
// jsdom has no `showModal()`, so going full screen is tested in
// `inPlaceFullScreen.browser.test.tsx`.

function Shield() {
	return <output>{useIsDrawnOver() ? "shielded" : "open"}</output>;
}

function Card({ sheet = false }: { sheet?: boolean }) {
	return (
		<>
			<InPlaceFullScreen fullScreen={false} label="The page" onClose={() => {}}>
				<button type="button">Inside</button>
				<Shield />
			</InPlaceFullScreen>
			{sheet && (
				<Sheet title="Over the page" onClose={() => {}}>
					Body
				</Sheet>
			)}
		</>
	);
}

describe("InPlaceFullScreen inline", () => {
	it("shows its content without being a dialog", () => {
		render(<Card />);

		expect(screen.getByRole("button", { name: "Inside" })).toBeVisible();
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("is shielded by a layer over the page, as anything inline is", () => {
		const { rerender } = render(<Card />);
		expect(screen.getByRole("status")).toHaveTextContent("open");

		rerender(<Card sheet />);

		expect(screen.getByRole("status")).toHaveTextContent("shielded");
	});
});
