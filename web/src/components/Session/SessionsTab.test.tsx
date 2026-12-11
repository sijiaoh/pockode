import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { JSONRPCErrorException } from "json-rpc-2.0";
import type { ComponentProps } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionViewWorktree } from "../../lib/rpc/sessionView";
import {
	CURRENT_WORKTREE_FILTER,
	type SessionListExclusions,
} from "../../lib/sessionFilter";
import { useSessionStore } from "../../lib/sessionStore";
import { resetShellStore, shellActions } from "../../lib/shellStore";
import { useWorktreeStore } from "../../lib/worktreeStore";
import { makeSessionListItem } from "../../test/sessionFixtures";
import type { SessionListItem, SessionListPage } from "../../types/message";
import { SidebarContext } from "../Layout/SidebarContext";
import SessionsTab from "./SessionsTab";

const mockRefresh = vi.fn();
const sessionState = {
	sessions: [] as SessionListItem[],
	isLoading: false,
	isReloading: false,
};

vi.mock("../../hooks/useSession", () => ({
	useSession: () => ({ ...sessionState, refresh: mockRefresh }),
}));

const sessionViewWorktrees = vi.fn<() => Promise<SessionViewWorktree[]>>();
const sessionViewList =
	vi.fn<
		(
			worktree: string,
			exclusions: SessionListExclusions,
			cursor?: string,
		) => Promise<SessionListPage>
	>();

const wsState = {
	status: "connected",
	workDir: "/repo",
	actions: { sessionViewWorktrees, sessionViewList },
};
vi.mock("../../lib/wsStore", () => ({
	useWSStore: Object.assign(
		(selector: (state: unknown) => unknown) => selector(wsState),
		{ getState: () => wsState },
	),
	wsActions: { listWorktrees: vi.fn() },
}));

// The worktree list is the other half of a row's origin: it says whether the
// worktree is still there, and what to call the main one.
vi.mock("../../hooks/useWorktreeList", () => ({
	useWorktreeList: () => [
		{ name: "", branch: "main", path: "/repo", is_main: true },
		{ name: "feature-x", branch: "feature-x", path: "/wt/x", is_main: false },
	],
}));

const session = (id: string) => makeSessionListItem({ id, title: id });

const testClient = () =>
	new QueryClient({ defaultOptions: { queries: { retry: false } } });

// The sidebar bumps refreshSignal when it opens; raising it is how a test asks
// the tab to refresh.
function tab(
	refreshSignal: number,
	isSwitchingWorktree: boolean,
	onSelectSession = vi.fn(),
	shellProps: Partial<ComponentProps<typeof SessionsTab>> = {},
) {
	return (
		// Retries off: the app's client retries these reads, and the wait between
		// attempts is not the behaviour under test here.
		<QueryClientProvider client={testClient()}>
			<SidebarContext.Provider value={{ activeTab: "sessions", refreshSignal }}>
				<SessionsTab
					currentSessionId="a1"
					onSelectSession={onSelectSession}
					onCreateSession={vi.fn()}
					onDeleteSession={vi.fn()}
					isSwitchingWorktree={isSwitchingWorktree}
					currentShellId={null}
					onSelectShell={vi.fn()}
					onCreateShell={vi.fn(async () => {})}
					onDeleteShell={vi.fn(async () => {})}
					onRetryShells={vi.fn()}
					{...shellProps}
				/>
			</SidebarContext.Provider>
		</QueryClientProvider>
	);
}

