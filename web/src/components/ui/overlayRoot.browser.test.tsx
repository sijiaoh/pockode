import {
	ConfirmDialog,
	LayerHistoryContext,
	Sheet,
	showModalBelowOverlays,
} from "@pockode/shared";
import { createBrowserHistory } from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { layerHistoryFor } from "../../lib/layerHistory";
import { isOnTop } from "../../test/topLayer";

// jsdom has no top layer, so what is drawn over a modal dialog — and whether
// it takes input there — can only be asked of a real browser. The clicks and
// keys are Playwright's, so a press lands on whatever is actually on top: an
// overlay drawn under the dialog, or left inert by it, fails to be clicked.

function overlayRoot(): HTMLDialogElement {
	const root = document.querySelector<HTMLDialogElement>(
		"dialog[data-overlay-root]",
	);
	if (!root) throw new Error("no overlay root");
	return root;
}

function pageDialog(): HTMLDialogElement {
	return screen.getByTestId("page-dialog") as unknown as HTMLDialogElement;
}

const cleanups: (() => void)[] = [];
afterEach(() => {
	// A dialog left open would keep the next test's page inert.
	for (const dialog of document.querySelectorAll("dialog")) {
		if (dialog !== overlayRoot() && dialog.open) dialog.close();
	}
	for (const cleanup of cleanups.splice(0)) cleanup();
});

function Harness({
	sheetOpen: initialSheet = false,
	dismissible = true,
}: {
	sheetOpen?: boolean;
	dismissible?: boolean;
}) {
	const [sheet, setSheet] = useState(initialSheet);
	const [confirm, setConfirm] = useState(false);
	const [clicks, setClicks] = useState(0);
	return (
		<>
			<button type="button" onClick={() => setSheet(true)}>
				Open sheet from page
			</button>
			<dialog data-testid="page-dialog">
				<button type="button" onClick={() => setSheet(true)}>
					Open sheet
				</button>
				<button type="button" onClick={() => setClicks((n) => n + 1)}>
					Dialog clicks: {clicks}
				</button>
			</dialog>
			{sheet && (
				<Sheet
					title="Over the dialog"
					dismissible={dismissible}
					onClose={() => setSheet(false)}
				>
					<button type="button" onClick={() => setConfirm(true)}>
						Ask
					</button>
				</Sheet>
			)}
			{confirm && (
				<ConfirmDialog
					title="Sure?"
					message="Asked over a sheet over a dialog."
					onConfirm={() => setConfirm(false)}
					onCancel={() => setConfirm(false)}
				/>
			)}
		</>
	);
}

