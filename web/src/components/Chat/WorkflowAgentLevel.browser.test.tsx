import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type {
	WorkflowAgentImageResult,
	WorkflowAgentReadParams,
	WorkflowAgentReadResult,
} from "../../lib/rpc/workflowAgent";
import { workflowAgentKey } from "../../lib/transcriptLevels";
import { useWSStore } from "../../lib/wsStore";
import { resetItems, text, tool } from "../../test/chatItemsFixture";
// Served by the test server as a capability path would be.
import shotPath from "../../test/shot-160x90.png?url";
import type { PageItem } from "../../types/chatItems";
import type {
	AssistantMessage,
	WorkflowAgent,
	WorkflowPhase,
} from "../../types/message";
import { SubagentTranscript } from "./SubagentTranscript";
import {
	SubagentTranscriptContext,
	WorkflowRecordsContext,
} from "./subagentTranscriptContext";
import { WorkflowPhaseCard } from "./WorkflowPhaseCard";

// Where the level opens, and that a part landing above moves nothing, are
// measured positions (docs/tool-call-ui.md#where-it-opens-and-older-parts).

const before = useWSStore.getState();
afterEach(() => useWSStore.setState(before, true));
beforeEach(resetItems);

const LABEL = "verify:a-label-far-too-long-for-the-crumb-of-a-phone";
const agentOf = (fields: Partial<WorkflowAgent> = {}): WorkflowAgent => ({
	index: 1,
	label: LABEL,
	state: "done",
	agentId: "a1",
	...fields,
});
const phaseOf = (agent: WorkflowAgent): WorkflowPhase => ({
	launchId: "wf",
	index: 1,
	title: "Verify",
	workflow: "review-changes",
	agents: [agent],
});

/** Paragraphs a few lines tall, each parted from the next by a call. */
const steps = (from: number, to: number): PageItem[] =>
	Array.from({ length: to - from }, (_, i) => [
		text(`Step ${from + i}. ${"lorem ipsum dolor sit amet ".repeat(20)}`),
		tool("Bash", { command: `echo ${from + i}` }),
	]).flat();

async function settle(frames = 4) {
	for (let i = 0; i < frames; i++) {
		await act(
			() => new Promise<void>((done) => requestAnimationFrame(() => done())),
		);
	}
}

async function openLevel(
	agent: WorkflowAgent,
	reply: (params: WorkflowAgentReadParams) => Partial<WorkflowAgentReadResult>,
) {
	const read = vi.fn(
		async (
			params: WorkflowAgentReadParams,
		): Promise<WorkflowAgentReadResult> => ({
			status: "ok",
			record_id: "a1",
			items: [],
			...reply(params),
		}),
	);
	useWSStore.setState({
		status: "connected",
		actions: { ...before.actions, readWorkflowAgent: read },
	});
	const ui = (shown: WorkflowAgent) => {
		const phase = phaseOf(shown);
		const message: AssistantMessage = {
			id: "m",
			role: "assistant",
			status: "complete",
			createdAt: new Date(0),
			parts: [{ type: "workflow_phase", id: "p", phase }],
		};
		return (
			<div className="relative" style={{ height: 500, width: 360 }}>
				<SubagentTranscript
					messages={[message]}
					path={[workflowAgentKey(phase, shown)]}
					onPathChange={vi.fn()}
					escapeHeld={false}
					partProps={{ sessionId: "s1" }}
				/>
			</div>
		);
	};
	const queryClient = new QueryClient();
	const { rerender } = render(ui(agent), {
		wrapper: ({ children }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		),
	});
	await settle();
	const scroller = document.querySelector<HTMLElement>("[data-subagent-level]");
	if (!scroller) throw new Error("no level drawn");
	return {
		read,
		scroller,
		update: async (next: WorkflowAgent) => {
			rerender(ui(next));
			await settle();
		},
		belowView: () =>
			scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop,
		topOf: (content: string | RegExp) =>
			screen.getByText(content).getBoundingClientRect().top -
			scroller.getBoundingClientRect().top,
	};
}

it("opens an ended agent on how it ended, and holds the view as older work lands above", async () => {
	const newest = steps(20, 40);
	const { read, scroller, belowView, topOf } = await openLevel(
		agentOf(),
		({ before: cursor }) =>
			cursor === undefined
				? {
						ended: true,
						items: [...newest, text("The last words.")],
						has_more: true,
						before: 5,
						after: 10,
					}
				: {
						// Before every item already there.
						items: steps(0, 20).map((item) => ({
							...item,
							id: (item.id ?? 0) - 1e6,
						})),
						before: 0,
						prompt: "Check web.",
					},
	);
	expect(belowView()).toBeLessThanOrEqual(1);
	expect(topOf("The last words.")).toBeGreaterThan(0);
	expect(read).toHaveBeenCalledTimes(1);

	// To where the older part is asked for; it lands with the reader mid-way.
	await act(async () => {
		scroller.scrollTop = 300;
	});
	const at = topOf(/^Step 21\./);
	await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(2));
	await settle();
	expect(screen.getByText("Check web.")).toBeInTheDocument();
	expect(topOf(/^Step 21\./)).toBeCloseTo(at, 0);
});

