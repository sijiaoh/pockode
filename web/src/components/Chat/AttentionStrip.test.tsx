import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useWorkStore } from "../../lib/workStore";
import type {
	ContentPart,
	Message,
	PermissionStatus,
	SessionTurn,
	ToolRunStatus,
	TurnBlocker,
	WatchedStory,
	WorkflowAgent,
} from "../../types/message";
import AttentionStrip, { type PermissionEntry } from "./AttentionStrip";
import { ARM_MS } from "./SendStopSlot";

function turn(
	phase: SessionTurn["phase"],
	blockers?: TurnBlocker[],
): SessionTurn {
	return {
		phase,
		open: phase !== "idle",
		since: "2026-01-02T14:02:00Z",
		blockers,
	};
}

const permission: TurnBlocker = {
	kind: "permission",
	request_id: "p1",
	raised_at: "2026-01-02T14:02:00Z",
};
const background: TurnBlocker = {
	kind: "background",
	raised_at: "2026-01-02T14:02:00Z",
};

function unanswered(n: number) {
	return Array.from({ length: n }, (_, i) => ({
		request_id: `u${i}`,
		header: "Database",
		question: "Which database should I use?",
		options: [],
		multi_select: false,
		asked_at: "2026-01-02T14:02:00Z",
	}));
}