describe("overlays over a dialog shown with showModalBelowOverlays", () => {
	it("draws a sheet opened from inside the dialog above it, and lets it be used", async () => {
		render(<Harness />);
		showModalBelowOverlays(pageDialog());

		// By keyboard: WebKit does not focus a button it clicks, which would
		// leave no opener for focus to go back to.
		const opener = screen.getByRole("button", { name: "Open sheet" });
		opener.focus();
		await userEvent.keyboard("{Enter}");
		const sheet = await screen.findByRole("dialog", {
			name: "Over the dialog",
		});
		const close = screen.getByRole("button", { name: "Close" });
		expect(isOnTop(close)).toBe(true);

		await userEvent.click(close);
		expect(sheet).not.toBeInTheDocument();
		expect(pageDialog().open).toBe(true);
		// The page is what is on top again, and usable: the root went back to
		// lying flat once nothing was in it.
		expect(overlayRoot().matches(":modal")).toBe(false);
		await waitFor(() => expect(document.activeElement).toBe(opener));
		await userEvent.click(
			screen.getByRole("button", { name: /Dialog clicks/ }),
		);
		expect(
			screen.getByRole("button", { name: "Dialog clicks: 1" }),
		).toBeInTheDocument();
	});

	it("raises a sheet that was open before the dialog over it", async () => {
		render(<Harness sheetOpen />);
		const sheet = screen.getByRole("dialog", { name: "Over the dialog" });
		await waitFor(() => expect(document.activeElement).toBe(sheet));

		showModalBelowOverlays(pageDialog());

		const ask = screen.getByRole("button", { name: "Ask" });
		expect(isOnTop(ask)).toBe(true);
		// Focus stays in the sheet rather than moving into the dialog under it.
		expect(sheet.contains(document.activeElement)).toBe(true);
		await userEvent.click(ask);
		expect(
			await screen.findByRole("dialog", { name: "Sure?" }),
		).toBeInTheDocument();
	});

	it("adds no tint of its own over the dialog", () => {
		render(<Harness sheetOpen />);
		showModalBelowOverlays(pageDialog());

		const root = overlayRoot();
		expect(root.matches(":modal")).toBe(true);
		// The UA gives a modal dialog a Canvas box and a tinted `::backdrop`;
		// each overlay brings its own backdrop, so the root must draw neither.
		expect(getComputedStyle(root).backgroundColor).toBe("rgba(0, 0, 0, 0)");
		expect(getComputedStyle(root, "::backdrop").backgroundColor).toBe(
			"rgba(0, 0, 0, 0)",
		);
	});

	it("raises the overlays straight back when the browser closes them", async () => {
		render(<Harness sheetOpen />);
		showModalBelowOverlays(pageDialog());
		const ask = screen.getByRole("button", { name: "Ask" });
		ask.focus();

		// What the browser does to a raised root once it may refuse no more
		// Escapes — an inner field that claims the key without marking it.
		overlayRoot().close();

		await waitFor(() => expect(overlayRoot().matches(":modal")).toBe(true));
		expect(isOnTop(ask)).toBe(true);
		expect(document.activeElement).toBe(ask);
		expect(pageDialog().open).toBe(true);
	});

	it("stacks a confirmation over the sheet it was asked from", async () => {
		render(<Harness sheetOpen />);
		showModalBelowOverlays(pageDialog());

		await userEvent.click(screen.getByRole("button", { name: "Ask" }));
		const cancel = await screen.findByRole("button", { name: "Cancel" });
		expect(isOnTop(cancel)).toBe(true);
		// The sheet is under the confirmation, not beside it.
		expect(isOnTop(screen.getByRole("button", { name: "Ask" }))).toBe(false);

		await userEvent.click(cancel);
		const ask = screen.getByRole("button", { name: "Ask" });
		expect(isOnTop(ask)).toBe(true);
		expect(overlayRoot().matches(":modal")).toBe(true);
	});

	it("keeps an open sheet usable when the dialog closes under it", async () => {
		render(<Harness sheetOpen />);
		showModalBelowOverlays(pageDialog());
		expect(overlayRoot().matches(":modal")).toBe(true);

		pageDialog().close();

		await waitFor(() => expect(overlayRoot().matches(":modal")).toBe(false));
		const ask = screen.getByRole("button", { name: "Ask" });
		expect(isOnTop(ask)).toBe(true);
		await userEvent.click(ask);
		expect(
			await screen.findByRole("dialog", { name: "Sure?" }),
		).toBeInTheDocument();
	});

	it("gives Escape to the sheet, not to the dialog under it", async () => {
		render(<Harness />);
		showModalBelowOverlays(pageDialog());
		await userEvent.click(screen.getByRole("button", { name: "Open sheet" }));
		await screen.findByRole("dialog", { name: "Over the dialog" });

		await userEvent.keyboard("{Escape}");

		expect(
			screen.queryByRole("dialog", { name: "Over the dialog" }),
		).not.toBeInTheDocument();
		expect(pageDialog().open).toBe(true);
	});

	it("keeps a sheet that refuses Escape on top, however often it is pressed", async () => {
		render(<Harness sheetOpen dismissible={false} />);
		showModalBelowOverlays(pageDialog());

		// The browser lets a dialog refuse a close request only so many times
		// without user activation in between, and Escape is not activation.
		for (let i = 0; i < 4; i++) await userEvent.keyboard("{Escape}");

		expect(pageDialog().open).toBe(true);
		expect(overlayRoot().matches(":modal")).toBe(true);
		expect(isOnTop(screen.getByRole("button", { name: "Ask" }))).toBe(true);
	});
});

