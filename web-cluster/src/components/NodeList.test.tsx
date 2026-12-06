import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { NodeWithStatus } from "../types/node";
import { NodeList, POLL_INTERVAL_MS } from "./NodeList";

const staleNode: NodeWithStatus = {
	id: "n1",
	path: "/home/you/projects/my-app",
	name: "my-app",
	created_at: "2026-09-16T10:00:00Z",
	updated_at: "2026-09-16T10:00:00Z",
	last_used_at: "2026-09-16T10:00:00Z",
	status: { id: "n1", status: "stale" },
};

const actions = {
	listNodes: vi.fn(),
	cleanupNode: vi.fn(),
	startNode: vi.fn(),
	stopNode: vi.fn(),
	deleteNode: vi.fn(),
	serverVersion: vi.fn(),
	// The release check is ClusterVersion.update.test.tsx's; here it never answers.
	serverUpdateCheck: vi.fn(() => new Promise(() => {})),
	restartServer: vi.fn(),
	// The header's Cloud button is CloudLink.test.tsx's; here it never answers.
	cloudLinkSubscribe: vi.fn(() => new Promise(() => {})),
	cloudLinkUnsubscribe: vi.fn(),
	lanAddressesSubscribe: vi.fn(() => new Promise(() => {})),
	lanAddressesUnsubscribe: vi.fn(),
};

// Mutable so a test can speak for the store: the header renders the version
// and the restart this page asked for.
const wsState: {
	status: string;
	version: string | null;
	restartRequestedAt: number | null;
	remoteUrl: string;
	remoteUrlRead: { kind: "following" };
	retryRemoteUrl: null;
	actions: typeof actions;
} = {
	status: "connected",
	version: null,
	restartRequestedAt: null,
	remoteUrl: "",
	remoteUrlRead: { kind: "following" },
	retryRemoteUrl: null,
	actions,
};

vi.mock("../lib/wsStore", () => ({
	useWSStore: Object.assign(
		(select?: (state: typeof wsState) => unknown) =>
			select ? select(wsState) : wsState,
		{ getState: () => wsState },
	),
}));

describe("NodeList: a refused cleanup", () => {
	beforeEach(() => {
		// Faked from before the render, not partway through: a timer this
		// component schedules on mount is only reachable by the fake clock if the
		// clock was already fake when it was scheduled. `shouldAdvanceTime` keeps
		// it moving on its own so testing-library's own waiting, which runs on
		// real time, still resolves.
		vi.useFakeTimers({ shouldAdvanceTime: true });
		actions.listNodes.mockResolvedValue([staleNode]);
		actions.cleanupNode.mockRejectedValue(new Error("node is still running"));
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.clearAllMocks();
	});

	it("reports it in that node's card, and leaves it there", async () => {
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		render(<NodeList />);

		await user.click(await screen.findByRole("button", { name: "Clean up" }));

		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("node is still running");

		// Errors used to clear themselves after 5s — the one notice class the user
		// has to act on was the one that vanished mid-read. Three of those
		// intervals later it is still on screen.
		await act(async () => {
			await vi.advanceTimersByTimeAsync(15_000);
		});
		expect(screen.getByRole("alert")).toHaveTextContent(
			"node is still running",
		);
	});

	// The refusal is also information about the node: `node is still running`
	// means the card calling itself stale is the thing that is wrong. Refreshing
	// on the failure path is what turns the refusal into a correct card instead
	// of an error sitting on top of a lie.
	it("refreshes the card it just got refused on", async () => {
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		render(<NodeList />);

		const cleanUp = await screen.findByRole("button", { name: "Clean up" });
		actions.listNodes.mockResolvedValue([
			{
				...staleNode,
				status: {
					id: "n1",
					status: "running",
					port: 9870,
					local_url: "http://localhost:9870",
				},
			},
		]);
		await user.click(cleanUp);

		// Asserted in this order on purpose: the refreshed card has to be there
		// *by the time* the error is, which is what the awaited refresh on the
		// failure path buys. Waiting for the card instead would be satisfied by
		// the 5s poll a moment later, and would pass with that refresh deleted.
		await waitFor(() => expect(screen.getByRole("alert")).toBeInTheDocument());
		expect(screen.getByRole("alert")).toHaveTextContent(
			"node is still running",
		);
		expect(screen.getByRole("link", { name: "Open" })).toBeInTheDocument();
	});

	it("keeps it until the next action on that node succeeds", async () => {
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		render(<NodeList />);

		await user.click(await screen.findByRole("button", { name: "Clean up" }));
		await screen.findByRole("alert");

		actions.cleanupNode.mockResolvedValue({ id: "n1", status: "stopped" });
		await user.click(screen.getByRole("button", { name: "Clean up" }));

		await waitFor(() =>
			expect(screen.queryByRole("alert")).not.toBeInTheDocument(),
		);
	});
});

