import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
	WorkflowAgentImageResult,
	WorkflowAgentReadResult,
} from "../../lib/rpc/workflowAgent";
import { workflowAgentKey } from "../../lib/transcriptLevels";
import { useWSStore } from "../../lib/wsStore";
import { resetItems, text, tool, warning } from "../../test/chatItemsFixture";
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

const read = vi.fn<(params: object) => Promise<WorkflowAgentReadResult>>();
const loadImage =
	vi.fn<(params: object) => Promise<WorkflowAgentImageResult>>();
const before = useWSStore.getState();

beforeEach(() => {
	resetItems();
	read.mockReset();
	loadImage.mockReset();
	useWSStore.setState({
		status: "connected",
		actions: {
			...before.actions,
			readWorkflowAgent: read,
			loadWorkflowAgentImage: loadImage,
		},
	});
});
afterEach(() => useWSStore.setState(before, true));

const part = (
	fields: Partial<WorkflowAgentReadResult> = {},
): WorkflowAgentReadResult => ({
	status: "ok",
	record_id: "a1",
	items: [],
	after: 10,
	ended: true,
	...fields,
});

const agentOf = (fields: Partial<WorkflowAgent> = {}): WorkflowAgent => ({
	index: 1,
	label: "verify:web",
	state: "done",
	agentId: "a1",
	...fields,
});
const phaseOf = (...agents: WorkflowAgent[]): WorkflowPhase => ({
	launchId: "wf",
	index: 1,
	title: "Verify",
	workflow: "review-changes",
	agents,
});

/** A phase card and, over it, the layer its rows open, as the chat has them. */
function renderCard(
	agents: WorkflowAgent[],
	{ readable = true, open = false } = {},
) {
	const queryClient = new QueryClient();
	function Harness({ phase }: { phase: WorkflowPhase }) {
		const [path, setPath] = useState<string[]>(
			open ? [workflowAgentKey(phase, phase.agents[0])] : [],
		);
		const message: AssistantMessage = {
			id: "m",
			role: "assistant",
			status: "complete",
			createdAt: new Date(0),
			parts: [{ type: "workflow_phase", id: "p", phase }],
		};
		return (
			<QueryClientProvider client={queryClient}>
				<WorkflowRecordsContext value={readable}>
					<SubagentTranscriptContext value={(id) => setPath([id])}>
						<WorkflowPhaseCard phase={phase} />
					</SubagentTranscriptContext>
					{path.length > 0 && (
						<SubagentTranscript
							messages={[message]}
							path={path}
							onPathChange={setPath}
							escapeHeld={false}
							partProps={{ sessionId: "s1" }}
						/>
					)}
				</WorkflowRecordsContext>
			</QueryClientProvider>
		);
	}
	const { rerender } = render(<Harness phase={phaseOf(...agents)} />);
	return (...next: WorkflowAgent[]) =>
		rerender(<Harness phase={phaseOf(...next)} />);
}

const openLevel = (fields: Partial<WorkflowAgent> = {}) =>
	renderCard([agentOf(fields)], { open: true });

describe("a phase card's rows", () => {
	it("open the agent's work, read only once pressed", async () => {
		const user = userEvent.setup();
		read.mockResolvedValue(
			part({ prompt: "Check web.", items: [text("Found nothing.")] }),
		);
		renderCard([agentOf()]);
		expect(read).not.toHaveBeenCalled();

		await user.click(screen.getByRole("button", { name: /verify:web/ }));
		expect(await screen.findByText("Check web.")).toBeInTheDocument();
		expect(read).toHaveBeenCalledWith({
			session_id: "s1",
			tool_use_id: "wf",
			index: 1,
		});
		const path = screen.getByRole("navigation", { name: "Subagent path" });
		expect(path).toHaveTextContent("Chatverify:web");
	});

	it("are only text for an agent with nothing to open, or one that cannot be read here", () => {
		renderCard([
			agentOf({ index: 1, state: "queued", agentId: undefined }),
			agentOf({ index: 2, agentId: undefined }),
		]);
		expect(screen.queryByRole("button")).not.toBeInTheDocument();
	});

	it("are only text in a view of another worktree's session", () => {
		renderCard([agentOf(), agentOf({ index: 2 })], { readable: false });
		expect(screen.queryByRole("button")).not.toBeInTheDocument();
	});
});

