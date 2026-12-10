import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Activity } from "../../lib/activity";
import { useAgentRoleStore } from "../../lib/agentRoleStore";
import { clearAnswerIntent, takeAnswerIntent } from "../../lib/answerIntent";
import { useSessionStore } from "../../lib/sessionStore";
import { useWorkStore } from "../../lib/workStore";
import { useWorktreeStore } from "../../lib/worktreeStore";
import { useWSStore } from "../../lib/wsStore";
import { makeSessionListItem } from "../../test/sessionFixtures";
import type { AgentRole } from "../../types/agentRole";
import type { PendingQuestion } from "../../types/message";
import type { Work } from "../../types/work";
import WorkDetailOverlay from "./WorkDetailOverlay";

const mockUseWorkDetailSubscription = vi.fn();

vi.mock("../../hooks/useWorkDetailSubscription", () => ({
	useWorkDetailSubscription: (workId: string) =>
		mockUseWorkDetailSubscription(workId),
}));

vi.mock("../ui/MarkdownContent", () => ({
	MarkdownContent: ({ content }: { content: string }) => <div>{content}</div>,
}));

vi.mock("../Worktree", () => ({
	WorktreeBadge: () => null,
	useWorktreeBadgeVisible: () => false,
}));

const createWork = (overrides: Partial<Work> = {}): Work => ({
	id: "work-1",
	type: "story",
	title: "Story",
	body: "Work description",
	status: "active",
	agent_role_id: "role-1",
	current_step: 0,
	created_at: "2026-03-04T00:00:00Z",
	updated_at: "2026-03-04T00:00:00Z",
	...overrides,
});

const createRole = (overrides: Partial<AgentRole> = {}): AgentRole => ({
	id: "role-1",
	name: "Engineer",
	role_prompt: "Build the feature.",
	steps: ["Implement", "Verify"],
	created_at: "2026-03-04T00:00:00Z",
	updated_at: "2026-03-04T00:00:00Z",
	...overrides,
});

function expectToAppearBefore(first: Node, second: Node) {
	expect(
		first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING,
	).toBeTruthy();
}

const renderWithWork = (
	work: Work,
	activity: Activity = "idle",
	pendingQuestions: PendingQuestion[] = [],
) => {
	mockUseWorkDetailSubscription.mockReturnValue({
		work,
		activity,
		comments: [],
		children: [],
		parent: null,
		pendingQuestions,
		loading: false,
		error: null,
	});
	return render(
		<WorkDetailOverlay
			workId="work-1"
			segment="current"
			onGoUp={vi.fn()}
			onNavigateToSession={vi.fn()}
			onOpenWorkDetail={vi.fn()}
		/>,
	);
};