function stoppedNode(id: string, name: string): NodeWithStatus {
	return {
		id,
		path: `/home/you/projects/${name}`,
		name,
		created_at: "2026-09-16T10:00:00Z",
		updated_at: "2026-09-16T10:00:00Z",
		last_used_at: "2026-09-16T10:00:00Z",
		status: { id, status: "stopped" },
	};
}

async function cardFor(name: string) {
	const heading = await screen.findByRole("heading", { name });
	return within(heading.closest("div.rounded-lg") as HTMLElement);
}

describe("NodeList: the node password", () => {
	beforeEach(() => {
		actions.listNodes.mockResolvedValue([
			stoppedNode("n1", "my-app"),
			stoppedNode("n2", "other-app"),
		]);
	});

	afterEach(() => {
		vi.clearAllMocks();
	});

	// Nothing is remembered between starts: a password that started one node is
	// not carried into the next one, on this card or any other.
	it("asks for the password on every start", async () => {
		const user = userEvent.setup();
		actions.startNode.mockResolvedValue({ id: "n1", status: "running" });
		render(<NodeList />);

		await user.click(
			(await cardFor("my-app")).getByRole("button", { name: "Start" }),
		);
		await user.type(screen.getByLabelText("Node password"), "node-password");
		await user.click(
			within(screen.getByRole("dialog")).getByRole("button", { name: "Start" }),
		);

		await waitFor(() =>
			expect(actions.startNode).toHaveBeenCalledWith({
				id: "n1",
				password: "node-password",
			}),
		);
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);

		await user.click(
			(await cardFor("other-app")).getByRole("button", { name: "Start" }),
		);

		expect(await screen.findByLabelText("Node password")).toHaveValue("");
		expect(actions.startNode).toHaveBeenCalledTimes(1);
	});
});

function nodeOf(
	id: string,
	name: string,
	status: NodeWithStatus["status"]["status"],
	lastUsedAt = "2026-09-16T10:00:00Z",
): NodeWithStatus {
	return {
		id,
		path: `/home/you/projects/${name}`,
		name,
		created_at: "2026-09-16T10:00:00Z",
		updated_at: "2026-09-16T10:00:00Z",
		last_used_at: lastUsedAt,
		status: { id, status },
	};
}