describe("a dialog shown from inside an overlay", () => {
	function SheetWithDialog() {
		const ref = useRef<HTMLDialogElement>(null);
		const [clicks, setClicks] = useState(0);
		return (
			<Sheet title="Holds a dialog" onClose={() => {}}>
				<button
					type="button"
					onClick={() => ref.current && showModalBelowOverlays(ref.current)}
				>
					Show inner dialog
				</button>
				<dialog ref={ref}>
					<button type="button" onClick={() => setClicks((n) => n + 1)}>
						Inner clicks: {clicks}
					</button>
				</dialog>
			</Sheet>
		);
	}

	it("goes above the sheet it was opened from", async () => {
		render(<SheetWithDialog />);
		await userEvent.click(
			screen.getByRole("button", { name: "Show inner dialog" }),
		);

		const inner = screen.getByRole("button", { name: /Inner clicks/ });
		expect(isOnTop(inner)).toBe(true);
		expect(overlayRoot().matches(":modal")).toBe(false);
		await userEvent.click(inner);
		expect(
			await screen.findByRole("button", { name: "Inner clicks: 1" }),
		).toBeInTheDocument();
	});
});

describe("overlays with no dialog to be raised over", () => {
	it("leave the overlay root lying flat", async () => {
		render(<Harness />);
		await userEvent.click(
			screen.getByRole("button", { name: "Open sheet from page" }),
		);
		const close = await screen.findByRole("button", { name: "Close" });

		// Closed, not merely non-modal: an open dialog holds a close watcher,
		// which Android Firefox gives the back gesture to instead of going back.
		expect(overlayRoot().open).toBe(false);
		expect(document.querySelectorAll("dialog[open]")).toHaveLength(0);
		expect(getComputedStyle(overlayRoot()).display).toBe("contents");
		expect(isOnTop(close)).toBe(true);
	});
});

describe("a close request to a raised root", () => {
	/** A sheet with a history entry of its own, raised over a page dialog. */
	async function setup() {
		window.history.pushState({ __TSR_index: 0 }, "", "/page");
		const history = createBrowserHistory();
		cleanups.push(() => history.destroy());
		render(
			<LayerHistoryContext value={layerHistoryFor(history)}>
				<Harness sheetOpen />
			</LayerHistoryContext>,
		);
		showModalBelowOverlays(pageDialog());
		expect(overlayRoot().matches(":modal")).toBe(true);
		await expect.poll(layered).toBe(true);
	}

	const layered = () =>
		((window.history.state as { pockodeLayers?: unknown[] } | null)
			?.pockodeLayers?.length ?? 0) > 0;

	// Android's back gesture, while a modal dialog is up, is a close request
	// to the topmost one rather than a Back: it has to end where Back would.
	it("is taken as Back, closing the topmost layer and its entry", async () => {
		await setup();
		overlayRoot().requestClose();

		await waitFor(() =>
			expect(
				screen.queryByRole("dialog", { name: "Over the dialog" }),
			).not.toBeInTheDocument(),
		);
		await expect.poll(layered).toBe(false);
		expect(location.pathname).toBe("/page");
		expect(pageDialog().open).toBe(true);
		expect(overlayRoot().matches(":modal")).toBe(false);
	});

	it("is refused, and goes nowhere, when it is an Escape nobody claimed", async () => {
		await setup();
		// A field that stops the key without marking it: the sheet never hears
		// it, and the browser makes a close request of it.
		const ask = screen.getByRole("button", { name: "Ask" });
		ask.addEventListener("keydown", (e) => e.stopPropagation());
		ask.focus();

		await userEvent.keyboard("{Escape}");
		// A Back would have landed by now; nothing else announces that none came.
		await new Promise((resolve) => setTimeout(resolve, 200));

		expect(layered()).toBe(true);
		expect(overlayRoot().matches(":modal")).toBe(true);
		expect(isOnTop(ask)).toBe(true);
	});
});