describe("WorkDetailOverlay", () => {
	beforeEach(() => {
		mockUseWorkDetailSubscription.mockReset();
		useWorkStore.setState({
			works: [],
			isLoading: false,
			error: null,
		});
		useAgentRoleStore.setState({
			roles: [createRole()],
			isLoading: false,
			error: null,
		});
	});

	// The counter is shared with the chat top bar (utils/workSteps), so it has to
	// stay pinned on this side too.
	describe("step counter", () => {
		it("counts the step an active work sits on", () => {
			renderWithWork(createWork({ status: "active", current_step: 1 }));

			expect(
				screen.getByRole("heading", { name: "Steps (2/2)" }),
			).toBeInTheDocument();
		});

		it("counts every step once the work is closed", () => {
			renderWithWork(createWork({ status: "closed", current_step: 0 }));

			expect(
				screen.getByRole("heading", { name: "Steps (2/2)" }),
			).toBeInTheDocument();
		});

		// An open work sits on no step yet; the list still shows, the counter does not.
		it("omits the counter before the work starts", () => {
			renderWithWork(createWork({ status: "open", current_step: 0 }));

			expect(
				screen.getByRole("heading", { name: "Steps" }),
			).toBeInTheDocument();
			expect(screen.getByText("Implement")).toBeInTheDocument();
		});
	});

	// What changes goes above what does not: a running story's tasks move,
	// its brief and role were settled when it started.
	it("puts the sections that change above the ones that do not", () => {
		renderWithWork(createWork(), "idle", [
			{
				request_id: "req-1",
				header: "Scope",
				question: "Which one?",
				asked_at: "2026-03-04T00:00:00Z",
			},
		]);

		const headings = [
			/Waiting for your answer/,
			"Tasks",
			"Description",
			"Role",
			/Steps/,
			"Comments",
		].map((name) => screen.getByRole("heading", { name }));

		for (let i = 1; i < headings.length; i++) {
			expectToAppearBefore(headings[i - 1], headings[i]);
		}
	});

	// A batch shares one `asked_at`, so the section draws the session's list as
	// it stands; the headers run against the alphabet, so a sort on them shows.
	// A header has no length limit, and an inline-block chip sizes to its
	// longest word unless capped, which jsdom cannot lay out — so the cap is
	// read off the classes.
	it("lists a batch in the order it was asked, with a long header wrapping", () => {
		const askedAt = "2026-03-04T00:00:00.000000001Z";
		const long = "A".repeat(200);
		renderWithWork(createWork(), "idle", [
			{ request_id: "q1", header: "Zeta", question: "One?", asked_at: askedAt },
			{ request_id: "q2", header: long, question: "Two?", asked_at: askedAt },
		]);

		expectToAppearBefore(screen.getByText("One?"), screen.getByText("Two?"));
		expect(screen.getByText(long)).toHaveClass("max-w-full", "break-words");
	});

	// Comments are the agents' record of what happened, and the client has no
	// way to write one of its own: an edit affordance could only rewrite an
	// agent's words, and nothing on a comment says whose they were afterwards.
	it("shows a comment without any way to edit it", () => {
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork(),
			activity: "idle",
			comments: [
				{
					id: "comment-1",
					work_id: "work-1",
					body: "Implemented the thing",
					created_at: "2026-03-04T00:00:00Z",
				},
			],
			parent: null,
			pendingQuestions: [],
			loading: false,
			error: null,
			children: [],
		});

		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		expect(screen.getByText("Implemented the thing")).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: /comment/i }),
		).not.toBeInTheDocument();
	});

	// A story's children come with its detail, not out of the work list: that
	// list is the `Current` segment and holds no closed work, so a closed story
	// read from the archive would otherwise look childless
	// (docs/list-paging-ui.md §2.2).
	it("lists a story's children from its own detail", async () => {
		const user = userEvent.setup();
		const onOpenWorkDetail = vi.fn();
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork(),
			activity: "idle",
			comments: [],
			children: [
				{
					id: "task-1",
					type: "task",
					story_id: "work-1",
					agent_role_id: "role-1",
					title: "Wire it up",
					status: "open",
					activity: "open",
					updated_at: "2026-03-04T00:00:00Z",
				},
			],
			parent: null,
			pendingQuestions: [],
			loading: false,
			error: null,
		});

		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={onOpenWorkDetail}
			/>,
		);

		expect(
			screen.getByRole("heading", { name: "Tasks (0/1)" }),
		).toBeInTheDocument();

		// The shared row names its work and its state in one breath.
		await user.click(screen.getByRole("button", { name: "Wire it up — Open" }));
		expect(onOpenWorkDetail).toHaveBeenCalledWith("task-1");
	});

	// The section is a story's alone, and the page decides that from the `type`
	// the server derived from `story_id`
	// (docs/projects/api.md#work-list-rows-vs-work-detail). Asserted from the
	// task side as well as the story side above, because the tests that show the
	// section only pin one direction — a condition stuck at "always" would hang
	// a third level off a task.
	it("gives a task no Tasks section to hang a third level off", () => {
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork({ id: "task-1", type: "task", story_id: "story-1" }),
			activity: "idle",
			comments: [],
			children: [],
			parent: null,
			pendingQuestions: [],
			loading: false,
			error: null,
		});

		render(
			<WorkDetailOverlay
				workId="task-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		expect(
			screen.queryByRole("heading", { name: /^Tasks/ }),
		).not.toBeInTheDocument();
	});

	// A story's tasks are its agent's to create (`task_create`); the page lists
	// them and offers no way to add one by hand (docs/project-ui.md §4).
	it("offers no way to add a task by hand", () => {
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork(),
			activity: "idle",
			comments: [],
			pendingQuestions: [],
			loading: false,
			error: null,
			children: [],
		});

		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		expect(screen.getByText("No tasks yet")).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: /add task/i }),
		).not.toBeInTheDocument();
	});

	// The page is named by what it shows — Story or Task — and nothing stands in
	// for that before the work arrives.
	it("names the page by the work's type once it has arrived", () => {
		mockUseWorkDetailSubscription.mockReturnValue({
			work: null,
			activity: "idle",
			comments: [],
			pendingQuestions: [],
			loading: true,
			error: null,
			children: [],
		});
		const { rerender } = render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);
		const heading = screen.getByRole("heading", { level: 1 });
		expect(heading).toHaveAttribute("aria-busy", "true");
		expect(heading).toHaveTextContent("Loading");

		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork({ type: "task" }),
			activity: "idle",
			comments: [],
			pendingQuestions: [],
			loading: false,
			error: null,
			children: [],
		});
		rerender(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);
		expect(
			screen.getByRole("heading", { level: 1, name: "Task" }),
		).not.toHaveAttribute("aria-busy");
	});

	// §8 check 6. Back has one job — undo the step that got here — and the step
	// differs by what opened the page: a story is reached from the list, a task
	// from its story's Tasks section. It was already right before the rewrite and
	// nothing asserted it, which is the shape of thing a rewrite drops.
	describe("going back", () => {
		const storyPage = {
			type: "work-detail",
			workId: "story-1",
			segment: "current",
		};

		it("goes up from a story to the segment it was opened from", async () => {
			const user = userEvent.setup();
			const onGoUp = vi.fn();
			mockUseWorkDetailSubscription.mockReturnValue({
				work: createWork(),
				activity: "idle",
				comments: [],
				pendingQuestions: [],
				loading: false,
				error: null,
				children: [],
			});

			render(
				<WorkDetailOverlay
					workId="work-1"
					segment="closed"
					onGoUp={onGoUp}
					onNavigateToSession={vi.fn()}
					onOpenWorkDetail={vi.fn()}
				/>,
			);

			await user.click(screen.getByRole("button", { name: "Back to stories" }));
			expect(onGoUp).toHaveBeenCalledWith({
				type: "work-list",
				segment: "closed",
			});
		});

		it("goes up from a task to the story it belongs to", async () => {
			const user = userEvent.setup();
			const onGoUp = vi.fn();
			const onOpenWorkDetail = vi.fn();
			mockUseWorkDetailSubscription.mockReturnValue({
				parent: {
					id: "story-1",
					type: "story",
					agent_role_id: "role-1",
					title: "Cluster mode",
					status: "active",
					activity: "running",
					updated_at: "2026-03-04T00:00:00Z",
				},
				work: createWork({ type: "task", story_id: "story-1" }),
				activity: "idle",
				comments: [],
				pendingQuestions: [],
				loading: false,
				error: null,
				children: [],
			});

			render(
				<WorkDetailOverlay
					workId="work-1"
					segment="current"
					onGoUp={onGoUp}
					onNavigateToSession={vi.fn()}
					onOpenWorkDetail={onOpenWorkDetail}
				/>,
			);

			await user.click(
				screen.getByRole("button", { name: "Back to parent story" }),
			);
			// Up, not a push of the story: a pushed story left the task right
			// behind it for the browser's Back to reopen.
			expect(onGoUp).toHaveBeenCalledWith(storyPage);
			expect(onOpenWorkDetail).not.toHaveBeenCalled();
		});
	});

	// A job belongs to a schedule as a task belongs to its story: Back, the link
	// above the title and Delete all go to what the work belongs to, read off
	// the data (docs/schedule-ui.md §2, §7).
	describe("what the work belongs to", () => {
		const storyPage = {
			type: "work-detail",
			workId: "story-1",
			segment: "current",
		};
		const schedulePage = { type: "schedule-detail", scheduleId: "sched-1" };
		const parentStory = {
			id: "story-1",
			type: "story" as const,
			agent_role_id: "role-1",
			title: "Cluster mode",
			status: "active" as const,
			activity: "running" as const,
			updated_at: "2026-03-04T00:00:00Z",
		};
		const job = createWork({
			type: "job",
			title: "Nightly audit",
			schedule_id: "sched-1",
		});

		function renderDetail(detail: Record<string, unknown>, work: Work = job) {
			mockUseWorkDetailSubscription.mockReturnValue({
				work,
				activity: "idle",
				comments: [],
				pendingQuestions: [],
				loading: false,
				error: null,
				children: [],
				parent: null,
				schedule: null,
				...detail,
			});
			const nav = { onGoUp: vi.fn(), onOpenWorkDetail: vi.fn() };
			render(
				<WorkDetailOverlay
					workId="work-1"
					segment="current"
					onNavigateToSession={vi.fn()}
					{...nav}
				/>,
			);
			return nav;
		}

		async function deleteFromPage() {
			const user = userEvent.setup();
			await user.click(screen.getByRole("button", { name: /^Delete / }));
			await user.click(
				within(screen.getByRole("dialog")).getByRole("button", {
					name: "Delete",
				}),
			);
		}

		const realActions = useWSStore.getState().actions;
		beforeEach(() => {
			useWSStore.setState({
				actions: {
					...realActions,
					deleteWork: vi.fn().mockResolvedValue(undefined),
				},
			});
		});
		afterEach(() => {
			useWSStore.setState({ actions: realActions });
		});

		it("links a job to its schedule and goes back to it", async () => {
			const user = userEvent.setup();
			const nav = renderDetail({
				schedule: { id: "sched-1", title: "Nightly audit schedule" },
			});

			await user.click(
				screen.getByRole("button", {
					name: "Schedule: Nightly audit schedule",
				}),
			);
			expect(nav.onGoUp).toHaveBeenCalledWith(schedulePage);

			nav.onGoUp.mockClear();
			await user.click(
				screen.getByRole("button", { name: "Back to schedule" }),
			);
			expect(nav.onGoUp).toHaveBeenCalledWith(schedulePage);
		});

		it("says a deleted schedule is gone, and goes back to the schedules", async () => {
			const user = userEvent.setup();
			const nav = renderDetail({ schedule: null });

			expect(
				screen.getByText("Its schedule has been deleted."),
			).toBeInTheDocument();
			await user.click(
				screen.getByRole("button", { name: "Back to schedules" }),
			);
			expect(nav.onGoUp).toHaveBeenCalledWith({ type: "schedule-list" });
		});

		it("tells a job's description apart from its schedule's prompt", () => {
			renderDetail({ schedule: { id: "sched-1", title: "Nightly" } });
			expect(
				screen.getByText(/This run's copy of its schedule's prompt/),
			).toBeInTheDocument();
		});

		it("drops the note once the job's copy has been cleared", () => {
			renderDetail(
				{ schedule: { id: "sched-1", title: "Nightly" } },
				{ ...job, body: "" },
			);
			expect(
				screen.queryByText(/This run's copy of its schedule's prompt/),
			).toBeNull();
		});

		it("says nothing of schedules on a story", () => {
			renderDetail({}, createWork());
			expect(screen.queryByText(/schedule/i)).toBeNull();
		});

		it("lands a deleted job on its schedule", async () => {
			const nav = renderDetail({
				schedule: { id: "sched-1", title: "Nightly" },
			});
			await deleteFromPage();
			expect(nav.onGoUp).toHaveBeenCalledWith(schedulePage);
		});

		// A behaviour change, named in the design: Delete used to land a task on
		// the list while Back went to its story.
		it("lands a deleted task on its story, where Back goes", async () => {
			const nav = renderDetail(
				{ parent: parentStory },
				createWork({ type: "task", story_id: "story-1" }),
			);
			await deleteFromPage();
			expect(nav.onGoUp).toHaveBeenCalledWith(storyPage);
		});
	});

	// Usage rides on the detail subscription rather than on Work, so this is also
	// the assertion that the page reads it from there.
	it("puts the usage the subscription carries between steps and comments", () => {
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork(),
			activity: "idle",
			comments: [],
			usage: {
				own: {
					input_tokens: 124_000,
					output_tokens: 0,
					cache_read_tokens: 0,
					cache_write_tokens: 0,
				},
				total: {
					input_tokens: 1_200_000,
					output_tokens: 0,
					cache_read_tokens: 0,
					cache_write_tokens: 0,
				},
				task_count: 5,
			},
			pendingQuestions: [],
			loading: false,
			error: null,
			children: [],
		});

		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		const stepsHeading = screen.getByRole("heading", { name: /Steps/ });
		const usageHeading = screen.getByRole("heading", { name: "Usage" });
		const commentsHeading = screen.getByRole("heading", { name: "Comments" });

		expect(screen.getByText("1.2M")).toBeInTheDocument();
		expectToAppearBefore(stepsHeading, usageHeading);
		expectToAppearBefore(usageHeading, commentsHeading);
	});

	it("keeps steps below the empty description placeholder", () => {
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork({ body: undefined }),
			activity: "idle",
			comments: [],
			pendingQuestions: [],
			loading: false,
			error: null,
			children: [],
		});

		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		const placeholder = screen.getByRole("button", {
			name: "Add description...",
		});
		const stepsHeading = screen.getByRole("heading", { name: /Steps/ });

		expectToAppearBefore(placeholder, stepsHeading);
	});

	it("keeps steps below the description editor", async () => {
		const user = userEvent.setup();
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork(),
			activity: "idle",
			comments: [],
			pendingQuestions: [],
			loading: false,
			error: null,
			children: [],
		});

		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={vi.fn()}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Edit description" }));

		const descriptionEditor = screen.getByPlaceholderText("Add description...");
		const stepsHeading = screen.getByRole("heading", { name: /Steps/ });

		expectToAppearBefore(descriptionEditor, stepsHeading);
	});

	describe("the description", () => {
		it.each(["open", "active", "stopped", "closed"] as const)(
			"shows in full while %s",
			(status) => {
				renderWithWork(
					createWork({ status, body: "## Goal\n\nShip the reorder." }),
				);

				expect(screen.getByText(/Ship the reorder/)).toBeVisible();
				expect(
					screen.queryByRole("button", { name: "Expand description" }),
				).not.toBeInTheDocument();
			},
		);
	});

	// Moving to a parent or child renders the same page with another id, which
	// every way in — a task row, the parent link, the back button, browser
	// history between two details — goes through.
	describe("moving to another work", () => {
		// jsdom lays nothing out and ignores `scrollTop`, so the position is put
		// on the node by hand: it lives on the DOM element, which is exactly what
		// a reused page would carry over.
		const scrollBoxOf = (title: string) => {
			const box = screen
				.getByRole("heading", { level: 2, name: title })
				.closest(".overflow-auto");
			if (!(box instanceof HTMLElement)) throw new Error("no scroll box");
			return box;
		};
		const scrollPage = (title: string) =>
			Object.defineProperty(scrollBoxOf(title), "scrollTop", {
				value: 600,
				writable: true,
			});

		const showWork = (
			rerender: ReturnType<typeof render>["rerender"],
			work: Work,
		) => {
			mockUseWorkDetailSubscription.mockReturnValue({
				...mockUseWorkDetailSubscription.mock.results[0].value,
				work,
			});
			rerender(
				<WorkDetailOverlay
					workId={work.id}
					segment="current"
					onGoUp={vi.fn()}
					onNavigateToSession={vi.fn()}
					onOpenWorkDetail={vi.fn()}
				/>,
			);
		};

		it("opens the next work at its top", () => {
			const { rerender } = renderWithWork(createWork({ title: "Story" }));
			scrollPage("Story");

			showWork(
				rerender,
				createWork({ id: "task-1", type: "task", title: "Task" }),
			);

			expect(scrollBoxOf("Task").scrollTop).toBe(0);
		});

		// The subscription re-renders the page on every change to the work; the
		// reader's place must survive those.
		it("keeps the place on the same work as it updates", () => {
			const { rerender } = renderWithWork(createWork({ title: "Story" }));
			scrollPage("Story");

			showWork(rerender, createWork({ title: "Story, renamed" }));

			expect(scrollBoxOf("Story, renamed").scrollTop).toBe(600);
		});
	});
});