describe("NodeList: sections", () => {
	afterEach(() => {
		vi.clearAllMocks();
	});

	// Sections replaced a row of uncountable summary chips: the chip announced a
	// stale node and then left it to be found in a flat list, while a section
	// header both counts and holds the nodes it counted.
	it("puts what needs attention first and counts each section", async () => {
		actions.listNodes.mockResolvedValue([
			nodeOf("n1", "zeta", "stopped"),
			nodeOf("n2", "alpha", "running"),
			nodeOf("n3", "beta", "stale"),
			nodeOf("n4", "aardvark", "stopped"),
		]);
		render(<NodeList />);

		await screen.findByRole("heading", { name: "zeta" });
		expect(
			screen
				.getAllByRole("heading", { level: 2 })
				.map((heading) => heading.textContent),
		).toEqual(["Needs attention", "Running", "Stopped"]);

		// Anchored: `toHaveTextContent("2")` is a substring match, so it would
		// pass just as happily on a header that counted the whole cluster.
		const stopped = screen
			.getByRole("heading", { name: "Stopped" })
			.closest("div") as HTMLElement;
		expect(stopped).toHaveTextContent(/^Stopped2$/);

		// These four were last used at the same moment, so the tie-break decides:
		// by name, rather than the registry order they happened to be added in,
		// which is nothing the reader knows.
		expect(
			screen.getAllByRole("heading", { level: 3 }).map((h) => h.textContent),
		).toEqual(["beta", "alpha", "aardvark", "zeta"]);
	});

	// Alphabetical order handed the top of the list to whoever was named first
	// and left the node the user actually works in to be scrolled to.
	it("puts the most recently used node first within a section", async () => {
		actions.listNodes.mockResolvedValue([
			nodeOf("n1", "aardvark", "stopped", "2026-09-10T10:00:00Z"),
			nodeOf("n2", "zeta", "stopped", "2026-09-20T10:00:00Z"),
			nodeOf("n3", "middle", "stopped", "2026-09-15T10:00:00Z"),
		]);
		render(<NodeList />);

		await screen.findByRole("heading", { name: "zeta" });
		expect(
			screen.getAllByRole("heading", { level: 3 }).map((h) => h.textContent),
		).toEqual(["zeta", "middle", "aardvark"]);
	});

	it("does not draw a section with nothing in it", async () => {
		actions.listNodes.mockResolvedValue([nodeOf("n1", "only", "stopped")]);
		render(<NodeList />);

		await screen.findByRole("heading", { name: "only" });
		expect(
			screen.queryByRole("heading", { name: "Needs attention" }),
		).not.toBeInTheDocument();
		expect(screen.queryByRole("heading", { name: "Running" })).toBeNull();
	});

	// Leftovers arrive in batches — a reboot orphans every node at once — which
	// is the whole argument for the one batch action in this panel. A single
	// stale node does not need it: its own card's Clean up is right there.
	it("offers Clean up all only once cleaning up one by one would be a chore", async () => {
		actions.listNodes.mockResolvedValue([nodeOf("n1", "only", "stale")]);
		const { unmount } = render(<NodeList />);

		await screen.findByRole("heading", { name: "only" });
		expect(
			screen.queryByRole("button", { name: "Clean up all" }),
		).not.toBeInTheDocument();

		unmount();
		actions.listNodes.mockResolvedValue([
			nodeOf("n1", "one", "stale"),
			nodeOf("n2", "two", "stale"),
		]);
		actions.cleanupNode.mockResolvedValue({ id: "n1", status: "stopped" });
		const user = userEvent.setup();
		render(<NodeList />);

		await user.click(
			await screen.findByRole("button", { name: "Clean up all" }),
		);

		await waitFor(() => expect(actions.cleanupNode).toHaveBeenCalledTimes(2));
		expect(actions.cleanupNode).toHaveBeenCalledWith({ id: "n1" });
		expect(actions.cleanupNode).toHaveBeenCalledWith({ id: "n2" });
	});

	// The batch runs against nodes that may each refuse it, and a refusal leaves
	// the section — and this button — on screen. A control that spends one use
	// and stays spent is worse than no batch action at all.
	it("gives the batch button back when the batch is over", async () => {
		actions.listNodes.mockResolvedValue([
			nodeOf("n1", "one", "stale"),
			nodeOf("n2", "two", "stale"),
		]);
		actions.cleanupNode.mockRejectedValue(new Error("node is still running"));
		const user = userEvent.setup();
		render(<NodeList />);

		await user.click(
			await screen.findByRole("button", { name: "Clean up all" }),
		);

		const button = await screen.findByRole("button", { name: "Clean up all" });
		await waitFor(() => expect(button).toBeEnabled());
		expect(await screen.findAllByRole("alert")).toHaveLength(2);
	});

	it("shows the cluster version in the header", async () => {
		actions.listNodes.mockResolvedValue([nodeOf("n1", "only", "stopped")]);
		actions.serverVersion.mockResolvedValue({
			installed: { path: "/bin/pockode", version: "1.4.0" },
		});
		wsState.version = "1.4.0";
		render(<NodeList />);

		const header = await screen.findByRole("banner");
		expect(
			await within(header).findByRole("button", {
				name: "Pockode cluster v1.4.0",
			}),
		).toHaveTextContent("v1.4.0");
		wsState.version = null;
	});

	// From the accepted reply on, before the socket has even dropped.
	it("says Restarting in the header while a restart it asked for is out", async () => {
		actions.listNodes.mockResolvedValue([nodeOf("n1", "only", "stopped")]);
		wsState.restartRequestedAt = Date.now();
		render(<NodeList />);

		const header = await screen.findByRole("banner");
		expect(within(header).getByText("Restarting...")).toHaveClass(
			"text-th-warning",
		);
		wsState.restartRequestedAt = null;
	});
});

