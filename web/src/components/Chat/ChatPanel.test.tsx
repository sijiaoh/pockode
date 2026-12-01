import { MEDIA_QUERIES, Sheet } from "@pockode/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render as rtlRender,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { JSONRPCErrorCode, JSONRPCErrorException } from "json-rpc-2.0";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SHORT_VIEWPORT_QUERY } from "../../hooks/useShortViewport";
import { useAgentOptionsStore } from "../../lib/agentOptionsStore";
import { useAgentRoleStore } from "../../lib/agentRoleStore";
import { clearAnswerIntent, requestAnswerPanel } from "../../lib/answerIntent";
import { uploadChatAttachment } from "../../lib/chatAttachments";
import { useInputStore } from "../../lib/inputStore";
import { useQuestionDraftStore } from "../../lib/questionDraftStore";
import {
	resetChatUIConfig,
	setChatUIConfig,
} from "../../lib/registries/chatUIRegistry";
import { useSessionDetailStore } from "../../lib/sessionDetailStore";
import { useSessionStore } from "../../lib/sessionStore";
import { useSettingsStore } from "../../lib/settingsStore";
import { useWorkStore } from "../../lib/workStore";
import { worktreeActions } from "../../lib/worktreeStore";
import * as fx from "../../test/chatItemsFixture";
import {
	createFakeCliAuth,
	makeLogin,
	makeOverview,
	resetCliLoginStore,
} from "../../test/cliAuthFixtures";
import {
	makeSessionDetail,
	makeSessionListItem,
} from "../../test/sessionFixtures";
import type {
	ChatDelta,
	ChatPage,
	ChatTurn,
	ChatUpdate,
	MessageItem,
	PageItem,
	PageTurn,
	QuestionItem,
} from "../../types/chatItems";
import type { GitStatus } from "../../types/git";
import type {
	SessionDetail,
	SessionMode,
	SessionTurn,
} from "../../types/message";
import type { AgentType } from "../../types/settings";
import type { WorkListItem } from "../../types/work";
import Sidebar from "../Layout/Sidebar";
import ResponsivePanel from "../ui/ResponsivePanel";
import ChatPanel from "./ChatPanel";

// Mock scrollTo (not available in jsdom)
Element.prototype.scrollTo = vi.fn();

/**
 * The panel reads two things request/response — a viewed session's metadata and
 * its transcript — so it needs a query client whether or not a test exercises
 * them. A fresh client per render keeps one test's cached answer out of the
 * next one.
 */
function render(ui: React.ReactElement) {
	const queryClient = new QueryClient({
		defaultOptions: {
			// `retryDelay`, not `retry`: these reads decide for themselves how many
			// attempts a failure is worth — a refusal none, anything else a few —
			// so switching retries off here would not reach them. Removing the wait
			// between attempts does, and leaves the behaviour under test intact.
			queries: { retry: false, retryDelay: 0 },
		},
	});
	return rtlRender(ui, {
		wrapper: ({ children }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		),
	});
}

// Mocked for the same reason the Project overlays below are: it reads the
// route, and this suite renders no router. The file overlay is the one used
// here that leaves the composer mounted, which is what makes it the honest
// stand-in for "an overlay came and went".
// The file view draws a heading of its own, as a page does; the others stand
// for a page that does not (yet). Its way back is the plain kind: the chat kind
// reads the route for its unread dot, and this suite renders no router.
vi.mock("../Files", async () => {
	const { default: PageHeader } = await import("../Layout/PageHeader");
	return {
		FileView: ({
			path,
			onBack,
			keyboardUp,
		}: {
			path: string;
			onBack: () => void;
			keyboardUp?: boolean;
		}) => (
			<div
				data-testid="file-view"
				data-keyboard-up={keyboardUp ? "" : undefined}
			>
				<PageHeader
					back={{ to: "parent", label: "Back", onClick: onBack }}
					title={path}
				/>
			</div>
		),
		FileEditor: ({ keyboardUp }: { keyboardUp?: boolean }) => (
			<div
				data-testid="file-editor"
				data-keyboard-up={keyboardUp ? "" : undefined}
			/>
		),
	};
});

vi.mock("../Git", () => ({
	GitWorkspace: ({ keyboardUp }: { keyboardUp?: boolean }) => (
		<div
			data-testid="git-workspace"
			data-keyboard-up={keyboardUp ? "" : undefined}
		/>
	),
}));

vi.mock("../Settings", () => ({
	SettingsPage: () => <div data-testid="settings-page" />,
}));

// Mock Project overlays to avoid router dependency
vi.mock("../Project", () => ({
	WorkListOverlay: () => <div data-testid="work-list-overlay" />,
	WorkDetailOverlay: () => <div data-testid="work-detail-overlay" />,
	AgentRoleListOverlay: () => <div data-testid="agent-role-list-overlay" />,
	AgentRoleDetailOverlay: () => <div data-testid="agent-role-detail-overlay" />,
}));

// Use vi.hoisted to ensure mockState is available when vi.mock factory runs
const mockState = vi.hoisted(() => ({
	// Mirrors ChatActions.sendMessage: it resolves once the server has the
	// message, and says nothing more — the record arrives on the subscription.
	sendMessage: vi.fn(
		(
			_sessionId: string,
			_messageId: string,
			_content: string,
			..._rest: unknown[]
		): Promise<void> => Promise.resolve(),
	),
	interrupt: vi.fn(() => Promise.resolve()),
	permissionResponse: vi.fn(() => Promise.resolve()),
	questionResponse: vi.fn(() => Promise.resolve()),
	chatMessagesSubscribe: vi.fn(),
	chatMessagesUnsubscribe: vi.fn(),
	// Typed as the real actions are: the default implementations, set in
	// beforeEach, answer the way the server does — by pushing the new value back.
	setSessionMode: vi.fn(
		(_sessionId: string, _mode: SessionMode): Promise<void> =>
			Promise.resolve(),
	),
	setSessionAgentType: vi.fn(
		(_sessionId: string, _agentType: AgentType): Promise<void> =>
			Promise.resolve(),
	),
	setSessionModel: vi.fn(
		(_sessionId: string, _model: string): Promise<void> => Promise.resolve(),
	),
	setSessionEffort: vi.fn(
		(_sessionId: string, _effort: string): Promise<void> => Promise.resolve(),
	),
	setSessionHTMLFirst: vi.fn(
		(_sessionId: string, _htmlFirst: boolean): Promise<void> =>
			Promise.resolve(),
	),
	startWork: vi.fn(() => Promise.resolve()),
	// Read only once the project is a repository; the review row's count.
	getStatus: vi.fn(
		(): Promise<GitStatus> => Promise.resolve({ staged: [], unstaged: [] }),
	),
	forkSession: vi.fn(),
	// The read-only pair: one session's metadata and one page of its transcript,
	// out of a worktree the connection is not bound to.
	sessionViewGet: vi.fn(),
	sessionViewHistory: vi.fn(),
	/** Whether the server *refused* a read, as opposed to failing to answer. */
	isInvalidParamsRejection: vi.fn((_error: unknown) => false),
	/** A send refused because the session is a permission reviewer. */
	isPermissionReviewerRejection: vi.fn((_error: unknown) => false),
	/** A send refused because the session is a helper session. */
	isHelperRejection: vi.fn((_error: unknown) => false),
	// Another session's detail, which a reviewer's page follows for the main
	// session's title.
	sessionDetailSubscribe: vi.fn(),
	sessionDetailUnsubscribe: vi.fn(() => Promise.resolve()),
	// The agents the server declares. The fork UI here is tested on an agent that
	// can be forked; the refusal has its own test below.
	listAgents: vi.fn(() =>
		Promise.resolve([{ type: "claude", fork_support: "any_message" }]),
	),
	// The `cli_auth.*` actions, swapped per test for a fake server
	// (test/cliAuthFixtures) that the sign-in sheet talks to.
	cliAuth: {} as Record<string, (...args: never[]) => unknown>,
	/** The newest `through_seq` the subscription has been given. */
	throughSeq: undefined as number | undefined,
	/** What the subscription delivers to; `push` writes to it. */
	listener: null as ((notification: ChatUpdate | ChatDelta) => void) | null,
	sessionDetail: null as SessionDetail | null,
	/**
	 * The message item each send became, in the order sent: what the default
	 * `sendMessage` answers with, as the server's reply names it.
	 */
	sent: [] as PageItem[],
	/** The page the default subscription answers with. */
	page: null as ChatPage | null,
	uuidCounter: 0,
}));

vi.mock("../../lib/wsStore", () => {
	const createMockActions = () => ({
		connect: vi.fn(),
		disconnect: vi.fn(),
		sendMessage: mockState.sendMessage,
		interrupt: mockState.interrupt,
		permissionResponse: mockState.permissionResponse,
		questionResponse: mockState.questionResponse,
		chatMessagesSubscribe: async (
			sessionId: string,
			listener: (notification: ChatUpdate | ChatDelta) => void,
		) => {
			mockState.listener = listener;
			const reply = await mockState.chatMessagesSubscribe(sessionId, listener);
			mockState.throughSeq = reply?.initial?.through_seq;
			return reply;
		},
		chatMessagesUnsubscribe: mockState.chatMessagesUnsubscribe,
		markSessionRead: vi.fn(() => Promise.resolve()),
		setSessionMode: mockState.setSessionMode,
		setSessionAgentType: mockState.setSessionAgentType,
		setSessionModel: mockState.setSessionModel,
		setSessionEffort: mockState.setSessionEffort,
		setSessionHTMLFirst: mockState.setSessionHTMLFirst,
		startWork: mockState.startWork,
		getStatus: mockState.getStatus,
		forkSession: mockState.forkSession,
		listAgents: mockState.listAgents,
		sessionViewGet: mockState.sessionViewGet,
		sessionViewHistory: mockState.sessionViewHistory,
		sessionDetailSubscribe: mockState.sessionDetailSubscribe,
		sessionDetailUnsubscribe: mockState.sessionDetailUnsubscribe,
		// The composer's command palette, which is one of the surfaces that can
		// be open over the answer panel. An empty list still draws it.
		listCommands: () => Promise.resolve([]),
		invalidateCommandCache: vi.fn(),
		...Object.fromEntries(
			[
				"cliAuthStatus",
				"cliAuthLogout",
				"cliLoginStart",
				"cliLoginSubmitCode",
				"cliLoginCancel",
				"cliLoginSubscribe",
				"cliLoginUnsubscribe",
				"cliProfileSubscribe",
				"cliProfileUnsubscribe",
				"cliProfileInspect",
				"cliProfileSwitch",
			].map((name) => [
				name,
				(...args: never[]) => mockState.cliAuth[name](...args),
			]),
		),
	});

	// One actions object for the whole file, not a fresh one per read: a hook
	// that resubscribes when its subscribe function changes identity — as the
	// session detail subscription does — would never stop.
	const actions = createMockActions();
	const state = { status: "connected", workDir: "", actions };

	const mockStore = ((selector: (state: unknown) => unknown) =>
		selector(state)) as unknown as {
		(selector: (state: unknown) => unknown): unknown;
		getState: () => typeof state;
	};

	mockStore.getState = () => state;

	// Reached by the viewed-session read, which has to tell "not there" from
	// "could not ask".
	return {
		useWSStore: mockStore,
		wsActions: actions,
		isInvalidParamsRejection: mockState.isInvalidParamsRejection,
		isPermissionReviewerRejection: mockState.isPermissionReviewerRejection,
		isHelperRejection: mockState.isHelperRejection,
		// The real check reads the JSON-RPC code: 0 is the transport's own.
		isServerRejection: (error: unknown) =>
			error instanceof JSONRPCErrorException && error.code !== 0,
	};
});

vi.mock("../../lib/chatAttachments", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../lib/chatAttachments")>()),
	uploadChatAttachment: vi.fn(),
}));

vi.mock("../../utils/uuid", () => ({
	generateUUID: () => `uuid-${++mockState.uuidCounter}`,
}));

/**
 * What `session.detail.subscribe` has put in the store — the only source of the
 * session's agent, model, effort, mode and activation, and of where it was
 * forked from.
 *
 * Written straight to the store because the subscription is the app shell's:
 * whether the session exists is what it answers, and the shell does not mount
 * the panel until it knows (see AppShell). The panel only ever reads.
 */
const seedSessionDetail = (overrides: Partial<SessionDetail> = {}) => {
	mockState.sessionDetail = makeSessionDetail({
		id: "test-session",
		title: "Test Chat",
		...overrides,
	});
	useSessionDetailStore
		.getState()
		.setDetail(mockState.sessionDetail.id, mockState.sessionDetail);
};

/**
 * A setting the server took, arriving the only way one does: as a push on the
 * session's own subscription. Nothing applies a setting locally, so a fake that
 * merely resolved would leave the control showing the old value forever.
 */
// jsdom does not scroll. Where the jump lands is MessageList's own test; here
// it only has to not throw.
Element.prototype.scrollIntoView = vi.fn();

const acceptSetting = (overrides: Partial<SessionDetail>) => {
	if (!mockState.sessionDetail) throw new Error("no session detail seeded");
	mockState.sessionDetail = { ...mockState.sessionDetail, ...overrides };
	useSessionDetailStore
		.getState()
		.setDetail(mockState.sessionDetail.id, mockState.sessionDetail);
};

/** One dropped entry, as `DataTransferItem` describes it. */
function dropItem(file: File, isDirectory = false) {
	return {
		kind: "file",
		getAsFile: () => file,
		webkitGetAsEntry: () => ({ isDirectory }),
	};
}

/**
 * A file drag over `target`, as far as the drop handlers read one. jsdom has no
 * `DragEvent` or `DataTransfer`; React dispatches on the type name.
 * `dropEffect` starts unset, so an assertion on it reads what the zone wrote.
 */
function dragFiles(target: Element, items: ReturnType<typeof dropItem>[] = []) {
	const dataTransfer = {
		types: ["Files"],
		dropEffect: "",
		files: [],
		items,
	};
	const fire = (type: string) => {
		const event = new MouseEvent(type, { bubbles: true, cancelable: true });
		Object.defineProperty(event, "dataTransfer", { value: dataTransfer });
		fireEvent(target, event);
		return event;
	};
	fire("dragenter");
	const over = fire("dragover");
	return {
		dataTransfer,
		/** Whether anything under the window claimed the drag. */
		claimed: over.defaultPrevented,
		drop: () => fire("drop"),
	};
}