describe("how a workflow agent ended", () => {
	/** The transcript alone: the card's row and the header name the error too. */
	const transcript = () =>
		within(screen.getByRole("region", { name: /work$/ }));

	it("is its last words as a report, not drawn twice", async () => {
		read.mockResolvedValue(
			part({
				items: [tool("Bash", { command: "go test" }), text("All good.")],
			}),
		);
		openLevel({ totalTokens: 45600, attempt: 2 });
		expect(await screen.findByText("Report")).toBeInTheDocument();
		expect(screen.getAllByText("All good.")).toHaveLength(1);
		expect(
			screen.getByText(/ · attempt 2 · 45\.6K tokens$/),
		).toBeInTheDocument();
	});

	it.each<[string, Partial<WorkflowAgent>, string]>([
		["a failure in full", { state: "failed", error: "one\ntwo" }, "Error"],
		[
			"a failure without a reason",
			{ state: "failed" },
			"The agent failed without saying why.",
		],
		[
			"being cut short",
			{ state: "interrupted", endedWithRun: "stopped" },
			"Stopped with the workflow.",
		],
		[
			"a reused result",
			{ cached: true },
			"Reused from an earlier run. This is the work it did then.",
		],
		["saying nothing", {}, "The agent finished without reporting anything."],
	])("is %s", async (_, fields, says) => {
		read.mockResolvedValue(part());
		openLevel(fields);
		expect(await screen.findByText(says)).toBeInTheDocument();
	});

	it("is an error said once, the record's last words being the same", async () => {
		read.mockResolvedValue(
			part({ items: [text("Looking."), warning("Too long.")] }),
		);
		openLevel({ state: "failed", error: "Too long." });
		expect(await screen.findByText("Error")).toBeInTheDocument();
		expect(transcript().getAllByText(/Too long\./)).toHaveLength(1);
		expect(screen.getByText("Looking.")).toBeInTheDocument();
	});

	it("is an error said beside the warning when the end was not read", async () => {
		read.mockResolvedValueOnce(
			part({ ended: false, items: [warning("Too long.")] }),
		);
		const update = openLevel({ state: "running" });
		expect(await transcript().findByText(/Too long\./)).toBeInTheDocument();
		read.mockResolvedValue(part({ status: "gone" }));
		update(agentOf({ state: "failed", error: "Too long." }));
		expect(await screen.findByText("Error")).toBeInTheDocument();
		expect(transcript().getAllByText(/Too long\./)).toHaveLength(2);
	});

	it("is an error without the record", async () => {
		read.mockResolvedValue(part({ status: "gone" }));
		openLevel({ state: "failed", error: "Too long." });
		expect(await screen.findByText("Error")).toBeInTheDocument();
		expect(transcript().getByText("Too long.")).toBeInTheDocument();
	});

	it("is not said while the agent runs", async () => {
		read.mockResolvedValue(part({ ended: false, items: [text("Looking.")] }));
		openLevel({ state: "running" });
		expect(await screen.findByText("Looking.")).toBeInTheDocument();
		expect(screen.queryByText("Report")).not.toBeInTheDocument();
	});
});

describe("a record that cannot be shown", () => {
	it.each([
		["gone", "This agent's record is no longer here"],
		["none", "This agent's record can't be found"],
		["empty", "This agent's record is empty"],
		["unknown_format", "This agent's record could not be read"],
	] as const)(
		"says why when %s, with what Pockode kept",
		async (status, headline) => {
			read.mockResolvedValue(part({ status }));
			openLevel({ resultPreview: "All goo" });
			expect(await screen.findByText(headline)).toBeInTheDocument();
			expect(screen.getByText("Result preview")).toBeInTheDocument();
			expect(screen.getByText("All goo")).toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Retry" }),
			).not.toBeInTheDocument();
		},
	);

	it("is read again on Retry", async () => {
		const user = userEvent.setup();
		read.mockResolvedValueOnce(
			part({ status: "unreadable", reason: "permission denied" }),
		);
		openLevel();
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("permission denied");

		read.mockResolvedValueOnce(part({ items: [text("All good.")] }));
		await user.click(within(alert).getByRole("button", { name: "Retry" }));
		expect(await screen.findByText("All good.")).toBeInTheDocument();
	});

	it("is read again when the connection is back", async () => {
		useWSStore.setState({ status: "disconnected" });
		openLevel();
		expect(await screen.findByText("Not connected")).toBeInTheDocument();
		expect(read).not.toHaveBeenCalled();

		read.mockResolvedValue(part({ items: [text("All good.")] }));
		act(() => useWSStore.setState({ status: "connected" }));
		expect(await screen.findByText("All good.")).toBeInTheDocument();
	});
});