describe("SessionsTab", () => {
	beforeEach(() => {
		vi.clearAllMocks();
		sessionState.sessions = [session("a1")];
		sessionState.isLoading = false;
		sessionState.isReloading = false;
		useSessionStore.setState({ worktreeFilter: CURRENT_WORKTREE_FILTER });
		sessionViewWorktrees.mockResolvedValue([]);
		sessionViewList.mockResolvedValue({ sessions: [] });
	});

	// Refreshing mid-switch resubscribes over a connection still bound to the
	// worktree being left, and the list that comes back looks authoritative
	// enough to release AppShell's redirect effect — which then bounces the user
	// off the session they were navigating to.
	it("does not refresh a list that belongs to the worktree being left", () => {
		const { rerender } = render(tab(0, true));

		rerender(tab(1, true));

		expect(mockRefresh).not.toHaveBeenCalled();
	});

	// The window the guard exists for. Once the store worktree has caught up,
	// isSwitchingWorktree is already false and AppShell's own gate on the redirect
	// effect is open; isReloading is all that still marks the list as the previous
	// worktree's.
	it("does not refresh once the switch has landed but the new list has not", () => {
		sessionState.isReloading = true;
		const { rerender } = render(tab(0, false));

		rerender(tab(1, false));

		expect(mockRefresh).not.toHaveBeenCalled();
	});

	it("refreshes when the list is the current worktree's", () => {
		const { rerender } = render(tab(0, false));

		rerender(tab(1, false));

		expect(mockRefresh).toHaveBeenCalledTimes(1);
	});

	// A session created now would land in whichever worktree the connection is
	// still bound to, which is not the one the user is on their way to.
	it("blocks new chats while the worktree switch is in flight", () => {
		render(tab(0, true));

		expect(screen.getByRole("button", { name: /New Chat/ })).toBeDisabled();
	});
});