describe("AttentionStrip", () => {
	it.each<[SessionTurn["phase"], TurnBlocker[] | undefined]>([
		["idle", undefined],
		["running", undefined],
	])("says nothing while the turn is %s", (phase, blockers) => {
		const { container } = render(
			<AttentionStrip turn={turn(phase, blockers)} onJumpToRequest={vi.fn()} />,
		);
		expect(container).toBeEmptyDOMElement();
	});

	it("jumps to the permission request holding the turn up", async () => {
		const user = userEvent.setup();
		const onJump = vi.fn();
		render(
			<AttentionStrip
				turn={turn("blocked", [permission])}
				onJumpToRequest={onJump}
			/>,
		);

		expect(
			screen.getByText(/Waiting for your permission\./),
		).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Jump to request" }));
		expect(onJump).toHaveBeenCalledWith("p1");
	});

	// Permission outranks background — the same precedence the activity derivation
	// uses, and for the same reason: one of them has something to press.
	it("speaks for the permission when a background wait is live too", async () => {
		const user = userEvent.setup();
		const onJump = vi.fn();
		render(
			<AttentionStrip
				turn={turn("blocked", [background, permission])}
				onJumpToRequest={onJump}
			/>,
		);

		expect(
			screen.getByText(/Waiting for your permission\./),
		).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Jump to request" }));
		expect(onJump).toHaveBeenCalledWith("p1");
	});

	// The two things a user who has waited an hour needs told before they reach
	// for Stop.
	it("explains a background wait on request", async () => {
		const user = userEvent.setup();
		render(
			<AttentionStrip
				turn={turn("blocked", [background])}
				onJumpToRequest={vi.fn()}
			/>,
		);

		expect(
			screen.getByText(/nothing to answer/, { exact: false }),
		).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Details" }));

		const detail = screen.getByText(/resumes on its own/, { exact: false });
		expect(detail).toHaveTextContent(
			"Stopping ends the turn and loses the tasks.",
		);
		// Stated as a time, never as a countdown to a lease the user cannot change.
		expect(detail.textContent).toMatch(/since \d{2}:\d{2}\./);
	});

	it("drops the clock rather than showing an unreadable one", async () => {
		const user = userEvent.setup();
		render(
			<AttentionStrip
				turn={{ ...turn("blocked", [background]), since: "not a time" }}
				onJumpToRequest={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Details" }));

		const detail = screen.getByText(/resumes on its own/, { exact: false });
		expect(detail.textContent).toMatch(/^Waiting on background tasks\. /);
	});

	// docs/turn-progress-ui.md#45-naming-what-a-background-wait-waits-on
	describe("naming what a background wait waits on", () => {
		const task = (
			id: string,
			status: ToolRunStatus,
			input: unknown = { command: "npm run build" },
			name = "Bash",
		): ContentPart => ({
			type: "tool_call",
			id: `part-${id}`,
			tool: { id, name, input, status },
		});
		const transcript = (parts: ContentPart[]): Message[] => [
			{
				id: "m",
				role: "assistant",
				parts,
				status: "streaming",
				createdAt: new Date(),
			},
		];
		const strip = (
			messages: Message[],
			props: Partial<ComponentProps<typeof AttentionStrip>> = {},
		) => (
			<AttentionStrip
				turn={turn("blocked", [background])}
				onJumpToRequest={vi.fn()}
				messages={messages}
				{...props}
			/>
		);

		it("names the one task, worded as its row", () => {
			render(
				strip(
					transcript([
						task(
							"a",
							"background",
							{
								description: "Find retry handling",
								subagent_type: "Explore",
							},
							"Agent",
						),
					]),
				),
			);
			expect(screen.getByText("Waiting on").parentElement).toHaveTextContent(
				"Waiting onExploreFind retry handling· nothing to answer.",
			);
		});

		it("counts several", () => {
			render(
				strip(transcript([task("a", "background"), task("b", "background")])),
			);
			expect(
				screen.getByText("Waiting on 2 background tasks · nothing to answer."),
			).toBeInTheDocument();
		});

		// On a page not loaded, or nothing in background at all.
		it("keeps the unnamed copy when no task is loaded", () => {
			render(strip(transcript([task("a", "success")])));
			expect(
				screen.getByText("Waiting on a background task — nothing to answer."),
			).toBeInTheDocument();
		});

		it("lists the tasks in Details, each a way to its row", async () => {
			const user = userEvent.setup();
			const onJumpToCall = vi.fn();
			render(
				strip(
					transcript([
						task(
							"a",
							"background",
							{
								description: "Find retry handling",
								subagent_type: "Explore",
							},
							"Agent",
						),
						task("b", "background"),
					]),
					{ onJumpToCall },
				),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));
			const list = screen.getByRole("list", { name: "Background tasks" });
			const items = within(list).getAllByRole("button");
			expect(items).toHaveLength(2);
			// Named from its visible words first, not from its status glyph.
			expect(items[0]).toHaveAccessibleName(
				"Explore, Find retry handling, running in the background, go to its row",
			);
			await user.click(items[1]);
			expect(onJumpToCall).toHaveBeenCalledWith("b");
		});

		// As the agents panel's entries do (docs/turn-progress-ui.md#43-the-agents).
		it("opens a subagent with work to show as its transcript", async () => {
			const user = userEvent.setup();
			const onJumpToCall = vi.fn();
			const onOpenTranscript = vi.fn();
			const subagent = task(
				"a",
				"background",
				{ description: "Find retry handling", subagent_type: "Explore" },
				"Agent",
			);
			render(
				strip(
					transcript([
						{
							...subagent,
							...(subagent.type === "tool_call" && {
								tool: {
									...subagent.tool,
									children: [{ type: "text", id: "c", content: "Reading." }],
								},
							}),
						},
					]),
					{ onJumpToCall, onOpenTranscript },
				),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));
			const item = within(
				screen.getByRole("list", { name: "Background tasks" }),
			).getByRole("button");
			expect(item).toHaveAccessibleName(
				"Explore, Find retry handling, running in the background, open its transcript",
			);
			await user.click(item);
			expect(onOpenTranscript).toHaveBeenCalledWith("a", item);
			expect(onJumpToCall).not.toHaveBeenCalled();
		});

		it("stands the jump down while the answer panel is sending", async () => {
			const user = userEvent.setup();
			render(
				strip(transcript([task("a", "background")]), {
					onJumpToCall: vi.fn(),
					jumpDisabled: true,
				}),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));
			expect(
				within(
					screen.getByRole("list", { name: "Background tasks" }),
				).getByRole("button"),
			).toBeDisabled();
		});

		it("adds a task that goes to the background while Details is open", async () => {
			const user = userEvent.setup();
			const { rerender } = render(strip(transcript([task("a", "background")])));
			await user.click(screen.getByRole("button", { name: "Details" }));
			rerender(
				strip(transcript([task("a", "background"), task("b", "background")])),
			);
			rerender(
				strip(transcript([task("a", "background"), task("b", "success")])),
			);
			expect(
				within(
					screen.getByRole("list", { name: "Background tasks" }),
				).getAllByRole("button"),
			).toHaveLength(2);
		});

		// Nothing moves under a press; the line counts live tasks only.
		it("keeps a task that settles while Details is open", async () => {
			const user = userEvent.setup();
			const { rerender } = render(
				strip(transcript([task("a", "background"), task("b", "background")])),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));

			rerender(
				strip(transcript([task("a", "success"), task("b", "background")])),
			);
			expect(
				within(
					screen.getByRole("list", { name: "Background tasks" }),
				).getAllByRole("button"),
			).toHaveLength(2);
			expect(screen.getByText("Waiting on").parentElement).toHaveTextContent(
				"Waiting onBashnpm run build· nothing to answer.",
			);

			await user.click(screen.getByRole("button", { name: "Details" }));
			await user.click(screen.getByRole("button", { name: "Details" }));
			expect(
				within(
					screen.getByRole("list", { name: "Background tasks" }),
				).getAllByRole("button"),
			).toHaveLength(1);
		});
	});

	// docs/tool-call-ui.md#the-strip
	describe("waiting on a workflow", () => {
		const launch = (status: ToolRunStatus, id = "wf"): ContentPart => ({
			type: "tool_call",
			id: `part-${id}`,
			tool: {
				id,
				name: "Workflow",
				input: { script: "…" },
				status,
				workflow: { name: "review-changes", description: "Review the diff" },
			},
		});
		const phase = (
			index: number,
			title: string | undefined,
			states: WorkflowAgent["state"][],
			launchId = "wf",
		): ContentPart => ({
			type: "workflow_phase",
			id: `part-${launchId}-${index}`,
			phase: {
				launchId,
				index,
				...(title ? { title } : {}),
				workflow: "review-changes",
				agents: states.map((state, i) => ({
					index: index * 100 + i,
					label: `${title}:${i}`,
					state,
				})),
			},
		});
		const strip = (
			parts: ContentPart[],
			props: Partial<ComponentProps<typeof AttentionStrip>> = {},
		) => (
			<AttentionStrip
				turn={turn("blocked", [background])}
				onJumpToRequest={vi.fn()}
				messages={[
					{
						id: "m",
						role: "assistant",
						parts,
						status: "streaming",
						createdAt: new Date(),
					},
				]}
				{...props}
			/>
		);
		const statement = () =>
			screen.getByText("Waiting on").parentElement?.parentElement;
		const listed = () =>
			within(screen.getByRole("list", { name: "Background tasks" }))
				.getAllByRole("button")
				.map((button) => button.getAttribute("aria-label"));

		it("names the workflow alone before its first agent, then how far its newest unfinished phase is", () => {
			const { rerender } = render(strip([launch("background")]));
			expect(statement()).toHaveTextContent(
				/^Waiting onreview-changes· nothing to answer\.$/,
			);
			const scan = phase(1, "Scan", ["running", "queued"]);
			const verify = phase(2, "Verify", ["done", "failed", "running"]);
			rerender(strip([launch("background"), scan, verify]));
			expect(statement()).toHaveTextContent("review-changes·Verify2/3");
			rerender(
				strip([launch("background"), scan, phase(2, "Verify", ["done"])]),
			);
			expect(statement()).toHaveTextContent("review-changes·Scan0/2");
			rerender(
				strip([launch("background"), phase(0, undefined, ["done", "running"])]),
			);
			expect(statement()).toHaveTextContent("review-changes·1/2");
		});

		it("counts a workflow as one task beside other background work", () => {
			render(
				strip([
					launch("background"),
					phase(1, "Scan", ["running", "running"]),
					launch("background", "other"),
				]),
			);
			expect(
				screen.getByText("Waiting on 2 background tasks · nothing to answer."),
			).toBeInTheDocument();
		});

		it("lists each workflow's running agents under it, and goes to their phase", async () => {
			const user = userEvent.setup();
			const onJumpToPhase = vi.fn();
			render(
				strip(
					[
						launch("background"),
						launch("background", "wf2"),
						phase(1, "Scan", ["running", "queued", "done"]),
						phase(1, "Verify", Array(7).fill("running"), "wf2"),
					],
					{ onJumpToCall: vi.fn(), onJumpToPhase },
				),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));
			const row =
				"Workflow, review-changes · Review the diff, running in the background, go to its row";
			expect(listed()).toEqual([
				row,
				"Scan:0, Scan, running, go to its phase",
				row,
				...[0, 1, 2, 3, 4].map(
					(i) => `Verify:${i}, Verify, running, go to its phase`,
				),
				"2 more running, Verify · review-changes, go to its phase",
			]);
			await user.click(screen.getByRole("button", { name: /^Scan:0/ }));
			expect(onJumpToPhase).toHaveBeenLastCalledWith({
				phaseKey: "wf:1",
				agent: 100,
			});
			await user.click(screen.getByRole("button", { name: /^2 more/ }));
			expect(onJumpToPhase).toHaveBeenLastCalledWith({ phaseKey: "wf2:1" });
		});

		it("opens an agent whose work was recorded, in place of its phase", async () => {
			const user = userEvent.setup();
			const onJumpToPhase = vi.fn();
			const onOpenTranscript = vi.fn();
			const recorded = phase(1, "Scan", ["running"]);
			if (recorded.type === "workflow_phase") {
				recorded.phase.agents[0].agentId = "a1";
			}
			render(
				strip([launch("background"), recorded], {
					onJumpToPhase,
					onOpenTranscript,
				}),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));
			const item = screen.getByRole("button", {
				name: "Scan:0, Scan, running, open its transcript",
			});
			await user.click(item);
			expect(onOpenTranscript).toHaveBeenCalledWith(
				"workflow_agent:wf:1:100",
				item,
			);
			expect(onJumpToPhase).not.toHaveBeenCalled();
		});

		it("keeps an agent that settles while Details is open, and lets it go after", async () => {
			const user = userEvent.setup();
			const { rerender } = render(
				strip([launch("background"), phase(1, "Scan", ["running", "running"])]),
			);
			await user.click(screen.getByRole("button", { name: "Details" }));
			rerender(
				strip([launch("background"), phase(1, "Scan", ["done", "running"])]),
			);
			expect(listed()).toContain("Scan:0, Scan, succeeded, go to its phase");
			await user.click(screen.getByRole("button", { name: "Details" }));
			await user.click(screen.getByRole("button", { name: "Details" }));
			expect(listed()).toHaveLength(2);
		});
	});

	describe("the unanswered questions row", () => {
		it("counts them and offers the one way to answer", async () => {
			const user = userEvent.setup();
			const onAnswer = vi.fn();
			render(
				<AttentionStrip
					turn={{ ...turn("idle"), unanswered: unanswered(2) }}
					onJumpToRequest={vi.fn()}
					onAnswer={onAnswer}
				/>,
			);

			expect(
				screen.getByText("2 questions are waiting for your answer."),
			).toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: "Answer" }));
			expect(onAnswer).toHaveBeenCalled();
		});

		// Sending is not refused while a posted question is open: the agent may
		// be running, and a typed message is an ordinary message. A sentence
		// about sending here would be inventing a restriction to explain.
		it("says nothing about sending", () => {
			render(
				<AttentionStrip
					turn={{ ...turn("idle"), unanswered: unanswered(1) }}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
				/>,
			);
			expect(
				screen.getByText("1 question is waiting for your answer."),
			).toBeInTheDocument();
			expect(screen.queryByText(/before sending/)).not.toBeInTheDocument();
		});

		// No "nothing to answer", no empty frame.
		it("does not exist at zero", () => {
			const { container } = render(
				<AttentionStrip
					turn={{ ...turn("idle"), unanswered: [] }}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
				/>,
			);
			expect(container).toBeEmptyDOMElement();
		});

		// Permission is the only row the composer is disabled under, and the only
		// state in which the server refuses the answer message itself.
		it("yields to a permission request", () => {
			render(
				<AttentionStrip
					turn={{
						...turn("blocked", [permission]),
						unanswered: unanswered(1),
					}}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
				/>,
			);
			expect(
				screen.getByText(/Waiting for your permission\./),
			).toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Answer" }),
			).not.toBeInTheDocument();
		});

		// The panel is that sentence already, said in full. The row comes back
		// intact the moment the panel is closed, which is what makes its Answer
		// button the one way back in.
		it("stands down while the answer panel is up, and returns when it closes", () => {
			const { rerender } = render(
				<AttentionStrip
					turn={{ ...turn("idle"), unanswered: unanswered(2) }}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
					answerPanelOpen
				/>,
			);
			expect(
				screen.queryByText("2 questions are waiting for your answer."),
			).not.toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Answer" }),
			).not.toBeInTheDocument();

			rerender(
				<AttentionStrip
					turn={{ ...turn("idle"), unanswered: unanswered(2) }}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
					answerPanelOpen={false}
				/>,
			);
			expect(
				screen.getByText("2 questions are waiting for your answer."),
			).toBeInTheDocument();
			expect(
				screen.getByRole("button", { name: "Answer" }),
			).toBeInTheDocument();
		});

		// Standing down is not a blank frame held open for the panel: the whole
		// strip goes, and the composer moves up by that one line.
		it("leaves no empty frame behind when it stands down", () => {
			const { container } = render(
				<AttentionStrip
					turn={{ ...turn("idle"), unanswered: unanswered(1) }}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
					answerPanelOpen
				/>,
			);
			expect(container).toBeEmptyDOMElement();
		});

		// The panel says nothing about a permission request, so the row that does
		// is unaffected by it being up.
		it("still speaks for a permission request while the panel is up", () => {
			render(
				<AttentionStrip
					turn={{
						...turn("blocked", [permission]),
						unanswered: unanswered(1),
					}}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
					answerPanelOpen
				/>,
			);
			expect(
				screen.getByText(/Waiting for your permission\./),
			).toBeInTheDocument();
		});

		// It is the one row with something to *do* that is not already on screen.
		it("outranks the send receipt", () => {
			render(
				<AttentionStrip
					turn={{ ...turn("running"), unanswered: unanswered(1) }}
					onJumpToRequest={vi.fn()}
					onAnswer={vi.fn()}
					sendPending
				/>,
			);
			expect(
				screen.getByRole("button", { name: "Answer" }),
			).toBeInTheDocument();
		});
	});

	// A disabled Send with no reason on screen is a silent failure. The strip is
	// the only place that reason can go, so the sentence is part of the refusal,
	// not decoration.
	it("says why sending is refused during a permission request", () => {
		render(
			<AttentionStrip
				turn={turn("blocked", [permission])}
				onJumpToRequest={vi.fn()}
			/>,
		);

		expect(
			screen.getByText(/Answer above or Stop before sending\./),
		).toBeInTheDocument();
	});

	// The receipt for a message sent into a running turn the agent has yet to
	// read. For that stretch the reply above simply keeps growing and nothing
	// appears under the message, so a send that landed and a send that vanished
	// look identical. The read point ends it by putting a bubble under the
	// message, which is what clears `sendPending` upstream.
	describe("a message the agent has not read yet", () => {
		it("is acknowledged while the turn runs on", () => {
			render(
				<AttentionStrip
					turn={turn("running")}
					onJumpToRequest={vi.fn()}
					sendPending
				/>,
			);

			expect(
				screen.getByText("Sent — the agent has not read it yet."),
			).toBeInTheDocument();
		});

		// Sending *is* allowed during a background wait, so this is the one state
		// where the receipt has to outrank a blocker — otherwise a message lands
		// there with no acknowledgement at all.
		it("outranks a background wait", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", [background])}
					onJumpToRequest={vi.fn()}
					sendPending
				/>,
			);

			expect(
				screen.getByText("Sent — the agent has not read it yet."),
			).toBeInTheDocument();
			expect(screen.queryByText(/nothing to answer/)).not.toBeInTheDocument();
		});

		// A prompt is what the session is stuck on and what sending is refused
		// for; the receipt can wait. Reachable because a request can be raised
		// after the message went in.
		it("yields to a permission request", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", [permission])}
					onJumpToRequest={vi.fn()}
					sendPending
				/>,
			);

			expect(
				screen.queryByText("Sent — the agent has not read it yet."),
			).not.toBeInTheDocument();
			expect(
				screen.getByText(/Answer above or Stop before sending\./),
			).toBeInTheDocument();
		});
	});

	// There is no per-task kill: the model gives the host no way to end one task
	// without ending the turn, so the strip must not offer one.
	it("offers nothing to press against the task itself", () => {
		render(
			<AttentionStrip
				turn={turn("blocked", [background])}
				onJumpToRequest={vi.fn()}
			/>,
		);
		expect(screen.getAllByRole("button")).toHaveLength(1);
	});

	// The row a pending card makes of itself: the request on one line and the
	// two answers that need nothing more (docs/lifecycle-ui.md §2.2).
	describe("answering a permission request from the strip", () => {
		afterEach(() => {
			vi.useRealTimers();
		});

		function entry(
			requestId: string,
			status: PermissionStatus = "pending",
			toolName = "Bash",
			toolInput: unknown = { command: "rm -rf build/ && npm run build" },
		): PermissionEntry {
			return {
				request: {
					requestId,
					toolName,
					toolInput,
					toolUseId: `t-${requestId}`,
				},
				status,
			};
		}

		function blockers(...ids: string[]): TurnBlocker[] {
			return ids.map((request_id) => ({ ...permission, request_id }));
		}

		const armed = (name: string) =>
			screen.getByRole("button", { name }).closest("[inert]") === null;

		it("says the request in one line and answers it the card's way", () => {
			vi.useFakeTimers();
			const onRespond = vi.fn();
			const entries = [entry("p1")];
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={entries}
					onPermissionRespond={onRespond}
				/>,
			);

			const row = screen.getByRole("group", { name: "Permission request" });
			expect(row).toHaveTextContent("Bash");
			expect(row).toHaveTextContent("rm -rf build/ && npm run build");
			expect(screen.queryByText(/Waiting for your permission/)).toBeNull();
			// Adding rules is decided on the card, where the rules are spelled out.
			expect(screen.queryByRole("button", { name: /Always/ })).toBeNull();

			act(() => vi.advanceTimersByTime(ARM_MS));
			fireEvent.click(screen.getByRole("button", { name: "Allow" }));
			expect(onRespond).toHaveBeenCalledWith(entries[0].request, "allow");
			fireEvent.click(screen.getByRole("button", { name: "Deny" }));
			expect(onRespond).toHaveBeenCalledWith(entries[0].request, "deny");
		});

		// Answering one puts the next in the same place, so a second tap would
		// approve a command nobody read.
		it("holds the answers for a moment each time a new request takes the row", () => {
			vi.useFakeTimers();
			const props = {
				onJumpToRequest: vi.fn(),
				onPermissionRespond: vi.fn(),
			};
			const { rerender } = render(
				<AttentionStrip
					{...props}
					turn={turn("blocked", blockers("p1", "p2"))}
					permissionRequests={[entry("p1"), entry("p2")]}
				/>,
			);
			expect(armed("Allow")).toBe(false);
			expect(armed("Deny")).toBe(false);
			act(() => vi.advanceTimersByTime(ARM_MS));
			expect(armed("Allow")).toBe(true);

			rerender(
				<AttentionStrip
					{...props}
					turn={turn("blocked", blockers("p1", "p2"))}
					permissionRequests={[entry("p1", "allowed"), entry("p2")]}
				/>,
			);
			expect(armed("Allow")).toBe(false);
			act(() => vi.advanceTimersByTime(ARM_MS));
			expect(armed("Allow")).toBe(true);
		});

		it("jumps to the card from the summary", async () => {
			const user = userEvent.setup();
			const onJump = vi.fn();
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={onJump}
					permissionRequests={[entry("p1")]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			await user.click(
				screen.getByRole("button", { name: /^Show permission request: Bash/ }),
			);
			expect(onJump).toHaveBeenCalledWith("p1");
		});

		// With the caret in the composer or the answer panel, a press that moved
		// focus would drop the keyboard or bring the composer back mid-press.
		it.each(["Allow", "Deny"])("leaves focus where it is on %s", (name) => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[entry("p1")]}
					onPermissionRespond={vi.fn()}
				/>,
			);
			expect(fireEvent.mouseDown(screen.getByRole("button", { name }))).toBe(
				false,
			);
		});

		it("speaks for the oldest pending request and counts the rest", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1", "p2", "p3"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[
						entry("p1", "allowed"),
						entry("p2", "pending", "Write", { file_path: "/a/notes.md" }),
						entry("p3"),
					]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			const summary = screen.getByRole("button", {
				name: /^Show permission request: Write/,
			});
			expect(summary).toHaveTextContent("+1");
			expect(summary).toHaveAccessibleName(
				expect.stringContaining("1 more permission request waiting"),
			);
		});

		// Between the press and the server taking the blocker down, the row holds
		// still as the press's receipt rather than flashing another row.
		it("shows the answer as a receipt until the blocker goes", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[entry("p1", "denied")]}
					onPermissionRespond={vi.fn()}
					sendPending
				/>,
			);

			expect(screen.getByText("Denied")).toBeInTheDocument();
			expect(screen.queryByRole("button", { name: "Allow" })).toBeNull();
			expect(screen.queryByText(/Sent — /)).toBeNull();
		});

		// The answer was given here, so its refusal is said here; the card has
		// already gone back to pending, so it can be answered again.
		it("says a refused answer on the row and keeps the answers", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[entry("p1")]}
					onPermissionRespond={vi.fn()}
					promptError={{ requestId: "p1", message: "The process has ended." }}
				/>,
			);

			expect(screen.getByText("The process has ended.")).toBeInTheDocument();
			expect(screen.getByRole("button", { name: "Allow" })).toBeInTheDocument();
			// Allow is still live, so what it approves stays beside it.
			expect(
				screen.getByRole("button", {
					name: /^Show permission request: Bash .*answer refused: The process has ended\.$/,
				}),
			).toHaveTextContent("Bash");
		});

		// A Claude deny interrupts the turn, so the requests behind it are about
		// to expire: offering their answers would only collect refusals.
		it("holds a denial's receipt rather than handing the row on", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1", "p2"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[entry("p1", "denied"), entry("p2")]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			expect(screen.getByRole("status")).toHaveTextContent("Denied");
			expect(screen.queryByRole("button", { name: "Allow" })).toBeNull();
		});

		it("hands the row to the next request once an allowed one is answered", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1", "p2"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[
						entry("p1", "allowed"),
						entry("p2", "pending", "Write", { file_path: "/a/notes.md" }),
					]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			expect(
				screen.getByRole("button", { name: /^Show permission request: Write/ }),
			).toBeInTheDocument();
			expect(screen.queryByText("Allowed")).toBeNull();
		});

		// A card the server has expired has no answer left to give from here.
		it("falls back to the statement row for an expired card", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[entry("p1", "expired")]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			expect(
				screen.getByText(/Waiting for your permission\./),
			).toBeInTheDocument();
		});

		// The pressed button leaves with the answer; a keyboard user is not
		// dropped onto the page with it.
		it("keeps a keyboard answer's focus on the row", () => {
			vi.useFakeTimers();
			const props = {
				turn: turn("blocked", blockers("p1")),
				onJumpToRequest: vi.fn(),
				onPermissionRespond: vi.fn(),
			};
			const { rerender } = render(
				<AttentionStrip {...props} permissionRequests={[entry("p1")]} />,
			);
			act(() => vi.advanceTimersByTime(ARM_MS));

			const allow = screen.getByRole("button", { name: "Allow" });
			allow.focus();
			fireEvent.click(allow);
			rerender(
				<AttentionStrip
					{...props}
					permissionRequests={[entry("p1", "allowed")]}
				/>,
			);

			expect(
				screen.getByRole("button", { name: /^Show permission request/ }),
			).toHaveFocus();
		});

		it("keeps a keyboard answer's focus on the row while the jump is disabled", () => {
			vi.useFakeTimers();
			const props = {
				turn: turn("blocked", blockers("p1")),
				onJumpToRequest: vi.fn(),
				onPermissionRespond: vi.fn(),
				jumpDisabled: true,
			};
			const { rerender } = render(
				<AttentionStrip {...props} permissionRequests={[entry("p1")]} />,
			);
			act(() => vi.advanceTimersByTime(ARM_MS));

			const allow = screen.getByRole("button", { name: "Allow" });
			allow.focus();
			fireEvent.click(allow);
			rerender(
				<AttentionStrip
					{...props}
					permissionRequests={[entry("p1", "allowed")]}
				/>,
			);

			expect(
				screen.getByRole("group", { name: "Permission request" }),
			).toHaveFocus();
		});

		// The card and the tool row name an MCP call's server; one cut line
		// without it would read as a bare verb.
		it("names the call's server like the card does", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[
						entry("p1", "pending", "mcp__github__create_issue", {
							title: "Bug",
						}),
					]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			expect(
				screen.getByRole("group", { name: "Permission request" }),
			).toHaveTextContent("github");
		});

		// Approving a plan approves the work after it; one cut line is not enough.
		it("sends a plan to its card instead of approving it", async () => {
			vi.useFakeTimers({ shouldAdvanceTime: true });
			const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
			const onJump = vi.fn();
			const onRespond = vi.fn();
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={onJump}
					permissionRequests={[
						entry("p1", "pending", "ExitPlanMode", { plan: "# Plan" }),
					]}
					onPermissionRespond={onRespond}
				/>,
			);

			expect(screen.queryByRole("button", { name: "Allow" })).toBeNull();
			expect(screen.getByRole("button", { name: "Deny" })).toBeInTheDocument();
			act(() => vi.advanceTimersByTime(ARM_MS));
			expect(armed("Review")).toBe(true);
			await user.click(screen.getByRole("button", { name: "Review" }));
			expect(onJump).toHaveBeenCalledWith("p1");
			expect(onRespond).not.toHaveBeenCalled();
		});

		// Its event has not arrived, or it sits in history not paged in.
		describe("under review", () => {
			const reviewed = (...ids: string[]) =>
				blockers(...ids).map((b) => ({ ...b, reviewing: true }));

			it("says Reviewing and keeps both answers", () => {
				vi.useFakeTimers();
				const onRespond = vi.fn();
				const entries = [entry("p1"), entry("p2")];
				render(
					<AttentionStrip
						turn={turn("blocked", reviewed("p1", "p2"))}
						onJumpToRequest={vi.fn()}
						permissionRequests={entries}
						onPermissionRespond={onRespond}
					/>,
				);

				const summary = screen.getByRole("button", {
					name: /^Show permission request under review: Bash/,
				});
				expect(summary).toHaveTextContent(/^Reviewing ·/);
				expect(summary).toHaveTextContent("+1");
				act(() => vi.advanceTimersByTime(ARM_MS));
				const allow = screen.getByRole("button", { name: "Allow" });
				// Nothing waits on the user, so no answer is the one to press.
				expect(allow.className).not.toContain("bg-th-accent");
				fireEvent.click(allow);
				expect(onRespond).toHaveBeenCalledWith(entries[0].request, "allow");
			});

			// A request Pockode could not route needs the user.
			it("is the ordinary row unless every request is under review", () => {
				render(
					<AttentionStrip
						turn={turn("blocked", [...reviewed("p1"), ...blockers("p2")])}
						onJumpToRequest={vi.fn()}
						permissionRequests={[entry("p1"), entry("p2")]}
						onPermissionRespond={vi.fn()}
					/>,
				);

				expect(
					screen.getByRole("button", { name: /^Show permission request: / }),
				).not.toHaveTextContent("Reviewing");
			});

			it("says the reviewer is answering when the card is not loaded", () => {
				render(
					<AttentionStrip
						turn={turn("blocked", reviewed("p1"))}
						onJumpToRequest={vi.fn()}
						permissionRequests={[]}
						onPermissionRespond={vi.fn()}
					/>,
				);

				expect(
					screen.getByText(
						"The permission reviewer is answering a request. Answer it yourself or Stop before sending.",
					),
				).toBeInTheDocument();
				expect(screen.queryByText(/Waiting for your permission/)).toBeNull();
			});
		});

		it("falls back to the statement row when the card is not loaded", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", blockers("p1"))}
					onJumpToRequest={vi.fn()}
					permissionRequests={[]}
					onPermissionRespond={vi.fn()}
				/>,
			);

			expect(
				screen.getByText(/Waiting for your permission\./),
			).toBeInTheDocument();
			expect(
				screen.getByRole("button", { name: "Jump to request" }),
			).toBeInTheDocument();
		});
	});

	describe("the stories the chat watches", () => {
		const stories: WatchedStory[] = [
			{ id: "st1", title: "Ship the importer" },
			{ id: "st2", title: "Fix the flaky test" },
		];

		afterEach(() => useWorkStore.getState().reset());

		it.each([
			[
				1,
				"Watching 1 story.",
				"This chat wakes when it closes, stops, or asks.",
			],
			[
				2,
				"Watching 2 stories.",
				"This chat wakes when one closes, stops, or asks.",
			],
		])(
			"says how many it watches (%i), and when it wakes behind Details",
			async (n, line, wake) => {
				const user = userEvent.setup();
				render(
					<AttentionStrip
						turn={turn("idle")}
						onJumpToRequest={vi.fn()}
						watchedStories={stories.slice(0, n)}
					/>,
				);
				expect(screen.getByText(line)).toBeInTheDocument();
				expect(screen.queryByText(wake)).toBeNull();

				await user.click(screen.getByRole("button", { name: "Details" }));
				expect(screen.getByText(wake)).toBeInTheDocument();
			},
		);

		it("lists them behind Details, each a way to its page", async () => {
			const user = userEvent.setup();
			const onOpen = vi.fn();
			useWorkStore.getState().setWorks([
				{
					id: "st1",
					type: "story",
					title: "Ship the importer",
					status: "active",
					activity: "waiting_children",
					updated_at: "2026-01-02T14:02:00Z",
				},
			]);
			render(
				<AttentionStrip
					turn={turn("idle")}
					onJumpToRequest={vi.fn()}
					watchedStories={stories}
					onOpenWorkDetail={onOpen}
				/>,
			);

			expect(screen.queryByRole("list")).toBeNull();
			await user.click(screen.getByRole("button", { name: "Details" }));

			const list = screen.getByRole("list", { name: "Watched stories" });
			// The story's own activity, from the work list where it is paged in;
			// one the list has not paged in is still named, without it.
			expect(list).toHaveTextContent("Ship the importerWaiting on subtasks");
			expect(
				within(list).getByRole("button", { name: "Fix the flaky test" }),
			).toBeInTheDocument();

			await user.click(screen.getByText("Fix the flaky test"));
			expect(onOpen).toHaveBeenCalledWith("st2");
		});

		// Both are activity leaves, so the caller never passes both; a turn that
		// is blocked is the row that speaks.
		it("gives way to a background wait", () => {
			render(
				<AttentionStrip
					turn={turn("blocked", [background])}
					onJumpToRequest={vi.fn()}
					watchedStories={stories}
				/>,
			);
			expect(screen.queryByText(/Watching/)).toBeNull();
		});
	});
});