it("leaves the first try's work up until the reader goes over to the next", async () => {
	const user = userEvent.setup();
	read.mockResolvedValue(part({ ended: false, items: [text("First try.")] }));
	const update = openLevel({ state: "running" });
	expect(await screen.findByText("First try.")).toBeInTheDocument();

	update(agentOf({ state: "running", agentId: "a2", attempt: 2 }));
	expect(
		await screen.findByText("Attempt 2 has a record of its own."),
	).toBeInTheDocument();
	expect(screen.getByText("First try.")).toBeInTheDocument();

	read.mockResolvedValue(
		part({ record_id: "a2", ended: false, items: [text("Second try.")] }),
	);
	await user.click(screen.getByRole("button", { name: "Show attempt 2" }));
	expect(await screen.findByText("Second try.")).toBeInTheDocument();
	expect(screen.queryByText("First try.")).not.toBeInTheDocument();
});

describe("an image in the record", () => {
	const shot = (name: string) => ({
		type: "file" as const,
		file: {
			mime: "image/jpeg",
			size: 421_888,
			omitted: "not_loaded" as const,
			record_image: name,
		},
	});
	const UNOPENED = "View image, JPEG, 412 KB, not loaded";
	const openWithImages = async () => {
		read.mockResolvedValue(
			part({
				items: [
					tool(
						"Bash",
						{},
						{ result: { contents: [shot("7-0"), shot("7-1")] } },
					),
				],
			}),
		);
		openLevel();
		return screen.findAllByRole("button", { name: UNOPENED });
	};

	it("is fetched when pressed, alone, with the viewer up meanwhile", async () => {
		const user = userEvent.setup();
		let answer: (result: WorkflowAgentImageResult) => void = () => {};
		loadImage.mockReturnValue(
			new Promise((resolve) => {
				answer = resolve;
			}),
		);
		const [first] = await openWithImages();
		expect(loadImage).not.toHaveBeenCalled();

		await user.click(first);
		const viewer = await screen.findByRole("dialog", { name: "JPEG image" });
		expect(within(viewer).getByRole("button", { name: "Save" })).toBeDisabled();
		expect(loadImage.mock.calls).toEqual([
			[
				{
					session_id: "s1",
					tool_use_id: "wf",
					index: 1,
					record_id: "a1",
					image: "7-0",
				},
			],
		]);

		await act(async () =>
			answer({
				status: "ok",
				attachment_id: "abc",
				file: {
					name: "abc",
					type: "file",
					path: "abc",
					size: 421_888,
					mime: "image/jpeg",
					content: "",
					encoding: "http",
					raw_path: "/api/raw/store/abc",
				},
			}),
		);
		expect(
			await within(viewer).findByRole("img", { name: "JPEG image" }),
		).toHaveAttribute("src", expect.stringContaining("/api/raw/store/abc"));
		expect(screen.getAllByLabelText(UNOPENED)).toHaveLength(1);
	});

	it("that failed to load says why, and is loaded in place on Retry", async () => {
		const user = userEvent.setup();
		loadImage.mockRejectedValueOnce(new Error("Not connected"));
		const [first] = await openWithImages();
		await user.click(first);
		const viewer = await screen.findByRole("dialog", { name: "JPEG image" });
		expect(
			await within(viewer).findByText("Not connected"),
		).toBeInTheDocument();
		await user.click(within(viewer).getByRole("button", { name: "Close" }));

		loadImage.mockReturnValueOnce(new Promise(() => {}));
		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(
			await screen.findByRole("button", {
				name: "View image, JPEG, 412 KB, loading",
			}),
		).toBeInTheDocument();
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("of a record that is gone cannot be tried again", async () => {
		const user = userEvent.setup();
		loadImage.mockResolvedValue({ status: "gone" });
		const [first] = await openWithImages();
		await user.click(first);
		expect(
			await screen.findByText("Record no longer here"),
		).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Retry" }),
		).not.toBeInTheDocument();
	});
});