it("follows a running agent, and goes to its ending once that is all there", async () => {
	let ended = false;
	const items = steps(0, 10);
	const last = text("The last words.");
	const { update, belowView, topOf } = await openLevel(
		agentOf({ state: "running" }),
		({ after }) =>
			after === undefined
				? { items, after: 10 }
				: ended
					? { ended: true, items: [last], after: 20 }
					: { after: 10 },
	);
	expect(belowView()).toBeLessThanOrEqual(1);

	ended = true;
	await update(agentOf());
	await screen.findByText("Report", undefined, { timeout: 3000 });
	await settle();
	expect(topOf("Report")).toBeGreaterThanOrEqual(0);
	expect(screen.getAllByText("The last words.")).toHaveLength(1);
});

it.each([
	["its own shape", { width: 160, height: 90 }],
	["a sliver", { width: 20, height: 400 }],
	["no known shape", {}],
])(
	"opens an image of %s in the box it waited in, and gives the focus back",
	async (_, size) => {
		const { scroller } = await openLevel(agentOf(), () => ({
			ended: true,
			after: 10,
			items: [
				tool(
					"Bash",
					{},
					{
						result: {
							contents: [
								{
									type: "file",
									file: {
										mime: "image/png",
										size: 2048,
										omitted: "not_loaded",
										record_image: "7-0",
										...size,
									},
								},
							],
						},
					},
				),
				text("The last words."),
			],
		}));
		let answer: (result: WorkflowAgentImageResult) => void = () => {};
		const loadWorkflowAgentImage = vi.fn(
			() =>
				new Promise<WorkflowAgentImageResult>((resolve) => {
					answer = resolve;
				}),
		);
		const { actions } = useWSStore.getState();
		useWSStore.setState({ actions: { ...actions, loadWorkflowAgentImage } });

		const unopened = screen.getByRole("button", { name: /not loaded$/ });
		const box = unopened.getBoundingClientRect();
		const scrolled = scroller.scrollHeight;
		expect(box.width).toBeGreaterThanOrEqual(96);
		expect(unopened.scrollWidth).toBeLessThanOrEqual(unopened.clientWidth);

		await act(async () => {
			unopened.focus();
			unopened.click();
		});
		await screen.findByRole("dialog", { name: "PNG image" });
		const loading = screen.getByRole("button", {
			name: /loading$/,
			hidden: true,
		});
		expect(loading.getBoundingClientRect()).toEqual(box);

		// Closed early, the load goes on, and the viewer stays closed.
		await act(async () => {
			screen.getByRole("button", { name: "Close" }).click();
		});
		await vi.waitFor(() => expect(loading).toHaveFocus());
		await act(async () =>
			answer({
				status: "ok",
				attachment_id: "abc",
				file: {
					name: "abc",
					type: "file",
					path: "abc",
					size: 2048,
					mime: "image/png",
					content: "",
					encoding: "http",
					raw_path: shotPath,
				},
			}),
		);
		const opened = await screen.findByRole("button", {
			name: "View PNG image",
		});
		await vi.waitFor(() => expect(opened).toBeEnabled());
		expect(opened.getBoundingClientRect()).toEqual(box);
		expect(scroller.scrollHeight).toBe(scrolled);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(opened.parentElement).toHaveFocus();

		await act(async () => {
			opened.focus();
			opened.click();
		});
		await screen.findByRole("button", { name: /^Zoom:/ });
		await act(async () => {
			screen.getByRole("button", { name: "Close" }).click();
		});
		await vi.waitFor(() => expect(opened).toHaveFocus());
		expect(loadWorkflowAgentImage).toHaveBeenCalledTimes(1);
	},
);

it("unfolds a name cut in the path", async () => {
	await openLevel(agentOf(), () => ({ ended: true, after: 10 }));
	const show = screen.getByRole("button", { name: "Show full name" });
	expect(show).toHaveAttribute("aria-expanded", "false");
	await act(async () => show.click());
	const full = document.getElementById(
		show.getAttribute("aria-controls") ?? "",
	);
	expect(full).toHaveTextContent(LABEL);
	expect(full?.scrollWidth).toBe(full?.clientWidth);
});

it("draws a row that opens as tall as one that does not", () => {
	const card = (readable: boolean) => (
		<WorkflowRecordsContext value={readable}>
			<SubagentTranscriptContext value={vi.fn()}>
				<WorkflowPhaseCard phase={phaseOf(agentOf({ toolUses: 3 }))} />
			</SubagentTranscriptContext>
		</WorkflowRecordsContext>
	);
	const { container, rerender } = render(card(false));
	const text = container.getBoundingClientRect().height;
	rerender(card(true));
	expect(screen.getByRole("button")).toBeInTheDocument();
	expect(container.getBoundingClientRect().height).toBe(text);
	expect(
		screen.getByRole("button").getBoundingClientRect().height,
	).toBeGreaterThanOrEqual(44);
});