// The agent's own words for what it is waiting for. This page is the only place
// they are shown, and before the work layer carried them the user could not read
// what the agent wanted at all.
describe("the wait line", () => {
	beforeEach(() => {
		mockUseWorkDetailSubscription.mockReset();
		useWorkStore.setState({ works: [], isLoading: false, error: null });
		useAgentRoleStore.setState({
			roles: [createRole()],
			isLoading: false,
			error: null,
		});
	});

	// A wait on the *user* is no longer a line of the agent's free text: it is a
	// question like any other, and it is drawn by the section below where it can
	// be answered rather than only read (docs/answering-ui.md §4).
	// The wait on the user, and the free-text reason that went with it, are gone
	// from the wire as well as from here: what the agent wants is a question on the
	// session's unanswered list, which this page draws as a block of its own.
	it("says nothing about a wait on the user", () => {
		const { container } = renderWithWork(createWork({ status: "active" }));

		expect(container.textContent).not.toMatch(/waiting for you|Needs input/i);
	});

	it("says what a wait on subtasks is, which has no reason to show", () => {
		renderWithWork(createWork({ status: "active", wait: "child" }));

		expect(
			screen.getByText(/Waiting for its subtasks to finish/),
		).toBeInTheDocument();
	});

	it("says nothing about a work that is not waiting", () => {
		const { container } = renderWithWork(createWork({ status: "active" }));

		expect(container.textContent).not.toMatch(/Waiting/);
	});

	// A wait means nothing once the engine has let go of the work, and the store
	// clears it — but a row that drew one anyway would promise a resumption
	// nothing is going to deliver.
	it("says nothing about a stopped work", () => {
		const { container } = renderWithWork(
			createWork({ status: "stopped", wait: "child" }),
		);

		expect(container.textContent).not.toMatch(/Waiting/);
	});
});

