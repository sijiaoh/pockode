import { ConfirmDialog, InPlaceFullScreen, Sheet } from "@pockode/shared";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

// Lives here beside `Sheet.test.tsx` for the reason given there: shared has no
// test entry point of its own. What is drawn over a modal dialog is asked of a
// real browser in `overlayRoot.browser.test.tsx`; this holds the state with no
// modal dialog at all, which is nearly always.

describe("with nothing shown modally", () => {
	// An open `<dialog>`, modal or not, registers a close watcher, and Android
	// Firefox gives the back gesture of a page holding one to the watcher
	// instead of going back: Back did nothing on every page while the overlay
	// root lay flat, opened by its attribute.
	it("leaves no dialog open, and every overlay and card still drawn", () => {
		render(
			<>
				<InPlaceFullScreen fullScreen={false} label="Card" onClose={() => {}}>
					<button type="button">In the card</button>
				</InPlaceFullScreen>
				<Sheet title="A sheet" onClose={() => {}}>
					<button type="button">In the sheet</button>
				</Sheet>
				<ConfirmDialog
					title="Sure?"
					message="Over the sheet."
					onConfirm={() => {}}
					onCancel={() => {}}
				/>
			</>,
		);

		expect(document.querySelector("dialog[data-overlay-root]")).not.toBeNull();
		expect(document.querySelectorAll("dialog[open]")).toHaveLength(0);
		expect(screen.getByRole("button", { name: "In the card" })).toBeVisible();
		expect(screen.getByRole("button", { name: "In the sheet" })).toBeVisible();
		expect(screen.getByRole("button", { name: "Cancel" })).toBeVisible();
	});
});
