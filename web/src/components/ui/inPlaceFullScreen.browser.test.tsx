import {
	CoveredSurface,
	InPlaceFullScreen,
	type LayerBack,
	type LayerHistory,
	LayerHistoryContext,
	Sheet,
	useIsDrawnOver,
	useIsPageCovered,
} from "@pockode/shared";
import { render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { isOnTop } from "../../test/topLayer";

// Lives here for the reason `pageCover.test.tsx` gives: shared has no test
// entry point of its own. In a real browser because jsdom has neither a top
// layer nor layout, which are the whole of what this component is about.

/** Same-origin, so the test can tell one document from another. */
const PAGE = `<!doctype html><body style="margin:0;height:120px">
<input aria-label="Typed"><script>window.loads = (window.loads || 0) + 1;</script>`;

function Harness({
	initiallyFull = false,
	onClose,
}: {
	initiallyFull?: boolean;
	onClose?: () => void;
}) {
	const [full, setFull] = useState(initiallyFull);
	const [sheet, setSheet] = useState(false);
	return (
		<div>
			<p style={{ height: 200 }}>Before</p>
			<button type="button" onClick={() => setFull(true)}>
				Expand
			</button>
			<InPlaceFullScreen
				fullScreen={full}
				label="The page"
				onClose={() => {
					onClose?.();
					setFull(false);
				}}
				className="flex flex-col"
			>
				<button type="button" onClick={() => setFull(!full)}>
					{full ? "Shrink" : "Expand here"}
				</button>
				<button type="button" onClick={() => setSheet(true)}>
					Open sheet
				</button>
				<iframe title="Page" srcDoc={PAGE} className="h-[120px] w-full" />
				<Shield />
			</InPlaceFullScreen>
			<p data-testid="after" style={{ height: 2000 }}>
				After
			</p>
			{sheet && (
				<Sheet title="Over it" onClose={() => setSheet(false)}>
					Sheet body
				</Sheet>
			)}
			<Covered />
		</div>
	);
}

function Covered() {
	return <output>{useIsPageCovered() ? "covered" : "clear"}</output>;
}

/** What a page's frame shield reads, from inside the content. */
function Shield() {
	return (
		<span data-testid="shield">{useIsDrawnOver() ? "shielded" : "open"}</span>
	);
}

function frame(): HTMLIFrameElement {
	return screen.getByTitle("Page") as HTMLIFrameElement;
}

async function loaded(): Promise<Window & { loads?: number }> {
	await waitFor(() =>
		expect(
			(frame().contentWindow as (Window & { loads?: number }) | null)?.loads,
		).toBe(1),
	);
	return frame().contentWindow as Window & { loads?: number };
}

function dialog(): HTMLDialogElement {
	const el = frame().closest("dialog");
	if (!el) throw new Error("no dialog");
	return el;
}

describe("InPlaceFullScreen", () => {
	it("goes full screen and back with the same document in the frame", async () => {
		render(<Harness />);
		const page = await loaded();
		const doc = frame().contentDocument;
		const typed = doc?.querySelector("input");
		if (!typed) throw new Error("page not loaded");
		typed.value = "kept";

		for (let i = 0; i < 5; i++) {
			await userEvent.click(screen.getByRole("button", { name: "Expand" }));
			expect(dialog().matches(":modal")).toBe(true);
			await userEvent.click(screen.getByRole("button", { name: "Shrink" }));
			expect(dialog().matches(":modal")).toBe(false);
		}

		expect(frame().contentWindow).toBe(page);
		expect(frame().contentDocument).toBe(doc);
		expect(page.loads).toBe(1);
		expect(doc?.querySelector("input")?.value).toBe("kept");
	});

	it("covers the viewport while full screen", async () => {
		render(<Harness />);
		await userEvent.click(screen.getByRole("button", { name: "Expand" }));

		const box = dialog().getBoundingClientRect();
		expect(box.left).toBe(0);
		expect(box.top).toBe(0);
		expect(box.width).toBe(document.documentElement.clientWidth);
		expect(box.height).toBe(window.innerHeight);
		expect(isOnTop(screen.getByRole("button", { name: "Shrink" }))).toBe(true);
		// Opaque: nothing of the page shows through.
		expect(getComputedStyle(dialog()).backgroundColor).not.toBe(
			"rgba(0, 0, 0, 0)",
		);
	});

	it("holds its place while full screen and comes back to it", async () => {
		render(<Harness />);
		await loaded();
		const after = screen.getByTestId("after");
		const place = dialog().parentElement;
		if (!place) throw new Error("no place");
		const top = after.getBoundingClientRect().top;
		const height = place.getBoundingClientRect().height;
		expect(height).toBeGreaterThan(0);

		await userEvent.click(screen.getByRole("button", { name: "Expand" }));
		expect(after.getBoundingClientRect().top).toBe(top);
		expect(place.getBoundingClientRect().height).toBe(height);

		await userEvent.click(screen.getByRole("button", { name: "Shrink" }));
		expect(after.getBoundingClientRect().top).toBe(top);
		expect(place.getBoundingClientRect().height).toBe(height);
		expect(dialog().getBoundingClientRect().height).toBe(height);
	});

	it("takes no focus inline, and is no dialog there", async () => {
		const view = (card: boolean) => (
			<>
				<input aria-label="Composer" />
				{card && <Harness />}
			</>
		);
		const { rerender } = render(view(false));
		const composer = screen.getByRole("textbox", { name: "Composer" });
		composer.focus();

		// Mounted while the user is typing elsewhere, as a card streams in.
		rerender(view(true));
		await loaded();

		expect(document.activeElement).toBe(composer);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("is a named dialog holding focus while full screen, and hands focus back", async () => {
		render(<Harness />);
		const expand = screen.getByRole("button", { name: "Expand" });
		// By keyboard: WebKit does not focus a button it clicks.
		expand.focus();
		await userEvent.keyboard("{Enter}");

		const full = screen.getByRole("dialog", { name: "The page" });
		expect(document.activeElement).toBe(full);
		expect(screen.getByRole("status")).toHaveTextContent("covered");
		expect(document.body.style.overflow).toBe("hidden");

		// Claimed: a surface below listening on `window` is not closed with it.
		let heard = 0;
		const listener = (e: KeyboardEvent) => {
			if (e.key === "Escape") heard++;
		};
		window.addEventListener("keydown", listener);
		await userEvent.keyboard("{Escape}");
		window.removeEventListener("keydown", listener);
		expect(heard).toBe(0);

		expect(dialog().matches(":modal")).toBe(false);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		await waitFor(() => expect(document.activeElement).toBe(expand));
		expect(screen.getByRole("status")).toHaveTextContent("clear");
		expect(document.body.style.overflow).toBe("");
	});

	it("hands focus back to an opener inside it that stays mounted", async () => {
		render(<Harness />);
		const toggle = screen.getByRole("button", { name: "Expand here" });
		toggle.focus();
		await userEvent.keyboard("{Enter}");
		expect(dialog().matches(":modal")).toBe(true);

		await userEvent.keyboard("{Escape}");

		await waitFor(() => expect(document.activeElement).toBe(toggle));
		expect(toggle).toHaveAccessibleName("Expand here");
	});

	it("tells the caller when the browser closes it", async () => {
		let closed = 0;
		render(<Harness initiallyFull onClose={() => closed++} />);
		expect(dialog().matches(":modal")).toBe(true);

		// What the browser does on Escape it was not allowed to refuse, or on
		// Android's back.
		dialog().close();

		await waitFor(() => expect(closed).toBe(1));
		// Back inline at once, closed — an open dialog would hold a close
		// watcher, which Android Firefox gives the back gesture to instead of
		// going back — but not hidden as a closed dialog is.
		expect(dialog().open).toBe(false);
		expect(isOnTop(screen.getByRole("button", { name: "Expand" }))).toBe(true);
		expect(isOnTop(screen.getByRole("button", { name: "Expand here" }))).toBe(
			true,
		);
		expect(getComputedStyle(dialog()).position).toBe("static");
	});

	// The top layer leaves an inert ancestor's inertness on it: left up, it
	// would be drawn over everything and reached by nothing.
	it("closes when what is around it is made inert", async () => {
		let closed = 0;
		const { container } = render(
			<Harness initiallyFull onClose={() => closed++} />,
		);
		expect(dialog().matches(":modal")).toBe(true);

		container.setAttribute("inert", "");

		await waitFor(() => expect(closed).toBe(1));
		expect(dialog().matches(":modal")).toBe(false);
	});

	it("does not go full screen inside what is already inert", async () => {
		let closed = 0;
		const host = document.createElement("div");
		host.setAttribute("inert", "");
		document.body.append(host);
		try {
			render(<Harness initiallyFull onClose={() => closed++} />, {
				container: host,
			});
			await waitFor(() => expect(closed).toBe(1));
			expect(dialog().matches(":modal")).toBe(false);
		} finally {
			host.remove();
		}
	});

	it("draws a sheet over itself, and lets Escape close only the sheet", async () => {
		render(<Harness initiallyFull />);
		// Its own layer is not something drawn over its content.
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent("covered"),
		);
		expect(screen.getByTestId("shield")).toHaveTextContent("open");
		await userEvent.click(screen.getByRole("button", { name: "Open sheet" }));
		const close = await screen.findByRole("button", { name: "Close" });
		expect(isOnTop(close)).toBe(true);
		expect(screen.getByTestId("shield")).toHaveTextContent("shielded");

		await userEvent.keyboard("{Escape}");

		expect(
			screen.queryByRole("dialog", { name: "Over it" }),
		).not.toBeInTheDocument();
		expect(dialog().matches(":modal")).toBe(true);

		await userEvent.keyboard("{Escape}");
		expect(dialog().matches(":modal")).toBe(false);
	});

	/** Full screen, under a history that records the entries it holds. */
	async function fullScreenWithHistory() {
		const opened: LayerBack[] = [];
		const history: LayerHistory = {
			open(layer) {
				opened.push(layer);
				return () => {
					opened.splice(opened.indexOf(layer), 1);
				};
			},
			unwind: async () => {},
			busy: false,
			settled: async () => {},
		};
		render(
			<LayerHistoryContext value={history}>
				<Harness initiallyFull />
			</LayerHistoryContext>,
		);
		await waitFor(() => expect(opened).toHaveLength(1));
		return opened;
	}

	it("closes on Back", async () => {
		const opened = await fullScreenWithHistory();

		opened[0].onBack();

		await waitFor(() => expect(dialog().matches(":modal")).toBe(false));
		await waitFor(() => expect(opened).toHaveLength(0));
	});

	// Android's back gesture, with the dialog up, is a close request to it
	// rather than a Back: it has to end where Back would, entry and all.
	it("closes on a close request, and gives its entry back", async () => {
		const opened = await fullScreenWithHistory();

		dialog().requestClose();

		await waitFor(() => expect(dialog().matches(":modal")).toBe(false));
		await waitFor(() => expect(opened).toHaveLength(0));
	});

	it("closes when its surface is covered", async () => {
		let closed = 0;
		const view = (covered: boolean) => (
			<CoveredSurface covered={covered}>
				<Harness initiallyFull onClose={() => closed++} />
			</CoveredSurface>
		);
		const { rerender } = render(view(false));
		expect(dialog().matches(":modal")).toBe(true);

		rerender(view(true));

		expect(dialog().matches(":modal")).toBe(false);
		await waitFor(() => expect(closed).toBe(1));
	});

	it("does not go full screen over what already covers its surface", async () => {
		let closed = 0;
		render(
			<CoveredSurface covered>
				<Harness initiallyFull onClose={() => closed++} />
			</CoveredSurface>,
		);

		expect(dialog().matches(":modal")).toBe(false);
		await waitFor(() => expect(closed).toBe(1));
	});

	it("lets the overlays down when it is unmounted while full screen", async () => {
		// A sheet that outlives it: only the dialog's own close tells the
		// overlay root that nothing is under the overlays any more.
		function Outer() {
			const [card, setCard] = useState(true);
			return (
				<>
					{card && (
						<InPlaceFullScreen fullScreen label="Gone" onClose={() => {}}>
							<p>Content</p>
						</InPlaceFullScreen>
					)}
					<Sheet title="Outlives it" onClose={() => {}}>
						<button type="button" onClick={() => setCard(false)}>
							Remove card
						</button>
					</Sheet>
				</>
			);
		}
		render(<Outer />);
		const root = document.querySelector("dialog[data-overlay-root]");
		await waitFor(() => expect(root?.matches(":modal")).toBe(true));

		await userEvent.click(screen.getByRole("button", { name: "Remove card" }));

		expect(screen.queryByText("Content")).not.toBeInTheDocument();
		await waitFor(() => expect(root?.matches(":modal")).toBe(false));
		expect(isOnTop(screen.getByRole("button", { name: "Remove card" }))).toBe(
			true,
		);
		expect(document.body.style.overflow).toBe("hidden");
	});
});