const question: PendingQuestion = {
	request_id: "q1",
	header: "Database",
	question: "Which database should I use?",
	options: [
		{ label: "Postgres", description: "Managed" },
		{ label: "SQLite", description: "One file" },
	],
	multi_select: false,
	asked_at: "2026-01-02T14:02:00Z",
};

describe("the unanswered questions section", () => {
	beforeEach(() => {
		mockUseWorkDetailSubscription.mockReset();
		useWorkStore.setState({ works: [], isLoading: false, error: null });
		useAgentRoleStore.setState({
			roles: [createRole()],
			isLoading: false,
			error: null,
		});
		clearAnswerIntent();
	});

	// Read-only on purpose: answering is a conversation, and this page has no
	// transcript to watch it happen in.
	it("shows what is being asked, and offers no form", () => {
		renderWithWork(
			createWork({ status: "active", session_id: "s1" }),
			"running",
			[question],
		);

		expect(
			screen.getByText("Which database should I use?"),
		).toBeInTheDocument();
		expect(screen.getByText("Postgres · SQLite")).toBeInTheDocument();
		expect(screen.queryByRole("radio")).toBeNull();
	});

	it("tags the option the agent recommends, in the order it gave", () => {
		renderWithWork(
			createWork({ status: "active", session_id: "s1" }),
			"running",
			[
				{
					...question,
					options: [
						{ label: "Postgres", description: "Managed" },
						{ label: "SQLite", description: "One file", recommended: true },
					],
				},
			],
		);

		const list = screen.getByText(/Postgres/);
		expect(list).toHaveTextContent("Postgres · SQLite, Recommended");
		expect(within(list).getByText("Recommended")).toBeVisible();
	});

	// The list is empty exactly when it should be — closing a work withdraws its
	// questions — so "while the list is non-empty" is both shorter and right.
	it("shows them on a stopped work too", () => {
		renderWithWork(
			createWork({ status: "stopped", session_id: "s1" }),
			"stopped",
			[question],
		);

		expect(
			screen.getByText("Which database should I use?"),
		).toBeInTheDocument();
	});

	it("says nothing when nothing is waiting", () => {
		const { container } = renderWithWork(
			createWork({ status: "active", session_id: "s1" }),
		);

		expect(container.textContent).not.toMatch(/waiting for your answer/i);
	});

	// The intent decides, not the destination: `Open Chat` leads to the same
	// place and never opens the sheet.
	it("carries the intent to answer into the chat it navigates to", async () => {
		const user = userEvent.setup();
		const onNavigateToSession = vi.fn();
		mockUseWorkDetailSubscription.mockReturnValue({
			work: createWork({ status: "active", session_id: "s1" }),
			activity: "running",
			comments: [],
			children: [],
			parent: null,
			pendingQuestions: [question],
			loading: false,
			error: null,
		});
		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={onNavigateToSession}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Answer" }));
		expect(onNavigateToSession).toHaveBeenCalledWith("s1", "");
		expect(takeAnswerIntent("s1")).toEqual({
			sessionId: "s1",
			requestId: "q1",
		});
	});

	it("leaves Open Chat as a way to look, never a way to answer", async () => {
		const user = userEvent.setup();
		renderWithWork(
			createWork({ status: "active", session_id: "s1" }),
			"running",
			[question],
		);

		await user.click(screen.getByRole("button", { name: "Open Chat" }));
		expect(takeAnswerIntent("s1")).toBeNull();
	});
});

