import {
	ConfirmDialog,
	type LayerHistory,
	LayerHistoryContext,
} from "@pockode/shared";
import {
	createBrowserHistory,
	createRouter,
	RouterContextProvider,
} from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { flushSync } from "react-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { historyTrailFor } from "../lib/historyTrail";
import { layerHistoryFor } from "../lib/layerHistory";
import { overlayToNavigation } from "../lib/navigation";
import { routeTree } from "../router";
import { memoryStorage } from "../test/memoryStorage";
import type { OverlayState, Page } from "../types/overlay";
import { useGoToParent } from "./useGoToParent";

// ← asked for while a confirmation's layer entry is up, or still being gone
// back over — a delete confirmed in its dialog. Only the window's history
// shows the race: a traversal there lands a task later, and a memory history
// (useGoToParent.test.tsx) lands it inside the call.

const cleanups: (() => void)[] = [];
afterEach(() => {
	for (const cleanup of cleanups.splice(0)) cleanup();
	vi.unstubAllGlobals();
});

/** A traversal lands in a task of its own; a layer issues its `go()` within these. */
async function microtasks() {
	for (let i = 0; i < 10; i++) await Promise.resolve();
}

/** Flows whose pinned order did not hold: the case would test another. */
const unpinned: string[] = [];
const pin = (flow: string) => {
	if (!layered()) unpinned.push(flow);
};

/**
 * When the dialog's layer closes, against the ← the delete ends in. React
 * commits a close when it likes; each of these pins one order down.
 */
const FLOWS = {
	// A work's delete closes the dialog and goes up in one handler, and React
	// commits the close after the ← has started back.
	"closes as the ← goes back": async (close: () => void, goUp: () => void) => {
		goUp();
		await microtasks();
		pin("closes as the ← goes back");
		flushSync(close);
	},
	// A schedule's and an agent role's go up with the dialog still up.
	"stays up as it goes up": (_close: () => void, goUp: () => void) => {
		goUp();
	},
	// The dialog's entry is queued to be gone back over, not yet under way.
	"closes just before it goes up": (close: () => void, goUp: () => void) => {
		flushSync(close);
		goUp();
	},
	// The dialog's entry is being gone back over: the item left the store
	// before the reply came, and the dialog went with it.
	"is being gone back over as it goes up": async (
		close: () => void,
		goUp: () => void,
	) => {
		flushSync(close);
		await microtasks();
		pin("is being gone back over as it goes up");
		goUp();
	},
};
type Flow = keyof typeof FLOWS;

// A work's: the schedule's and the agent role's details differ only in the
// parent the URL names, which useGoToParent.test.tsx holds.
const DETAIL: OverlayState = {
	type: "work-detail",
	workId: "w1",
	segment: "current",
};
const LIST: OverlayState = { type: "work-list", segment: "current" };

async function setup(flow: Flow) {
	const history = createBrowserHistory();
	cleanups.push(() => history.destroy());
	const router = createRouter({ routeTree, history });
	// In the app's order (router.tsx).
	const layers = layerHistoryFor(history);
	historyTrailFor(history, memoryStorage());
	const hrefOf = (overlay: OverlayState) =>
		overlay
			? router.buildLocation(overlayToNavigation(overlay, "", null)).href
			: "/";
	for (const overlay of [null, LIST, DETAIL]) {
		history.push(hrefOf(overlay));
		// The router writes a push to the window a microtask late, and only the
		// last of those made in one task.
		await expect.poll(() => location.href.endsWith(hrefOf(overlay))).toBe(true);
	}
	const page: Page = { worktree: "", overlay: DETAIL };

	function Detail() {
		const goToParent = useGoToParent();
		const [confirming, setConfirming] = useState(false);
		const deleted = async () => {
			// The delete's reply.
			await new Promise((resolve) => setTimeout(resolve, 10));
			await FLOWS[flow](
				() => setConfirming(false),
				() => goToParent(page),
			);
		};
		return (
			<>
				<button type="button" onClick={() => setConfirming(true)}>
					Delete
				</button>
				{confirming && (
					<ConfirmDialog
						title="Delete"
						message="Delete it?"
						confirmLabel="Confirm"
						onConfirm={deleted}
						onCancel={() => setConfirming(false)}
					/>
				)}
			</>
		);
	}
	render(
		// biome-ignore lint/suspicious/noExplicitAny: test router uses no app context
		<RouterContextProvider router={router as any}>
			<LayerHistoryContext value={layers}>
				<Detail />
			</LayerHistoryContext>
		</RouterContextProvider>,
	);
	return { hrefOf, layers };
}

const layered = () =>
	((window.history.state as { pockodeLayers?: unknown[] } | null)?.pockodeLayers
		?.length ?? 0) > 0;

/** Where the history has come to rest: no layer moving, nothing else for a while. */
async function resting(layers: LayerHistory) {
	let last = "";
	let still = 0;
	await expect
		.poll(() => {
			const now = `${location.href}|${window.history.length}`;
			still = now === last && !layers.busy ? still + 1 : 0;
			last = now;
			return still >= 5;
		})
		.toBe(true);
}

// WebKit may not have the Navigation API; where it does not, both would be
// the same case.
describe.each(
	"navigation" in window
		? [
				["with the Navigation API", true],
				["without the Navigation API", false],
			]
		: [["without the Navigation API", false]],
)("going up from a delete's confirmation, %s", (_, navigationApi) => {
	it.each(Object.keys(FLOWS) as Flow[])(
		"lands on the list when the dialog %s",
		async (flow) => {
			if (!navigationApi) vi.stubGlobal("navigation", undefined);
			unpinned.length = 0;
			const { hrefOf, layers } = await setup(flow);

			await userEvent.click(screen.getByRole("button", { name: "Delete" }));
			await expect.poll(layered).toBe(true);
			await userEvent.click(screen.getByRole("button", { name: "Confirm" }));

			await resting(layers);
			expect(unpinned).toEqual([]);
			expect(`${location.pathname}${location.search}`).toBe(hrefOf(LIST));
			expect(layered()).toBe(false);
			expect(screen.queryByRole("dialog")).toBeNull();

			// Up, not back: the detail is not on the way back.
			window.history.back();
			await expect.poll(() => location.pathname).toBe("/");
		},
	);
});