describe("SessionsTab showing another worktree", () => {
	beforeEach(() => {
		vi.clearAllMocks();
		sessionState.sessions = [session("a1")];
		sessionState.isLoading = false;
		sessionState.isReloading = false;
		useSessionStore.setState({
			worktreeFilter: { kind: "worktree", worktree: "feature-x" },
			showTaskSessions: false,
			showReviewerSessions: true,
			showHelperSessions: false,
		});
		sessionViewWorktrees.mockResolvedValue([
			{ worktree: "feature-x", exists: true, session_count: 1 },
		]);
		sessionViewList.mockResolvedValue({
			sessions: [makeSessionListItem({ id: "x1", title: "Over there" })],
		});
	});

	it("reads that worktree's list instead of the live one", async () => {
		render(tab(0, false));

		expect(await screen.findByText("Over there")).toBeInTheDocument();
		// The live list's row is not merged in: the two lists are never both.
		expect(screen.queryByText("a1")).not.toBeInTheDocument();
		expect(sessionViewList).toHaveBeenCalledWith(
			"feature-x",
			{
				workSessions: true,
				permissionReviewerSessions: false,
				helperSessions: true,
			},
			undefined,
		);
	});

	// The difference between the two kinds of row — one switches worktree, one
	// can only be read — is announced once for the list rather than on every row.
	it("says what opening a row from this list will do", async () => {
		render(tab(0, false));

		expect(
			await screen.findByText(
				'Sessions in "feature-x". Opening one switches to that worktree.',
			),
		).toBeInTheDocument();
	});

	it("says the worktree is gone when it is", async () => {
		sessionViewWorktrees.mockResolvedValue([
			{ worktree: "gone", exists: false, session_count: 1 },
		]);
		useSessionStore.setState({
			worktreeFilter: { kind: "worktree", worktree: "gone" },
		});

		render(tab(0, false));

		expect(
			await screen.findByText(
				'"gone" was deleted. Its sessions can only be read.',
			),
		).toBeInTheDocument();
	});

	it("hands the row's worktree back when one is opened", async () => {
		const onSelectSession = vi.fn();
		const user = userEvent.setup();
		render(tab(0, false, onSelectSession));

		await user.click(await screen.findByText("Over there"));

		expect(onSelectSession).toHaveBeenCalledWith("x1", "feature-x");
	});

	// An empty list under a filter must not claim the worktree has never been
	// used — it is saying something about somewhere else entirely.
	it("names the worktree when its list is empty", async () => {
		sessionViewList.mockResolvedValue({ sessions: [] });

		render(tab(0, false));

		expect(
			await screen.findByText('No sessions in "feature-x".'),
		).toBeInTheDocument();
	});

	// The last session of a deleted worktree taking that worktree out of the
	// filter is the whole reason the panel prints a count beside it.
	it("falls back once the worktree has no sessions left", async () => {
		sessionViewWorktrees.mockResolvedValue([]);

		render(tab(0, false));

		await waitFor(() =>
			expect(useSessionStore.getState().worktreeFilter).toEqual(
				CURRENT_WORKTREE_FILTER,
			),
		);
	});

	// "All worktrees" has nothing left to span once this worktree is the only
	// one with sessions, and the panel stops offering worktree rows at the same
	// moment — so a selection left standing here would be one the user could no
	// longer undo, on a snapshot of the list they already have live.
	it("falls back from All worktrees once no other worktree has sessions", async () => {
		useSessionStore.setState({ worktreeFilter: { kind: "all" } });
		sessionViewWorktrees.mockResolvedValue([
			{ worktree: "", exists: true, session_count: 2 },
		]);

		render(tab(0, false));

		await waitFor(() =>
			expect(useSessionStore.getState().worktreeFilter).toEqual(
				CURRENT_WORKTREE_FILTER,
			),
		);
	});

	// The current worktree is always in the source list and is never one of the
	// places to go, so it must not be what keeps "All worktrees" alive.
	it("keeps All worktrees while another worktree still has sessions", async () => {
		useSessionStore.setState({ worktreeFilter: { kind: "all" } });
		sessionViewWorktrees.mockResolvedValue([
			{ worktree: "", exists: true, session_count: 2 },
			{ worktree: "feature-x", exists: false, session_count: 1 },
		]);

		render(tab(0, false));

		expect(
			await screen.findByText(
				"Sessions from every worktree. Opening one may switch worktree.",
			),
		).toBeInTheDocument();
		expect(useSessionStore.getState().worktreeFilter).toEqual({ kind: "all" });
	});

	// An empty list left behind by a failed read is not evidence the worktree
	// has no sessions, and the filter is the user's selection.
	it("keeps the selection when the source list could not be read", async () => {
		sessionViewWorktrees.mockRejectedValue(new Error("no answer"));

		render(tab(0, false));

		expect(await screen.findByText("Over there")).toBeInTheDocument();
		expect(useSessionStore.getState().worktreeFilter).toEqual({
			kind: "worktree",
			worktree: "feature-x",
		});
	});

	// "All worktrees" is the one filter that cannot be read without the source
	// list, so its failure is the list's failure rather than an empty list.
	it("says why All worktrees could not be read", async () => {
		useSessionStore.setState({ worktreeFilter: { kind: "all" } });
		sessionViewWorktrees.mockRejectedValue(new Error("no answer"));

		render(tab(0, false));

		expect(await screen.findByText("no answer")).toBeInTheDocument();
		expect(screen.queryByText("No sessions.")).not.toBeInTheDocument();
	});

	it("says why a list could not be read, rather than showing an empty one", async () => {
		sessionViewList.mockRejectedValue(new Error("worktree data unreadable"));

		render(tab(0, false));

		expect(
			await screen.findByText("worktree data unreadable"),
		).toBeInTheDocument();
	});
});

