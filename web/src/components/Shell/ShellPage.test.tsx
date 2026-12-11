import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useShellSubscription } from "../../hooks/useShellSubscription";
import { resetShellStore, shellActions } from "../../lib/shellStore";
import { useWorktreeStore } from "../../lib/worktreeStore";
import type {
	BlockRecord,
	ShellListItem,
	ShellSubscribeResult,
} from "../../types/shell";
import ShellPage from "./ShellPage";

vi.mock("../../hooks/useOpenSessionUnread", () => ({
	useOpenSessionUnread: () => false,
}));

const route = { worktree: "" };
vi.mock("../../hooks/useRouteState", () => ({
	useCurrentWorktree: () => route.worktree,
}));

const refresh = vi.fn();
vi.mock("../../hooks/useShellSubscription", () => ({
	useShellSubscription: vi.fn(() => ({ refresh })),
}));

const shellDelete = vi.fn();
const shellClear = vi.fn();
const shellCreate = vi.fn();
const shellRun = vi.fn();
const wsState = {
	workDir: "/Users/me/pockode",
	status: "disconnected",
	actions: { shellDelete, shellClear, shellCreate, shellRun },
};
vi.mock("../../lib/wsStore", () => ({
	useWSStore: Object.assign(
		(selector: (state: unknown) => unknown) => selector(wsState),
		{ getState: () => wsState },
	),
	isConnectionLost: () => connectionLost.value,
}));
const connectionLost = { value: false };

const item = (extra: Partial<ShellListItem> = {}): ShellListItem => ({
	id: "s1",
	created_at: "2026-12-10T09:00:00Z",
	process: "ready",
	ended: false,
	cwd: "/Users/me/pockode/web",
	...extra,
});

const snapshot = (
	extra: Partial<ShellSubscribeResult> = {},
): ShellSubscribeResult => ({
	shell: item(),
	live: {
		process: "ready",
		ended: false,
		shell: "zsh",
		cwd: "/Users/me/pockode/web",
		queued: [],
		masked_input: false,
		full_screen: false,
	},
	records: [],
	has_more: false,
	server_time: "2026-12-10T10:00:00Z",
	...extra,
});

const block: BlockRecord = {
	type: "block",
	seq: 1,
	run_id: "r1",
	command: "ls",
	cwd: "/Users/me/pockode",
	outcome: "exited",
	exit_code: 0,
};

/** The page as it is once it has opened on `s1`. */
function opened(listed: ShellListItem[] = [item()]) {
	shellActions.listSubscribed({ supported: true, shells: listed }, "");
	shellActions.viewOpen("s1");
	shellActions.viewSubscribed("s1", snapshot(), Date.now());
}