describe("the watcher line", () => {
	const watched = (worktree?: string) =>
		createWork({ watcher: { session_id: "lead", worktree } });

	beforeEach(() => {
		mockUseWorkDetailSubscription.mockReset();
		useWorktreeStore.setState({ current: "" });
		useSessionStore.getState().reset();
		useSessionStore.setState({
			sessions: [makeSessionListItem({ id: "lead", title: "Lead chat" })],
		});
	});

	it("names the chat it wakes, and leads back to it", async () => {
		const user = userEvent.setup();
		const onNavigateToSession = vi.fn();
		mockUseWorkDetailSubscription.mockReturnValue({
			work: watched(),
			activity: "running",
			comments: [],
			children: [],
			parent: null,
			pendingQuestions: [],
			loading: false,
			error: null,
		});
		render(
			<WorkDetailOverlay
				workId="work-1"
				segment="current"
				onGoUp={vi.fn()}
				onNavigateToSession={onNavigateToSession}
				onOpenWorkDetail={vi.fn()}
			/>,
		);

		expect(screen.getByText("Watched by")).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Lead chat" }));
		expect(onNavigateToSession).toHaveBeenCalledWith("lead", "");
	});

	// The session list holds the worktree in view, so a watcher elsewhere is
	// named by where it lives rather than called missing.
	it("names a watcher in another worktree by its worktree", () => {
		renderWithWork(watched("feature-x"));
		expect(
			screen.getByRole("button", { name: "a session in feature-x" }),
		).toBeInTheDocument();
	});

	it("says nothing about a story nobody watches", () => {
		renderWithWork(createWork());
		expect(screen.queryByText("Watched by")).toBeNull();
	});
});