describe("ChatPanel", () => {
	const defaultProps = {
		sessionId: "test-session",
		sessionTitle: "Test Chat",
		isSessionResolved: true,
		onUpdateTitle: vi.fn(),
	};

	/** The header's title, which opens the session panel. */
	const sessionTrigger = () =>
		screen.getByRole("button", { name: /^Session:/ });
	const sessionPanel = () =>
		screen.queryByRole("dialog", { name: defaultProps.sessionTitle });

	/**
	 * Delivers what the server sends the subscription, in order. An update no
	 * newer than what the subscription already holds is one the client rightly
	 * drops as already applied, so a test sending one would assert on nothing:
	 * it fails here instead.
	 */
	const push = (...notifications: (ChatUpdate | ChatDelta)[]) =>
		act(() => deliver(...notifications));

	/** `push` for a caller already inside `act`: a send the test drives. */
	const deliver = (...notifications: (ChatUpdate | ChatDelta)[]) => {
		for (const n of notifications) {
			if (n.type === "update" && n.through_seq !== undefined) {
				const held = mockState.throughSeq;
				if (held !== undefined && n.through_seq <= held) {
					throw new Error(
						`update through_seq ${n.through_seq} is not newer than ${held}`,
					);
				}
				mockState.throughSeq = n.through_seq;
			}
			mockState.listener?.(n);
		}
	};

	/**
	 * The server starting a turn — opened by `opener` when a message opened
	 * it, which the update carries into the turn.
	 */
	const startTurn = (opener?: PageItem): PageTurn => {
		// Its turn_started is a record of its own, after the message's.
		const started = opener
			? fx.turn({ ended: false, start_seq: fx.record() }, opener)
			: fx.turn({ ended: false, origin: "output", start_seq: fx.record() });
		const turn = started.turn as ChatTurn;
		push(
			fx.update({
				turns: [{ turn }],
				turnId: turn.turn_id,
				...(opener ? { items: [opener] } : {}),
			}),
		);
		return started;
	};

	/**
	 * `i` with what the CLI marked it with — an auth failure, a usage limit —
	 * added to its payload. Here rather than in the builders: a builder's body
	 * is scanned as a possible class helper (tests/classScan.ts), and one that
	 * names more drags unrelated classes into the contrast checks.
	 */
	const withPayload = <K extends "error" | "warning">(
		i: PageItem,
		kind: K,
		fields: NonNullable<PageItem[K]>,
	): PageItem => ({ ...i, [kind]: { ...i[kind], ...fields } });

	/** The server's first turn, opened by this tab's first send. */
	const startReply = () => startTurn(mockState.sent[0]);

	/** Items the server upserts into `t`, as they happen. */
	const say = (t: PageTurn, ...upserts: PageItem[]) =>
		push(fx.update({ turnId: t.turn?.turn_id, items: upserts }));

	/** The server ending `t`, completed unless `fields` say otherwise. */
	const endTurn = (t: PageTurn, fields: Partial<ChatTurn> = {}) =>
		push(fx.update({ turns: [fx.ended(t, fields)] }));

	beforeEach(() => {
		vi.clearAllMocks();
		mockState.sent = [];
		// What the server does with a send: records it under the id the client
		// sent it with, and tells every subscriber — the sender too.
		mockState.sendMessage.mockImplementation(
			async (_sessionId, messageId, content) => {
				const sent = fx.msg(content, { message_id: messageId });
				mockState.sent.push(sent);
				deliver(fx.update({ items: [sent] }));
			},
		);
		mockState.listener = null;
		mockState.throughSeq = undefined;
		fx.resetItems();
		mockState.uuidCounter = 0;
		mockState.page = fx.page([]);
		useSessionDetailStore.getState().clear();
		seedSessionDetail();
		mockState.setSessionMode.mockImplementation(async (_id, mode) =>
			acceptSetting({ mode }),
		);
		mockState.setSessionAgentType.mockImplementation(async (_id, agentType) =>
			acceptSetting({ agent_type: agentType }),
		);
		mockState.setSessionModel.mockImplementation(async (_id, model) =>
			acceptSetting({ model }),
		);
		mockState.setSessionEffort.mockImplementation(async (_id, effort) =>
			acceptSetting({ effort }),
		);
		mockState.setSessionHTMLFirst.mockImplementation(async (_id, htmlFirst) =>
			acceptSetting({ html_first: htmlFirst }),
		);
		// Default: subscribe returns empty history and ended state
		mockState.chatMessagesSubscribe.mockImplementation(() =>
			Promise.resolve({
				id: "sub-1",
				initial: {
					...mockState.page,
					turn: { phase: "idle", open: false, since: "" },
				},
			}),
		);
		mockState.chatMessagesUnsubscribe.mockResolvedValue(undefined);
		mockState.forkSession.mockReset();
		mockState.isInvalidParamsRejection.mockReturnValue(false);
		mockState.sessionViewGet.mockResolvedValue(
			makeSessionDetail({ id: "test-session", title: "Old Chat" }),
		);
		mockState.sessionViewHistory.mockResolvedValue(fx.page([]));
		useSessionStore.setState({ sessions: [] });
		useInputStore.setState({ inputs: {}, attachments: {} });
		useQuestionDraftStore.setState({ drafts: {}, restorable: {} });
		clearAnswerIntent();
		useWorkStore.getState().reset();
		useAgentRoleStore.getState().reset();
		worktreeActions.reset();
		// Stands in for the one options fetch the app shell does. Only Claude has
		// effort levels here, which is also how an agent without any is expressed.
		useAgentOptionsStore.getState().setModels({
			claude: [
				{ id: "opus", label: "Opus" },
				{ id: "sonnet", label: "Sonnet" },
			],
			codex: [{ id: "gpt-5.6-sol", label: "GPT-5.6 Sol" }],
		});
		useAgentOptionsStore.getState().setEfforts({
			claude: [
				{ id: "low", label: "Low" },
				{ id: "high", label: "High" },
			],
		});
	});

	// The work list is the overlay that also unmounts the composer, so the
	// rectangle the transcript sits in changes size under it — the hardest of
	// the overlays for the list to come back from, and the one the sheets it
	// raised have to be taken away by.
	const workList = { type: "work-list", segment: "current" } as const;

	// Helper to wait for history loading to complete
	const waitForHistoryLoad = async () => {
		await waitFor(() => {
			expect(
				screen.queryByLabelText("Loading conversation"),
			).not.toBeInTheDocument();
		});
	};

	// The work this session runs, as the global subscription would have it.
	const seedWork = (
		overrides: Partial<WorkListItem> & Pick<WorkListItem, "status">,
		steps?: string[],
	) => {
		useAgentRoleStore.getState().setRoles([
			{
				id: "role-1",
				name: "Engineer",
				role_prompt: "",
				steps,
				created_at: "2024-01-01T00:00:00Z",
				updated_at: "2024-01-01T00:00:00Z",
			},
		]);
		useWorkStore.getState().setWorks([
			{
				id: "work-1",
				type: "task",
				agent_role_id: "role-1",
				title: "Ship the status bar",
				activity: "idle",
				session_id: "test-session",
				updated_at: "2024-01-01T00:00:00Z",
				...overrides,
			},
		]);
	};

	const setWorkStatus = (status: WorkListItem["status"]) => {
		act(() => {
			useWorkStore
				.getState()
				.updateWorks((works) => works.map((w) => ({ ...w, status })));
		});
	};

	// A switch hands the panel the destination's id before anything else about the
	// destination is known. Whatever is still on screen belongs to the session the
	// user came from: showing it reads as having opened the wrong chat, and the
	// input would send the next message into it.
	// The strip says the session is watching by the rule its row is drawn by:
	// a settled turn with stories watched, and the stories' own work's wait
	// does not come into it (docs/lifecycle-ui.md §1.2).
	describe("the stories the chat watches", () => {
		const watchedStories = [{ id: "st1", title: "Ship the importer" }];

		it("says it is watching once the turn settles, and opens a story from the list", async () => {
			const user = userEvent.setup();
			const onOpenWorkDetail = vi.fn();
			seedSessionDetail({ watching: 1, watched_stories: watchedStories });
			render(
				<ChatPanel {...defaultProps} onOpenWorkDetail={onOpenWorkDetail} />,
			);
			await waitForHistoryLoad();

			expect(screen.getByText("Watching 1 story.")).toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: "Details" }));
			await user.click(screen.getByText("Ship the importer"));
			expect(onOpenWorkDetail).toHaveBeenCalledWith("st1");
		});

		it("leaves a running turn to say what it is doing", async () => {
			seedSessionDetail({
				watching: 1,
				watched_stories: watchedStories,
				turn: { phase: "running", open: true, since: "" },
			});
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(screen.queryByText(/^Watching/)).toBeNull();
		});
	});

	describe("the files the idle agent left changed", () => {
		const changed: GitStatus = {
			staged: [{ path: "b.ts", status: "M" }],
			unstaged: [
				{ path: "b.ts", status: "M" },
				{ path: "a.ts", status: "?" },
			],
		};

		beforeEach(() => {
			mockState.getStatus.mockResolvedValue(changed);
			worktreeActions.setIsGitRepo(true);
		});
		afterEach(() =>
			mockState.getStatus.mockResolvedValue({ staged: [], unstaged: [] }),
		);

		it("says how many once the agent is idle, and opens the review", async () => {
			const user = userEvent.setup();
			const onOpenReview = vi.fn();
			const onCanShow = vi.fn();
			render(
				<ChatPanel
					{...defaultProps}
					onOpenReview={onOpenReview}
					onReviewRowCanShowChange={onCanShow}
				/>,
			);

			expect(await screen.findByText("2 changed files")).toBeInTheDocument();
			expect(onCanShow).toHaveBeenLastCalledWith(true);
			await user.click(screen.getByRole("button", { name: "Review" }));
			expect(onOpenReview).toHaveBeenCalledOnce();
		});

		// The optimistic half of `turnOpen`: gone in the frame Send is pressed,
		// and the sidebar's watch told to stop with it.
		it("goes the moment the user sends", async () => {
			const user = userEvent.setup();
			const onCanShow = vi.fn();
			render(
				<ChatPanel
					{...defaultProps}
					onOpenReview={vi.fn()}
					onReviewRowCanShowChange={onCanShow}
				/>,
			);
			await screen.findByText("2 changed files");

			await user.type(screen.getByRole("textbox"), "commit it");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(screen.queryByText("2 changed files")).toBeNull();
			expect(onCanShow).toHaveBeenLastCalledWith(false);
		});

		// With the answer panel up the questions row is hidden, and this row
		// must not rise into its place under the card.
		it("stands down while a question waits", async () => {
			const onCanShow = vi.fn();
			seedSessionDetail({
				turn: {
					phase: "idle",
					open: false,
					since: "",
					unanswered: [
						{
							request_id: "q1",
							header: "Database",
							question: "Which database should I use?",
							options: [],
							multi_select: false,
							asked_at: "2024-01-01T00:00:00Z",
						},
					],
				},
			});
			render(
				<ChatPanel
					{...defaultProps}
					onOpenReview={vi.fn()}
					onReviewRowCanShowChange={onCanShow}
				/>,
			);
			await waitForHistoryLoad();

			expect(onCanShow).not.toHaveBeenCalledWith(true);
		});

		// The gate is what the sidebar's watch follows, so it is asserted
		// directly: the row would also stay away for want of a count.
		it("is not offered in a project without a repository", async () => {
			const onCanShow = vi.fn();
			act(() => worktreeActions.setIsGitRepo(false));
			render(
				<ChatPanel
					{...defaultProps}
					onOpenReview={vi.fn()}
					onReviewRowCanShowChange={onCanShow}
				/>,
			);
			await waitForHistoryLoad();

			expect(screen.queryByText(/changed files/)).toBeNull();
			expect(onCanShow).not.toHaveBeenCalledWith(true);
		});

		// Until the detail lands the turn is a placeholder that says idle, and a
		// running session would flash the row for a round trip.
		it("waits for the session's detail to say it is idle", async () => {
			const onCanShow = vi.fn();
			useSessionDetailStore.getState().clear();
			render(
				<ChatPanel
					{...defaultProps}
					onOpenReview={vi.fn()}
					onReviewRowCanShowChange={onCanShow}
				/>,
			);
			await waitForHistoryLoad();
			expect(onCanShow).not.toHaveBeenCalledWith(true);

			act(() => seedSessionDetail());
			expect(await screen.findByText("2 changed files")).toBeInTheDocument();
		});

		// A story waiting on its tasks is not done with the tree: they may be
		// editing it.
		it("stands down while the chat's work waits on its subtasks", async () => {
			const onCanShow = vi.fn();
			useWorkStore.getState().setWorks([
				{
					id: "w1",
					type: "story",
					title: "Ship the importer",
					status: "active",
					wait: "child",
					activity: "waiting_children",
					updated_at: "2024-01-01T00:00:00Z",
				},
			]);
			seedSessionDetail({ work_id: "w1" });
			render(
				<ChatPanel
					{...defaultProps}
					onOpenReview={vi.fn()}
					onReviewRowCanShowChange={onCanShow}
				/>,
			);
			await waitForHistoryLoad();

			expect(onCanShow).not.toHaveBeenCalledWith(true);
		});
	});

	describe("while the destination session is still resolving", () => {
		it("drops the previous session's messages and refuses to send", async () => {
			const user = userEvent.setup();
			const { rerender } = render(
				<ChatPanel {...defaultProps} sessionId="previous" />,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hello");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			expect(screen.getByText("Hello")).toBeInTheDocument();

			rerender(
				<ChatPanel
					{...defaultProps}
					sessionId="destination"
					sessionTitle=""
					isSessionResolved={false}
				/>,
			);

			expect(screen.queryByText("Hello")).not.toBeInTheDocument();
			expect(screen.getByLabelText("Loading conversation")).toBeInTheDocument();
			expect(screen.getByRole("textbox")).toBeDisabled();
			expect(screen.getByRole("button", { name: /Send/ })).toBeDisabled();
			// Subscribing now would target a session the connection can't see yet.
			expect(mockState.chatMessagesSubscribe).not.toHaveBeenCalledWith(
				"destination",
				expect.anything(),
			);
			expect(mockState.sendMessage).toHaveBeenCalledTimes(1);
			expect(mockState.sendMessage).not.toHaveBeenCalledWith(
				"destination",
				expect.anything(),
			);
		});

		it("opens the destination once it resolves", async () => {
			const { rerender } = render(
				<ChatPanel
					{...defaultProps}
					sessionId="destination"
					sessionTitle=""
					isSessionResolved={false}
				/>,
			);

			rerender(
				<ChatPanel
					{...defaultProps}
					sessionId="destination"
					sessionTitle="Destination"
				/>,
			);
			await waitForHistoryLoad();

			expect(mockState.chatMessagesSubscribe).toHaveBeenCalledWith(
				"destination",
				expect.anything(),
			);
			expect(screen.getByRole("textbox")).not.toBeDisabled();
		});
	});

	// The whole answering path, end to end: the strip offers it, the panel sends
	// it, and the card in the transcript settles when the update recording the
	// answer arrives — the sender is told like every other tab
	// (docs/answering-ui.md §3).
	describe("answering a posted question", () => {
		const question = {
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

		/**
		 * The answer panel. A dialog, because a backdrop dims the transcript
		 * behind it — but without `aria-modal`, because that backdrop stops at
		 * the transcript's edges and the composer, the strip and the bars stay
		 * usable, which `aria-modal` would deny.
		 */
		const answerPanel = () => screen.getByRole("dialog", { name: /question/ });

		/** The waiting question's item and the turn it was asked in. */
		let posted: PageItem;
		let asked: PageTurn;

		const seedUnansweredQuestion = () => {
			const go = fx.msg("go");
			posted = fx.question(question.question, {
				request_id: "q1",
				header: question.header,
				options: question.options,
				multi_select: false,
				asked_at: question.asked_at,
			});
			asked = fx.turn({ ended: false }, go, posted);
			mockState.page = fx.page([asked]);
			acceptSetting({
				turn: {
					phase: "idle",
					open: false,
					since: "",
					unanswered: [question],
				},
			});
		};

		/**
		 * What the server sends this tab once it takes an answer: the question
		 * settled. The message itself is left out — the sender builds it from
		 * the reply.
		 */
		const answerTaken = (answers: string[]) =>
			fx.update({
				turnId: asked.turn?.turn_id,
				items: [
					fx.changed(posted, {
						question: {
							...(posted.question as QuestionItem),
							status: "answered",
							answer: {
								request_id: "q1",
								header: question.header,
								question: question.question,
								answers,
								answered_at: "",
							},
						},
					}),
				],
			});

		/** What a reload leaves behind: a stored draft, not vouched for yet. */
		const seedStoredDraft = (requestId: string) =>
			useQuestionDraftStore.setState({
				restorable: {
					"test-session": {
						[requestId]: {
							labels: ["SQLite"],
							text: "",
							otherPicked: false,
							declined: false,
							note: "",
							answerNote: "",
						},
					},
				},
			});

		// The half of the persistence rule the user sees: what they typed before
		// the reload is on the block again, because the list the page came back to
		// still carries that question (docs/answering-ui.md §5).
		it("puts a stored draft back when the arriving list still carries its question", async () => {
			seedStoredDraft("q1");
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const panel = within(answerPanel());
			expect(panel.getByRole("radio", { name: /SQLite/ })).toBeChecked();
			expect(panel.getByText("1 of 1 ready")).toBeInTheDocument();
		});

		// The other half, and the reason persisting is safe at all: the question
		// was answered or withdrawn while the page was away, so its block never
		// appears and the draft goes without a word.
		it("drops a stored draft the arriving list has no question for", async () => {
			seedStoredDraft("gone");
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await waitFor(() =>
				expect(useQuestionDraftStore.getState().drafts["test-session"]).toEqual(
					{},
				),
			);
			const panel = within(answerPanel());
			expect(panel.getByRole("radio", { name: /SQLite/ })).not.toBeChecked();
		});

		it("shows itself for a waiting question and settles the card in the transcript", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			mockState.sendMessage.mockImplementationOnce(async (_s, messageId) => {
				deliver(
					fx.update({ items: [fx.msg("", { message_id: messageId })] }),
					answerTaken(["SQLite"]),
				);
			});
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			// The card is a record: it says Pending and holds no form.
			expect(screen.getByText("Pending")).toBeInTheDocument();

			// Nothing was pressed to get here. The question is on screen because
			// it is waiting, which is the whole of the rule.
			expect(answerPanel()).toBeInTheDocument();
			// And the app put it there, so the caret is left where it was.
			expect(answerPanel()).not.toHaveFocus();

			// Scoped to the panel: the composer below it has a Send of its own.
			const panel = within(answerPanel());
			await user.click(panel.getByRole("radio", { name: /SQLite/ }));
			await user.click(panel.getByRole("button", { name: "Send" }));

			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				// The server writes what the agent reads from the answers.
				"",
				[{ request_id: "q1", answers: ["SQLite"] }],
			);
			expect(await screen.findByText("Answered")).toBeInTheDocument();
			expect(screen.queryByText("Pending")).not.toBeInTheDocument();
		});

		// This tab's own answer, thrown away by a Stop whose record lands before
		// the send's reply does: the card must still find out.
		it("stops calling the card Answered when a Stop threw the answer away", async () => {
			const user = userEvent.setup();
			let reply: () => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise<void>((resolve) => {
					reply = resolve;
				}),
			);
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const panel = within(answerPanel());
			await user.click(panel.getByRole("radio", { name: /SQLite/ }));
			await user.click(panel.getByRole("button", { name: "Send" }));
			// The Stop's update reaches the sender too: it carries the message
			// it discarded, under the id this tab sent it with.
			const id = mockState.sendMessage.mock.calls[0][1];
			const answer = {
				request_id: "q1",
				header: question.header,
				question: question.question,
				answers: ["SQLite"],
				answered_at: "",
			};
			const sent = fx.msg("", {
				message_id: id,
				answering: [answer],
				discarded: true,
			});
			push(
				fx.update({
					turnId: asked.turn?.turn_id,
					turns: [
						{
							...fx.ended(asked, {
								outcome: "aborted",
								ended_by: "interrupted",
							}),
							discarded: [{ message_id: id, seq: sent.seq }],
						},
					],
					items: [
						sent,
						fx.changed(posted, {
							question: {
								...(posted.question as QuestionItem),
								status: "open",
								discarded_answer: answer,
								discarded_in: id,
							},
						}),
					],
				}),
			);
			await act(async () => reply());

			expect(await screen.findByText("Not read")).toBeInTheDocument();
			expect(screen.queryByText("Answered")).not.toBeInTheDocument();
		});

		// Nothing was written and nothing was delivered, so the transcript must
		// look exactly as it did — no phantom message, no error bubble under it.
		it("takes its echo back when the server refuses the whole message", async () => {
			const user = userEvent.setup();
			mockState.sendMessage.mockRejectedValueOnce(
				new Error(
					"that question is not waiting for an answer: q1 (answered by the user at 14:05)",
				),
			);
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const panel = within(answerPanel());
			await user.click(panel.getByRole("radio", { name: /SQLite/ }));
			await user.click(panel.getByRole("button", { name: "Send" }));

			expect(
				await screen.findByText("Already answered elsewhere."),
			).toBeInTheDocument();
			// The echo is drawn from its answers, so a bubble left behind would
			// say "SQLite" somewhere other than the panel's own option.
			expect(
				screen
					.queryAllByText("SQLite")
					.filter((el) => !answerPanel().contains(el)),
			).toHaveLength(0);
			expect(screen.getByText("Pending")).toBeInTheDocument();
		});

		// Where the backdrop stops. Dimming the composer as well would make this
		// a modal over the whole app, and the composer is where the user says
		// the thing none of the questions asked for.
		it("does not reach the composer", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(answerPanel()).toBeInTheDocument();

			// Not merely present: usable, and used. The Send picked here is the
			// composer's — the panel has one of its own, which is the point.
			await user.type(
				screen.getByPlaceholderText(/^Type a message/),
				"meanwhile",
			);
			const composerSend = screen
				.getAllByRole("button", { name: /^Send/ })
				.filter((button) => !answerPanel().contains(button));
			expect(composerSend).toHaveLength(1);
			await user.click(composerSend[0]);
			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"meanwhile",
				undefined,
			);
			expect(answerPanel()).toBeInTheDocument();
		});

		// The backdrop dims the transcript and swallows every press meant for it,
		// so `inert` is the same statement made to a keyboard and a screen
		// reader: without it every dimmed control would still be in the Tab
		// order — ahead of the panel, there being no focus trap — and still in
		// the accessibility tree, which for a conversation nobody can press
		// would be a lie.
		it("puts the transcript out of reach under the backdrop", async () => {
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(answerPanel()).toBeInTheDocument();
			const card = screen.getByText("Pending").closest("[inert]");
			expect(card).not.toBeNull();
			// The panel is not inside what it covers, or it would be inert too.
			expect(card?.contains(answerPanel())).toBe(false);
		});

		// `inert` blurs whatever was focused inside the transcript, and the
		// browser drops that focus on `<body>` — Tab would then restart at the
		// top of the page instead of entering the panel that took it away. The
		// panel catches it, and only in this one case: focus held in the
		// composer, the strip or the header stays where it is.
		it("catches the focus the transcript loses to it", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(
				within(answerPanel()).getByRole("button", { name: "Close" }),
			);
			// A control of the transcript's own, focused the way a keyboard user
			// reaches one.
			const card = screen.getAllByRole("button", { name: /Database/ })[0];
			act(() => card.focus());
			expect(card).toHaveFocus();

			// A second question arrives, which opens the panel over it.
			act(() =>
				acceptSetting({
					turn: {
						phase: "idle",
						open: false,
						since: "",
						unanswered: [
							question,
							{ ...question, request_id: "q2", header: "Region" },
						],
					},
				}),
			);

			expect(answerPanel()).toHaveFocus();
		});

		// The rescue is worth exactly the arrival that caused it. An overlay
		// unmounts the panel and brings it back with nobody having asked, and a
		// rescue held over from before would have it announce itself then — the
		// one thing an automatic re-show must not do.
		it("does not carry the rescue through an overlay", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(
				within(answerPanel()).getByRole("button", { name: "Close" }),
			);
			const card = screen.getAllByRole("button", { name: /Database/ })[0];
			act(() => card.focus());
			act(() =>
				acceptSetting({
					turn: {
						phase: "idle",
						open: false,
						since: "",
						unanswered: [
							question,
							{ ...question, request_id: "q2", header: "Region" },
						],
					},
				}),
			);
			expect(answerPanel()).toHaveFocus();

			rerender(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "file", path: "a.ts" }}
				/>,
			);
			rerender(<ChatPanel {...defaultProps} />);

			expect(answerPanel()).toBeInTheDocument();
			expect(answerPanel()).not.toHaveFocus();
		});

		// Escape does one thing per press. The session header stays lit beside
		// the panel, so what it opens sits over the panel and claims the key
		// first — without that, one press would put away a panel the user was
		// not even looking at.
		it("leaves Escape to whatever the lit header has opened over it", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(sessionTrigger());
			const info = sessionPanel;
			expect(info()).toBeInTheDocument();

			await user.keyboard("{Escape}");
			expect(info()).not.toBeInTheDocument();
			expect(answerPanel()).toBeInTheDocument();
		});

		// The same rule, and the same press, on the pointer side. Above the
		// expanded tier the header's panel is a dropdown anchored to its trigger
		// with no backdrop of its own, so the click that dismisses it lands on
		// the one thing dimmed behind it — this panel's backdrop. Everything
		// else that can be opened over the panel portals a backdrop of its own
		// and never reaches this one; this tier of this panel is the whole of
		// the overlap, and it costs the user an Answer they did not mean to
		// give up.
		it("leaves a backdrop press to the dropdown the lit header has opened", async () => {
			const user = userEvent.setup();
			const narrow = window.matchMedia;
			window.matchMedia = (query: string) =>
				({
					...narrow(query),
					matches: query === MEDIA_QUERIES.atLeastExpanded,
				}) as MediaQueryList;
			try {
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				await user.click(sessionTrigger());
				const info = sessionPanel;
				expect(info()).toBeInTheDocument();

				await user.click(screen.getByTestId("answer-panel-backdrop"));
				expect(info()).not.toBeInTheDocument();
				expect(answerPanel()).toBeInTheDocument();
			} finally {
				window.matchMedia = narrow;
			}
		});

		// The other direction of the same rule. The panel is a dialog, but only
		// over the transcript: the header it leaves lit is ordinary screen, so a
		// press in the panel has to dismiss what the header has open — the
		// exemption that spares a confirmation modal must not spare this.
		it("closes the lit header's dropdown when the press lands in it", async () => {
			const user = userEvent.setup();
			const narrow = window.matchMedia;
			window.matchMedia = (query: string) =>
				({
					...narrow(query),
					matches: query === MEDIA_QUERIES.atLeastExpanded,
				}) as MediaQueryList;
			try {
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				await user.click(sessionTrigger());
				const info = sessionPanel;
				expect(info()).toBeInTheDocument();

				const panel = answerPanel();
				if (!panel) throw new Error("the panel should be up");
				await user.click(panel);
				expect(info()).not.toBeInTheDocument();
				expect(answerPanel()).toBeInTheDocument();
			} finally {
				window.matchMedia = narrow;
			}
		});

		// The composer's palette is the other one, and unlike the header's
		// dropdown it hangs with no backdrop at every width, not on wide screens
		// alone.
		it("leaves a backdrop press to the palette the lit composer has opened", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(screen.getByRole("button", { name: "Add" }));
			await user.click(screen.getByRole("menuitem", { name: "Commands" }));
			const palette = () => screen.queryByRole("listbox");
			await waitFor(() => expect(palette()).toBeInTheDocument());

			await user.click(screen.getByTestId("answer-panel-backdrop"));
			expect(palette()).not.toBeInTheDocument();
			expect(answerPanel()).toBeInTheDocument();
		});

		// Escape is the chat's interrupt, and that is not what a user pressing it
		// at a dimmed transcript means. The panel owns the key while it is up,
		// ChatPanel's own listener stands down, and the press that follows the
		// panel's departure interrupts as it always did — the mistake in this
		// direction costs one press, and in the other it ends the agent's turn
		// for good.
		it("takes Escape from the interrupt while it is up", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			// An open turn, so an interrupt is on offer at all.
			act(() =>
				acceptSetting({
					turn: {
						phase: "running",
						open: true,
						since: "2024-01-01T00:00:00Z",
						unanswered: [question],
					},
				}),
			);

			await user.keyboard("{Escape}");
			expect(
				screen.queryByRole("dialog", { name: /question/ }),
			).not.toBeInTheDocument();
			expect(mockState.interrupt).not.toHaveBeenCalled();

			await user.keyboard("{Escape}");
			expect(mockState.interrupt).toHaveBeenCalled();
		});

		// The panel is the strip's second row, said in full. Closing gives the row
		// back, and its Answer button is the one way back in — there is no second
		// button anywhere.
		it("trades the strip's question row for the panel, and back", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(
				screen.queryByText("1 question is waiting for your answer."),
			).not.toBeInTheDocument();

			await user.click(
				within(answerPanel()).getByRole("button", { name: "Close" }),
			);
			expect(
				screen.queryByRole("dialog", { name: /question/ }),
			).not.toBeInTheDocument();
			expect(
				screen.getByText("1 question is waiting for your answer."),
			).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Answer" }));
			expect(answerPanel()).toBeInTheDocument();
		});

		// Whether the panel is open is held, never read off the unanswered list.
		// Derived, it would vanish in the frame the last question is answered from
		// another tab — taking a half-typed answer with it.
		it("stays up when the last question is answered from somewhere else", async () => {
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			act(() =>
				acceptSetting({
					turn: {
						phase: "idle",
						open: false,
						since: "",
						unanswered: [],
					},
				}),
			);

			expect(answerPanel()).toBeInTheDocument();
			expect(screen.getByText("Nothing left to answer.")).toBeInTheDocument();
		});

		// The panel stays up when a permission request arrives over it — nothing
		// vanishes under the user's hand. But the card the strip offers to jump
		// to is behind the backdrop and `inert`, so this row is the only way left
		// to reach it at all; the jump closes the panel, which costs nothing but
		// a tap on `Answer`.
		//
		// Focus is the half of this that can be lost without anything looking
		// wrong: an `inert` subtree drops a `focus()` into it silently, so a jump
		// fired before the close is on the screen still scrolls and still
		// highlights, and leaves the keyboard user on `<body>`.
		it("gets out of the way of a jump to a covered request", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			push(
				fx.update({
					turnId: asked.turn?.turn_id,
					items: [
						fx.awaiting("Edit", { file_path: "/etc/hosts" }, "req-9", {
							tool_use_id: "tool-9",
						}),
					],
				}),
			);
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-9",
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
						unanswered: [question],
					},
				}),
			);
			// The panel is not what closes under a permission request.
			expect(answerPanel()).toBeInTheDocument();

			await user.click(
				screen.getByRole("button", { name: /^Show permission request/ }),
			);

			expect(
				screen.queryByRole("dialog", { name: /question/ }),
			).not.toBeInTheDocument();

			const card = document.querySelector<HTMLElement>(
				"[data-permission-request-id='req-9']",
			);
			expect(card).not.toBeNull();
			if (!card) return;
			expect(
				within(card).getByRole("button", { name: "Allow" }),
			).toBeInTheDocument();
			expect(card?.closest("[inert]")).toBeNull();
			expect(card?.querySelector("button")).toHaveFocus();
		});

		// The background row's tasks take the same way to their rows
		// (docs/lifecycle-ui.md §2.2): the panel covering the transcript closes
		// first, so the focus the jump ends on is not dropped into `inert`.
		it("gets out of the way of a jump to a background task's row", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			push(
				fx.update({
					turnId: asked.turn?.turn_id,
					items: [
						fx.tool(
							"Bash",
							{ command: "npm run build", run_in_background: true },
							{
								tool_use_id: "tool-bg",
								status: "background",
								backgrounded: true,
								placeholder: "Command running in background with ID: bash_1",
								result: {
									text: "Command running in background with ID: bash_1",
									subtype: "background_started",
								},
							},
						),
					],
				}),
			);
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{ kind: "background", raised_at: "2024-01-01T00:00:00Z" },
						],
						unanswered: [question],
					},
				}),
			);
			// With the panel up, its question row gives way to the wait's.
			expect(answerPanel()).toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: "Details" }));
			await user.click(
				within(
					screen.getByRole("list", { name: "Background tasks" }),
				).getByRole("button"),
			);

			expect(
				screen.queryByRole("dialog", { name: /question/ }),
			).not.toBeInTheDocument();
			const row = document.querySelector<HTMLElement>(
				"[data-tool-use-id='tool-bg']",
			);
			expect(row?.closest("[inert]")).toBeNull();
			expect(row).toHaveClass("jump-highlight");
			expect(row?.querySelector("button")).toHaveFocus();
		});

		// Unlike the jump, answering needs nothing from the transcript, and it is
		// what lets the panel's own send through afterwards.
		it("leaves the panel up when the strip answers a permission request", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			push(
				fx.update({
					turnId: asked.turn?.turn_id,
					items: [
						fx.awaiting("Bash", { command: "npm test" }, "req-9", {
							tool_use_id: "tool-9",
						}),
					],
				}),
			);
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-9",
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
						unanswered: [question],
					},
				}),
			);

			const allow = () =>
				within(
					screen.getByRole("group", { name: "Permission request" }),
				).getByRole("button", { name: "Allow" });
			await waitFor(() => expect(allow().closest("[inert]")).toBeNull());
			await user.click(allow());

			expect(mockState.permissionResponse).toHaveBeenCalledWith(
				expect.objectContaining({ request_id: "req-9", choice: "allow" }),
			);
			expect(answerPanel()).toBeInTheDocument();
		});

		// The jump closes the panel from outside, so it stands down mid-send like
		// the panel's own ways out. Here that matters most: the send is refused
		// *because of* the permission request, and a panel closed before the
		// refusal lands takes the one explanation of it away.
		it("holds the jump while the panel is sending", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-9",
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
						unanswered: [question],
					},
				}),
			);

			let refuse: (reason: Error) => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise((_resolve, reject) => {
					refuse = reject;
				}),
			);
			await user.click(
				within(answerPanel()).getByRole("radio", { name: /SQLite/ }),
			);
			await user.click(
				within(answerPanel()).getByRole("button", { name: "Send" }),
			);

			const jump = screen.getByRole("button", { name: "Jump to request" });
			expect(jump).toBeDisabled();

			await act(async () =>
				refuse(
					new Error(
						"this turn is waiting for an answer to the request on screen",
					),
				),
			);

			expect(
				within(answerPanel()).getByText(/waiting for a permission decision/),
			).toBeInTheDocument();
			expect(jump).toBeEnabled();
		});

		// The panel outlives an overlay, but the tap that opened it does not:
		// coming back from a file or a diff is the app re-showing the panel, and
		// an automatic re-show must not pull the caret out of the composer.
		it("stops taking focus once an overlay has been through", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			// Asked for by hand, so it is read out: close it and press Answer.
			await user.click(
				within(answerPanel()).getByRole("button", { name: "Close" }),
			);
			await user.click(screen.getByRole("button", { name: "Answer" }));
			expect(answerPanel()).toHaveFocus();

			rerender(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "file", path: "a.ts" }}
				/>,
			);
			rerender(<ChatPanel {...defaultProps} />);

			// Back, because closing it was never asked for — but it is the app
			// that brought it back, so the caret stays where the user left it.
			expect(answerPanel()).toBeInTheDocument();
			expect(answerPanel()).not.toHaveFocus();
		});

		// The work detail is an overlay over this very panel, so its `Answer` on a
		// question of the session already on screen navigates nowhere but out of
		// the overlay. The intent still has to be read, or that entry point does
		// nothing at all.
		it("opens on the question the work detail named, with no session switch", async () => {
			seedUnansweredQuestion();
			const { rerender } = render(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "work-detail", workId: "w1", segment: "current" }}
				/>,
			);
			await waitForHistoryLoad();

			requestAnswerPanel({ sessionId: "test-session", requestId: "q1" });
			rerender(<ChatPanel {...defaultProps} />);

			expect(answerPanel()).toBeInTheDocument();
			// A user action, so it is read out rather than left to be noticed.
			expect(answerPanel()).toHaveFocus();
		});

		// A posted question does not block the turn, so nothing about sending is
		// refused while one is open.
		it("leaves the composer alone", async () => {
			const user = userEvent.setup();
			seedUnansweredQuestion();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(
				screen.getByPlaceholderText(/^Type a message/),
				"an ordinary message",
			);
			// The panel has a Send of its own; this one is the composer's.
			await user.click(
				screen
					.getAllByRole("button", { name: /^Send/ })
					.filter((button) => !answerPanel().contains(button))[0],
			);

			// It answers nothing: no `answering`, and the card stays Pending.
			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"an ordinary message",
				undefined,
			);
			expect(screen.getByText("Pending")).toBeInTheDocument();
		});

		// A phone with the soft keyboard up leaves the card about 19px of body to
		// say a question in, because the panel is sharing what is left of the
		// screen with chrome that has nothing to do with answering. The room is
		// taken back by folding that chrome away, and the card takes it on the
		// same flag — its whole rectangle, its header folded into the footer — so the
		// card's short shape never shows without the fold, nor the fold without
		// it (docs/answering-ui.md §3, "Room on a short viewport").
		describe("on a short viewport", () => {
			/**
			 * A `matchMedia` that answers the height gate live and hands every other
			 * query to the suite's own mock, so nothing else in the panel changes
			 * shape underneath these tests.
			 */
			const installShortViewport = () => {
				const original = window.matchMedia;
				const listeners = new Set<(e: MediaQueryListEvent) => void>();
				let short = false;
				let coarse = false;
				window.matchMedia = (query: string) => {
					// Read once, before render: nothing here swaps the pointer mid-test.
					if (query === MEDIA_QUERIES.primaryCoarsePointer) {
						return { ...original(query), matches: coarse } as MediaQueryList;
					}
					if (query !== SHORT_VIEWPORT_QUERY) return original(query);
					return {
						// A getter, not a snapshot: the real `matches` is live on the
						// MediaQueryList, and `useMediaQuery` holds on to one.
						get matches() {
							return short;
						},
						media: query,
						addEventListener: (
							_: string,
							fn: (e: MediaQueryListEvent) => void,
						) => listeners.add(fn),
						removeEventListener: (
							_: string,
							fn: (e: MediaQueryListEvent) => void,
						) => listeners.delete(fn),
					} as unknown as MediaQueryList;
				};
				return {
					set(next: boolean) {
						short = next;
						act(() => {
							for (const fn of listeners) {
								fn({
									matches: next,
									media: SHORT_VIEWPORT_QUERY,
								} as MediaQueryListEvent);
							}
						});
					},
					/** A finger as the primary pointer. Call before rendering. */
					touch() {
						coarse = true;
					},
					restore() {
						window.matchMedia = original;
					},
				};
			};

			let viewport: ReturnType<typeof installShortViewport>;
			beforeEach(() => {
				viewport = installShortViewport();
			});
			afterEach(() => viewport.restore());

			// Under a permission request the placeholder is the reason Send is
			// refused, so both are the composer.
			const composer = () =>
				screen.queryByPlaceholderText(
					/^(Type a message|Allow or deny to send)/,
				);
			/**
			 * Whether the card is in its folded shape. jsdom lays nothing out, so
			 * the cap is read off the class it is written in; the padding rides on
			 * the same prop and is AnswerPanel's own test to hold.
			 */
			const cardTakesTheRoom = () =>
				answerPanel().classList.contains("max-h-full");
			/** Moves the caret into the card, which is the second of the three. */
			const answerInThePanel = async (
				user: ReturnType<typeof userEvent.setup>,
			) => {
				await user.click(
					within(answerPanel()).getByRole("radio", { name: /SQLite/ }),
				);
			};

			it("folds the composer away while the user answers", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				// The panel being up is not enough on its own: until the caret is in
				// the card, the chrome below it is still the user's.
				expect(composer()).toBeInTheDocument();
				expect(cardTakesTheRoom()).toBe(false);

				await answerInThePanel(user);

				expect(composer()).not.toBeInTheDocument();
				expect(cardTakesTheRoom()).toBe(true);
			});

			// Folded only by a card on the screen: one focused when a Git detail
			// opened is unmounted without a blur, and must not take the composer
			// away from the page with it.
			it("leaves the composer to a Git detail opened from the card", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				worktreeActions.setIsGitRepo(true);
				seedUnansweredQuestion();
				const { rerender } = render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);
				expect(composer()).not.toBeInTheDocument();

				rerender(
					<ChatPanel
						{...defaultProps}
						overlay={{ type: "diff", path: "a.ts", staged: false }}
					/>,
				);

				expect(composer()).toBeInTheDocument();
			});

			// Files dropped there would go into a draft nobody can see.
			it("refuses a drop while the composer is folded away", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);

				const drag = dragFiles(answerPanel(), [
					dropItem(new File(["a"], "a.txt")),
				]);
				expect(drag.dataTransfer.dropEffect).toBe("none");
				expect(
					screen.getByText("Close the question card to attach files"),
				).toBeInTheDocument();
				drag.drop();
				expect(uploadChatAttachment).not.toHaveBeenCalled();
			});

			// The strip is what is deliberately *not* folded, and this is why: a
			// permission request can arrive while the panel is up, the server
			// refuses answers until it is dealt with, and the strip's first row is
			// the only route to the card holding it (§2, §7). Folding the strip
			// for the room would wall the user in.
			it("keeps the strip, and with it the way to a permission request", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);
				expect(composer()).not.toBeInTheDocument();

				act(() =>
					acceptSetting({
						turn: {
							phase: "blocked",
							open: true,
							since: "2024-01-01T00:00:00Z",
							blockers: [
								{
									kind: "permission",
									request_id: "req-9",
									raised_at: "2024-01-01T00:00:00Z",
								},
							],
							unanswered: [question],
						},
					}),
				);

				expect(
					screen.getByRole("button", { name: "Jump to request" }),
				).toBeInTheDocument();
				// And taking it is a way out of the collapse as well: the panel
				// closes on its way, so the chrome comes back with it.
				await user.click(
					screen.getByRole("button", { name: "Jump to request" }),
				);
				expect(composer()).toBeInTheDocument();
			});

			// Stop lives on the folded bar, and this is the whole of what that
			// costs: one press outside the card, or the press that closes the
			// panel, and it is back. Worth stating because Stop is one of the
			// user's two exits from a blocked turn (§2).
			it("gives Stop back with the bar, on the press that leaves the card", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				acceptSetting({
					turn: {
						phase: "running",
						open: true,
						since: "2024-01-01T00:00:00Z",
						unanswered: [question],
					},
				});
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				const stop = () => screen.queryByRole("button", { name: "Stop" });
				expect(stop()).toBeInTheDocument();

				await answerInThePanel(user);
				expect(stop()).not.toBeInTheDocument();

				await user.click(screen.getByRole("banner"));
				await waitFor(() => expect(stop()).toBeInTheDocument());
			});

			it("brings them back when the caret leaves the card", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);
				expect(composer()).not.toBeInTheDocument();

				// A press on the session header is a press on lit, reachable screen
				// — the panel stays up, and the chrome it was borrowing room from
				// comes back with the caret.
				await user.click(screen.getByRole("banner"));

				await waitFor(() => expect(composer()).toBeInTheDocument());
				expect(cardTakesTheRoom()).toBe(false);
			});

			it("brings them back when the viewport grows again", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);
				expect(composer()).not.toBeInTheDocument();

				// The keyboard going down is the ordinary case of this, and nothing
				// about the caret has changed.
				viewport.set(false);

				expect(composer()).toBeInTheDocument();
				expect(cardTakesTheRoom()).toBe(false);
			});

			// The one this gate exists for. A question arriving over somebody
			// mid-sentence must not take the sentence, the composer and the
			// keyboard away under them.
			it("leaves the composer alone while the user is typing in it", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				const textarea = composer();
				if (!textarea) throw new Error("the composer should be up");
				await user.type(textarea, "half a sentence");

				expect(composer()).toHaveValue("half a sentence");
				expect(cardTakesTheRoom()).toBe(false);
				// Under a mouse the card stays, too: there is no soft keyboard to
				// make room for, and the composer that focuses itself on mount
				// would otherwise send the card away on every press that left it.
				expect(answerPanel()).not.toHaveAttribute("inert");
			});

			// The converse of the fold: with the caret in the composer on a touch
			// screen, the card is what gives way, to the very form a close leaves
			// — the strip's `Answer` row — without being closed
			// (docs/answering-ui.md §3, "Room on a short viewport").
			describe("with the caret in the composer under a thumb", () => {
				/** Off the screen and out of reach, but still mounted. */
				const cardYielded = () =>
					answerPanel().closest("[inert]") !== null &&
					answerPanel().closest(".invisible") !== null;
				const answerRow = () =>
					screen.queryByRole("button", { name: "Answer" });

				const typeInComposer = async (
					user: ReturnType<typeof userEvent.setup>,
				) => {
					const textarea = composer();
					if (!textarea) throw new Error("the composer should be up");
					await user.type(textarea, "half a sentence");
				};

				const renderYielded = async () => {
					const user = userEvent.setup();
					viewport.touch();
					viewport.set(true);
					seedUnansweredQuestion();
					render(<ChatPanel {...defaultProps} />);
					await waitForHistoryLoad();
					return user;
				};

				it("steps the card aside for the strip's Answer row", async () => {
					const user = await renderYielded();
					expect(cardYielded()).toBe(false);
					expect(answerRow()).not.toBeInTheDocument();

					await typeInComposer(user);

					expect(cardYielded()).toBe(true);
					expect(answerRow()).toBeInTheDocument();
					// Nothing is dimmed any more, so nothing is out of reach either.
					expect(screen.getByText("Pending").closest("[inert]")).toBeNull();
					expect(composer()).toHaveValue("half a sentence");
				});

				// Stepping aside is not a close: the card that comes back is the
				// one that left — same element, so the same scroll position — with
				// the pick still in it, and it takes nothing on its way back.
				it("brings the card back as it was when the viewport grows", async () => {
					const user = await renderYielded();
					await answerInThePanel(user);
					await user.click(screen.getByRole("banner"));
					await waitFor(() => expect(composer()).toBeInTheDocument());
					const card = answerPanel();

					await typeInComposer(user);
					expect(cardYielded()).toBe(true);

					viewport.set(false);

					expect(cardYielded()).toBe(false);
					expect(answerPanel()).toBe(card);
					expect(
						within(card).getByRole("radio", { name: /SQLite/ }),
					).toBeChecked();
					expect(composer()).toHaveFocus();
				});

				it("brings the card back when the caret leaves the composer", async () => {
					const user = await renderYielded();
					await typeInComposer(user);
					expect(cardYielded()).toBe(true);

					await user.click(screen.getByRole("banner"));

					expect(cardYielded()).toBe(false);
					expect(answerRow()).not.toBeInTheDocument();
				});

				// Escape in the composer meant "put the questions away" before the
				// card stepped aside, and still does: it closes, so the keyboard
				// going down does not bring the card back — and it is still not an
				// interrupt.
				it("closes on Escape without interrupting", async () => {
					const user = await renderYielded();
					act(() =>
						acceptSetting({
							turn: {
								phase: "running",
								open: true,
								since: "2024-01-01T00:00:00Z",
								unanswered: [question],
							},
						}),
					);
					await typeInComposer(user);
					expect(cardYielded()).toBe(true);

					await user.keyboard("{Escape}");

					expect(
						screen.queryByRole("dialog", { name: /question/ }),
					).not.toBeInTheDocument();
					expect(mockState.interrupt).not.toHaveBeenCalled();
					viewport.set(false);
					expect(
						screen.queryByRole("dialog", { name: /question/ }),
					).not.toBeInTheDocument();
				});

				// The press ends the yield itself rather than waiting for the
				// composer's blur: focus cannot enter an `inert` card, and which of
				// the two a phone delivers first is not promised. `fireEvent` so
				// that no blur comes at all.
				it("takes the caret into the card on Answer, with no blur first", async () => {
					const user = await renderYielded();
					await typeInComposer(user);
					const answer = answerRow();
					if (!answer) throw new Error("the Answer row should be up");

					await act(async () => fireEvent.click(answer));

					expect(cardYielded()).toBe(false);
					expect(answerPanel()).toHaveFocus();
					// And the caret being in the card is what folds the chrome.
					expect(composer()).not.toBeInTheDocument();
				});

				// The ordinary press, which is the hard one: a press that moved focus
				// would blur the composer first, end the aside and take the row away
				// before its own click arrived. The row keeps the caret until then.
				it("takes the caret into the card on an ordinary press of Answer", async () => {
					const user = await renderYielded();
					await typeInComposer(user);
					const answer = answerRow();
					if (!answer) throw new Error("the Answer row should be up");

					await user.click(answer);

					expect(cardYielded()).toBe(false);
					expect(answerPanel()).toHaveFocus();
				});

				// While the card is aside the transcript is live, and a control
				// focused there is blurred onto `<body>` the moment the card comes
				// back over it — the same drop its first arrival is rescued from.
				it("catches the focus the transcript loses when it comes back", async () => {
					const user = await renderYielded();
					await typeInComposer(user);

					const card = screen.getAllByRole("button", { name: /Database/ })[0];
					act(() => card.focus());

					expect(cardYielded()).toBe(false);
					expect(answerPanel()).toHaveFocus();
				});

				// The question that arrives mid-sentence is the case §4 protects:
				// it shows up as the row's count, and nothing rises over the
				// composer.
				it("lets a question arriving mid-sentence wait on the row", async () => {
					const user = await renderYielded();
					await typeInComposer(user);

					act(() =>
						acceptSetting({
							turn: {
								phase: "idle",
								open: false,
								since: "",
								unanswered: [
									question,
									{ ...question, request_id: "q2", header: "Region" },
								],
							},
						}),
					);

					expect(cardYielded()).toBe(true);
					expect(
						screen.getByText("2 questions are waiting for your answer."),
					).toBeInTheDocument();
					expect(composer()).toHaveFocus();
				});
			});

			// And when the user does go into the card, the half-sentence is not
			// lost with the bar that was holding it: the draft lives in the input
			// store, keyed by session.
			it("keeps what was typed in the composer when it does fold", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				const textarea = composer();
				if (!textarea) throw new Error("the composer should be up");
				await user.type(textarea, "half a sentence");
				await answerInThePanel(user);
				expect(composer()).not.toBeInTheDocument();

				await user.keyboard("{Escape}");

				expect(
					screen.queryByRole("dialog", { name: /question/ }),
				).not.toBeInTheDocument();
				expect(composer()).toHaveValue("half a sentence");
			});

			// A card unmounted under the caret fires no blur, so "focus is in the
			// card" cannot be left to the card's own last word: a panel that
			// opens again would open already folded, with nobody in it. Here the
			// second question brings the panel back by itself (§4: nobody named
			// it, so it takes no focus) — which is exactly the state condition
			// two exists to protect.
			it("opens again with the chrome up, not with the last visit's focus", async () => {
				const user = userEvent.setup();
				viewport.set(true);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);
				expect(composer()).not.toBeInTheDocument();

				await user.keyboard("{Escape}");
				expect(composer()).toBeInTheDocument();

				act(() =>
					acceptSetting({
						turn: {
							phase: "idle",
							open: false,
							since: "",
							unanswered: [
								question,
								{ ...question, request_id: "q2", header: "Region" },
							],
						},
					}),
				);

				expect(answerPanel()).toBeInTheDocument();
				expect(composer()).toBeInTheDocument();
			});

			it("changes nothing on a viewport with room to spare", async () => {
				const user = userEvent.setup();
				viewport.set(false);
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await answerInThePanel(user);

				expect(composer()).toBeInTheDocument();
				expect(cardTakesTheRoom()).toBe(false);
			});
		});

		// Closing says "not now", and it is worth exactly that: this one stretch
		// of looking at this chat. An unanswered question is where the work has
		// stopped, so going away and coming back puts it back on screen — the
		// rule is one sentence and takes no exceptions, least of all for the
		// overlays that sit right on top of the chat (docs/answering-ui.md §4).
		describe("after the user closes it", () => {
			const closeThePanel = async (
				user: ReturnType<typeof userEvent.setup>,
			) => {
				await user.click(
					within(answerPanel()).getByRole("button", { name: "Close" }),
				);
				expect(
					screen.queryByRole("dialog", { name: /question/ }),
				).not.toBeInTheDocument();
			};

			it("stays closed for the rest of this visit", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				// The same list arriving again is not a new question, and must not
				// undo what the user just did.
				act(() =>
					acceptSetting({
						turn: {
							phase: "idle",
							open: false,
							since: "",
							unanswered: [question],
						},
					}),
				);
				expect(
					screen.queryByRole("dialog", { name: /question/ }),
				).not.toBeInTheDocument();
				expect(
					screen.getByText("1 question is waiting for your answer."),
				).toBeInTheDocument();
			});

			// A question that arrived while the panel was up has been shown, so the
			// close covers it too. Counting only what was there when the panel
			// opened would put the panel straight back up on the next render.
			it("stays closed over a question that arrived while it was up", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				act(() =>
					acceptSetting({
						turn: {
							phase: "idle",
							open: false,
							since: "",
							unanswered: [
								question,
								{ ...question, request_id: "q2", header: "Cache" },
							],
						},
					}),
				);
				expect(within(answerPanel()).getByText("Cache")).toBeInTheDocument();

				await closeThePanel(user);
				expect(
					screen.queryByRole("dialog", { name: /question/ }),
				).not.toBeInTheDocument();
			});

			it("comes back after a look at another session", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				const { rerender } = render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				rerender(<ChatPanel {...defaultProps} sessionId="elsewhere" />);
				await waitForHistoryLoad();
				rerender(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(answerPanel()).toBeInTheDocument();
			});

			it("comes back after an overlay over the transcript", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				const { rerender } = render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				rerender(
					<ChatPanel
						{...defaultProps}
						overlay={{ type: "file", path: "a.ts" }}
					/>,
				);
				rerender(<ChatPanel {...defaultProps} />);

				expect(answerPanel()).toBeInTheDocument();
				// Brought back by the app, so it does not take the caret.
				expect(answerPanel()).not.toHaveFocus();
			});

			it("comes back when the work list leads back into the session", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				const { rerender } = render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				// The way in from a work item or a notification: an overlay closes
				// and the session changes in the same step.
				rerender(
					<ChatPanel
						{...defaultProps}
						sessionId="elsewhere"
						overlay={{ type: "work-list", segment: "current" }}
					/>,
				);
				rerender(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(answerPanel()).toBeInTheDocument();
			});

			it("comes back after a reload", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				const { unmount } = render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				// A reload keeps nothing of this: the flag is memory, and memory is
				// what the page just threw away.
				unmount();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(answerPanel()).toBeInTheDocument();
			});

			it("comes back for a question it has not shown before", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				act(() =>
					acceptSetting({
						turn: {
							phase: "idle",
							open: false,
							since: "",
							unanswered: [
								question,
								{ ...question, request_id: "q2", header: "Cache" },
							],
						},
					}),
				);

				// "Not now" was said about what was on screen at the time. This one
				// was not.
				expect(answerPanel()).toBeInTheDocument();
			});

			// A Stop threw away the message answering it before the agent read it,
			// so the server lists the question again. The close was about it
			// waiting, and it has been answered since.
			it("comes back for a question whose answer was taken back", async () => {
				const user = userEvent.setup();
				seedUnansweredQuestion();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				await closeThePanel(user);

				const listing = (unanswered: (typeof question)[]) =>
					act(() =>
						acceptSetting({
							turn: { phase: "idle", open: false, since: "", unanswered },
						}),
					);
				listing([]);
				listing([question]);

				expect(answerPanel()).toBeInTheDocument();
			});
		});

		// The server refuses an answer while a permission request is outstanding,
		// so a panel opened over one could only be typed into and then turned
		// away. The strip's first row is what has to be dealt with first.
		describe("while a permission request is waiting", () => {
			const blockOnPermission = () =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-9",
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
						unanswered: [question],
					},
				});

			it("does not show itself", async () => {
				seedUnansweredQuestion();
				blockOnPermission();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(
					screen.queryByRole("dialog", { name: /question/ }),
				).not.toBeInTheDocument();
			});

			it("shows itself as soon as the permission is dealt with", async () => {
				seedUnansweredQuestion();
				blockOnPermission();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				act(() =>
					acceptSetting({
						turn: {
							phase: "idle",
							open: false,
							since: "",
							unanswered: [question],
						},
					}),
				);

				expect(answerPanel()).toBeInTheDocument();
			});
		});
	});

	describe("sending messages", () => {
		it("sends message via RPC with session_id and content", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hello AI");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			// An ordinary message answers nothing, so the third argument is absent.
			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"Hello AI",
				undefined,
			);
			expect(screen.getByText("Hello AI")).toBeInTheDocument();
		});

		it("updates title on first message when title is 'New Chat'", async () => {
			const user = userEvent.setup();
			const onUpdateTitle = vi.fn();
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="New Chat"
					onUpdateTitle={onUpdateTitle}
				/>,
			);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "My first message");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(onUpdateTitle).toHaveBeenCalledWith("My first message");
		});

		// The generic wording alone made "the CLI isn't installed" and "the network
		// dropped" indistinguishable; the server's own reason has to reach the user.
		it("shows the server's reason when send fails", async () => {
			mockState.sendMessage.mockRejectedValueOnce(
				new Error('failed to start claude: exec: "claude": not found in $PATH'),
			);
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hello");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			await waitFor(() => {
				expect(screen.getByText(/not found in \$PATH/)).toBeInTheDocument();
			});
		});
	});

	// A refused command was never sent anywhere, so nothing may look sent: the
	// echo goes, what was typed comes back, and the server's reason is shown.
	describe("a refused Pockode command", () => {
		const refusal = (message: string) =>
			new JSONRPCErrorException(message, JSONRPCErrorCode.InvalidParams);
		const refuse = () =>
			mockState.sendMessage.mockRejectedValueOnce(
				refusal(
					'Unknown Pockode command "/pockode-foo". Available: /pockode-lead',
				),
			);

		beforeEach(() => {
			mockState.isInvalidParamsRejection.mockImplementation(
				(error: unknown) =>
					error instanceof JSONRPCErrorException &&
					error.code === JSONRPCErrorCode.InvalidParams,
			);
		});

		it("restores the draft and shows the server's reason", async () => {
			refuse();
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "/pockode-foo do it");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(await screen.findByRole("alert")).toHaveTextContent(
				'Unknown Pockode command "/pockode-foo"',
			);
			expect(textarea).toHaveValue("/pockode-foo do it");
			expect(
				screen.queryByRole("button", { name: /\/pockode-foo/ }),
			).not.toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Dismiss error" }));
			expect(screen.queryByRole("alert")).not.toBeInTheDocument();
		});

		// The input already holds something new; the refusal must not overwrite it.
		it("keeps whatever the user typed after sending", async () => {
			let reject: (reason: Error) => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise((_resolve, rejectSend) => {
					reject = rejectSend;
				}),
			);
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "/pockode-foo do it");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			await user.type(textarea, "something else");
			await act(async () => {
				reject(refusal("Unknown Pockode command"));
			});

			expect(await screen.findByRole("alert")).toBeInTheDocument();
			expect(textarea).toHaveValue("something else");
		});

		// A typo must not become the new session's name.
		it("names a new chat only once the command is accepted", async () => {
			const onUpdateTitle = vi.fn();
			const user = userEvent.setup();
			const { rerender } = render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="New Chat"
					onUpdateTitle={onUpdateTitle}
				/>,
			);
			await waitForHistoryLoad();

			refuse();
			await user.type(screen.getByRole("textbox"), "/pockode-foo x");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			await screen.findByRole("alert");
			expect(onUpdateTitle).not.toHaveBeenCalled();

			rerender(
				<ChatPanel
					{...defaultProps}
					sessionTitle="New Chat"
					onUpdateTitle={onUpdateTitle}
				/>,
			);
			await user.clear(screen.getByRole("textbox"));
			await user.type(screen.getByRole("textbox"), "/pockode-lead x");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			await waitFor(() =>
				expect(onUpdateTitle).toHaveBeenCalledWith("/pockode-lead x"),
			);
		});

		// The refusal belongs to the conversation it was sent from.
		it("does not report the refusal in another session", async () => {
			let reject: (reason: Error) => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise((_resolve, rejectSend) => {
					reject = rejectSend;
				}),
			);
			const user = userEvent.setup();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "/pockode-foo do it");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			rerender(<ChatPanel {...defaultProps} sessionId="elsewhere" />);
			await waitForHistoryLoad();
			await act(async () => {
				reject(refusal("Unknown Pockode command"));
			});

			expect(screen.queryByRole("alert")).not.toBeInTheDocument();
			expect(useInputStore.getState().inputs[defaultProps.sessionId]).toBe(
				"/pockode-foo do it",
			);

			rerender(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			expect(await screen.findByRole("alert")).toHaveTextContent(
				"Unknown Pockode command",
			);
		});
	});

	describe("a message with files", () => {
		const shot = {
			id: "a1.png",
			name: "shot.png",
			size: 4,
			mime: "image/png",
		};

		beforeEach(() => {
			URL.createObjectURL = vi.fn(() => "blob:preview");
			URL.revokeObjectURL = vi.fn();
			vi.mocked(uploadChatAttachment).mockResolvedValue(shot);
			mockState.isInvalidParamsRejection.mockImplementation(
				(error: unknown) =>
					error instanceof JSONRPCErrorException &&
					error.code === JSONRPCErrorCode.InvalidParams,
			);
		});

		async function pickAndSend(user: ReturnType<typeof userEvent.setup>) {
			await user.upload(
				screen.getByTestId("photo-input"),
				new File(["abcd"], "shot.png", { type: "image/png" }),
			);
			const send = screen.getByRole("button", { name: "Send" });
			await waitFor(() => expect(send).toBeEnabled());
			await user.click(send);
		}

		// Files the agent cannot receive are refused, and a refused message must
		// not leave its name behind — so the rename waits, as a command's does.
		it("names a new chat after its files once the message is accepted", async () => {
			let accept: () => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise<void>((resolve) => {
					accept = resolve;
				}),
			);
			const onUpdateTitle = vi.fn();
			const user = userEvent.setup();
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="New Chat"
					onUpdateTitle={onUpdateTitle}
				/>,
			);
			await waitForHistoryLoad();

			await pickAndSend(user);

			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"",
				undefined,
				[{ id: "a1.png", name: "shot.png" }],
			);
			expect(onUpdateTitle).not.toHaveBeenCalled();
			await act(async () => accept());
			expect(onUpdateTitle).toHaveBeenCalledWith("shot.png");
		});

		it("keeps the files and says why when the agent refuses them", async () => {
			mockState.sendMessage.mockRejectedValueOnce(
				new JSONRPCErrorException(
					"this agent cannot receive attachments",
					JSONRPCErrorCode.InvalidParams,
				),
			);
			const onUpdateTitle = vi.fn();
			const user = userEvent.setup();
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="New Chat"
					onUpdateTitle={onUpdateTitle}
				/>,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "what is this");
			await pickAndSend(user);

			expect(await screen.findByRole("alert")).toHaveTextContent(
				"cannot receive attachments",
			);
			expect(
				await screen.findByRole("img", { name: "shot.png" }),
			).toBeInTheDocument();
			expect(screen.getByRole("textbox")).toHaveValue("what is this");
			expect(onUpdateTitle).not.toHaveBeenCalled();
		});
	});

	// Dropping is a shortcut for the composer's `+`, taken exactly where that
	// button can be used, and said no to — with the reason — everywhere else
	// under the header.
	describe("dropping files", () => {
		const shot = {
			id: "a1.png",
			name: "shot.png",
			size: 4,
			mime: "image/png",
		};
		const file = () => new File(["abcd"], "shot.png", { type: "image/png" });
		/** Everything under the header, whatever is drawn in it right now. */
		const dropZone = () => {
			const zone = screen.getByRole("banner").nextElementSibling;
			if (!zone) throw new Error("nothing under the header");
			return zone;
		};
		const overlayText = () =>
			screen.queryByTestId("chat-drop-overlay")?.textContent ?? null;

		beforeEach(() => {
			URL.createObjectURL = vi.fn(() => "blob:preview");
			URL.revokeObjectURL = vi.fn();
			vi.mocked(uploadChatAttachment).mockResolvedValue(shot);
		});
		afterEach(() => resetChatUIConfig());

		it("attaches what is dropped on the transcript", async () => {
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const drag = dragFiles(screen.getByRole("group", { name: "Session" }), [
				dropItem(file()),
			]);
			expect(drag.dataTransfer.dropEffect).toBe("copy");
			expect(overlayText()).toBe("Drop files to attach");

			drag.drop();
			expect(overlayText()).toBeNull();
			expect(
				await screen.findByRole("img", { name: "shot.png" }),
			).toBeInTheDocument();
		});

		// The composer stays under these pages, so the files land where the
		// user can see them.
		it("attaches over a page that keeps the composer", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "file", path: "a.ts" }}
				/>,
			);
			await waitForHistoryLoad();

			const drag = dragFiles(screen.getByTestId("file-view"), [
				dropItem(file()),
			]);
			expect(drag.dataTransfer.dropEffect).toBe("copy");
			drag.drop();
			expect(
				await screen.findByRole("img", { name: "shot.png" }),
			).toBeInTheDocument();
		});

		// The `+` menu counts as covering the page, which is why the zone asks
		// the DOM rather than the cover count.
		it("still attaches with the + menu open", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await user.click(screen.getByRole("button", { name: "Add" }));

			const drag = dragFiles(screen.getByRole("menuitem", { name: /Files/ }), [
				dropItem(file()),
			]);
			expect(drag.dataTransfer.dropEffect).toBe("copy");
			drag.drop();
			expect(uploadChatAttachment).toHaveBeenCalled();
		});

		it("attaches the files of a drop and says why its folder was not", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "file", path: "a.ts" }}
				/>,
			);
			await waitForHistoryLoad();

			dragFiles(screen.getByTestId("file-view"), [
				dropItem(file()),
				dropItem(new File([], "src"), true),
			]).drop();

			expect(await screen.findByRole("alert")).toHaveTextContent(
				"Folders can't be attached",
			);
			expect(uploadChatAttachment).toHaveBeenCalledTimes(1);

			// The next clean drop takes the refusal back.
			dragFiles(screen.getByTestId("file-view"), [dropItem(file())]).drop();
			expect(screen.queryByRole("alert")).not.toBeInTheDocument();
		});

		it.each([
			[
				"a read-only session",
				{
					view: { worktree: "feature-x", exists: true, label: "feature-x" },
				},
				"Read-only — files can't be attached here",
			],
			[
				"a route with no session",
				{ sessionId: "", isSessionResolved: false },
				"Open a session to attach files",
			],
			[
				"a page that hides the composer",
				{ overlay: { type: "work-list", segment: "current" } as const },
				"Go back to the chat to attach files",
			],
			[
				"a session still loading",
				{ isSessionResolved: false },
				"Wait for the session to load",
			],
		])("refuses on %s, and says why", async (_, props, reason) => {
			render(<ChatPanel {...defaultProps} {...props} />);

			const drag = dragFiles(dropZone(), [dropItem(file())]);
			expect(drag.dataTransfer.dropEffect).toBe("none");
			expect(overlayText()).toBe(reason);

			drag.drop();
			expect(uploadChatAttachment).not.toHaveBeenCalled();
			expect(useInputStore.getState().attachments).toEqual({});
		});

		// Files must never go into a draft the user cannot see.
		it("refuses under a message box of an extension's", async () => {
			setChatUIConfig({ InputBar: () => <div>custom bar</div> });
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const drag = dragFiles(screen.getByText("custom bar"), [
				dropItem(file()),
			]);
			expect(drag.dataTransfer.dropEffect).toBe("none");
			expect(overlayText()).toBe("This message box doesn't take files");
			drag.drop();
			expect(uploadChatAttachment).not.toHaveBeenCalled();
		});

		it("leaves a drag over the header to the window guard", async () => {
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			// No guard is mounted here, so nothing at all may touch the drag.
			const drag = dragFiles(screen.getByRole("banner"));
			expect(drag.claimed).toBe(false);
			expect(drag.dataTransfer.dropEffect).toBe("");
			expect(overlayText()).toBeNull();
		});

		// Pasting is the same shortcut again, for a screenshot on the clipboard.
		describe("pasting into the composer", () => {
			const paste = (
				items: ReturnType<typeof dropItem>[],
				text = "",
			): ClipboardEvent => {
				const event = new Event("paste", {
					bubbles: true,
					cancelable: true,
				}) as ClipboardEvent;
				Object.defineProperty(event, "clipboardData", {
					value: {
						types: [...(text ? ["text/plain"] : []), "Files"],
						getData: (type: string) => (type === "text/plain" ? text : ""),
						files: [],
						items,
					},
				});
				fireEvent(screen.getByRole("textbox"), event);
				return event;
			};

			it("attaches a clipboard that holds only files", async () => {
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(paste([dropItem(file())]).defaultPrevented).toBe(true);
				expect(
					await screen.findByRole("img", { name: "shot.png" }),
				).toBeInTheDocument();
			});

			// Copying from a spreadsheet or a web page brings a rendered picture
			// along; the text is what was meant.
			it("leaves a paste with text in it to the browser", async () => {
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(paste([dropItem(file())], "a | b").defaultPrevented).toBe(false);
				expect(uploadChatAttachment).not.toHaveBeenCalled();
			});

			// A file manager puts the copied file's name beside it as text.
			it("attaches a file copied in a file manager, not its name", async () => {
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				expect(paste([dropItem(file())], "shot.png").defaultPrevented).toBe(
					true,
				);
				expect(
					await screen.findByRole("img", { name: "shot.png" }),
				).toBeInTheDocument();
			});

			it("attaches the files of a paste and says why its folder was not", async () => {
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				paste([dropItem(file()), dropItem(new File([], "src"), true)]);
				expect(await screen.findByRole("alert")).toHaveTextContent(
					"Folders can't be attached",
				);
				expect(uploadChatAttachment).toHaveBeenCalledTimes(1);
			});
		});
	});

	// "A turn is open" stopped being a reason to refuse: both CLIs steer the
	// running turn with what arrives mid-reply. What refuses now is a request
	// owning the agent's next line of input — the server refuses those too, and
	// sending over one used to hang the turn for good (docs/lifecycle-ui.md §2.3).
	describe("sending while the agent is working", () => {
		const setTurn = (
			phase: SessionTurn["phase"],
			blockers?: SessionTurn["blockers"],
		) =>
			act(() => {
				acceptSetting({
					turn: {
						phase,
						open: phase !== "idle",
						since: "2024-01-01T00:00:00Z",
						blockers,
					},
				});
			});

		const permission = {
			kind: "permission" as const,
			request_id: "p1",
			raised_at: "2024-01-01T00:00:00Z",
		};
		const background = {
			kind: "background" as const,
			raised_at: "2024-01-01T00:00:00Z",
		};

		it.each<[string, SessionTurn["phase"], SessionTurn["blockers"]]>([
			["running", "running", undefined],
			["blocked on background work", "blocked", [background]],
		])("sends while the turn is %s", async (_label, phase, blockers) => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			setTurn(phase, blockers);

			await user.type(screen.getByRole("textbox"), "Also look at X");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"Also look at X",
				undefined,
			);
		});

		// Send and Stop share one slot, never side by side. A draft written
		// mid-turn is a steering message, so it has the slot; emptying the draft
		// hands it back to Stop.
		it("gives the slot to Send while a draft is written", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			setTurn("running");
			const send = () => screen.queryByRole("button", { name: "Send" });
			const stop = () => screen.queryByRole("button", { name: "Stop" });
			expect(stop()).toBeInTheDocument();
			expect(send()).not.toBeInTheDocument();

			await user.type(screen.getByRole("textbox"), "Also look at X");
			expect(send()).toBeEnabled();
			expect(stop()).not.toBeInTheDocument();

			await user.clear(screen.getByRole("textbox"));
			expect(stop()).toBeInTheDocument();
			expect(send()).not.toBeInTheDocument();
		});

		// A permission request is the one thing left that owns the agent's next line
		// of input. A posted question does not: the agent carried on working, so the
		// composer stays live and the answer travels as an ordinary message.
		it("refuses while a permission request owns the input", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			setTurn("blocked", [permission]);

			await user.type(screen.getByRole("textbox"), "never mind");
			// Send has nothing to do, so the slot holds Stop — one of the two
			// exits the strip names — draft or no draft.
			expect(
				screen.queryByRole("button", { name: "Send" }),
			).not.toBeInTheDocument();
			expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
			await user.keyboard("{Enter}");

			// A disabled control with no reason on screen is a silent failure.
			expect(
				screen.getByText(/Answer above or Stop before sending\./),
			).toBeInTheDocument();
			expect(mockState.sendMessage).not.toHaveBeenCalled();
		});

		// The optimistic half of `turnOpen` covers the round trip between pressing
		// send and the server reporting `running`. A second message typed inside
		// that same round trip is appended below the placeholder rather than making
		// one of its own, so a check that only looked at the end of the transcript
		// would take Stop away exactly when the user has sent twice and most needs
		// it.
		it("keeps Stop through a second send made before the server answers", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "first");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			expect(screen.getByRole("button", { name: /Stop/ })).toBeInTheDocument();

			// Still no word from the server: the turn is reported idle throughout.
			await user.type(screen.getByRole("textbox"), "second");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(screen.getByRole("button", { name: /Stop/ })).toBeInTheDocument();
		});

		// There is no placeholder for a mid-turn send to fail in, and a refusal is
		// reachable — the server refuses one sent while a permission or question is
		// waiting, and the request can be raised in the moment between the check and
		// the send. The message must not be left looking delivered.
		it("reports a refused mid-turn send under the message it refused", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			setTurn("running");
			const answering = startReply();
			say(answering, fx.text("Working on it"));

			// Held open so the transcript can move on underneath the call, which is
			// what decides whether the reason lands beside its message or wherever
			// the end happens to be by the time it arrives.
			let refuse: (reason: Error) => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise((_resolve, reject) => {
					refuse = reject;
				}),
			);
			await user.type(screen.getByRole("textbox"), "Also look at X");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			say(answering, fx.msg("sent from another tab"));
			act(() => {
				refuse(
					new Error(
						"this turn is waiting for an answer to the request on screen",
					),
				);
			});

			const reason = "waiting for an answer to the request on screen";
			await waitFor(() => {
				expect(screen.getByText(new RegExp(reason))).toBeInTheDocument();
			});

			// Beside the message it could not deliver, not at the end of a
			// transcript that has moved on past it.
			const transcript = document.body.textContent ?? "";
			expect(transcript.indexOf("Also look at X")).toBeLessThan(
				transcript.indexOf(reason),
			);
			expect(transcript.indexOf(reason)).toBeLessThan(
				transcript.indexOf("sent from another tab"),
			);

			// The turn it failed to reach is untouched and still running.
			say(answering, fx.text("Carrying on."));
			expect(screen.getByText("Carrying on.")).toBeInTheDocument();
			const after = document.body.textContent ?? "";
			expect(after.indexOf("Carrying on.")).toBeLessThan(
				after.indexOf("Also look at X"),
			);
		});

		// The other reason a mid-turn send finds no placeholder to fail in, and the
		// one that must not be mistaken for the first: the transcript on screen is
		// no longer the one the message was sent to. Reporting into it would put a
		// failure from one conversation into another.
		it("says nothing when the session was switched under a failed send", async () => {
			const user = userEvent.setup();
			const { rerender } = render(
				<ChatPanel {...defaultProps} sessionId="previous" />,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			setTurn("running");
			const answering = startReply();
			say(answering, fx.text("Working on it"));

			let refuse: (reason: Error) => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise((_resolve, reject) => {
					refuse = reject;
				}),
			);
			await user.type(screen.getByRole("textbox"), "Also look at X");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			rerender(<ChatPanel {...defaultProps} sessionId="destination" />);
			await waitForHistoryLoad();

			// Awaited rather than a bare `act`: the rejection is handled on a
			// microtask, so a synchronous flush would assert on a transcript the
			// failure had not reached yet and pass whatever the code did with it.
			const reason = "waiting for an answer to the request on screen";
			await act(async () => {
				refuse(new Error(reason));
			});

			expect(screen.queryByText(new RegExp(reason))).not.toBeInTheDocument();
			expect(screen.queryByText("Also look at X")).not.toBeInTheDocument();
		});

		// The reply the message went into is still being written, and the bubble
		// has to keep saying so. It stops being the last row the moment the message
		// lands under it, so anything reading position takes the spinner away
		// exactly when the user has just asked the agent something.
		it("keeps the reply spinning under the message sent into it", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			setTurn("running");
			const answering = startReply();
			say(answering, fx.text("Working on it"));
			expect(await screen.findByText("Agent is running")).toBeInTheDocument();

			await user.type(screen.getByRole("textbox"), "Also look at X");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			await screen.findByText("Also look at X");
			expect(await screen.findByText("Agent is running")).toBeInTheDocument();

			// And it goes when the turn does, rather than spinning on.
			endTurn(answering);
			expect(screen.queryByText("Agent is running")).not.toBeInTheDocument();
		});

		// The only receipt a mid-turn send gets until the agent reads it: nothing
		// appears under the message, because the reply above it goes on growing.
		it("acknowledges a message that went into the running turn", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			setTurn("running");
			const answering = startReply();
			say(answering, fx.text("Working on it"));

			await user.type(screen.getByRole("textbox"), "Also look at X");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			await waitFor(() => {
				expect(
					screen.getByText("Sent — the agent has not read it yet."),
				).toBeInTheDocument();
			});

			// The reply carries on in the bubble it was already in, above the new
			// message, and the receipt goes when the turn ends.
			say(answering, fx.text("And X."));
			expect(screen.getByText("And X.")).toBeInTheDocument();

			endTurn(answering);
			act(() => {
				acceptSetting({
					turn: { phase: "idle", open: false, since: "2024-01-01T00:00:00Z" },
				});
			});
			expect(
				screen.queryByText("Sent — the agent has not read it yet."),
			).not.toBeInTheDocument();
		});

		// The read point, end to end: the agent picks the message up, the reply
		// above is finished where it stood, and what follows is written below the
		// message it answers.
		it("answers a mid-turn message below it once the agent reads it", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			setTurn("running");
			const answering = startReply();
			say(answering, fx.text("Working on it"));

			await user.type(screen.getByRole("textbox"), "Also look at X");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			await screen.findByText("Also look at X");

			say(
				answering,
				fx.read(mockState.sent[1].message?.message_id),
				fx.text("X is fine"),
			);

			// Two bubbles, not one: the first half stands as it was written.
			expect(screen.getByText("Working on it")).toBeInTheDocument();
			const sent = screen.getByText("Also look at X");
			const answer = screen.getByText("X is fine");
			expect(
				sent.compareDocumentPosition(answer) & Node.DOCUMENT_POSITION_FOLLOWING,
			).toBeTruthy();

			// And the receipt is gone: there is something under the message now,
			// which says more than the line did.
			expect(
				screen.queryByText("Sent — the agent has not read it yet."),
			).not.toBeInTheDocument();
		});
	});

	describe("receiving messages", () => {
		it("adds each text message to the assistant message", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			const answering = startReply();
			say(answering, fx.text("Hello."));
			say(answering, fx.text("There!"));

			expect(screen.getByText("Hello.")).toBeInTheDocument();
			expect(screen.getByText("There!")).toBeInTheDocument();
		});

		it("displays tool calls with results", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "List files");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			const answering = startReply();
			const call = fx.tool(
				"Bash",
				{ command: "ls" },
				{ tool_use_id: "tool-1", status: "running" },
			);
			say(answering, call);
			say(
				answering,
				fx.changedTool(call, {
					status: "succeeded",
					result: { text: "file1.txt" },
				}),
			);

			expect(screen.getByText("Bash")).toBeInTheDocument();
			// Result visible after expanding
			await user.click(screen.getByText("Bash"));
			expect(screen.getByText("file1.txt")).toBeInTheDocument();
		});

		it("shows error message from server", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			const answering = startReply();
			push(
				fx.update({
					turnId: answering.turn?.turn_id,
					turns: [
						fx.ended(answering, { outcome: "failed", ended_by: "failed" }),
					],
					items: [fx.error("Something went wrong")],
				}),
			);

			expect(screen.getByText("Something went wrong")).toBeInTheDocument();
		});
	});

	describe("permission requests", () => {
		it("shows inline permission request and sends allow response", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			say(
				startTurn(),
				fx.awaiting("Bash", { command: "rm -rf /" }, "req-1", {
					tool_use_id: "tool-1",
				}),
			);

			// Permission request now shows inline in message flow
			expect(screen.getByText("Bash")).toBeInTheDocument();
			expect(screen.getByRole("button", { name: "Allow" })).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Allow" }));

			expect(mockState.permissionResponse).toHaveBeenCalledWith({
				session_id: "test-session",
				request_id: "req-1",
				tool_use_id: "tool-1",
				tool_input: { command: "rm -rf /" },
				permission_suggestions: undefined,
				choice: "allow",
			});
		});

		it("shows Always Allow button for Codex sessions", async () => {
			const user = userEvent.setup();
			seedSessionDetail({ agent_type: "codex" });
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			say(
				startTurn(),
				fx.awaiting("Bash", { command: "npm test" }, "req-codex", {
					tool_use_id: "tool-codex",
				}),
			);

			expect(
				screen.getByRole("button", { name: "Always Allow" }),
			).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Always Allow" }));

			expect(mockState.permissionResponse).toHaveBeenCalledWith({
				session_id: "test-session",
				request_id: "req-codex",
				tool_use_id: "tool-codex",
				tool_input: { command: "npm test" },
				permission_suggestions: undefined,
				choice: "always_allow",
			});
		});

		it("hides Always Allow button for Claude sessions without permissionSuggestions", async () => {
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			say(
				startTurn(),
				fx.awaiting("Bash", { command: "ls" }, "req-claude", {
					tool_use_id: "tool-claude",
				}),
			);

			expect(
				screen.queryByRole("button", { name: "Always Allow" }),
			).not.toBeInTheDocument();
		});

		// The strip answers through the card's path, and the card shows the
		// outcome straight away like a press on the card itself.
		it("answers from the attention strip the way the card does", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			say(
				startTurn(),
				fx.awaiting("Bash", { command: "npm test" }, "req-3", {
					tool_use_id: "tool-3",
				}),
			);
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-3",
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
					},
				}),
			);

			const strip = screen.getByRole("group", { name: "Permission request" });
			expect(screen.getByRole("textbox")).toHaveAttribute(
				"placeholder",
				"Allow or deny to send",
			);
			// Armed after it arrives; the wait is real time here.
			await waitFor(() =>
				expect(
					within(strip)
						.getByRole("button", { name: "Allow" })
						.closest("[inert]"),
				).toBeNull(),
			);
			await user.click(within(strip).getByRole("button", { name: "Allow" }));

			expect(mockState.permissionResponse).toHaveBeenCalledWith({
				session_id: "test-session",
				request_id: "req-3",
				tool_use_id: "tool-3",
				tool_input: { command: "npm test" },
				permission_suggestions: undefined,
				choice: "allow",
			});
			// The receipt holds the row until the server takes the blocker down.
			expect(within(strip).getByText("Allowed")).toBeInTheDocument();
			const card = document.querySelector<HTMLElement>(
				"[data-permission-request-id='req-3']",
			);
			expect(
				card && within(card).queryByRole("button", { name: "Allow" }),
			).toBeNull();
		});

		// A subagent's request is filed under its Task call, not at the top of
		// the message; the strip has to find it there all the same.
		it("answers a subagent's request from the strip", async () => {
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			const running = startTurn();
			const task = fx.tool(
				"Agent",
				{ description: "explore", subagent_type: "Explore" },
				{ tool_use_id: "task-1", status: "running" },
			);
			say(running, task);
			push(
				fx.update({
					items: [
						{
							parent: task.id,
							item: fx.awaiting("Bash", { command: "ls" }, "req-4", {
								tool_use_id: "tool-4",
								parent_tool_use_id: "task-1",
							}),
						},
					],
				}),
			);
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-4",
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
					},
				}),
			);

			expect(
				within(
					screen.getByRole("group", { name: "Permission request" }),
				).getByRole("button", { name: "Allow" }),
			).toBeInTheDocument();
		});

		// docs/subagent-transcript-ui.md
		describe("a subagent's transcript", () => {
			/** An Explore subagent running two calls, as it streams in. */
			const streamSubagent = () => {
				const turn = startTurn();
				const task = fx.tool(
					"Agent",
					{ description: "explore", subagent_type: "Explore" },
					{ tool_use_id: "task-1", status: "running" },
				);
				const child = (name: string, input: unknown, toolUseId: string) =>
					fx.tool(name, input, {
						tool_use_id: toolUseId,
						parent_tool_use_id: "task-1",
						status: "running",
					});
				const read = child("Read", { file_path: "/repo/a.go" }, "tool-3");
				const bash = child("Bash", { command: "ls" }, "tool-4");
				push(
					fx.update({
						turnId: turn.turn?.turn_id,
						items: [
							task,
							{ parent: task.id, item: read },
							{ parent: task.id, item: bash },
						],
					}),
				);
				return { turn, task, bash };
			};
			const openTranscript = async (
				user: ReturnType<typeof userEvent.setup>,
			) => {
				await user.click(screen.getByRole("button", { name: /explore/ }));
				const opener = screen.getByRole("button", {
					name: "Open Explore subagent's transcript",
				});
				await user.click(opener);
				return opener;
			};
			const layer = () =>
				screen.queryByRole("region", { name: "Explore subagent's transcript" });

			it("opens over the list, which it leaves as it was", async () => {
				const user = userEvent.setup();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				streamSubagent();

				const opener = await openTranscript(user);
				expect(layer()).toBeInTheDocument();
				expect(opener.closest("[inert]")).not.toBeNull();
				// The composer is not under it.
				expect(screen.getByRole("textbox").closest("[inert]")).toBeNull();

				await user.click(screen.getByRole("button", { name: "Back to chat" }));
				expect(layer()).toBeNull();
				expect(opener.closest("[inert]")).toBeNull();
				expect(opener).toHaveFocus();
			});

			it("jumps to a request it shows without closing", async () => {
				const user = userEvent.setup();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				const { task, bash } = streamSubagent();
				push(
					fx.update({
						items: [
							{
								parent: task.id,
								item: fx.changedTool(bash, {
									status: "awaiting_permission",
									permission: { request_id: "req-4", status: "pending" },
								}),
							},
						],
					}),
				);
				act(() =>
					acceptSetting({
						turn: {
							phase: "blocked",
							open: true,
							since: "2024-01-01T00:00:00Z",
							blockers: [
								{
									kind: "permission",
									request_id: "req-4",
									raised_at: "2024-01-01T00:00:00Z",
								},
							],
						},
					}),
				);
				await openTranscript(user);
				await user.click(
					screen.getByRole("button", { name: /^Show permission request/ }),
				);

				const shown = layer();
				expect(shown).not.toBeNull();
				const card = shown?.querySelector<HTMLElement>(
					"[data-permission-request-id='req-4']",
				);
				expect(card?.querySelector("button")).toHaveFocus();
			});

			it("makes way for a jump to a request it does not show", async () => {
				const user = userEvent.setup();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				const { turn } = streamSubagent();
				await openTranscript(user);
				say(
					turn,
					fx.awaiting("Edit", { file_path: "/etc/hosts" }, "req-5", {
						tool_use_id: "tool-5",
					}),
				);
				act(() =>
					acceptSetting({
						turn: {
							phase: "blocked",
							open: true,
							since: "2024-01-01T00:00:00Z",
							blockers: [
								{
									kind: "permission",
									request_id: "req-5",
									raised_at: "2024-01-01T00:00:00Z",
								},
							],
						},
					}),
				);
				await user.click(
					screen.getByRole("button", { name: /^Show permission request/ }),
				);

				expect(layer()).toBeNull();
				const card = document.querySelector<HTMLElement>(
					"[data-permission-request-id='req-5']",
				);
				expect(card?.closest("[inert]")).toBeNull();
				expect(card?.querySelector("button")).toHaveFocus();
			});

			it("opens a nested subagent with the path down to it", async () => {
				const user = userEvent.setup();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				const { task } = streamSubagent();
				const plan = fx.tool(
					"Agent",
					{ description: "plan", subagent_type: "Plan" },
					{
						tool_use_id: "task-2",
						parent_tool_use_id: "task-1",
						status: "running",
					},
				);
				const read = fx.tool(
					"Read",
					{ file_path: "/repo/b.go" },
					{
						tool_use_id: "tool-6",
						parent_tool_use_id: "task-2",
						status: "running",
					},
				);
				push(
					fx.update({
						items: [
							{ parent: task.id, item: plan },
							{ parent: plan.id, item: read },
						],
					}),
				);
				await user.click(screen.getByRole("button", { name: /explore/ }));
				await user.click(screen.getByRole("button", { name: /^Process/ }));
				await user.click(screen.getByRole("button", { name: /plan/ }));
				const opener = screen.getByRole("button", {
					name: "Open Plan subagent's transcript",
				});
				await user.click(opener);

				expect(
					screen.getByRole("region", { name: "Plan subagent's transcript" }),
				).toBeInTheDocument();
				// ← goes up to the subagent it ran under, not back to the chat.
				await user.click(
					screen.getByRole("button", { name: "Back to Explore" }),
				);
				expect(layer()).toBeInTheDocument();
				await user.click(screen.getByRole("button", { name: "Back to chat" }));
				expect(layer()).toBeNull();
				expect(opener).toHaveFocus();
			});
		});

		it("shows inline permission request and sends deny response", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			say(
				startTurn(),
				fx.awaiting("Edit", { file_path: "/etc/passwd" }, "req-2", {
					tool_use_id: "tool-2",
				}),
			);

			expect(screen.getByText("Edit")).toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: "Deny" }));

			expect(mockState.permissionResponse).toHaveBeenCalledWith({
				session_id: "test-session",
				request_id: "req-2",
				tool_use_id: "tool-2",
				tool_input: { file_path: "/etc/passwd" },
				permission_suggestions: undefined,
				choice: "deny",
			});
		});

		// An answer only ever reaches the process that raised the prompt, so the
		// server refuses one aimed at a process that is gone. What that refusal
		// means for the card is not the failure's to say — a dropped socket looks
		// exactly the same from here — so the session's turn decides, and it is
		// the thing that lists the prompts still waiting on someone
		// (docs/lifecycle-ui.md §8).
		describe("an answer the server refuses", () => {
			// The card's, not the strip's: while blocked, the strip offers the same
			// answers.
			const cardButton = (name: string) =>
				within(
					document.querySelector<HTMLElement>(
						"[data-permission-request-id='req-9']",
					) ?? document.body,
				).getByRole("button", { name });

			const raisePermission = () =>
				say(
					startTurn(),
					fx.awaiting("Edit", { file_path: "/etc/hosts" }, "req-9", {
						tool_use_id: "tool-9",
					}),
				);

			const blockedOn = (requestId: string) =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: requestId,
								raised_at: "2024-01-01T00:00:00Z",
							},
						],
					},
				});

			it("leaves the card answerable when the prompt is still waiting", async () => {
				const user = userEvent.setup();
				mockState.permissionResponse.mockRejectedValueOnce(
					new Error("connection lost"),
				);
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				raisePermission();
				act(() => blockedOn("req-9"));

				await user.click(cardButton("Allow"));

				expect(await screen.findByRole("alert")).toHaveTextContent(
					"connection lost",
				);
				// Still pending, so the user can simply press it again.
				expect(cardButton("Allow")).toBeInTheDocument();
			});

			it("retires the card once the turn no longer lists the prompt", async () => {
				const user = userEvent.setup();
				mockState.permissionResponse.mockRejectedValueOnce(
					new Error("session is no longer running"),
				);
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();
				raisePermission();
				act(() =>
					acceptSetting({
						turn: { phase: "idle", open: false, since: "2024-01-01T00:00:00Z" },
					}),
				);

				await user.click(screen.getByRole("button", { name: "Allow" }));

				// The reason survives the buttons going away: an error that
				// disappears with the control it belongs to is a silent failure.
				expect(await screen.findByRole("alert")).toHaveTextContent(
					"session is no longer running",
				);
				expect(
					screen.queryByRole("button", { name: "Allow" }),
				).not.toBeInTheDocument();
			});
		});

		// The card reads who is answering from the session's turn, and who
		// answered from the answer's record (docs/unattended-mode-ui.md §3).
		it("shows a request under review, then the reviewer's verdict with a way to it", async () => {
			const user = userEvent.setup();
			const onSelectSession = vi.fn();
			render(<ChatPanel {...defaultProps} onSelectSession={onSelectSession} />);
			await waitForHistoryLoad();

			const reviewed = startTurn();
			const call = fx.awaiting("Bash", { command: "rm -rf out" }, "req-r", {
				tool_use_id: "tool-r",
			});
			say(reviewed, call);
			act(() =>
				acceptSetting({
					turn: {
						phase: "blocked",
						open: true,
						since: "2024-01-01T00:00:00Z",
						blockers: [
							{
								kind: "permission",
								request_id: "req-r",
								raised_at: "2024-01-01T00:00:00Z",
								reviewing: true,
							},
						],
					},
				}),
			);
			const card = () => {
				const el = document.querySelector<HTMLElement>(
					"[data-permission-request-id='req-r']",
				);
				if (!el) throw new Error("no card");
				return el;
			};
			expect(card()).toHaveTextContent("Permission reviewer is checking this");

			say(
				reviewed,
				fx.changedTool(call, {
					status: "denied",
					permission: {
						request_id: "req-r",
						status: "denied",
						choice: "deny",
						by: "permission_reviewer",
						review: {
							session_id: "reviewer-1",
							category: "system_damage",
							reason: "It deletes the build output.",
						},
					},
				}),
			);
			act(() =>
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				}),
			);

			expect(card()).toHaveTextContent(
				"Denied by the permission reviewer — Could damage the system",
			);
			expect(card()).not.toHaveTextContent("checking this");
			await user.click(
				within(card()).getByRole("button", { name: "View review" }),
			);
			expect(onSelectSession).toHaveBeenCalledWith("reviewer-1");
		});
	});

	describe("interrupt", () => {
		it("sends interrupt when Stop clicked", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			// Stop follows the session's turn, not the transcript: the server
			// reporting a running turn is what puts the button on screen.
			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});
			mockState.interrupt.mockClear();

			await user.click(screen.getByRole("button", { name: /Stop/ }));

			expect(mockState.interrupt).toHaveBeenCalledWith("test-session");
		});

		it("sends interrupt when Escape pressed during streaming", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});
			mockState.interrupt.mockClear();

			// Press Escape while the turn is open
			await user.keyboard("{Escape}");

			expect(mockState.interrupt).toHaveBeenCalledWith("test-session");
		});

		it("does not interrupt on Escape when input-bar-hiding overlay is active", async () => {
			const user = userEvent.setup();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			await user.type(textarea, "Hi");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			say(startReply(), fx.text("Hello"));
			mockState.interrupt.mockClear();

			// Re-render with work-list overlay (hides InputBar)
			rerender(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "work-list", segment: "current" }}
					onGoUp={vi.fn()}
				/>,
			);

			await user.keyboard("{Escape}");

			expect(mockState.interrupt).not.toHaveBeenCalled();
		});

		// Escape on a Git page belongs to the page — the review's line selection
		// clears on it — even where the composer, and its Stop, are there.
		it("does not interrupt on Escape over a Git detail", async () => {
			const user = userEvent.setup();
			worktreeActions.setIsGitRepo(true);
			render(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "diff", path: "a.ts", staged: false }}
				/>,
			);
			await waitForHistoryLoad();
			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});

			await user.keyboard("{Escape}");

			expect(mockState.interrupt).not.toHaveBeenCalled();
			expect(screen.getByRole("button", { name: /Stop/ })).toBeInTheDocument();
		});

		// A panel raised from outside the chat — a Git sheet, a header dropdown,
		// the session drawer — listens on `document` beside the interrupt, where
		// stopping the press does not silence a sibling and marking it comes too
		// late for one registered first; only the shared cover count holds. The
		// dropdown is the expanded tier's, which locks nothing, so it is the
		// count and not the body lock that is being read.
		it.each([
			[
				"sheet",
				(open: boolean, onClose: () => void) =>
					open && (
						<Sheet title="Panel" onClose={onClose}>
							content
						</Sheet>
					),
			],
			[
				"dropdown",
				(open: boolean, onClose: () => void) => (
					<ResponsivePanel
						isOpen={open}
						onClose={onClose}
						title="Panel"
						isExpanded
					>
						content
					</ResponsivePanel>
				),
			],
			[
				"session drawer",
				(open: boolean, onClose: () => void) => (
					<Sidebar isOpen={open} onClose={onClose} isExpanded={false}>
						content
					</Sidebar>
				),
			],
		])("leaves Escape to an open %s, then interrupts once it is gone", async (_, renderPanel) => {
			function PanelOpener() {
				const [open, setOpen] = useState(false);
				return (
					<>
						<button
							type="button"
							aria-expanded={open}
							onClick={() => setOpen(true)}
						>
							Open panel
						</button>
						{renderPanel(open, () => setOpen(false))}
					</>
				);
			}

			const user = userEvent.setup();
			render(
				<>
					<ChatPanel {...defaultProps} />
					<PanelOpener />
				</>,
			);
			await waitForHistoryLoad();

			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});
			const opener = screen.getByRole("button", { name: "Open panel" });
			await user.click(opener);
			expect(opener).toHaveAttribute("aria-expanded", "true");
			mockState.interrupt.mockClear();

			await user.keyboard("{Escape}");

			expect(opener).toHaveAttribute("aria-expanded", "false");
			expect(mockState.interrupt).not.toHaveBeenCalled();

			await user.keyboard("{Escape}");

			expect(mockState.interrupt).toHaveBeenCalledWith("test-session");
		});
	});

	// Transcripts written before Pockode stopped letting a CLI ask its own
	// blocking question still hold `ask_user_question` records. They render through
	// the same card a posted question gets, so an old conversation reads the way it
	// always did — but a pending one says it can no longer be answered, because the
	// process that was holding that tool call open is long gone.
	describe("a legacy CLI question in history", () => {
		/** The card the server makes of the CLI's question, as it stands. */
		const legacyQuestion = (fields: Partial<QuestionItem> = {}) =>
			fx.page([
				fx.turn(
					{ origin: "output" },
					fx.question("Which library?", {
						request_id: "q-2",
						tool_use_id: "toolu_q_2",
						header: "Library",
						options: [
							{ label: "React", description: "UI library" },
							{ label: "Vue", description: "Progressive framework" },
						],
						multi_select: false,
						legacy: true,
						...fields,
					}),
				),
			]);

		it("restores the answered form when replaying history", async () => {
			const user = userEvent.setup();
			mockState.page = legacyQuestion({
				status: "answered",
				answer: {
					request_id: "q-2",
					header: "Library",
					question: "Which library?",
					answers: ["Vue"],
					answered_at: "",
				},
			});

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(screen.getByRole("button", { name: /Library/ }));

			const chosen = screen.getByRole("radio", {
				name: /Progressive framework/,
			});
			expect(chosen).toBeChecked();
			expect(chosen).toBeDisabled();
		});

		// Nothing can answer it, so the card says so rather than offering a way in
		// to a panel the question is not in.
		it("says an unanswered one can no longer be answered", async () => {
			const user = userEvent.setup();
			mockState.page = legacyQuestion();

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(screen.getByText("Pending")).toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: /Library/ }));

			expect(screen.getByText(/can no longer be answered/)).toBeInTheDocument();
			expect(screen.queryByRole("button", { name: "Answer this" })).toBeNull();
		});

		it("shows a cancelled question as cancelled when replaying history", async () => {
			mockState.page = legacyQuestion({ status: "withdrawn" });

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(screen.getByText("Cancelled")).toBeInTheDocument();
			expect(screen.queryByText("Answered")).not.toBeInTheDocument();
		});
	});

	describe("engine selector", () => {
		const seedSession = (activated: boolean, model = "", effort = "") =>
			seedSessionDetail({ model, effort, activated });

		/** The engine's row in the session panel, opening the panel for it. */
		const engineRow = async (name: string | RegExp) => {
			if (!sessionPanel()) await userEvent.click(sessionTrigger());
			return screen.getByRole("button", { name });
		};

		const openPanel = async (user: ReturnType<typeof userEvent.setup>) => {
			await user.click(await engineRow(/^Engine:/));
		};

		// Both lists name their empty value "Auto"; the legend above each is what
		// tells them apart, for a screen reader as much as for this test.
		const section = (title: string) =>
			within(screen.getByRole("group", { name: title }));

		// The engine is described entirely from the session's own settings — agent
		// included — and a session that has not described itself yet has none.
		// Naming a placeholder would describe the session wrongly and then correct
		// itself a round trip later.
		it("names nothing until the session's own snapshot arrives", async () => {
			useSessionDetailStore.getState().clear();

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(sessionTrigger()).toHaveAccessibleName(
				"Session: Test Chat, loading",
			);
			// Not "Engine: Claude, loading": the agent is a setting too, and Claude
			// is only the placeholder the session would be misdescribed by. Held,
			// too, because picking the shown value back would be taken for "no
			// change" and swallowed.
			expect(await engineRow("Engine: loading")).toHaveAttribute(
				"aria-disabled",
				"true",
			);
			// Same for the mode, and here the placeholder is the calm one: a YOLO
			// session would wear Default's dot until the snapshot landed.
			for (const radio of within(
				screen.getByRole("group", { name: "Permissions" }),
			).getAllByRole("radio")) {
				expect(radio).not.toBeChecked();
				expect(radio).toBeDisabled();
			}
		});

		// A first turn that failed before the agent said anything leaves messages
		// in the transcript but never started the session, and switching agents is
		// the only way out of it — so the transcript must not be what locks it.
		it("stays switchable when a failed first turn left messages behind", async () => {
			const user = userEvent.setup();
			seedSession(false);
			mockState.page = fx.page([
				fx.turn(
					{ outcome: "failed", ended_by: "failed" },
					fx.msg("Hello"),
					fx.error("Invalid API key"),
				),
			]);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);

			expect(screen.getByRole("radio", { name: /Codex/ })).toBeEnabled();
		});

		// Only the agent half locks: the server takes a new model at any point in a
		// session's life, and that is the choice someone mid-conversation reaches for.
		it("locks the agent once it has answered, leaving the model changeable", async () => {
			const user = userEvent.setup();
			seedSession(true);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);

			// Only the agent it is stuck with is listed: a third section made the
			// scroll expensive, and an unselectable alternative buys nothing.
			expect(screen.getByRole("radio", { name: /Claude/ })).toBeDisabled();
			expect(
				screen.queryByRole("radio", { name: /Codex/ }),
			).not.toBeInTheDocument();
			expect(
				screen.getByText("Agent is locked once the session starts"),
			).toBeInTheDocument();
			expect(screen.getByRole("radio", { name: "Sonnet" })).toBeEnabled();
			expect(
				screen.getByText("Switching restarts the CLI. History is kept."),
			).toBeInTheDocument();
		});

		it("shows the session's model in the header and sends the new one", async () => {
			const user = userEvent.setup();
			seedSession(false, "opus");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(sessionTrigger()).toHaveAccessibleName(
				"Session: Test Chat, Opus · Default",
			);

			await openPanel(user);
			await user.click(screen.getByRole("radio", { name: "Sonnet" }));

			expect(mockState.setSessionModel).toHaveBeenCalledWith(
				"test-session",
				"sonnet",
			);
		});

		// A radio group selects as the arrow keys move through it, so closing on
		// selection would leave a keyboard user able to reach only the option next
		// to the current one.
		it("stays open after a model is picked", async () => {
			const user = userEvent.setup();
			seedSession(false);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);
			await user.click(screen.getByRole("radio", { name: "Sonnet" }));

			expect(screen.getByRole("radio", { name: "Opus" })).toBeInTheDocument();
		});

		// The reason is reported outside the panel, which the drawer covers below
		// the expanded tier — so a refused switch has to get out of the way.
		it("closes on a refused switch so the reason is not covered", async () => {
			const user = userEvent.setup();
			seedSession(false);
			mockState.setSessionModel.mockRejectedValueOnce(new Error("nope"));

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);
			await user.click(screen.getByRole("radio", { name: "Sonnet" }));

			await waitFor(() => {
				expect(
					screen.queryByRole("radio", { name: "Opus" }),
				).not.toBeInTheDocument();
			});
			expect(await screen.findByRole("alert")).toBeInTheDocument();
		});

		// The empty model is the server's "let the CLI decide"; "Auto" is this
		// layer's name for it and has to survive the round trip as an empty string.
		it("sends the empty model for Auto", async () => {
			const user = userEvent.setup();
			seedSession(false, "opus");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);
			await user.click(section("Model").getByRole("radio", { name: /^Auto/ }));

			expect(mockState.setSessionModel).toHaveBeenCalledWith(
				"test-session",
				"",
			);
		});

		// The one fetch is not retried until the socket reconnects, so a failed
		// list would otherwise leave the model unchangeable — not even back to
		// Auto, which this layer names on its own and needs no list to offer.
		it("still offers Auto and the current model when the list failed to load", async () => {
			const user = userEvent.setup();
			seedSession(false, "opus-4");
			useAgentOptionsStore.setState({
				models: null,
				efforts: null,
				error: "request timed out",
			});

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);

			expect(
				screen.getByText(/Couldn't load the engine options: request timed out/),
			).toBeInTheDocument();
			expect(screen.getByRole("radio", { name: "opus-4" })).toBeChecked();
			// One error line for both lists — they are one fetch as far as the panel
			// is concerned — and the effort rows survive it for the same reason the
			// model rows do: Auto is this layer's own constant.
			expect(
				section("Effort").getByRole("radio", { name: /^Auto/ }),
			).toBeInTheDocument();
			expect(
				screen.queryAllByText(/Couldn't load the engine options/),
			).toHaveLength(1);

			await user.click(section("Model").getByRole("radio", { name: /^Auto/ }));

			expect(mockState.setSessionModel).toHaveBeenCalledWith(
				"test-session",
				"",
			);
		});

		// A session keeps a model the server has since stopped offering. Rewriting
		// it to Auto would misreport what the session will actually run.
		it("shows a model the server no longer lists as itself", async () => {
			seedSession(false, "opus-4");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(await engineRow("Engine: Claude, opus-4")).toBeInTheDocument();
		});

		// Switching is a deliberate act whose only other feedback is the control
		// snapping back. Without the server's reason, "that model is not this
		// agent's" and "the connection dropped" look identical.
		it("shows the server's reason when a model switch is refused", async () => {
			const user = userEvent.setup();
			seedSession(false);
			mockState.setSessionModel.mockRejectedValueOnce(
				new Error('model not available for this agent type: model "sonnet"'),
			);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);
			await user.click(screen.getByRole("radio", { name: "Sonnet" }));

			const alert = await screen.findByRole("alert");
			expect(alert).toHaveTextContent("Failed to change model");
			expect(alert).toHaveTextContent("model not available");

			// The engine row keeps reporting what the session is still set to.
			expect(await engineRow("Engine: Claude, Auto")).toBeInTheDocument();
		});

		// Non-Auto only: Auto has no level to name.
		it("shows the effort next to the model on the engine row", async () => {
			seedSession(false, "opus", "high");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(
				await engineRow("Engine: Claude, Opus, High effort"),
			).toHaveTextContent("Claude · Opus · High");
		});

		// Auto has no value to report: what the CLI then picks is its own business.
		it("leaves the engine row alone while the effort is Auto", async () => {
			seedSession(false, "opus");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(await engineRow("Engine: Claude, Opus")).toBeInTheDocument();
		});

		// The two are one string on the engine row, so a level named from a list that has
		// not arrived would flash its raw id beside a model that waited properly.
		it("waits for both names before showing either on the engine row", async () => {
			seedSession(false, "", "high");
			useAgentOptionsStore.setState({
				models: null,
				efforts: null,
				error: null,
			});

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(await engineRow("Engine: Claude, loading")).toBeInTheDocument();
		});

		it("sends the picked effort, and the empty one for Auto", async () => {
			const user = userEvent.setup();
			seedSession(false, "opus", "high");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);

			await user.click(section("Effort").getByRole("radio", { name: "Low" }));
			expect(mockState.setSessionEffort).toHaveBeenCalledWith(
				"test-session",
				"low",
			);

			await user.click(section("Effort").getByRole("radio", { name: /^Auto/ }));
			expect(mockState.setSessionEffort).toHaveBeenCalledWith(
				"test-session",
				"",
			);
		});

		// The levels belong to the agent, so switching agents has to swap the list
		// — and an agent the server lists no levels for has to say so rather than
		// leave a control that does nothing, or a gap at the bottom of a panel
		// whose end nobody scrolls to.
		it("says so when the chosen agent has no effort setting", async () => {
			const user = userEvent.setup();
			seedSession(false);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);

			expect(
				section("Effort").getByRole("radio", { name: "High" }),
			).toBeInTheDocument();

			await user.click(screen.getByRole("radio", { name: /Codex/ }));

			expect(
				await screen.findByText("Codex has no effort setting."),
			).toBeInTheDocument();
			expect(section("Effort").queryByRole("radio")).not.toBeInTheDocument();
		});

		// The server drops a level the new agent cannot take, but until that lands
		// the session really is still set to one — and hiding it behind "no effort
		// setting" would leave the one value that needs clearing unreachable.
		it("keeps a level the agent no longer offers visible and clearable", async () => {
			const user = userEvent.setup();
			seedSession(false, "", "high");

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);
			await user.click(screen.getByRole("radio", { name: /Codex/ }));

			expect(
				screen.queryByText("Codex has no effort setting."),
			).not.toBeInTheDocument();
			expect(
				section("Effort").getByRole("radio", { name: "high" }),
			).toBeChecked();

			await user.click(section("Effort").getByRole("radio", { name: /^Auto/ }));
			expect(mockState.setSessionEffort).toHaveBeenCalledWith(
				"test-session",
				"",
			);
		});

		// Whether this agent has effort levels at all is not yet known, and every
		// way of showing that would be inventing an answer.
		it("hides the effort section until the lists arrive", async () => {
			const user = userEvent.setup();
			seedSession(false);
			useAgentOptionsStore.setState({
				models: null,
				efforts: null,
				error: null,
			});

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);

			expect(screen.getByText("Loading models…")).toBeInTheDocument();
			expect(
				screen.queryByRole("group", { name: "Effort" }),
			).not.toBeInTheDocument();
		});

		// Switching is a deliberate act whose only other feedback is the control
		// snapping back, and the server's reason is what tells a refused level
		// apart from a dropped connection.
		it("shows the server's reason when an effort switch is refused", async () => {
			const user = userEvent.setup();
			seedSession(false);
			mockState.setSessionEffort.mockRejectedValueOnce(
				new Error("effort not available for this agent type"),
			);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await openPanel(user);
			await user.click(section("Effort").getByRole("radio", { name: "High" }));

			const alert = await screen.findByRole("alert");
			expect(alert).toHaveTextContent("Failed to change effort");
			expect(alert).toHaveTextContent("effort not available");
		});

		it("reports a refused mode switch the same way", async () => {
			const user = userEvent.setup();
			seedSession(false);
			mockState.setSessionMode.mockRejectedValueOnce(new Error("no such mode"));

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(sessionTrigger());
			await user.click(screen.getByRole("radio", { name: /^YOLO/ }));

			expect(await screen.findByRole("alert")).toHaveTextContent(
				"Failed to change mode: no such mode",
			);
		});

		// The panel that raised it is not reachable from a page, so neither is its
		// reason — until the user is back where they can act on it.
		it("holds a refused switch's reason back while an overlay is up", async () => {
			const user = userEvent.setup();
			seedSession(false);
			mockState.setSessionMode.mockRejectedValueOnce(new Error("no such mode"));

			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await user.click(sessionTrigger());
			await user.click(screen.getByRole("radio", { name: /^YOLO/ }));
			expect(await screen.findByRole("alert")).toHaveTextContent(
				"Failed to change mode: no such mode",
			);

			rerender(<ChatPanel {...defaultProps} overlay={workList} />);
			expect(screen.queryByRole("alert")).toBeNull();

			rerender(<ChatPanel {...defaultProps} />);
			expect(screen.getByRole("alert")).toHaveTextContent("no such mode");
		});
	});

	// The panel reads the session's usage off the same detail subscription every
	// other setting comes from, which is what makes the figures live.
	describe("session info", () => {
		it("shows what the session has spent, and keeps up as it spends more", async () => {
			const user = userEvent.setup();
			seedSessionDetail({
				usage: {
					input_tokens: 800,
					output_tokens: 200,
					cache_read_tokens: 0,
					cache_write_tokens: 0,
				},
			});
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(sessionTrigger());
			expect(await screen.findByText("1,000")).toBeInTheDocument();

			act(() => {
				acceptSetting({
					usage: {
						input_tokens: 1200,
						output_tokens: 300,
						cache_read_tokens: 0,
						cache_write_tokens: 0,
					},
				});
			});

			expect(await screen.findByText("1,500")).toBeInTheDocument();
		});
	});

	// docs/html-first-session-ui.md: a draft until the first message, then fixed.
	describe("the Chat / HTML first switch", () => {
		const sessionGroup = () => screen.queryByRole("group", { name: "Session" });
		const segment = (name: string) => screen.getByRole("button", { name });

		it("offers Chat on a new session, and lights HTML first once the server says so", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(segment("Chat")).toHaveAttribute("aria-pressed", "true");
			expect(
				screen.getByText(/answers in text, and draws a page/),
			).toBeInTheDocument();

			await user.click(segment("HTML first"));

			expect(mockState.setSessionHTMLFirst).toHaveBeenCalledWith(
				"test-session",
				true,
			);
			expect(segment("HTML first")).toHaveAttribute("aria-pressed", "true");
			expect(
				screen.getByText(/answers with pages you can work in/),
			).toBeInTheDocument();
		});

		it("holds Send until both the reply and a fresh detail are in", async () => {
			let reply: () => void = () => {};
			mockState.setSessionHTMLFirst.mockReturnValueOnce(
				new Promise<void>((resolve) => {
					reply = resolve;
				}),
			);
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await user.type(screen.getByRole("textbox"), "Hello");

			await user.click(segment("HTML first"));
			const send = screen.getByRole("button", { name: /Send/ });
			expect(send).toBeDisabled();
			expect(sessionGroup()).toHaveAttribute("aria-disabled", "true");
			// Still the stored value: nothing is lit ahead of the server.
			expect(segment("Chat")).toHaveAttribute("aria-pressed", "true");

			await act(async () => reply());
			expect(send).toBeDisabled();

			act(() => acceptSetting({ html_first: true }));
			await waitFor(() => expect(send).toBeEnabled());
			await user.click(send);
			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"Hello",
				undefined,
			);
		});

		// Another device switched it there and back before this render saw
		// either: the value never moves, and Send must not wait for it.
		it("releases Send on a fresh detail even when the value did not move", async () => {
			mockState.setSessionHTMLFirst.mockResolvedValueOnce(undefined);
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await user.type(screen.getByRole("textbox"), "Hello");

			await user.click(segment("HTML first"));
			const send = screen.getByRole("button", { name: /Send/ });
			expect(send).toBeDisabled();

			act(() => acceptSetting({ html_first: false }));
			await waitFor(() => expect(send).toBeEnabled());
			expect(segment("Chat")).toHaveAttribute("aria-pressed", "true");
		});

		describe("with an extension's hints", () => {
			afterEach(() => resetChatUIConfig());

			it("sends a hint pressed during a switch once the switch has landed", async () => {
				setChatUIConfig({
					EmptyState: ({ onHintClick }) => (
						<button type="button" onClick={() => onHintClick?.("Hi")}>
							Say hi
						</button>
					),
				});
				let reply: () => void = () => {};
				mockState.setSessionHTMLFirst.mockReturnValueOnce(
					new Promise<void>((resolve) => {
						reply = resolve;
					}),
				);
				const user = userEvent.setup();
				render(<ChatPanel {...defaultProps} />);
				await waitForHistoryLoad();

				await user.click(segment("HTML first"));
				await user.click(screen.getByRole("button", { name: "Say hi" }));
				expect(mockState.sendMessage).not.toHaveBeenCalled();

				await act(async () => reply());
				act(() => acceptSetting({ html_first: true }));

				await waitFor(() =>
					expect(mockState.sendMessage).toHaveBeenCalledWith(
						"test-session",
						expect.any(String),
						"Hi",
						undefined,
					),
				);
			});
		});

		it("goes away with the first message", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Hello");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(screen.getByText("Hello")).toBeInTheDocument();
			expect(sessionGroup()).not.toBeInTheDocument();
		});

		it.each([
			["a started session (a fork)", { started: true }],
			["an activated session", { activated: true }],
			["a work session", { work_id: "w1" }],
		])("is not offered on %s", async (_name, overrides) => {
			seedSessionDetail(overrides);
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(sessionGroup()).not.toBeInTheDocument();
		});

		it("is not offered over a conversation", async () => {
			mockState.page = fx.page([fx.turn({ ended: false }, fx.msg("go"))]);
			render(<ChatPanel {...defaultProps} />);
			expect(await screen.findByText("go")).toBeInTheDocument();

			expect(sessionGroup()).not.toBeInTheDocument();
		});

		it("says the session has started when the first message got there first", async () => {
			mockState.setSessionHTMLFirst.mockRejectedValueOnce(
				new JSONRPCErrorException(
					"session has already started",
					JSONRPCErrorCode.InvalidParams,
					{ reason: "session_started" },
				),
			);
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(segment("HTML first"));

			expect(await screen.findByRole("alert")).toHaveTextContent(
				"This session has already started, so it stays a Chat session.",
			);
			expect(segment("Chat")).toHaveAttribute("aria-pressed", "true");
			// Never held: the send is the one that won.
			expect(sessionGroup()).not.toHaveAttribute("aria-disabled");

			act(() => acceptSetting({ started: true }));
			expect(sessionGroup()).not.toBeInTheDocument();
			expect(screen.queryByRole("alert")).not.toBeInTheDocument();
		});

		it("reports any other failure, and lets the next press retry", async () => {
			mockState.setSessionHTMLFirst.mockRejectedValueOnce(
				new Error("Not connected"),
			);
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(segment("HTML first"));
			expect(await screen.findByRole("alert")).toHaveTextContent(
				"Couldn't switch: Not connected",
			);

			await user.click(segment("HTML first"));
			expect(screen.queryByRole("alert")).not.toBeInTheDocument();
			expect(segment("HTML first")).toHaveAttribute("aria-pressed", "true");
		});

		it("is read in the session panel once an HTML first session has started", async () => {
			const user = userEvent.setup();
			seedSessionDetail({ html_first: true, started: true });
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(sessionTrigger());
			const section = await screen.findByRole("region", { name: "Session" });
			expect(section).toHaveTextContent("HTML first");
			expect(section).toHaveTextContent(
				"Fixed when the first message was sent.",
			);
		});

		it("is not in the session panel of a Chat session", async () => {
			const user = userEvent.setup();
			seedSessionDetail({ started: true });
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(sessionTrigger());
			await screen.findByRole("region", { name: "Usage" });
			expect(
				screen.queryByRole("region", { name: "Session" }),
			).not.toBeInTheDocument();
		});
	});

	// A work's life and its chat process are two separate clocks, and the chat
	// now reads neither off the other: an interrupt stops the work without
	// emitting any message, so anything in the transcript claiming to know the
	// work's state would be lying exactly when the user most needs the truth.
	describe("when a work and its chat process end at different times", () => {
		/** Pockode nudging the agent on: a turn opened by its message. */
		const autoContinue = () =>
			startTurn(
				fx.msg("Your last turn ended without moving this task along.", {
					origin: "system",
					subtype: "auto_continue",
					meta: {
						work_id: "work-1",
						work_type: "task",
						title: "Ship the status bar",
						step: { current: 2, total: 3 },
					},
				}),
			);

		// The only way into the work from the chat now that the top bar is gone,
		// so the whole path from the event line to the host has to hold.
		it("opens the work detail from the event it happened to", async () => {
			const user = userEvent.setup();
			const onOpenWorkDetail = vi.fn();
			seedWork({ status: "active" }, ["a", "b", "c"]);
			render(
				<ChatPanel {...defaultProps} onOpenWorkDetail={onOpenWorkDetail} />,
			);
			await waitForHistoryLoad();

			autoContinue();

			await user.click(screen.getByText("Pockode · Continued"));
			await user.click(screen.getByRole("button", { name: "Details" }));

			expect(onOpenWorkDetail).toHaveBeenCalledWith("work-1");
		});

		it("leaves the work's status out of the chat entirely", async () => {
			seedWork({ status: "active" }, ["a", "b", "c"]);
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const continued = autoContinue();
			// The user interrupts before the agent writes a word.
			endTurn(continued, { outcome: "aborted", ended_by: "interrupted" });

			// The turn speaks only for the agent's output.
			expect(screen.getByText("Interrupted")).toBeInTheDocument();
			// The event says what happened, in the past tense, and stops there.
			expect(screen.getByText("Pockode · Continued")).toBeInTheDocument();
			expect(
				screen.queryByRole("status", { name: "Loading" }),
			).not.toBeInTheDocument();

			// The work stopping changes nothing on screen: no element was reporting
			// its status to begin with.
			setWorkStatus("stopped");

			expect(screen.getByText("Pockode · Continued")).toBeInTheDocument();
			expect(screen.queryByText(/Stopped/)).not.toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Restart" }),
			).not.toBeInTheDocument();
			expect(screen.getByText("Interrupted")).toBeInTheDocument();
		});

		it("lets the chat keep streaming after the work has closed", async () => {
			seedWork({ status: "active" }, ["a", "b", "c"]);
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});
			say(autoContinue(), fx.text("wrapping up"));

			setWorkStatus("closed");

			// The turn is untouched by the work reaching its end: still streaming,
			// still running, still showing what the agent wrote.
			expect(screen.getByText("wrapping up")).toBeInTheDocument();
			expect(await screen.findByText("Agent is running")).toBeInTheDocument();
		});
	});

	describe("history replay", () => {
		it("loads and displays history on mount", async () => {
			const user = userEvent.setup();
			mockState.page = fx.page([
				fx.turn(
					{},
					fx.msg("Hello"),
					fx.text("Hi there!"),
					fx.tool("Bash", { command: "ls" }, { result: { text: "file.txt" } }),
				),
			]);

			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(screen.getByText("Hello")).toBeInTheDocument();
			expect(screen.getByText("Hi there!")).toBeInTheDocument();
			expect(screen.getByText("Bash")).toBeInTheDocument();
			await user.click(screen.getByText("Bash"));
			expect(screen.getByText("file.txt")).toBeInTheDocument();
		});
	});

	// An overlay is the user looking at something else for a moment, not leaving
	// the conversation: what it covers has to be there, and the same, on the way
	// back — and out of reach for as long as it is covered.
	describe("under an overlay", () => {
		const openableHistory = () =>
			fx.page([
				fx.turn(
					{},
					fx.msg("Hello"),
					fx.tool("Bash", { command: "ls" }, { result: { text: "file.txt" } }),
				),
			]);

		it("hands the transcript back with the cards the reader opened", async () => {
			const user = userEvent.setup();
			mockState.page = openableHistory();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await user.click(screen.getByText("Bash"));
			expect(screen.getByText("file.txt")).toBeInTheDocument();

			rerender(<ChatPanel {...defaultProps} overlay={workList} />);
			expect(screen.getByTestId("work-list-overlay")).toBeInTheDocument();
			rerender(<ChatPanel {...defaultProps} />);

			// An opened card is state that lives nowhere but in the row that holds
			// it, so this is the whole of the evidence that the list was never
			// unmounted — and with it go the scroll position and the highlight
			// ring, which jsdom cannot see.
			expect(screen.getByText("file.txt")).toBeInTheDocument();
			// And nothing was asked for a second time: the history outlives the
			// trip whichever way this goes, so a reload would cost the reader
			// their place for rows that came back identical.
			expect(mockState.chatMessagesSubscribe).toHaveBeenCalledTimes(1);
		});

		it("puts the transcript out of reach while the overlay is up", async () => {
			mockState.page = openableHistory();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			rerender(<ChatPanel {...defaultProps} overlay={workList} />);

			// Still mounted, so every button in it would otherwise be in the Tab
			// order — ahead of the overlay, there being no focus trap — and still
			// in the accessibility tree, for a conversation nobody can see.
			const covered = screen.getByText("Bash").closest("[inert]");
			expect(covered).not.toBeNull();
			// The overlay is not inside what it covers, or it would be inert too.
			expect(covered?.contains(screen.getByTestId("work-list-overlay"))).toBe(
				false,
			);
		});

		// The one fact about this that jsdom cannot check for itself, guarded
		// here because getting it wrong fails silently. Tailwind's `hidden` is
		// the obvious way to put the list away and would pass every test above —
		// the rows stay in the document, the opened card comes back. In a browser
		// it leaves the scroll container with no box, and a container with no box
		// has no scroll position: the very thing staying mounted is for. Measured
		// in Chromium on this markup — under `display: none` the container
		// reports clientHeight, scrollHeight and scrollTop all 0; under
		// `visibility: hidden` it keeps all three, losing only the height of the
		// composer that went with the overlay.
		// Until the server says the project is a repository, a git view would only
		// send reads that fail; the shell replaces the route if it is not one.
		it("holds a git view until the project is known to be a repository", async () => {
			const diff = { type: "diff", path: "a.ts", staged: false } as const;
			render(<ChatPanel {...defaultProps} overlay={diff} />);
			await waitForHistoryLoad();
			expect(screen.queryByTestId("git-workspace")).toBeNull();

			act(() => worktreeActions.setIsGitRepo(true));
			expect(screen.getByTestId("git-workspace")).toBeInTheDocument();
		});

		// A detail is where the user reads what the agent changed and tells it
		// what to change next, so the chat's own composer is there — and a send
		// leaves them on the page, which `git.changed` keeps up to date.
		it.each([
			{ type: "diff", path: "a.ts", staged: false },
			{ type: "commit", hash: "abc123" },
			{ type: "commit-diff", hash: "abc123", path: "a.ts" },
			{ type: "commit-file", hash: "abc123", path: "a.ts" },
			{ type: "branch", ref: "topic", remote: false },
		] as const)("keeps the composer under a Git $type layer", async (layer) => {
			const user = userEvent.setup();
			const onGoUp = vi.fn();
			worktreeActions.setIsGitRepo(true);
			render(<ChatPanel {...defaultProps} overlay={layer} onGoUp={onGoUp} />);
			await waitForHistoryLoad();

			const textarea = screen.getByRole("textbox");
			// The page is there to be read: the caret is not taken from it.
			expect(textarea).not.toHaveFocus();
			await user.type(textarea, "rename it");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"rename it",
				undefined,
			);
			expect(screen.getByTestId("git-workspace")).toBeInTheDocument();
			expect(onGoUp).not.toHaveBeenCalled();
		});

		// The transcript that reports a failed send is covered by the page, so
		// the composer says it — until the chat is back to say why.
		it("says a send failed over a Git detail", async () => {
			mockState.sendMessage.mockRejectedValueOnce(new Error("socket closed"));
			const user = userEvent.setup();
			worktreeActions.setIsGitRepo(true);
			const diff = { type: "diff", path: "a.ts", staged: false } as const;
			const { rerender } = render(
				<ChatPanel {...defaultProps} overlay={diff} />,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "rename it");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(
				await screen.findByText(
					"Your message couldn't be sent. The chat says why.",
				),
			).toBeInTheDocument();

			rerender(<ChatPanel {...defaultProps} />);
			expect(
				screen.queryByText("Your message couldn't be sent. The chat says why."),
			).toBeNull();
			expect(screen.getByText(/socket closed/)).toBeInTheDocument();
		});

		// The refused text is back in the draft under the page, so its reason
		// is said there too.
		it("says why a command was refused over a Git detail", async () => {
			mockState.isInvalidParamsRejection.mockReturnValue(true);
			mockState.sendMessage.mockRejectedValueOnce(
				new Error('Unknown Pockode command "/pockode-foo"'),
			);
			const user = userEvent.setup();
			worktreeActions.setIsGitRepo(true);
			render(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "diff", path: "a.ts", staged: false }}
				/>,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "/pockode-foo");
			await user.keyboard("{Escape}");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(
				await screen.findByText(/Unknown Pockode command/),
			).toBeInTheDocument();
			expect(screen.getByRole("textbox")).toHaveValue("/pockode-foo");
		});

		// The draft is the session's, not the page's: what was typed in the chat
		// is what the composer under a diff holds, and the other way round.
		it("shares the draft between the chat and a Git detail", async () => {
			const user = userEvent.setup();
			worktreeActions.setIsGitRepo(true);
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await user.type(screen.getByRole("textbox"), "look at");

			rerender(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "diff", path: "a.ts", staged: false }}
				/>,
			);
			expect(screen.getByRole("textbox")).toHaveValue("look at");
			await user.type(screen.getByRole("textbox"), " this");

			rerender(<ChatPanel {...defaultProps} />);
			expect(screen.getByRole("textbox")).toHaveValue("look at this");
		});

		// What takes a detail's actions off a phone's screen: the composer holding
		// the caret where that raises a soft keyboard.
		describe("the keyboard a detail makes room for", () => {
			const withPointer = (coarse: boolean) => {
				const original = window.matchMedia;
				window.matchMedia = (query: string) =>
					({
						...original(query),
						matches:
							query === MEDIA_QUERIES.primaryCoarsePointer ? coarse : false,
					}) as MediaQueryList;
				return () => {
					window.matchMedia = original;
				};
			};
			const renderOverDiff = async () => {
				worktreeActions.setIsGitRepo(true);
				render(
					<ChatPanel
						{...defaultProps}
						overlay={{ type: "diff", path: "a.ts", staged: false }}
					/>,
				);
				await waitForHistoryLoad();
				return screen.getByTestId("git-workspace");
			};

			it("is up while the composer has the caret under a thumb", async () => {
				const restore = withPointer(true);
				try {
					const user = userEvent.setup();
					const workspace = await renderOverDiff();
					expect(workspace).not.toHaveAttribute("data-keyboard-up");

					await user.type(screen.getByRole("textbox"), "fix");
					expect(workspace).toHaveAttribute("data-keyboard-up");

					// Where a tap on Send leaves focus under a finger: still in the
					// composer, with the keyboard gone.
					act(() => screen.getByRole("button", { name: "Send" }).focus());
					expect(workspace).not.toHaveAttribute("data-keyboard-up");

					await user.click(screen.getByRole("textbox"));
					expect(workspace).toHaveAttribute("data-keyboard-up");
					act(() => screen.getByRole("textbox").blur());
					expect(workspace).not.toHaveAttribute("data-keyboard-up");
				} finally {
					restore();
				}
			});

			it.each([
				["viewer", { type: "file", path: "a.ts" }, "file-view"],
				["editor", { type: "file", path: "a.ts", edit: true }, "file-editor"],
			] as const)("reaches the file %s too", async (_, overlay, testId) => {
				const restore = withPointer(true);
				try {
					const user = userEvent.setup();
					render(<ChatPanel {...defaultProps} overlay={overlay} />);
					await waitForHistoryLoad();
					const view = screen.getByTestId(testId);
					expect(view).not.toHaveAttribute("data-keyboard-up");

					await user.click(screen.getByRole("textbox"));
					expect(view).toHaveAttribute("data-keyboard-up");
				} finally {
					restore();
				}
			});

			it("is never up under a fine pointer", async () => {
				const restore = withPointer(false);
				try {
					const user = userEvent.setup();
					const workspace = await renderOverDiff();
					await user.click(screen.getByRole("textbox"));
					expect(workspace).not.toHaveAttribute("data-keyboard-up");
				} finally {
					restore();
				}
			});
		});

		// An overlay is a page of its own: the header names it, and the session
		// behind it is neither shown nor reconfigurable from there.
		it("puts the page's heading in the header in place of the session's", async () => {
			const user = userEvent.setup();
			const onGoUp = vi.fn();
			render(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "file", path: "a.ts" }}
					onGoUp={onGoUp}
				/>,
			);
			await waitForHistoryLoad();

			const header = within(screen.getByRole("banner"));
			expect(header.getByRole("heading", { level: 1 })).toHaveTextContent(
				"a.ts",
			);
			expect(screen.queryByRole("button", { name: /^Session:/ })).toBeNull();

			await user.click(header.getByRole("button", { name: "Back" }));
			// With nothing: the page goes up to its own parent, and the click is no `to`.
			expect(onGoUp).toHaveBeenCalledWith();
		});

		it("offers no way to Settings over the Settings page itself", async () => {
			const onOpenSettings = vi.fn();
			const { rerender } = render(
				<ChatPanel
					{...defaultProps}
					overlay={workList}
					onOpenSettings={onOpenSettings}
				/>,
			);
			await waitForHistoryLoad();
			expect(
				screen.getByRole("button", { name: "Settings" }),
			).toBeInTheDocument();

			rerender(
				<ChatPanel
					{...defaultProps}
					overlay={{ type: "settings" }}
					onOpenSettings={onOpenSettings}
				/>,
			);
			expect(screen.queryByRole("button", { name: "Settings" })).toBeNull();
		});

		it("keeps the project's name over a page that draws no heading", async () => {
			render(<ChatPanel {...defaultProps} overlay={workList} />);
			await waitForHistoryLoad();

			expect(
				screen.getByRole("heading", { level: 1, name: "Pockode" }),
			).toBeInTheDocument();
			expect(screen.queryByRole("button", { name: /^Session:/ })).toBeNull();
		});

		it("shows a held git view's heading as loading", async () => {
			const diff = { type: "diff", path: "a.ts", staged: false } as const;
			render(<ChatPanel {...defaultProps} overlay={diff} />);
			await waitForHistoryLoad();

			expect(screen.getByRole("heading", { level: 1 })).toHaveAttribute(
				"aria-busy",
				"true",
			);
		});

		it("hides the covered transcript without taking its box away", async () => {
			mockState.page = openableHistory();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			rerender(<ChatPanel {...defaultProps} overlay={workList} />);

			const covered = screen.getByText("Bash").closest("[inert]");
			expect(covered).not.toBeNull();
			expect(covered?.className).toContain("invisible");
			expect(covered?.className.split(/\s+/)).not.toContain("hidden");
		});
	});
	// The chat's way in to signing a CLI in (docs/cli-login-ui.md#from-the-chat).
	describe("signing in from an auth failure", () => {
		/** A turn that failed for want of a signed-in CLI. */
		const failedHistory = (message: Partial<MessageItem> = {}) =>
			fx.page([
				fx.turn(
					{ outcome: "failed", ended_by: "failed" },
					fx.msg("fix the build", message),
					withPayload(fx.error("Not logged in · Please run /login"), "error", {
						auth_failure: { agent: "codex", profile_id: "" },
					}),
				),
			]);

		let server: ReturnType<typeof createFakeCliAuth>;

		const signInAndFinish = async (
			user: ReturnType<typeof userEvent.setup>,
		) => {
			server.actions.cliLoginStart.mockResolvedValue(
				makeLogin({ id: "l1", agent: "codex", user_code: "ABCD-12345" }),
			);
			await user.click(
				await screen.findByRole("button", { name: "Sign in to Codex" }),
			);
			await screen.findByText("ABCD-12345");
			server.push(
				makeLogin({
					id: "l1",
					agent: "codex",
					revision: 2,
					phase: "succeeded",
				}),
			);
			await screen.findByRole("heading", { name: "Signed in to Codex" });
		};

		beforeEach(() => {
			resetCliLoginStore();
			mockState.page = failedHistory();
			// From the first render: the notice follows the account list.
			server = createFakeCliAuth();
			mockState.cliAuth = server.actions as typeof mockState.cliAuth;
			server.setStatuses([{ agent: "codex", state: "signed_out" }]);
		});

		it("puts the failed message back as a draft once signed in", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await signInAndFinish(user);
			await user.click(screen.getByRole("button", { name: "Send again" }));

			expect(screen.queryByRole("dialog")).toBeNull();
			expect(screen.getByRole("textbox")).toHaveValue("fix the build");
			expect(useInputStore.getState().inputs["test-session"]).toBe(
				"fix the build",
			);
			expect(mockState.sendMessage).not.toHaveBeenCalled();
		});

		// Text alone would send the message again without what it was about.
		it("puts the failed message's files back with it", async () => {
			mockState.page = failedHistory({
				attachments: [
					{
						name: "shot.png",
						mime: "image/png",
						size: 4,
						attachment_id: "a1.png",
					},
				],
			});
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await signInAndFinish(user);
			await user.click(screen.getByRole("button", { name: "Send again" }));

			expect(
				screen.getByRole("button", { name: "Remove shot.png" }),
			).toBeInTheDocument();
			await user.click(screen.getByRole("button", { name: "Send" }));
			expect(mockState.sendMessage).toHaveBeenCalledWith(
				"test-session",
				expect.any(String),
				"fix the build",
				undefined,
				[{ id: "a1.png", name: "shot.png" }],
			);
		});

		it("leaves a draft already in the input alone", async () => {
			const user = userEvent.setup();
			useInputStore.setState({ inputs: { "test-session": "half-typed" } });
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await signInAndFinish(user);

			expect(screen.queryByRole("button", { name: "Send again" })).toBeNull();
			expect(
				screen.getByRole("button", { name: "Copy message" }),
			).toBeInTheDocument();
			expect(useInputStore.getState().inputs["test-session"]).toBe(
				"half-typed",
			);
		});

		// The panel outlives a session switch, and a history seq names a turn
		// only within its own session: the other one's turn at the same place is
		// not the one that failed.
		it("offers no Send again once another session is on screen", async () => {
			const user = userEvent.setup();
			const { rerender } = render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();
			await signInAndFinish(user);

			rerender(<ChatPanel {...defaultProps} sessionId="elsewhere" />);
			await waitForHistoryLoad();

			expect(screen.queryByRole("button", { name: "Send again" })).toBeNull();
			expect(screen.getByRole("button", { name: "Done" })).toBeInTheDocument();
			expect(useInputStore.getState().inputs.elsewhere).toBeUndefined();
		});
	});

	// The chat's way to another account (docs/cli-profiles-ui.md#the-switch-sheet).
	describe("switching accounts from a usage limit", () => {
		const WORK = "p-work";
		const overview = (current: string) =>
			makeOverview({
				clis: [
					{
						agent: "claude",
						...(current ? { current_profile_id: current } : {}),
						profiles: [{ id: WORK, name: "Work" }],
					},
					{ agent: "codex", profiles: [] },
				],
			});

		let server: ReturnType<typeof createFakeCliAuth>;

		beforeEach(() => {
			resetCliLoginStore();
			// Claude's: the limit on a warning, then an unmarked failed ending.
			mockState.page = fx.page([
				fx.turn(
					{ outcome: "failed", ended_by: "failed" },
					fx.msg("fix the build"),
					withPayload(
						fx.warning("You've hit your limit · resets 5pm", "rate_limit"),
						"warning",
						{ usage_limit: { agent: "claude", profile_id: WORK } },
					),
					fx.error("Claude exited"),
				),
			]);
			server = createFakeCliAuth();
			mockState.cliAuth = server.actions as typeof mockState.cliAuth;
			server.setOverview(overview(WORK));
			server.setInspections(
				["", WORK].map((id) => ({
					status: {
						agent: "claude" as const,
						...(id ? { profile_id: id } : {}),
						state: "signed_in" as const,
					},
				})),
			);
			server.actions.cliProfileSwitch.mockImplementation(async () => {
				server.pushProfiles(overview(""));
			});
		});

		it("puts the message back once another account is current", async () => {
			const user = userEvent.setup();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.click(
				await screen.findByRole("button", { name: "Switch account" }),
			);
			const sheet = await screen.findByRole("dialog");
			expect(
				within(sheet).queryByRole("button", { name: "Send again" }),
			).toBeNull();
			await user.click(
				await within(sheet).findByRole("button", { name: "Use Default" }),
			);
			await user.click(
				await within(sheet).findByRole("button", { name: "Send again" }),
			);

			expect(screen.queryByRole("dialog")).toBeNull();
			expect(screen.getByRole("textbox")).toHaveValue("fix the build");
			expect(mockState.sendMessage).not.toHaveBeenCalled();
		});

		// Another Pockode process added Work and ran the turn as it; its change
		// was never pushed here.
		it("catches up with an account the list had not heard of", async () => {
			server.actions.cliProfileSubscribe.mockImplementationOnce(async () => ({
				id: "stale",
				initial: makeOverview(),
			}));
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			expect(
				await screen.findByText(/requests as Work were turned away/),
			).toBeInTheDocument();
			expect(server.actions.cliProfileSubscribe).toHaveBeenCalledTimes(2);
		});

		it("asks once about an account that really is gone", async () => {
			server.setOverview(makeOverview());
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await vi.waitFor(() =>
				expect(server.actions.cliProfileSubscribe).toHaveBeenCalledTimes(2),
			);
			// Pushes keep coming; the id stays unheard of.
			server.pushProfiles(makeOverview());
			server.pushProfiles(makeOverview());
			await new Promise((resolve) => setTimeout(resolve, 50));
			expect(server.actions.cliProfileSubscribe).toHaveBeenCalledTimes(2);
		});

		it("offers the switch, but neither sign-in nor Send again, in a viewed session", async () => {
			const user = userEvent.setup();
			mockState.sessionViewHistory.mockResolvedValue(mockState.page);
			server.setInspections([
				{ status: { agent: "claude", state: "signed_in" } },
				{
					status: { agent: "claude", profile_id: WORK, state: "signed_out" },
				},
			]);
			server.actions.cliProfileSwitch.mockImplementation(async () => {
				server.pushProfiles(overview(WORK));
			});
			server.setOverview(overview(""));
			render(
				<ChatPanel
					{...defaultProps}
					view={{ worktree: "feature-x", exists: true, label: "feature-x" }}
				/>,
			);

			await user.click(
				await screen.findByRole("button", { name: "Switch account" }),
			);
			const sheet = await screen.findByRole("dialog");
			await user.click(
				await within(sheet).findByRole("button", { name: "Use Work" }),
			);
			// Work is current now and signed out: a writable session would offer
			// its sign-in here.
			expect(
				await within(sheet).findByRole("button", { name: "Use Default" }),
			).toBeInTheDocument();
			expect(
				within(sheet).queryByRole("button", { name: /Sign in/ }),
			).toBeNull();
			expect(
				within(sheet).queryByRole("button", { name: "Send again" }),
			).toBeNull();
		});
	});

	describe("forking a session", () => {
		/**
		 * Two settled turns, built first in the test so their seqs are 1–3 (the
		 * first turn ends at 3) and 4–6.
		 */
		const forkHistory = () =>
			fx.page([
				fx.turn({}, fx.msg("Hello"), fx.text("Hi there!")),
				fx.turn({}, fx.msg("Try again"), fx.text("Second answer")),
			]);

		const forkedSession = makeSessionListItem({
			id: "forked-session",
			title: "Test Chat (fork)",
			forked_from: { session_id: "test-session" },
		});

		/**
		 * Opens the menu of the nth user message; -1 is the last. Only the user's
		 * side has a `…`: the agent's row stands its actions as buttons.
		 */
		const openMenu = async (
			user: ReturnType<typeof userEvent.setup>,
			index = 0,
		) => {
			const triggers = await screen.findAllByRole("button", {
				name: "Actions for your message",
			});
			await user.click(triggers[index < 0 ? triggers.length + index : index]);
		};

		// The Fork button at the end of the first assistant answer. That answer is
		// the first offer in the transcript — the opening prompt above it has
		// nothing behind it to fork to.
		const openForkSheet = async (user: ReturnType<typeof userEvent.setup>) => {
			const forks = await screen.findAllByRole("button", {
				name: "Fork from here",
			});
			await user.click(forks[0]);
		};

		/** The fork row of the menu that is open, not a turn's own Fork button. */
		const menuForkRow = () =>
			within(screen.getByRole("dialog")).getByRole("button", {
				name: /Fork from here/,
			});

		// An agent that was never forkable has no refusal to explain, so it gets
		// neither the `…` nor the slot the `…` would have sat in — a session that
		// can do nothing to its messages should not pay for the room. Driven by
		// the server's declaration, not by which agent the session runs.
		it("reserves nothing at all when the agent cannot be forked", async () => {
			mockState.page = forkHistory();
			mockState.listAgents.mockResolvedValueOnce([
				{ type: "claude", fork_support: "none" },
			]);

			// The trigger exists only where forking can navigate to the result.
			const { container } = render(
				<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />,
			);
			await waitForHistoryLoad();

			// Waited for, not asserted once: the declaration arrives after the
			// first paint, and `null` until then means "offer it" (useForkSupport).
			await waitFor(() =>
				expect(
					screen.queryAllByRole("button", { name: /actions for/i }),
				).toHaveLength(0),
			);
			expect(
				screen.queryByRole("button", { name: "Fork from here" }),
			).not.toBeInTheDocument();
			// The transcript really is on screen, so the absence below is the
			// declaration talking and not a render that never happened.
			expect(screen.getByText("Hi there!")).toBeInTheDocument();
			// Scoped to the transcript rows, and matched by size, not by alignment:
			// over the whole panel this would also count the composer's own 36px
			// buttons and could never reach 0, while naming the alignment would
			// leave the selector empty — and this assertion silently passing — the
			// next time the alignment changes.
			const rows = container.querySelectorAll("[data-message-id]");
			expect(rows).not.toHaveLength(0);
			for (const row of rows) {
				expect(row.querySelectorAll("div.size-9")).toHaveLength(0);
			}
		});

		it("forks from the chosen message and opens the new session", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			mockState.forkSession.mockResolvedValue(forkedSession);
			const onSelectSession = vi.fn();

			render(<ChatPanel {...defaultProps} onSelectSession={onSelectSession} />);
			await waitForHistoryLoad();

			await openForkSheet(user);

			// The anchor is echoed back, and so is what forking there costs.
			const sheet = within(screen.getByRole("dialog"));
			expect(sheet.getByText("Hi there!")).toBeInTheDocument();
			expect(
				sheet.getByText(/The 2 messages after it stay in this session/),
			).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Fork" }));

			await waitFor(() =>
				expect(onSelectSession).toHaveBeenCalledWith("forked-session"),
			);
			// Seq 3, the last record folded into that answer — never a count of the
			// messages above it.
			expect(mockState.forkSession).toHaveBeenCalledWith(
				"test-session",
				3,
				"Test Chat (fork)",
			);
			// Findable straight away, rather than only once the subscription
			// catches up.
			expect(useSessionStore.getState().sessions.map((s) => s.id)).toContain(
				"forked-session",
			);
			// An agent anchor is kept by the fork, so there is nothing to restore
			// and the new session opens on an empty input box.
			expect(useInputStore.getState().inputs["forked-session"]).toBeUndefined();
		});

		// Landing the user in a session that may not exist is worse than the error.
		it("keeps the sheet open and never navigates when the fork fails", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			mockState.forkSession.mockRejectedValue(new Error("session not found"));
			const onSelectSession = vi.fn();

			render(<ChatPanel {...defaultProps} onSelectSession={onSelectSession} />);
			await waitForHistoryLoad();

			await openForkSheet(user);
			await user.click(screen.getByRole("button", { name: "Fork" }));

			await waitFor(() =>
				expect(screen.getByRole("alert")).toHaveTextContent(
					"session not found",
				),
			);
			expect(onSelectSession).not.toHaveBeenCalled();
			// Retrying is pressing Fork again.
			expect(screen.getByRole("button", { name: "Fork" })).toBeEnabled();
		});

		// The live path and the replay path have to agree: a seq that only
		// survived one of them would fork from a different place depending on
		// whether the user had reloaded.
		it("anchors on a seq that arrived live, not only on replayed history", async () => {
			const user = userEvent.setup();
			mockState.forkSession.mockResolvedValue(forkedSession);
			const onSelectSession = vi.fn();

			render(<ChatPanel {...defaultProps} onSelectSession={onSelectSession} />);
			await waitForHistoryLoad();

			// Another tab's message, so the updates are all this tab hears of it.
			const opened = startTurn(fx.msg("Hello"));
			say(opened, fx.text("Hi there!"));
			endTurn(opened);

			await openForkSheet(user);
			await user.click(screen.getByRole("button", { name: "Fork" }));

			await waitFor(() =>
				expect(mockState.forkSession).toHaveBeenCalledWith(
					"test-session",
					// The turn's end, the newest record of that answer: after the
					// message, its turn_started and the text.
					4,
					"Test Chat (fork)",
				),
			);
		});

		// The seq arrives a moment later, so the row stays where it was and says
		// why instead of vanishing. `aria-disabled`, not the native attribute:
		// the reason is worth nothing if focus cannot reach it.
		it("disables fork on a message that has no settled cut point", async () => {
			const user = userEvent.setup();
			// No seq: a record the server could not persist. Nothing the client
			// can name.
			const opening = fx.turn({}, fx.msg("Opening"), fx.text("Sure"));
			const { seq: _, last_seq: __, ...unaddressed } = fx.msg("Hello");
			mockState.page = fx.page([
				opening,
				fx.turn({ ended: false }, unaddressed),
			]);

			render(<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />);
			await waitForHistoryLoad();

			// "Hello", the message with no seq — the one above it opens the session
			// and is refused for its own reason.
			await openMenu(user, 1);
			const fork = menuForkRow();
			expect(fork).toHaveAttribute("aria-disabled", "true");
			// Written out where a finger can read it: a tooltip never fires on a
			// touch screen, so a reason living only in a label is out of reach.
			expect(fork).toHaveTextContent(
				"This message has no saved position to fork from.",
			);
			// Nothing the user can do about it, and one flavour of it no reload
			// brings back, so the sentence neither directs nor promises.
			expect(fork).not.toHaveTextContent("yet");
			fork.focus();
			expect(fork).toHaveFocus();

			await user.click(fork);
			// The menu is still the only dialog: nothing replaced it.
			expect(screen.getByRole("dialog")).toHaveAccessibleName("Your message");
			expect(screen.queryByRole("button", { name: "Fork" })).toBeNull();
		});

		// A fork anchored on something the user said returns to before they said
		// it, so the session's opening prompt has nothing behind it to keep —
		// permanently, which is why this label does not say "yet".
		it("disables fork on the message that opens the session", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();

			render(<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />);
			await waitForHistoryLoad();

			await openMenu(user, 0);
			const fork = menuForkRow();
			expect(fork).toHaveAttribute("aria-disabled", "true");
			expect(fork).toHaveTextContent("Nothing before this message to keep.");
			// Permanent, so the sentence must not promise a later.
			expect(fork).not.toHaveTextContent("yet");

			await user.click(fork);
			expect(screen.queryByRole("button", { name: "Fork" })).toBeNull();
		});

		// The two features meet here: history pages in from the bottom, so the
		// message at the top of what is loaded is the session's opening prompt
		// only once there is nothing older left to read.
		it("keeps fork on the top message while older pages remain", async () => {
			const user = userEvent.setup();
			mockState.page = {
				...forkHistory(),
				has_more: true,
				next_before_seq: 1,
			};
			mockState.forkSession.mockResolvedValue(forkedSession);

			render(<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />);
			await waitForHistoryLoad();

			await openMenu(user, 0);
			const fork = menuForkRow();
			expect(fork).not.toHaveAttribute("aria-disabled");
			expect(fork).not.toHaveTextContent("Nothing before this message");

			await user.click(fork);
			expect(
				await screen.findByRole("button", { name: "Fork" }),
			).toBeInTheDocument();
		});

		// The message you just sent is the one you most want to fork from — you
		// asked, the answer disappointed, and you want to rephrase. Its record
		// reaches this tab as every other tab's does, seq and all.
		it("forks from a message this tab just sent, with no reload", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			mockState.forkSession.mockResolvedValue(forkedSession);

			render(<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "One more thing");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			// Nothing was resubscribed and no history was replayed: the seq came
			// with the message's own record.
			expect(mockState.chatMessagesSubscribe).toHaveBeenCalledTimes(1);
			await openMenu(user, -1);
			const fork = menuForkRow();
			expect(fork).not.toHaveAttribute("aria-disabled");

			await user.click(fork);
			const sheet = within(screen.getByRole("dialog"));
			expect(sheet.getByText("One more thing")).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Fork" }));

			await waitFor(() =>
				expect(mockState.forkSession).toHaveBeenCalledWith(
					"test-session",
					mockState.sent[0].seq,
					"Test Chat (fork)",
				),
			);
		});

		// The seq goes back untouched and the sheet says the anchor is left
		// behind: the "before this message" rule is the server's, and the client
		// neither shifts the address nor claims to keep the prompt.
		it("forks from a user message back to just before it", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			mockState.forkSession.mockResolvedValue(forkedSession);

			render(<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />);
			await waitForHistoryLoad();

			// "Try again", the second thing the user said.
			await openMenu(user, 1);
			await user.click(menuForkRow());

			const sheet = within(screen.getByRole("dialog"));
			expect(sheet.getByText("Try again")).toBeInTheDocument();
			expect(
				sheet.getByText(
					/up to just before this message\. This message and the one after it stay in this session/,
				),
			).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Fork" }));

			await waitFor(() =>
				expect(mockState.forkSession).toHaveBeenCalledWith(
					"test-session",
					4,
					"Test Chat (fork)",
				),
			);
			// The prompt the fork dropped waits in the new session's input box, to
			// re-send or edit. A draft, not a message: nothing was sent.
			expect(useInputStore.getState().inputs["forked-session"]).toBe(
				"Try again",
			);
			expect(mockState.sendMessage).not.toHaveBeenCalled();
		});

		/** The menu `openMenu` raises. */
		const menu = () => screen.queryByRole("dialog", { name: "Your message" });

		// Both sheets below are portalled to the overlay root, which is the whole
		// of the problem: `invisible` and `inert` travel down the DOM, and a
		// portal is the one child that has left it. Without the rule they go on
		// floating over the overlay, lit and clickable, describing a conversation
		// that is no longer on the screen. Reached by a navigation and only by one — the
		// sheet's own backdrop swallows every press in the app — so: Android's
		// back button, or an iOS swipe back, onto a URL that carries an overlay.
		it("takes the message menu away with the transcript an overlay covers", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			const props = { ...defaultProps, onSelectSession: vi.fn() };
			const { rerender } = render(<ChatPanel {...props} />);
			await waitForHistoryLoad();

			await openMenu(user);
			expect(menu()).toBeInTheDocument();

			rerender(<ChatPanel {...props} overlay={workList} />);
			expect(menu()).not.toBeInTheDocument();

			// Closed, not hidden: coming back hands the reader the conversation
			// they left, not the menu they had open before navigating away.
			rerender(<ChatPanel {...props} />);
			expect(menu()).not.toBeInTheDocument();
			expect(screen.getByText("Hi there!")).toBeInTheDocument();
		});

		it("takes the fork confirmation away with it too", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			const props = { ...defaultProps, onSelectSession: vi.fn() };
			const { rerender } = render(<ChatPanel {...props} />);
			await waitForHistoryLoad();

			await openForkSheet(user);
			const confirm = () =>
				screen.queryByRole("dialog", { name: "Fork session" });
			expect(confirm()).toBeInTheDocument();

			rerender(<ChatPanel {...props} overlay={workList} />);
			expect(confirm()).not.toBeInTheDocument();

			// Closing clears the target as well, so the confirmation does not come
			// back up on the way out — and nothing was forked by being covered.
			rerender(<ChatPanel {...props} />);
			expect(confirm()).not.toBeInTheDocument();
			expect(mockState.forkSession).not.toHaveBeenCalled();
		});

		// Covered is not dimmed, and this is the difference. The answer panel is
		// a layer of this conversation: it dims the transcript and takes it out
		// of reach, but the transcript is still on the screen and the user has
		// gone nowhere. A rule that could not tell the two apart would take the
		// menu out from under their hand here — and, applied the obvious way at
		// the row instead, would blank every `…` in the transcript with it.
		it("leaves the menu alone when the answer panel only dims the transcript", async () => {
			const user = userEvent.setup();
			mockState.page = forkHistory();
			render(<ChatPanel {...defaultProps} onSelectSession={vi.fn()} />);
			await waitForHistoryLoad();

			await openMenu(user);
			expect(menu()).toBeInTheDocument();

			// Pushed onto this transcript rather than seeded with the answer
			// panel's own helper: that one replaces the history, and this test
			// needs the forkable conversation the menu was opened from.
			act(() =>
				acceptSetting({
					turn: {
						phase: "idle",
						open: false,
						since: "",
						unanswered: [
							{
								request_id: "q1",
								header: "Database",
								question: "Which database should I use?",
								options: [{ label: "SQLite" }],
								multi_select: false,
								asked_at: "2026-01-02T14:02:00Z",
							},
						],
					},
				}),
			);

			// The panel really is up, so what follows is the rule talking and not
			// a dim that never happened.
			expect(screen.getByTestId("answer-panel-backdrop")).toBeInTheDocument();
			expect(menu()).toBeInTheDocument();
			// And the way into it is still drawn on every row behind it.
			expect(
				screen.getAllByRole("button", { name: /^Actions for/ }).length,
			).toBeGreaterThan(0);
		});

		it("says at the top of the transcript where the session came from", async () => {
			const user = userEvent.setup();
			const onSelectSession = vi.fn();
			seedSessionDetail({ forked_from: { session_id: "parent-session" } });
			// The parent's title is still resolved from the list: that one is a fact
			// about another session, which this session's detail cannot report.
			useSessionStore.setState({
				sessions: [
					{ ...forkedSession, id: "parent-session", title: "Parent chat" },
				],
			});
			mockState.page = forkHistory();

			render(<ChatPanel {...defaultProps} onSelectSession={onSelectSession} />);
			await waitForHistoryLoad();

			const banner = screen.getByRole("button", {
				name: /Forked from "Parent chat"/,
			});
			await user.click(banner);
			expect(onSelectSession).toHaveBeenCalledWith("parent-session");
		});
	});
	// A session whose data is read out of another worktree. Everything about the
	// screen that says "you cannot write here" is decided by the `view` prop
	// alone; the server refuses a write either way, so this is presentation.
	describe("when the session is read out of another worktree", () => {
		const deleted = { worktree: "old-fix", exists: false, label: "old-fix" };
		const elsewhere = {
			worktree: "feature-x",
			exists: true,
			label: "feature-x",
		};

		it("reads the transcript through session_view, not the chat subscription", async () => {
			mockState.sessionViewHistory.mockResolvedValue(
				fx.page([fx.turn({ ended: false }, fx.msg("What did we decide?"))]),
			);

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);

			expect(
				await screen.findByText("What did we decide?"),
			).toBeInTheDocument();
			expect(mockState.sessionViewHistory).toHaveBeenCalledWith(
				"old-fix",
				"test-session",
			);
			// Subscribing would ask the bound worktree about a session it has never
			// heard of — and would promise updates that cannot come.
			expect(mockState.chatMessagesSubscribe).not.toHaveBeenCalled();
		});

		it("replaces the composer with a statement of why there is none", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);
			await waitForHistoryLoad();

			expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: /Send/ }),
			).not.toBeInTheDocument();
			expect(
				screen.getByText(/the worktree "old-fix" no longer exists/i),
			).toBeInTheDocument();
		});

		it("says whose session it is, above the transcript", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);
			await waitForHistoryLoad();

			expect(
				screen.getByText(/Session from "old-fix" \(deleted\)/),
			).toBeInTheDocument();
		});

		it("offers the way back into a worktree that still exists", async () => {
			const user = userEvent.setup();
			const onOpenSessionThere = vi.fn();
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={elsewhere}
					onOpenSessionThere={onOpenSessionThere}
				/>,
			);
			await waitForHistoryLoad();

			await user.click(
				screen.getByRole("button", {
					name: "Open this session in worktree feature-x",
				}),
			);
			expect(onOpenSessionThere).toHaveBeenCalled();
		});

		it("offers no way back into a worktree that is gone", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
					onOpenSessionThere={vi.fn()}
				/>,
			);
			await waitForHistoryLoad();

			expect(
				screen.queryByRole("button", { name: /Open this session/ }),
			).not.toBeInTheDocument();
		});

		it("drops the controls that would change the session, keeping its facts", async () => {
			const user = userEvent.setup();
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);
			await waitForHistoryLoad();

			expect(sessionTrigger()).toHaveAccessibleName(/, Read-only$/);
			await user.click(sessionTrigger());

			// Removed rather than disabled: there is no execution environment to
			// come back.
			expect(
				screen.queryByRole("button", { name: /^Engine:/ }),
			).not.toBeInTheDocument();
			expect(screen.queryByRole("radio")).not.toBeInTheDocument();
			expect(
				screen.getByRole("heading", { level: 3, name: "Usage" }),
			).toBeInTheDocument();
		});

		// The openers a transcript carries for answering back, none of which has
		// a process to reach. A permission card is already settled by the idle
		// turn a viewed transcript is read under; the question card is not — its
		// status comes from the records themselves — so "Answer this" survived
		// into a screen whose answer panel is not even rendered.
		it("offers nothing to answer a question the transcript left pending", async () => {
			mockState.sessionViewHistory.mockResolvedValue(
				fx.page([
					fx.turn(
						{ ended: false, origin: "output" },
						fx.question("Which branch?", { request_id: "req-1" }),
					),
				]),
			);
			const user = userEvent.setup();

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);

			// The card is still there and still says the question went unanswered;
			// what is gone is the control that claims it can be answered now.
			const card = await screen.findByRole("button", { name: /Question/ });
			await user.click(card);
			expect(
				screen.queryByRole("button", { name: "Answer this" }),
			).not.toBeInTheDocument();
		});

		it("offers no Allow or Deny on a permission the transcript left pending", async () => {
			mockState.sessionViewHistory.mockResolvedValue(
				fx.page([
					fx.turn(
						{ ended: false, origin: "output" },
						fx.awaiting("Bash", { command: "rm -rf /" }, "req-1", {
							tool_use_id: "tool-1",
						}),
					),
				]),
			);

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);

			expect(await screen.findByText("Bash")).toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Allow" }),
			).not.toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Deny" }),
			).not.toBeInTheDocument();
		});

		// The bar below has just said this conversation cannot be added to.
		it("does not invite a conversation it has no composer for", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);
			await waitForHistoryLoad();

			expect(
				screen.getByText("Nothing was said in this conversation."),
			).toBeInTheDocument();
			expect(
				screen.queryByText("Start a conversation..."),
			).not.toBeInTheDocument();
			// Not this screen's to change.
			expect(
				screen.queryByRole("group", { name: "Session" }),
			).not.toBeInTheDocument();
		});

		// A work's chat link is the usual way onto this screen, so the row back to
		// that work is the one thing the session panel is kept open for here. It comes
		// off the viewed session's own detail — the detail store holds the bound
		// worktree's session and has no entry for this one.
		it("keeps the way back to the work the viewed session runs", async () => {
			const user = userEvent.setup();
			const onOpenWorkDetail = vi.fn();
			mockState.sessionViewGet.mockResolvedValue(
				makeSessionDetail({
					id: "test-session",
					title: "Old Chat",
					work_id: "work-1",
				}),
			);

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
					onOpenWorkDetail={onOpenWorkDetail}
				/>,
			);
			await waitForHistoryLoad();

			await user.click(sessionTrigger());
			await user.click(screen.getByRole("button", { name: "Old Chat" }));

			expect(onOpenWorkDetail).toHaveBeenCalledWith("work-1");
		});

		it("says so when the session is not there, rather than showing nothing", async () => {
			mockState.isInvalidParamsRejection.mockReturnValue(true);
			mockState.sessionViewGet.mockRejectedValue(
				new Error("session not found"),
			);
			mockState.sessionViewHistory.mockRejectedValue(
				new Error("session not found"),
			);

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);

			// An empty transcript would read as "they never said anything".
			expect(await screen.findByRole("alert")).toHaveTextContent(
				'This session is not in "old-fix" any more.',
			);
			// No name is coming, so the header stops waiting for one.
			expect(sessionTrigger()).toHaveAccessibleName(
				"Session: Unavailable session, Read-only",
			);
		});

		// The two reads answer one question — can this conversation be read — so a
		// transcript that failed while the metadata arrived must not come out as a
		// conversation in which nobody said anything.
		it("says so when the transcript alone could not be read", async () => {
			mockState.sessionViewHistory.mockRejectedValue(
				new Error("failed to read session history"),
			);

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);

			expect(await screen.findByRole("alert")).toHaveTextContent(
				"failed to read session history",
			);
		});

		it("takes its title from its own metadata, there being no row for it", async () => {
			mockState.isInvalidParamsRejection.mockReturnValue(false);
			mockState.sessionViewGet.mockResolvedValue(
				makeSessionDetail({ id: "test-session", title: "Old Chat" }),
			);

			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle=""
					isSessionResolved={false}
					view={deleted}
				/>,
			);
			await waitForHistoryLoad();

			await waitFor(() =>
				expect(mockState.sessionViewGet).toHaveBeenCalledWith(
					"old-fix",
					"test-session",
				),
			);
		});
	});

	// A Stop that threw away a message the agent had not read
	// (docs/discarded-messages-ui.md). The ending is drawn on the message, and
	// the end of the stopped turn offers it back to the composer.
	// A reviewer takes no input from a person, but is a live session of this
	// worktree: the read-only presentation is what keeps the user from meeting
	// the server's `permission_reviewer` refusal (docs/unattended-mode-ui.md §5).
	describe("a permission reviewer session", () => {
		const mainDetail = makeSessionDetail({ id: "main-1", title: "Fix login" });

		beforeEach(() => {
			seedSessionDetail({
				title: "Permission reviewer",
				permission_reviewer_of: "main-1",
				model: "sonnet",
			});
			mockState.sessionDetailSubscribe.mockResolvedValue({
				id: "detail-main",
				initial: { session: mainDetail },
			});
		});
		afterEach(() => {
			mockState.isPermissionReviewerRejection.mockReturnValue(false);
			useSettingsStore.setState({ settings: null });
		});

		it("draws no composer, and offers the main session instead", async () => {
			const user = userEvent.setup();
			const onSelectSession = vi.fn();
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="Permission reviewer"
					onSelectSession={onSelectSession}
				/>,
			);
			await waitForHistoryLoad();

			expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
			expect(
				screen.getByText("Read-only — Pockode writes here, not you."),
			).toBeInTheDocument();
			// Live, not a foreign transcript: it is subscribed as any session is.
			expect(mockState.chatMessagesSubscribe).toHaveBeenCalled();
			expect(
				screen.getByText("No requests have been reviewed yet."),
			).toBeInTheDocument();

			await user.click(
				await screen.findByRole("button", {
					name: "Open the session this reviewer answers for, Fix login",
				}),
			);
			expect(onSelectSession).toHaveBeenCalledWith("main-1");
		});

		it("names the main session above the transcript, from its own detail", async () => {
			render(
				<ChatPanel {...defaultProps} sessionTitle="Permission reviewer" />,
			);

			expect(
				await screen.findByText("Permission reviewer of “Fix login”"),
			).toBeInTheDocument();
			expect(mockState.sessionDetailSubscribe).toHaveBeenCalledWith(
				"main-1",
				expect.any(Function),
			);
		});

		it("claims no name for a main session it cannot read", async () => {
			mockState.sessionDetailSubscribe.mockRejectedValue(
				new Error("not there"),
			);
			render(
				<ChatPanel {...defaultProps} sessionTitle="Permission reviewer" />,
			);
			await waitForHistoryLoad();

			expect(
				await screen.findByText("Permission reviewer of another session"),
			).toBeInTheDocument();
		});

		// Stopping a reviewer denies everything it holds.
		it("offers no Stop, and Escape does not stop it", async () => {
			const user = userEvent.setup();
			render(
				<ChatPanel {...defaultProps} sessionTitle="Permission reviewer" />,
			);
			await waitForHistoryLoad();

			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});
			await user.keyboard("{Escape}");

			expect(
				screen.queryByRole("button", { name: /Stop/ }),
			).not.toBeInTheDocument();
			expect(mockState.interrupt).not.toHaveBeenCalled();
		});

		it("states the engine instead of offering one, and no Permissions", async () => {
			const user = userEvent.setup();
			useSettingsStore.setState({
				settings: {
					permission_reviewer: { claude: { model: "opus", effort: "low" } },
				},
			});
			render(
				<ChatPanel {...defaultProps} sessionTitle="Permission reviewer" />,
			);
			await waitForHistoryLoad();

			// The header's engine is the session's own: what the last review ran on.
			const trigger = sessionTrigger();
			expect(trigger).toHaveAccessibleName(
				"Session: Permission reviewer, Sonnet · Permission reviewer",
			);
			await user.click(trigger);

			expect(
				await screen.findByText("Next reviews: Opus · Low"),
			).toBeInTheDocument();
			expect(
				screen.queryByRole("group", { name: "Permissions" }),
			).not.toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: /^Engine:/ }),
			).not.toBeInTheDocument();
		});

		// Before the detail lands nothing says it is a reviewer; the refusal does.
		it("turns read-only when a send is refused as a reviewer's, keeping the draft", async () => {
			const user = userEvent.setup();
			seedSessionDetail({ title: "Permission reviewer" });
			const refusal = new JSONRPCErrorException(
				"this session is a permission reviewer",
				JSONRPCErrorCode.InvalidParams,
				{ reason: "permission_reviewer" },
			);
			mockState.sendMessage.mockRejectedValue(refusal);
			mockState.isPermissionReviewerRejection.mockImplementation(
				(error) => error === refusal,
			);
			render(
				<ChatPanel {...defaultProps} sessionTitle="Permission reviewer" />,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Why?");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(
				await screen.findByText("Read-only — Pockode writes here, not you."),
			).toBeInTheDocument();
			expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
			expect(screen.queryByText(/Failed to send/)).not.toBeInTheDocument();
			expect(screen.queryByText("Why?")).not.toBeInTheDocument();
			expect(useInputStore.getState().inputs["test-session"]).toBe("Why?");
		});
	});

	// The record of one AI call Pockode made: live like any session of this
	// worktree, but nothing can be sent, stopped or forked there
	// (docs/helper-sessions-ui.md §3).
	describe("a helper session", () => {
		const PROMPT = "Write a commit message.\n\n# Diff\n*bold* stays raw";

		beforeEach(() => {
			seedSessionDetail({
				title: "Commit message draft",
				helper_for: "commit_draft",
				model: "sonnet",
				effort: "high",
			});
			mockState.page = fx.page([
				fx.turn(
					{},
					fx.msg(PROMPT, { origin: "system" }),
					fx.text("Fix redirect loop after login"),
				),
			]);
		});
		afterEach(() => {
			mockState.isHelperRejection.mockReturnValue(false);
		});

		it("draws no composer and says what the record is", async () => {
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="Commit message draft"
					onSelectSession={vi.fn()}
				/>,
			);
			await waitForHistoryLoad();

			expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
			expect(
				screen.getByText(
					"Read-only — a record of Pockode drafting a commit message.",
				),
			).toBeInTheDocument();
			expect(mockState.chatMessagesSubscribe).toHaveBeenCalled();
			// The reply is drawn as any reply, and nothing offers to fork it: the
			// server keeps no CLI conversation to fork from.
			expect(
				await screen.findByText("Fix redirect loop after login"),
			).toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "Fork from here" }),
			).not.toBeInTheDocument();
		});

		it("shows the prompt collapsed, and as plain text when opened", async () => {
			const user = userEvent.setup();
			render(
				<ChatPanel {...defaultProps} sessionTitle="Commit message draft" />,
			);
			await waitForHistoryLoad();

			const row = await screen.findByRole("button", {
				name: /Pockode · Prompt/,
			});
			expect(row).toHaveAttribute("aria-expanded", "false");
			expect(row).toHaveTextContent("Commit message draft");
			expect(
				screen.queryByText("Pockode · System Message"),
			).not.toBeInTheDocument();

			await user.click(row);
			// Verbatim: markdown would have turned the heading and the emphasis
			// into formatting.
			expect(
				screen.getByText(
					(_, el) => el?.tagName === "PRE" && el.textContent === PROMPT,
				),
			).toBeInTheDocument();
		});

		// The run is the feature's to stop; the server refuses the interrupt.
		it("offers no Stop, and Escape does not stop it", async () => {
			const user = userEvent.setup();
			render(
				<ChatPanel {...defaultProps} sessionTitle="Commit message draft" />,
			);
			await waitForHistoryLoad();

			act(() => {
				acceptSetting({
					turn: { phase: "running", open: true, since: "2024-01-01T00:00:00Z" },
				});
			});
			await user.keyboard("{Escape}");

			expect(
				screen.queryByRole("button", { name: /Stop/ }),
			).not.toBeInTheDocument();
			expect(mockState.interrupt).not.toHaveBeenCalled();
		});

		it("names the kind in the header and states what the call ran on", async () => {
			const user = userEvent.setup();
			render(
				<ChatPanel {...defaultProps} sessionTitle="Commit message draft" />,
			);
			await waitForHistoryLoad();

			const trigger = sessionTrigger();
			expect(trigger).toHaveAccessibleName(
				"Session: Commit message draft, Sonnet · Helper",
			);
			await user.click(trigger);

			const helper = await screen.findByRole("region", { name: "Helper" });
			expect(helper).toHaveTextContent(
				"Commit message draftRan on Claude · Sonnet · High effort",
			);
			expect(
				screen.queryByRole("group", { name: "Permissions" }),
			).not.toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: /^Engine:/ }),
			).not.toBeInTheDocument();
		});

		it("leaves out what the CLI chose, and names no feature it does not know", async () => {
			const user = userEvent.setup();
			seedSessionDetail({
				title: "Something new",
				helper_for: "future_feature",
				model: "",
				effort: "",
			});
			render(<ChatPanel {...defaultProps} sessionTitle="Something new" />);
			await waitForHistoryLoad();

			expect(
				screen.getByText(
					"Read-only — a record of an AI call Pockode made for you.",
				),
			).toBeInTheDocument();
			const trigger = sessionTrigger();
			expect(trigger).toHaveAccessibleName(
				"Session: Something new, Claude · Helper",
			);
			await user.click(trigger);
			expect(await screen.findByText("Ran on Claude")).toBeInTheDocument();
		});

		// The foreign transcript's copy wins, but what the record was is still
		// told — and a viewed session never resolves in this worktree, so the
		// facts must not wait for that.
		it("read out of another worktree, keeps the prompt row and the Helper facts", async () => {
			const user = userEvent.setup();
			mockState.sessionViewGet.mockResolvedValue(
				makeSessionDetail({
					id: "test-session",
					title: "Commit message draft",
					helper_for: "commit_draft",
					model: "sonnet",
				}),
			);
			mockState.sessionViewHistory.mockResolvedValue(mockState.page);
			render(
				<ChatPanel
					{...defaultProps}
					sessionTitle="Commit message draft"
					isSessionResolved={false}
					view={{ worktree: "feature-x", exists: true, label: "feature-x" }}
				/>,
			);

			expect(
				await screen.findByText(
					'Read-only — this session belongs to "feature-x".',
				),
			).toBeInTheDocument();
			expect(
				await screen.findByRole("button", { name: /Pockode · Prompt/ }),
			).toBeInTheDocument();
			await user.click(sessionTrigger());
			expect(
				await screen.findByRole("region", { name: "Helper" }),
			).toHaveTextContent("Commit message draftRan on Claude · Sonnet");
		});

		// Before the detail lands nothing says it is a helper; the refusal does.
		it("turns read-only when a send is refused as a helper's, keeping the draft", async () => {
			const user = userEvent.setup();
			seedSessionDetail({ title: "Commit message draft" });
			const refusal = new JSONRPCErrorException(
				"this session is a helper session",
				JSONRPCErrorCode.InvalidParams,
				{ reason: "helper" },
			);
			mockState.sendMessage.mockRejectedValue(refusal);
			mockState.isHelperRejection.mockImplementation(
				(error) => error === refusal,
			);
			render(
				<ChatPanel {...defaultProps} sessionTitle="Commit message draft" />,
			);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Why?");
			await user.click(screen.getByRole("button", { name: /Send/ }));

			expect(
				await screen.findByText(
					"Read-only — a record of an AI call Pockode made for you.",
				),
			).toBeInTheDocument();
			expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
			expect(screen.queryByText(/Failed to send/)).not.toBeInTheDocument();
			expect(screen.queryByText("Why?")).not.toBeInTheDocument();
			expect(useInputStore.getState().inputs["test-session"]).toBe("Why?");
		});
	});

	describe("discarded messages", () => {
		/** A turn the user stopped, which threw message `m-2` away unread. */
		const stoppedWith = (...turnItems: PageItem[]) => {
			const discarded = turnItems.find((i) => i.message?.message_id === "m-2");
			return fx.page([
				fx.turn(
					{
						outcome: "aborted",
						ended_by: "interrupted",
						discarded: [{ message_id: "m-2", seq: discarded?.seq }],
					},
					...turnItems.map((i) =>
						i === discarded
							? { ...i, message: { ...i.message, discarded: true } }
							: i,
					),
				),
			]);
		};

		const stoppedTurn = () =>
			stoppedWith(
				fx.msg("Start", { message_id: "m-1" }),
				fx.text("Working"),
				fx.msg("Do X instead", { message_id: "m-2" }),
				fx.read("m-2"),
			);
		const restoreButton = () =>
			screen.getByRole("button", { name: "Restore to input" });

		it("draws the ending on the message and restores it into the input", async () => {
			const user = userEvent.setup();
			mockState.page = stoppedTurn();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			// On the message it happened to, and on no other.
			expect(
				await screen.findAllByText("Not read — won't be answered"),
			).toHaveLength(1);
			const transcript = document.body.textContent ?? "";
			expect(transcript.indexOf("Do X instead")).toBeLessThan(
				transcript.indexOf("Not read — won't be answered"),
			);
			expect(
				screen.getByText("1 unread message was discarded."),
			).toBeInTheDocument();

			await user.click(restoreButton());

			expect(screen.getByRole("textbox")).toHaveValue("Do X instead");
			// Not sent: restoring only fills the draft.
			expect(mockState.sendMessage).not.toHaveBeenCalled();
			expect(
				screen.getByRole("button", { name: "In input" }),
			).toBeInTheDocument();
		});

		it("adds to a draft the user is writing rather than replacing it", async () => {
			const user = userEvent.setup();
			mockState.page = stoppedTurn();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Half a thought");
			await user.click(
				await screen.findByRole("button", { name: "Restore to input" }),
			);

			expect(screen.getByRole("textbox")).toHaveValue(
				"Half a thought\n\nDo X instead",
			);
		});

		// The tab that sent the message knows it by the id it sent it with, so a
		// Stop's record landing before the send's reply marks it all the same.
		it("marks this tab's own message, whichever of reply and record comes first", async () => {
			const user = userEvent.setup();
			let reply: () => void = () => {};
			mockState.sendMessage.mockReturnValueOnce(
				new Promise<void>((resolve) => {
					reply = resolve;
				}),
			);
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Do X instead");
			await user.click(screen.getByRole("button", { name: /Send/ }));
			// The Stop's update reaches the sender too: the turn the message
			// opened, and the message itself, which it discarded.
			const id = mockState.sendMessage.mock.calls[0][1];
			const sent = fx.msg("Do X instead", {
				message_id: id,
				discarded: true,
			});
			const stopped = fx.turn(
				{
					outcome: "aborted",
					ended_by: "interrupted",
					discarded: [{ message_id: id, seq: sent.seq }],
				},
				sent,
			);
			push(
				fx.update({
					turnId: stopped.turn?.turn_id,
					turns: [
						{ turn: stopped.turn as ChatTurn, discarded: stopped.discarded },
					],
					items: [sent],
				}),
			);
			expect(
				await screen.findByText("1 unread message was discarded."),
			).toBeInTheDocument();
			// The update that discarded it carries the message itself, so the
			// bubble knows its ending before the reply arrives.
			expect(
				await screen.findByText("Not read — won't be answered"),
			).toBeInTheDocument();
			expect(screen.queryByText(/earlier history/)).not.toBeInTheDocument();

			await act(async () => reply());

			expect(
				await screen.findByText("Not read — won't be answered"),
			).toBeInTheDocument();
		});

		// A command only runs as the whole message, so it is never appended to
		// words already in the input.
		it("refuses to put a command after a draft, and says why", async () => {
			const user = userEvent.setup();
			mockState.page = stoppedWith(
				fx.msg("Start", { message_id: "m-1" }),
				fx.msg("expanded prompt", {
					message_id: "m-2",
					command: { name: "pockode-lead", args: "now" },
				}),
			);
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			await user.type(screen.getByRole("textbox"), "Something else");
			await user.click(
				await screen.findByRole("button", { name: "Restore to input" }),
			);

			expect(screen.getByRole("textbox")).toHaveValue("Something else");
			expect(
				screen.getByText(
					"Clear the input first. A command only runs as a whole message.",
				),
			).toBeInTheDocument();

			await user.clear(screen.getByRole("textbox"));
			await user.click(restoreButton());
			expect(screen.getByRole("textbox")).toHaveValue("/pockode-lead now");
		});

		// Restoring needs no navigation, so the message's menu offers it even
		// where fork is not on offer at all.
		it("offers restoring from the message's menu", async () => {
			const user = userEvent.setup();
			mockState.page = stoppedTurn();
			render(<ChatPanel {...defaultProps} />);
			await waitForHistoryLoad();

			const triggers = await screen.findAllByRole("button", {
				name: "Actions for your message",
			});
			// Only the discarded message has one: no host to fork into here.
			expect(triggers).toHaveLength(1);
			await user.click(triggers[0]);
			await user.click(
				within(screen.getByRole("dialog")).getByRole("button", {
					name: "Restore to input",
				}),
			);

			expect(screen.getByRole("textbox")).toHaveValue("Do X instead");
		});
	});
});