describe("ShellPage", () => {
	beforeEach(() => {
		vi.clearAllMocks();
		resetShellStore();
		route.worktree = "";
		connectionLost.value = false;
		wsState.status = "disconnected";
		useWorktreeStore.setState({ current: "" });
	});

	it("names the Shell and where it is", () => {
		opened();
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);

		// Its directory's name, the whole path under it.
		const heading = screen.getByRole("heading", { level: 1 });
		expect(within(heading).getByTitle("web")).toHaveTextContent(/^web$/);
		expect(screen.getByTitle("/Users/me/pockode/web")).toHaveTextContent(
			"pockode/web",
		);
		expect(screen.getByText(/· zsh/)).toBeInTheDocument();
	});

	it("says Windows has no Shells, without subscribing", async () => {
		const user = userEvent.setup();
		const onBack = vi.fn();
		shellActions.listSubscribed({ supported: false, shells: [] }, "");
		render(<ShellPage shellId="s1" onBack={onBack} />);

		expect(
			screen.getByText("Shells aren't available on Windows yet."),
		).toBeInTheDocument();
		expect(useShellSubscription).toHaveBeenLastCalledWith("s1", false);

		// The notice's own button, beside the header's ← of the same name.
		await user.click(screen.getByText("Back to chat"));
		expect(onBack).toHaveBeenCalled();
	});

	it("goes up from a URL that names no Shell", () => {
		const onBack = vi.fn();
		shellActions.listSubscribed({ supported: true, shells: [] }, "");
		render(<ShellPage shellId="gone" onBack={onBack} />);

		expect(onBack).toHaveBeenCalledTimes(1);
	});

	it("waits for the list before deciding a Shell is missing", () => {
		const onBack = vi.fn();
		render(<ShellPage shellId="s1" onBack={onBack} />);

		expect(onBack).not.toHaveBeenCalled();
		expect(
			screen.getByRole("status", { name: "Loading history" }),
		).toBeInTheDocument();
	});

	it("judges nothing by a list of the worktree it was reached from", () => {
		const onBack = vi.fn();
		// Back across a switch: the URL is feature-x's, the connection and its
		// list are still main's.
		route.worktree = "feature-x";
		shellActions.listSubscribed({ supported: true, shells: [] }, "");
		render(<ShellPage shellId="s1" onBack={onBack} />);

		expect(onBack).not.toHaveBeenCalled();
		expect(useShellSubscription).toHaveBeenLastCalledWith("s1", false);
	});

	it("subscribes only once the list has answered for the URL's worktree", () => {
		shellActions.listSubscribed({ supported: true, shells: [item()] }, "");
		shellActions.listReloading();
		const { rerender } = render(<ShellPage shellId="s1" onBack={vi.fn()} />);
		expect(useShellSubscription).toHaveBeenLastCalledWith("s1", false);

		shellActions.listSubscribed({ supported: true, shells: [item()] }, "");
		rerender(<ShellPage shellId="s1" onBack={vi.fn()} />);
		expect(useShellSubscription).toHaveBeenLastCalledWith("s1", true);
	});

	it("does not take a Shell it has just created for missing", async () => {
		const onBack = vi.fn();
		shellCreate.mockResolvedValue(item());
		shellActions.listSubscribed({ supported: true, shells: [] }, "");
		await shellActions.create();
		render(<ShellPage shellId="s1" onBack={onBack} />);

		expect(onBack).not.toHaveBeenCalled();
	});

	it("takes the Shell leaving the list as a deletion elsewhere", async () => {
		opened();
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);

		shellActions.listChanged({ id: "x", operation: "delete", shell_id: "s1" });

		expect(
			await screen.findByText("This Shell was deleted on another device."),
		).toBeInTheDocument();
		// A resubscribe could only fail beside the notice.
		expect(useShellSubscription).toHaveBeenLastCalledWith("s1", false);
	});

	it("stays readable when another device deletes the Shell", async () => {
		const user = userEvent.setup();
		opened();
		shellActions.viewSubscribed(
			"s1",
			snapshot({ records: [block] }),
			Date.now(),
		);
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);

		act(() =>
			shellActions.viewNotified("s1", { type: "deleted", shell_id: "s1" }),
		);

		expect(
			await screen.findByText("This Shell was deleted on another device."),
		).toBeInTheDocument();
		expect(screen.getByRole("article", { name: "ls" })).toBeInTheDocument();
		// Its input area is gone, and so is Edit, which needs it. (Run again is
		// hidden here anyway: the test's connection is down.)
		await user.click(screen.getByRole("button", { name: "Actions for ls" }));
		expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
	});

	it("keeps the history when a resubscribe fails before the list says it was deleted", () => {
		opened();
		shellActions.viewSubscribed(
			"s1",
			snapshot({ records: [block] }),
			Date.now(),
		);
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);

		act(() => {
			shellActions.viewFailed("s1", new Error("shell not found"), false);
			shellActions.listChanged({
				id: "x",
				operation: "delete",
				shell_id: "s1",
			});
		});

		expect(
			screen.getByText("This Shell was deleted on another device."),
		).toBeInTheDocument();
		expect(screen.getByRole("article", { name: "ls" })).toBeInTheDocument();
		expect(screen.queryByText(/Couldn't open this Shell/)).toBeNull();
	});

	it("shows a subscribe that failed, with a retry", async () => {
		const user = userEvent.setup();
		shellActions.listSubscribed({ supported: true, shells: [item()] }, "");
		shellActions.viewOpen("s1");
		shellActions.viewFailed("s1", new Error("PTY broke"), false);
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);

		expect(screen.getByRole("alert")).toHaveTextContent("PTY broke");
		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(refresh).toHaveBeenCalled();
	});

	it("deletes from its menu, naming what will be stopped, then goes up", async () => {
		const user = userEvent.setup();
		const onBack = vi.fn();
		shellDelete.mockResolvedValue(undefined);
		opened([item({ process: "busy", command: "npm run dev" })]);
		render(<ShellPage shellId="s1" onBack={onBack} />);

		await user.click(screen.getByRole("button", { name: "Shell actions" }));
		await user.click(screen.getByRole("button", { name: "Delete shell…" }));
		const dialog = await screen.findByRole("dialog", {
			name: "Delete this shell?",
		});
		expect(dialog).toHaveTextContent(
			"npm run dev is running and will be stopped.",
		);

		await user.click(screen.getByRole("button", { name: "Delete" }));
		await waitFor(() => expect(onBack).toHaveBeenCalled());
		expect(shellDelete).toHaveBeenCalledWith("s1");
		// Its own deletion is not news from another device.
		expect(
			screen.queryByText("This Shell was deleted on another device."),
		).toBeNull();
	});

	it("keeps the delete dialog up with the failure in it", async () => {
		const user = userEvent.setup();
		const onBack = vi.fn();
		shellDelete.mockRejectedValue(new Error("history file busy"));
		opened();
		render(<ShellPage shellId="s1" onBack={onBack} />);

		await user.click(screen.getByRole("button", { name: "Shell actions" }));
		await user.click(screen.getByRole("button", { name: "Delete shell…" }));
		await user.click(await screen.findByRole("button", { name: "Delete" }));

		expect(await screen.findByText("history file busy")).toBeInTheDocument();
		expect(onBack).not.toHaveBeenCalled();
	});

	it("goes up once the list confirms a delete whose reply was lost", async () => {
		const user = userEvent.setup();
		const onBack = vi.fn();
		connectionLost.value = true;
		shellDelete.mockRejectedValue(new Error("connection closed"));
		opened();
		render(<ShellPage shellId="s1" onBack={onBack} />);

		await user.click(screen.getByRole("button", { name: "Shell actions" }));
		await user.click(screen.getByRole("button", { name: "Delete shell…" }));
		await user.click(await screen.findByRole("button", { name: "Delete" }));
		expect(await screen.findByText("connection closed")).toBeInTheDocument();
		expect(onBack).not.toHaveBeenCalled();

		// The reconnect's snapshot no longer lists it: the delete went through.
		shellActions.listSubscribed({ supported: true, shells: [] }, "");
		await waitFor(() => expect(onBack).toHaveBeenCalledTimes(1));
		expect(
			screen.queryByText("This Shell was deleted on another device."),
		).toBeNull();
	});

	it("carries on when a lost reply's delete never happened", async () => {
		const user = userEvent.setup();
		const onBack = vi.fn();
		connectionLost.value = true;
		shellDelete.mockRejectedValue(new Error("Connection lost"));
		opened();
		render(<ShellPage shellId="s1" onBack={onBack} />);

		await user.click(screen.getByRole("button", { name: "Shell actions" }));
		await user.click(screen.getByRole("button", { name: "Delete shell…" }));
		await user.click(await screen.findByRole("button", { name: "Delete" }));
		await screen.findByText("Connection lost");
		await user.click(screen.getByRole("button", { name: "Cancel" }));

		shellActions.listSubscribed({ supported: true, shells: [item()] }, "");
		expect(useShellSubscription).toHaveBeenLastCalledWith("s1", true);

		// Deleted on another device after all: that is news again.
		shellActions.listChanged({ id: "x", operation: "delete", shell_id: "s1" });
		expect(
			await screen.findByText("This Shell was deleted on another device."),
		).toBeInTheDocument();
		expect(onBack).not.toHaveBeenCalled();
	});

	it("puts a block's command in the box with Edit, and replaces the input area once deleted elsewhere", async () => {
		const user = userEvent.setup();
		opened();
		shellActions.viewNotified("s1", {
			type: "record",
			record: {
				type: "block",
				seq: 1,
				run_id: "r1",
				command: "npm test",
				cwd: "/Users/me/pockode",
				outcome: "exited",
				exit_code: 0,
			},
		});
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);

		await user.click(
			screen.getByRole("button", { name: "Actions for npm test" }),
		);
		// The test's connection is down: Run again waits for it, as ➤ does.
		expect(screen.queryByRole("button", { name: "Run again" })).toBeNull();
		await user.click(screen.getByRole("button", { name: "Edit" }));
		const box = screen.getByRole("textbox", { name: "Command" });
		expect(box).toHaveValue("npm test");
		expect(box).toHaveFocus();

		shellActions.viewNotified("s1", { type: "deleted", shell_id: "s1" });
		expect(
			await screen.findByText("This Shell was deleted on another device."),
		).toBeInTheDocument();
		expect(screen.queryByRole("textbox")).toBeNull();
	});

	it("withholds Run again while a command is being sent, and leaves the box to it", async () => {
		const user = userEvent.setup();
		wsState.status = "connected";
		let answer: (r: { run_id: string; queued: boolean }) => void = () => {};
		shellRun.mockReturnValue(
			new Promise((resolve) => {
				answer = resolve;
			}),
		);
		opened();
		shellActions.viewNotified("s1", {
			type: "record",
			record: {
				type: "block",
				seq: 1,
				run_id: "r1",
				command: "npm test",
				cwd: "/Users/me/pockode",
				outcome: "exited",
				exit_code: 0,
			},
		});
		render(<ShellPage shellId="s1" onBack={vi.fn()} />);
		const box = screen.getByRole("textbox", { name: "Command" });
		await user.type(box, "npm test");

		const actions = screen.getByRole("button", {
			name: "Actions for npm test",
		});
		await user.click(actions);
		await user.click(screen.getByRole("button", { name: "Run again" }));
		expect(shellRun).toHaveBeenCalledWith("s1", "npm test");

		await user.click(actions);
		expect(screen.queryByRole("button", { name: "Run again" })).toBeNull();
		await user.keyboard("{Escape}");

		await act(async () => answer({ run_id: "r2", queued: false }));
		expect(box).toHaveValue("npm test");
	});
});
