import { showModalBelowOverlays } from "@pockode/shared";
import { render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { isOnTop } from "../../test/topLayer";
import ResponsivePanel from "./ResponsivePanel";

// The drawer is the half of the panel that leaves for the overlay root; the
// root itself is held by overlayRoot.browser.test.tsx. This is about the
// drawer being on it: drawn, and pressable, over a modal dialog.

afterEach(() => {
	for (const dialog of document.querySelectorAll("dialog")) {
		if (!dialog.hasAttribute("data-overlay-root") && dialog.open) {
			dialog.close();
		}
	}
});

function Harness() {
	const [open, setOpen] = useState(false);
	const [picked, setPicked] = useState("nothing");
	return (
		<dialog data-testid="page-dialog">
			<button type="button" onClick={() => setOpen(true)}>
				Open panel
			</button>
			<span>Picked {picked}</span>
			<ResponsivePanel
				isOpen={open}
				onClose={() => setOpen(false)}
				title="Pick one"
				isExpanded={false}
			>
				<button type="button" onClick={() => setPicked("main")}>
					main
				</button>
			</ResponsivePanel>
		</dialog>
	);
}

describe("ResponsivePanel over a modal dialog", () => {
	it("draws its drawer above the dialog and takes presses there", async () => {
		render(<Harness />);
		const dialog = screen.getByTestId(
			"page-dialog",
		) as unknown as HTMLDialogElement;
		showModalBelowOverlays(dialog);

		await userEvent.click(screen.getByRole("button", { name: "Open panel" }));
		const row = await screen.findByRole("button", { name: "main" });
		expect(isOnTop(row)).toBe(true);
		await userEvent.click(row);
		expect(await screen.findByText("Picked main")).toBeInTheDocument();

		await userEvent.click(screen.getByRole("button", { name: "Close" }));
		await waitFor(() =>
			expect(
				screen.queryByRole("dialog", { name: "Pick one" }),
			).not.toBeInTheDocument(),
		);
		expect(dialog.open).toBe(true);
	});
});