describe("NodeList: polling", () => {
	beforeEach(() => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		actions.listNodes.mockResolvedValue([nodeOf("n1", "only", "stopped")]);
	});

	afterEach(() => {
		setHidden(false);
		vi.useRealTimers();
		vi.clearAllMocks();
	});

	function setHidden(hidden: boolean) {
		Object.defineProperty(document, "hidden", {
			configurable: true,
			get: () => hidden,
		});
		document.dispatchEvent(new Event("visibilitychange"));
	}

	// The poll asks the host to stat every registered project directory. A phone
	// that left this open in a tab it has forgotten about would go on doing that
	// forever, for a list nobody is looking at.
	it("stops asking while the tab is in the background", async () => {
		render(<NodeList />);
		await screen.findByRole("heading", { name: "only" });

		await act(async () => {
			await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 2);
		});
		const whileVisible = actions.listNodes.mock.calls.length;
		expect(whileVisible).toBeGreaterThan(1);

		act(() => setHidden(true));
		await act(async () => {
			await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS * 4);
		});
		expect(actions.listNodes).toHaveBeenCalledTimes(whileVisible);
	});

	// Catching up on return is the other half: the list on screen is as old as
	// the time spent away, and waiting out a fresh interval before correcting it
	// would show a stale answer at exactly the moment it is read again.
	it("catches up the moment the tab comes back", async () => {
		render(<NodeList />);
		await screen.findByRole("heading", { name: "only" });
		act(() => setHidden(true));
		const whileHidden = actions.listNodes.mock.calls.length;

		act(() => setHidden(false));

		// Well inside one interval: given the whole span of a poll, the poll
		// itself would satisfy this and the catch-up could be deleted unnoticed.
		await waitFor(
			() =>
				expect(actions.listNodes.mock.calls.length).toBeGreaterThan(
					whileHidden,
				),
			{ timeout: POLL_INTERVAL_MS / 5 },
		);
	});

	// The socket rejects what it was still carrying when it drops. A poll caught
	// in that must not swap the nodes for an error screen: App keeps this list
	// mounted through a reconnect precisely so they stay readable.
	it("keeps the list when the connection drops mid-poll", async () => {
		render(<NodeList />);
		await screen.findByRole("heading", { name: "only" });

		let dropConnection = () => {};
		actions.listNodes.mockImplementationOnce(
			() =>
				new Promise((_, reject) => {
					dropConnection = () => {
						wsState.status = "reconnecting";
						reject(new Error("Connection lost"));
					};
				}),
		);
		await act(async () => {
			await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
		});

		try {
			await act(async () => dropConnection());

			expect(screen.getByRole("heading", { name: "only" })).toBeTruthy();
			expect(screen.queryByText("Connection lost")).toBeNull();
		} finally {
			wsState.status = "connected";
		}
	});

	// A poll the cluster refused is the list's failure, not the page's: the
	// header — and a sheet it holds open, such as a cloud link waiting for
	// approval — stays, and the next poll that answers puts the list back.
	it("says a failed poll in place of the list, under a header that stays", async () => {
		render(<NodeList />);
		await screen.findByRole("heading", { name: "only" });

		actions.listNodes.mockRejectedValueOnce(new Error("disk unreadable"));
		await act(async () => {
			await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
		});
		expect(screen.getByText("disk unreadable")).toBeVisible();
		expect(screen.queryByRole("heading", { name: "only" })).toBeNull();
		expect(screen.getByRole("button", { name: "Cloud account" })).toBeVisible();

		await act(async () => {
			await vi.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
		});
		expect(screen.getByRole("heading", { name: "only" })).toBeVisible();
		expect(screen.queryByText("disk unreadable")).toBeNull();
	});
});

