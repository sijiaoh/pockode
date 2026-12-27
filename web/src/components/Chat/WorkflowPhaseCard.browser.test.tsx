import { act, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { streamUpdates } from "../../test/chatHistoryServer";
import {
	msg,
	page,
	resetItems,
	text,
	tool,
	turn,
	workflowPhase,
} from "../../test/chatItemsFixture";
import { renderTranscript } from "../../test/transcriptFixture";
import type * as Wire from "../../types/wire.generated";

vi.mock("../../lib/wsStore", async (importOriginal) =>
	(await import("../../test/chatHistoryServer")).stubChatHistoryRpc(
		await importOriginal<typeof import("../../lib/wsStore")>(),
	),
);

const LAUNCH = "tu-wf";

const agents = (
	count: number,
	fields: (index: number) => Partial<Wire.WorkflowAgent> = () => ({}),
): Wire.WorkflowAgent[] =>
	Array.from({ length: count }, (_, i) => ({
		index: i + 1,
		label: `agent-${i + 1}`,
		phase: 1,
		...fields(i + 1),
	}));

/** A run with a phase of twenty at the end of a transcript taller than its view. */
async function openRun() {
	// A row's mono words, in WebKit, are a fraction of a pixel taller until their
	// face has loaded, which it is asked to only once they are drawn.
	await Promise.all(Array.from(document.fonts, (face) => face.load()));
	resetItems();
	const rendered = await renderTranscript({
		pages: [
			page([
				turn(
					{ ended: false },
					msg("go"),
					text("before\n\n".repeat(30)),
					tool("Workflow", {}, { tool_use_id: LAUNCH, status: "background" }),
					workflowPhase(LAUNCH, {
						phase: 1,
						title: "Verify",
						agents: agents(20),
					}),
				),
			]),
		],
		width: 360,
		height: 600,
	});
	const progress = async (list: Wire.WorkflowAgent[]) => {
		await act(async () => {
			streamUpdates([
				{
					type: "delta",
					tool: { tool_use_id: LAUNCH, workflow_progress: { agents: list } },
				},
			]);
		});
		await rendered.settle();
	};
	const card = () =>
		screen.getByRole("group", { name: "Verify, review-changes workflow" });
	const viewTop = (el: Element) =>
		el.getBoundingClientRect().top -
		rendered.scroller.getBoundingClientRect().top;
	return { ...rendered, progress, card, viewTop };
}

// docs/tool-call-ui.md#holding-the-transcript-still
it("keeps its height whatever its agents do, and its rows two lines", async () => {
	const { progress, card } = await openRun();
	const height = card().getBoundingClientRect().height;
	const heights = async (
		fields: (i: number) => Partial<Wire.WorkflowAgent>,
	) => {
		await progress(agents(20, fields));
		for (const row of card().querySelectorAll("li > div")) {
			expect(row.getBoundingClientRect().height).toBe(44);
		}
		return card().getBoundingClientRect().height;
	};
	expect(await heights(() => ({ state: "queued" }))).toBe(height);
	expect(
		await heights((i) => ({
			state: i < 9 ? "running" : "queued",
			tool_uses: 5,
			tool_name: i % 2 ? "Bash" : undefined,
			tool_summary:
				i % 2 ? "go test ./relay/... -run TestReconnect" : undefined,
		})),
	).toBe(height);
	expect(
		await heights((i) => ({
			state: i % 2 ? "failed" : "done",
			error: "A long reason that cannot fit on the line of a phone at all",
		})),
	).toBe(height);
});

it("unfolds under its header for a reader at the end, and folds back to it", async () => {
	const { progress, card, viewTop, scrollTo, scroller, settle } =
		await openRun();
	await progress(agents(20, () => ({ state: "queued" })));
	const at = viewTop(card());
	await act(async () => {
		screen.getByRole("button", { name: /^Show 15 more agents/ }).click();
	});
	await settle();
	expect(card().querySelectorAll("li")).toHaveLength(20);
	expect(viewTop(card())).toBeCloseTo(at, 0);

	await scrollTo(scroller.scrollHeight);
	expect(viewTop(card())).toBeLessThan(0);
	await act(async () => {
		screen.getByRole("button", { name: "Show fewer" }).click();
	});
	await settle();
	expect(card().querySelectorAll("li")).toHaveLength(5);
	expect(viewTop(card())).toBeGreaterThanOrEqual(-1);
});