describe("SessionsTab Shells", () => {
	const shell = (id: string, extra: object = {}) => ({
		id,
		created_at: "2026-12-10T09:00:00Z",
		process: "ready" as const,
		ended: false,
		cwd: `/repo/dir-${id}`,
		...extra,
	});

	const listShells = (...shells: ReturnType<typeof shell>[]) =>
		shellActions.listSubscribed({ supported: true, shells }, "");

	// The toggle's name carries the count and the running words.
	const toggle = () => screen.getByRole("button", { name: /^Shells/ });

	beforeEach(() => {
		vi.clearAllMocks();
		localStorage.clear();
		resetShellStore();
		useWorktreeStore.setState({ current: "" });
		sessionState.sessions = [session("a1")];
		sessionState.isLoading = false;
		sessionState.isReloading = false;
		useSessionStore.setState({ worktreeFilter: CURRENT_WORKTREE_FILTER });
	});

	it("draws nothing about Shells until the list has answered", () => {
		render(tab(0, false));

		expect(
			screen.queryByRole("button", { name: "New shell" }),
		).not.toBeInTheDocument();
		expect(screen.queryByRole("region", { name: "Shells" })).toBeNull();
	});

	it("offers no Shell on a server that has none", () => {
		shellActions.listSubscribed({ supported: false, shells: [] }, "");
		render(tab(0, false));

		expect(
			screen.queryByRole("button", { name: "New shell" }),
		).not.toBeInTheDocument();
	});

	it("shows the section with only its label and New shell while there is no Shell", () => {
		listShells();
		render(tab(0, false));

		expect(screen.getByRole("heading", { name: "Shells" })).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "New shell" })).toBeEnabled();
		expect(screen.queryByRole("button", { name: /^Shells/ })).toBeNull();
	});

	it("is collapsed by default, saying how many Shells there are and that one runs", () => {
		listShells(
			shell("1", { process: "busy", command: "npm run dev" }),
			shell("2"),
		);
		render(tab(0, false));

		expect(toggle()).toHaveAccessibleName("Shells, 2, 1 running");
		expect(toggle()).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByRole("button", { name: "dir-2" })).toBeNull();
	});

	it("lists the Shells when opened, named by their command or directory", async () => {
		const user = userEvent.setup();
		const onSelectShell = vi.fn();
		listShells(
			shell("1", { process: "busy", command: "npm run dev" }),
			shell("2"),
		);
		render(tab(0, false, vi.fn(), { onSelectShell }));

		await user.click(toggle());
		expect(toggle()).toHaveAttribute("aria-expanded", "true");
		// Busy when the list answered: named by its command at once, its
		// directory under it.
		expect(screen.getByText("npm run dev")).toHaveClass("font-mono");
		expect(screen.getByTitle("/repo/dir-1")).toHaveTextContent("repo/dir-1");
		expect(screen.getByRole("img", { name: "Command running" })).toBeVisible();
		expect(
			screen.getByRole("button", { name: "Delete shell npm run dev" }),
		).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "dir-2" }));
		expect(onSelectShell).toHaveBeenCalledWith("2");
	});

	it("says which Shells have no process", async () => {
		const user = userEvent.setup();
		listShells(shell("1", { process: "none", ended: true }));
		render(tab(0, false));

		await user.click(toggle());
		expect(
			screen.getByRole("button", { name: "dir-1, not running" }),
		).toBeInTheDocument();
	});

	it("remembers the choice made off a Shell page across reloads", async () => {
		const user = userEvent.setup();
		listShells(shell("1"));
		const { unmount } = render(tab(0, false));

		await user.click(toggle());
		unmount();
		resetShellStore();
		listShells(shell("1"));
		render(tab(0, false));

		expect(toggle()).toHaveAttribute("aria-expanded", "true");
	});

	it("opens on a Shell page with its row lit, and restores the user's choice on leaving", () => {
		listShells(shell("1"), shell("2"));
		const { rerender } = render(
			tab(0, false, vi.fn(), { currentShellId: "2" }),
		);

		expect(toggle()).toHaveAttribute("aria-expanded", "true");
		expect(screen.getByRole("button", { name: "dir-2" })).toBeVisible();

		rerender(tab(0, false, vi.fn(), { currentShellId: null }));
		expect(toggle()).toHaveAttribute("aria-expanded", "false");
	});

	it("honours a collapse on a Shell page until that page is left, without remembering it", async () => {
		const user = userEvent.setup();
		listShells(shell("1"), shell("2"));
		const { rerender } = render(
			tab(0, false, vi.fn(), { currentShellId: "1" }),
		);

		await user.click(toggle());
		expect(toggle()).toHaveAttribute("aria-expanded", "false");
		rerender(tab(0, false, vi.fn(), { currentShellId: "1" }));
		expect(toggle()).toHaveAttribute("aria-expanded", "false");

		// Off the page: the remembered choice, untouched by that press.
		act(() => shellActions.sectionShellShown(null));
		rerender(tab(0, false, vi.fn(), { currentShellId: null }));
		expect(toggle()).toHaveAttribute("aria-expanded", "false");
		expect(localStorage.getItem("pockode:shellSectionExpanded")).toBeNull();

		// Back on the same Shell's page: a new arrival, so open again.
		act(() => shellActions.sectionShellShown("1"));
		rerender(tab(0, false, vi.fn(), { currentShellId: "1" }));
		expect(toggle()).toHaveAttribute("aria-expanded", "true");
	});

	it("opens again when another Shell's page opens after a collapse", async () => {
		const user = userEvent.setup();
		listShells(shell("1"), shell("2"));
		const { rerender } = render(
			tab(0, false, vi.fn(), { currentShellId: "1" }),
		);

		await user.click(toggle());
		act(() => shellActions.sectionShellShown("2"));
		rerender(tab(0, false, vi.fn(), { currentShellId: "2" }));

		expect(toggle()).toHaveAttribute("aria-expanded", "true");
	});

	it("keeps a collapse on a Shell page when the user opens it again there", async () => {
		const user = userEvent.setup();
		listShells(shell("1"));
		render(tab(0, false, vi.fn(), { currentShellId: "1" }));

		await user.click(toggle());
		await user.click(toggle());

		expect(toggle()).toHaveAttribute("aria-expanded", "true");
		expect(localStorage.getItem("pockode:shellSectionExpanded")).toBeNull();
	});

	it("moves focus to the toggle when the body it was in closes", async () => {
		const user = userEvent.setup();
		listShells(shell("1"));
		const { rerender } = render(
			tab(0, false, vi.fn(), { currentShellId: "1" }),
		);

		screen.getByRole("button", { name: "dir-1" }).focus();
		rerender(tab(0, false, vi.fn(), { currentShellId: null }));

		expect(toggle()).toHaveFocus();
		await user.keyboard("{Enter}");
		expect(toggle()).toHaveAttribute("aria-expanded", "true");
	});

	it("stays under a filter showing another worktree's sessions", async () => {
		sessionViewWorktrees.mockResolvedValue([]);
		sessionViewList.mockResolvedValue({ sessions: [], has_more: false });
		listShells(shell("1"));
		useSessionStore.setState({
			worktreeFilter: { kind: "worktree", worktree: "feature-x" },
		});
		render(tab(0, false));

		expect(toggle()).toBeInTheDocument();
	});

	it("does not create a Shell while the worktree switch is in flight", () => {
		listShells();
		render(tab(0, true));

		expect(screen.getByRole("button", { name: "New shell" })).toBeDisabled();
	});

	it("says why a Shell was not created, even with the section closed", async () => {
		const user = userEvent.setup();
		listShells(shell("1"));
		const onCreateShell = vi.fn(async () => {
			throw new JSONRPCErrorException("refused", -32017, {
				reason: "worktree_deleting",
			});
		});
		render(tab(0, false, vi.fn(), { onCreateShell }));

		await user.click(screen.getByRole("button", { name: "New shell" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"This worktree is being deleted.",
		);

		await user.click(screen.getByRole("button", { name: "Dismiss" }));
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("does not report a failed create against the worktree moved to", async () => {
		const user = userEvent.setup();
		listShells();
		const onCreateShell = vi.fn(async () => {
			throw new Error("PTY broke");
		});
		render(tab(0, false, vi.fn(), { onCreateShell }));

		await user.click(screen.getByRole("button", { name: "New shell" }));
		expect(await screen.findByRole("alert")).toHaveTextContent("PTY broke");

		act(() => useWorktreeStore.setState({ current: "feature-x" }));
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("offers a retry under the header when the list failed", async () => {
		const user = userEvent.setup();
		const onRetryShells = vi.fn();
		shellActions.listFailed(new Error("socket closed"), "");
		render(tab(0, false, vi.fn(), { onRetryShells }));

		expect(screen.getByRole("alert")).toHaveTextContent(
			"Couldn't load Shells: socket closed",
		);
		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(onRetryShells).toHaveBeenCalled();
	});
});