// The server checks a role's work type when it is assigned, not afterwards, so
// a role restricted later stays on the work it already had.
describe("a role restricted to the other kind", () => {
	beforeEach(() => {
		mockUseWorkDetailSubscription.mockReset();
		useWorkStore.setState({ works: [], isLoading: false, error: null });
	});

	it("says it stays, in words rather than as an error", () => {
		useAgentRoleStore.setState({
			roles: [createRole({ name: "PM", work_type: "story" })],
			isLoading: false,
			error: null,
		});
		renderWithWork(createWork({ type: "task", story_id: "story-1" }));

		expect(
			screen.getByText(
				"PM only takes stories. It stays on this task until you change it.",
			),
		).toBeInTheDocument();
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("offers only roles that take the work when changing it", async () => {
		const user = userEvent.setup();
		useAgentRoleStore.setState({
			roles: [
				createRole({ name: "PM", work_type: "story" }),
				createRole({ id: "role-2", name: "Engineer", work_type: "task" }),
				createRole({ id: "role-3", name: "Reviewer" }),
			],
			isLoading: false,
			error: null,
		});
		renderWithWork(createWork({ type: "task", story_id: "story-1" }));

		await user.click(screen.getByRole("button", { name: "PM" }));

		expect(
			within(screen.getByRole("combobox"))
				.getAllByRole("option")
				.map((o) => o.textContent),
		).toEqual(["PM — stories only", "Engineer", "Reviewer"]);
		expect(screen.queryByText(/No role takes tasks/)).toBeNull();
	});

	it("says where to go when no role takes the work", async () => {
		const user = userEvent.setup();
		useAgentRoleStore.setState({
			roles: [createRole({ name: "PM", work_type: "story" })],
			isLoading: false,
			error: null,
		});
		renderWithWork(createWork({ type: "task", story_id: "story-1" }));

		await user.click(screen.getByRole("button", { name: "PM" }));

		expect(
			screen.getByText(
				"No role takes tasks. Set one to take tasks in Agent Roles.",
			),
		).toBeInTheDocument();
	});

	it("says nothing about kinds while the role list is empty", async () => {
		const user = userEvent.setup();
		// What a reconnect looks like: the store empties the list while it reloads.
		useAgentRoleStore.setState({ roles: [], isLoading: true, error: null });
		renderWithWork(createWork({ type: "task", story_id: "story-1" }));

		await user.click(screen.getByRole("button", { name: "—" }));

		expect(screen.getByRole("combobox")).toBeInTheDocument();
		expect(screen.queryByText(/No role takes tasks/)).toBeNull();
	});
});

describe("telling the agent of an edit", () => {
	const realActions = useWSStore.getState().actions;
	const updateWork = vi.fn();
	beforeEach(() => {
		mockUseWorkDetailSubscription.mockReset();
		useWorkStore.setState({ works: [], isLoading: false, error: null });
		useAgentRoleStore.setState({
			roles: [createRole()],
			isLoading: false,
			error: null,
		});
		updateWork.mockReset().mockResolvedValue(undefined);
		useWSStore.setState({ actions: { ...realActions, updateWork } });
	});
	afterEach(() => {
		useWSStore.setState({ actions: realActions });
	});

	const editors = [
		{
			field: "description",
			editButton: "Edit description",
			input: () => screen.getByPlaceholderText("Add description..."),
			sent: (text: string) => ({ body: text }),
		},
		{
			field: "title",
			editButton: "Edit title",
			input: () => screen.getByRole("textbox", { name: "Title" }),
			sent: (text: string) => ({ title: text }),
		},
	] as const;

	describe.each(editors)("in the $field editor", (editor) => {
		async function edit(text: string) {
			const user = userEvent.setup();
			await user.click(screen.getByRole("button", { name: editor.editButton }));
			await user.clear(editor.input());
			await user.type(editor.input(), text);
			return user;
		}

		it("offers the choice on an active work, checked", async () => {
			renderWithWork(createWork({ status: "active" }));
			await edit("New");

			expect(
				screen.getByRole("checkbox", { name: "Tell the agent" }),
			).toBeChecked();
			expect(screen.queryByText(/won't be told/)).toBeNull();
		});

		it("sends notify false once unchecked, and says what that means", async () => {
			renderWithWork(createWork({ status: "active" }));
			const user = await edit("New");

			const checkbox = screen.getByRole("checkbox", { name: "Tell the agent" });
			await user.click(checkbox);
			expect(checkbox).toHaveAccessibleDescription(
				"The agent won't be told. It sees this change only if it reads the work again.",
			);
			await user.click(screen.getByRole("button", { name: "Save" }));

			expect(updateWork).toHaveBeenCalledWith({
				id: "work-1",
				...editor.sent("New"),
				notify: false,
			});
		});

		it("sends notify true when left checked", async () => {
			renderWithWork(createWork({ status: "active" }));
			const user = await edit("New");
			await user.click(screen.getByRole("button", { name: "Save" }));

			expect(updateWork).toHaveBeenCalledWith({
				id: "work-1",
				...editor.sent("New"),
				notify: true,
			});
		});

		it("starts checked again on the next edit", async () => {
			renderWithWork(createWork({ status: "active" }));
			const user = await edit("New");
			await user.click(
				screen.getByRole("checkbox", { name: "Tell the agent" }),
			);
			await user.click(screen.getByRole("button", { name: "Cancel" }));

			await edit("Again");
			expect(
				screen.getByRole("checkbox", { name: "Tell the agent" }),
			).toBeChecked();
		});

		it.each(["open", "stopped", "closed"] as const)(
			"offers nothing on a %s work, and always tells",
			async (status) => {
				renderWithWork(createWork({ status }));
				const user = await edit("New");

				expect(screen.queryByRole("checkbox")).toBeNull();
				await user.click(screen.getByRole("button", { name: "Save" }));
				expect(updateWork).toHaveBeenCalledWith({
					id: "work-1",
					...editor.sent("New"),
					notify: true,
				});
			},
		);
	});
});