describe("NodeList: a half-finished Stop and delete", () => {
	afterEach(() => {
		vi.clearAllMocks();
	});

	// "Stop and delete" is two calls, and only the second one is allowed to fail
	// on its own. When it does, the stop has already happened: a card left
	// saying Running would offer an Open pointing at a server that is no longer
	// there, underneath an error about deleting.
	it("shows the node as it is now, not as it was before the stop", async () => {
		const user = userEvent.setup();
		actions.listNodes.mockResolvedValue([
			{
				...nodeOf("n1", "my-app", "running"),
				status: {
					id: "n1",
					status: "running",
					local_url: "http://localhost:9870",
				},
			},
		]);
		actions.stopNode.mockResolvedValue({ id: "n1", status: "stopped" });
		actions.deleteNode.mockRejectedValue(new Error("registry is read-only"));

		render(<NodeList />);
		await user.click(
			await screen.findByRole("button", { name: "More options for my-app" }),
		);
		await user.click(screen.getByRole("button", { name: "Delete" }));

		actions.listNodes.mockResolvedValue([nodeOf("n1", "my-app", "stopped")]);
		await user.click(screen.getByRole("button", { name: "Stop and delete" }));

		// Ordered like the refused-cleanup test above: the refreshed card has to
		// be there *by the time* the error is. Waiting for the card on its own
		// would be satisfied by the poll a few seconds later, and would pass with
		// the refresh deleted.
		await waitFor(() => expect(screen.getByRole("alert")).toBeInTheDocument());
		expect(screen.getByRole("alert")).toHaveTextContent(
			"registry is read-only",
		);
		expect(
			screen.queryByRole("link", { name: "Open" }),
		).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Start" })).toBeInTheDocument();
	});
});

// One read for the whole page, held here rather than by each card; and none in
// a dev build, where the cluster's port does not serve this page
// (docs/connect-ui.md#development-mode).
describe("NodeList: the LAN addresses", () => {
	const running: NodeWithStatus = {
		...staleNode,
		status: { id: "n1", status: "running", port: 9870 },
	};

	beforeEach(() => {
		vi.clearAllMocks();
		actions.listNodes.mockResolvedValue([running, { ...running, id: "n2" }]);
	});

	afterEach(() => {
		vi.unstubAllEnvs();
	});

	it("subscribes once for every card", async () => {
		vi.stubEnv("DEV", false);
		render(<NodeList />);

		expect(await screen.findAllByRole("link", { name: "Open" })).toHaveLength(
			2,
		);
		expect(actions.lanAddressesSubscribe).toHaveBeenCalledTimes(1);
	});

	// The sheet is drawn from the list's read, so it opens with the addresses
	// already there rather than starting a read of its own.
	it("feeds the Connect sheet from the same subscription", async () => {
		vi.stubEnv("DEV", false);
		const user = userEvent.setup();
		render(<NodeList />);
		await screen.findAllByRole("link", { name: "Open" });

		await user.click(
			screen.getByRole("button", { name: "Connect another device" }),
		);

		expect(
			within(screen.getByRole("dialog", { name: "Connect" })).getByText(
				"Reading network addresses…",
			),
		).toBeInTheDocument();
		expect(actions.lanAddressesSubscribe).toHaveBeenCalledTimes(1);
	});

	it("does not subscribe in a dev build", async () => {
		vi.stubEnv("DEV", true);
		render(<NodeList />);

		await screen.findAllByRole("link", { name: "Open" });
		expect(actions.lanAddressesSubscribe).not.toHaveBeenCalled();
	});
});
