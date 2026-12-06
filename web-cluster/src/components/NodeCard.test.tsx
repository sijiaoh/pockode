import type { ConnectPanelLan } from "@pockode/shared";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { InstalledVersionState } from "../hooks/useInstalledVersion";
import { removeClipboard } from "../test/clipboard";
import type { NodeStatus, NodeWithStatus } from "../types/node";
import { NodeCard } from "./NodeCard";

function makeNode(
	status: NodeStatus,
	overrides: Partial<NodeWithStatus["status"]> = {},
): NodeWithStatus {
	return {
		id: "n1",
		path: "/home/you/projects/my-app",
		name: "my-app",
		created_at: "2026-09-16T10:00:00Z",
		updated_at: "2026-09-16T10:00:00Z",
		last_used_at: "2026-09-16T10:00:00Z",
		// A running node reports its port; the card builds addresses from it.
		status: {
			id: "n1",
			status,
			...(status === "running" ? { port: 9870 } : {}),
			...overrides,
		},
	};
}

const WIFI: ConnectPanelLan = {
	kind: "addresses",
	lan: {
		addresses: [{ ip: "192.168.1.5", interface: "en0", kind: "lan" }],
		port: 9871,
	},
};
/** A page the relay served: nothing about it says this device reaches the machine. */
const RELAY_PAGE = { protocol: "https:", hostname: "cluster.example" };

/**
 * The list's installed read, already landed: a refresh resolves at once, so
 * nothing waits on one. A null `version` is a file that did not run.
 */
function installedState(
	version: string | null = "0.17.0",
): InstalledVersionState {
	return {
		read: {
			kind: "read",
			value: {
				path: "/usr/local/bin/pockode",
				version: version ?? undefined,
			},
		},
		last: null,
		landed: 0,
		forcing: false,
		refresh: () => 0,
	};
}

function renderCard(
	node: NodeWithStatus,
	props: Partial<Parameters<typeof NodeCard>[0]> = {},
) {
	const handlers = {
		onDismissError: vi.fn(),
		onEdit: vi.fn(),
		onDelete: vi.fn().mockResolvedValue(undefined),
		onStart: vi.fn().mockResolvedValue(true),
		onStop: vi.fn().mockResolvedValue(undefined),
		onCleanup: vi.fn().mockResolvedValue(undefined),
		onRestart: vi.fn().mockResolvedValue({ kind: "closed" }),
		onRestartOlder: vi.fn(),
		onLoginTicket: vi.fn().mockResolvedValue("tkt"),
	};
	render(
		<NodeCard
			node={node}
			installedState={installedState()}
			versionKind={null}
			older={false}
			lan={WIFI}
			{...handlers}
			{...props}
		/>,
	);
	return handlers;
}

const openMenu = async (user: ReturnType<typeof userEvent.setup>) =>
	user.click(screen.getByRole("button", { name: "More options for my-app" }));

// Which address is nodeOpen's, tested with it; here, what the card draws of it.
describe("NodeCard: Open", () => {
	const both = makeNode("running", {
		local_url: "http://localhost:9870",
		remote_url: "https://my-app.example",
	});

	it("opens the node directly on an http: page, with no second link", () => {
		renderCard(both, {
			page: { protocol: "http:", hostname: "192.168.1.5" },
		});

		expect(screen.getByRole("link", { name: "Open" })).toHaveAttribute(
			"href",
			"http://192.168.1.5:9870",
		);
		expect(screen.getAllByRole("link")).toHaveLength(1);
	});

	it("opens the relay on a relay page, with the LAN address beside it", () => {
		renderCard(both, { page: RELAY_PAGE });

		expect(screen.getByRole("link", { name: "Open" })).toHaveAttribute(
			"href",
			"https://my-app.example",
		);
		expect(
			screen.getByRole("link", { name: "Local network ↗" }),
		).toHaveAttribute("href", "http://192.168.1.5:9870");
	});

	it("never offers localhost: on the phone that is the phone", () => {
		renderCard(both, { page: RELAY_PAGE });

		expect(
			screen.queryByRole("link", { name: /Local ↗/ }),
		).not.toBeInTheDocument();
		for (const link of screen.getAllByRole("link")) {
			expect(link.getAttribute("href")).not.toContain("localhost");
		}
	});

	it("says so when this device has no address to open the node at", () => {
		renderCard(makeNode("running"), {
			page: RELAY_PAGE,
			lan: { kind: "failed", error: "boom" },
		});

		expect(
			screen.getByText(
				"Running, but this device has no address to open it at.",
			),
		).toBeInTheDocument();
		expect(screen.queryByRole("link")).not.toBeInTheDocument();
	});

	it("says nothing yet while the addresses are still being read", () => {
		renderCard(makeNode("running"), {
			page: RELAY_PAGE,
			lan: { kind: "reading" },
		});

		expect(screen.queryByText(/no address/)).not.toBeInTheDocument();
		expect(screen.queryByRole("link")).not.toBeInTheDocument();
	});
});

// The click side of the login ticket; the tab mechanics themselves are
// openDeferredTab's and are tested with it.
describe("NodeCard: Open logs in with a ticket", () => {
	const both = () =>
		makeNode("running", {
			local_url: "http://localhost:9870",
			remote_url: "https://my-app.example",
		});

	function openTab() {
		const tab = {
			opener: window,
			closed: false,
			location: { replace: vi.fn() },
		};
		const open = vi
			.spyOn(window, "open")
			.mockReturnValue(tab as unknown as Window);
		return { tab, open };
	}

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each([
		["Open", "https://my-app.example/#login_ticket=tkt"],
		["Local network ↗", "http://192.168.1.5:9870/#login_ticket=tkt"],
	])(
		"a plain click on %s sends a new tab to the address with the ticket in its fragment",
		async (name, expected) => {
			const { tab, open } = openTab();
			const { onLoginTicket } = renderCard(both(), { page: RELAY_PAGE });
			const link = screen.getByRole("link", { name });

			// false: the click's default was prevented, so the link itself opened nothing.
			expect(fireEvent.click(link)).toBe(false);
			expect(open).toHaveBeenCalledWith("", "_blank");
			expect(onLoginTicket).toHaveBeenCalledWith("n1");
			await waitFor(() =>
				expect(tab.location.replace).toHaveBeenCalledWith(expected),
			);
			// The plain address stays the link's: copying it is never a login.
			expect(link.getAttribute("href")).not.toContain("login_ticket");
		},
	);

	it.each([
		["middle", { button: 1 }],
		["Cmd", { metaKey: true }],
		["Ctrl", { ctrlKey: true }],
		["Shift", { shiftKey: true }],
		["Alt", { altKey: true }],
	])(
		"a %s click is left to the plain link and asks for no ticket",
		(_, init) => {
			const { open } = openTab();
			const { onLoginTicket } = renderCard(both(), { page: RELAY_PAGE });

			expect(
				fireEvent.click(screen.getByRole("link", { name: "Open" }), init),
			).toBe(true);
			expect(open).not.toHaveBeenCalled();
			expect(onLoginTicket).not.toHaveBeenCalled();
		},
	);

	it("sends the tab to the plain address when no ticket can be had, an older node's unsupported included", async () => {
		const { tab } = openTab();
		renderCard(both(), {
			page: RELAY_PAGE,
			onLoginTicket: vi.fn().mockRejectedValue(
				Object.assign(new Error("this node is too old"), {
					code: -32016,
					data: { reason: "unsupported" },
				}),
			),
		});

		fireEvent.click(screen.getByRole("link", { name: "Open" }));

		await waitFor(() =>
			expect(tab.location.replace).toHaveBeenCalledWith(
				"https://my-app.example",
			),
		);
	});

	it("lets the click through to the plain link when the browser blocks the tab", () => {
		vi.spyOn(window, "open").mockReturnValue(null);
		const { onLoginTicket } = renderCard(both(), { page: RELAY_PAGE });

		expect(fireEvent.click(screen.getByRole("link", { name: "Open" }))).toBe(
			true,
		);
		expect(onLoginTicket).not.toHaveBeenCalled();
	});
});

describe("NodeCard: which actions a card offers", () => {
	// Start on a stale card is only legal because the backend clears the
	// leftover `server.json` before spawning; before that fix the one-tap route
	// from leftovers to running did not exist, and the card had to offer cleanup
	// as its primary instead.
	it("makes Start the primary on a stale card, with Clean up beside it", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("stale"));

		expect(screen.getByRole("button", { name: "Start" })).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "Clean up" }),
		).toBeInTheDocument();

		await openMenu(user);
		expect(
			screen.queryByRole("button", { name: "Stop" }),
		).not.toBeInTheDocument();
	});
});

describe("NodeCard: confirmations", () => {
	it("cleans up on tap, without asking", async () => {
		const user = userEvent.setup();
		const { onCleanup } = renderCard(makeNode("stale"));

		await user.click(screen.getByRole("button", { name: "Clean up" }));

		expect(onCleanup).toHaveBeenCalledWith("n1");
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("asks before stopping, and says what stopping costs", async () => {
		const user = userEvent.setup();
		const { onStop } = renderCard(
			makeNode("running", { local_url: "http://localhost:9870" }),
		);

		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Stop" }));

		expect(onStop).not.toHaveBeenCalled();
		expect(screen.getByText(/Any running AI sessions end/)).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Stop" }));
		expect(onStop).toHaveBeenCalledWith("n1");
	});

	it("asks before deleting, and names the directory as untouched", async () => {
		const user = userEvent.setup();
		const { onDelete } = renderCard(makeNode("stopped"));

		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Delete" }));

		expect(onDelete).not.toHaveBeenCalled();
		expect(
			screen.getByText(/The project directory and its files are not touched/),
		).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Delete" }));
		expect(onDelete).toHaveBeenCalledWith("n1", { stopFirst: false });
	});

	it("warns that deleting a running node orphans its server, and offers to stop it first", async () => {
		const user = userEvent.setup();
		const { onDelete } = renderCard(
			makeNode("running", { local_url: "http://localhost:9870" }),
		);

		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Delete" }));

		expect(
			screen.getByText(/you will no longer be able to stop it from here/),
		).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Stop and delete" }));
		expect(onDelete).toHaveBeenCalledWith("n1", { stopFirst: true });
	});

	it("deletes a running node anyway when that is what was chosen", async () => {
		const user = userEvent.setup();
		const { onDelete } = renderCard(
			makeNode("running", { local_url: "http://localhost:9870" }),
		);

		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Delete" }));
		await user.click(screen.getByRole("button", { name: "Delete anyway" }));

		expect(onDelete).toHaveBeenCalledWith("n1", { stopFirst: false });
	});
});

describe("NodeCard: errors", () => {
	it("shows the node's own error and hands the dismissal back", async () => {
		const user = userEvent.setup();
		const { onDismissError } = renderCard(makeNode("stale"), {
			error: "Could not clean up this node: node is still running",
		});

		expect(screen.getByRole("alert")).toHaveTextContent(
			"node is still running",
		);

		await user.click(screen.getByRole("button", { name: "Dismiss" }));
		expect(onDismissError).toHaveBeenCalledWith("n1");
	});
});

// The card and the start sheet both have a button reading "Start"; this is the
// sheet's.
const submitStart = (user: ReturnType<typeof userEvent.setup>) =>
	user.click(
		within(screen.getByRole("dialog")).getByRole("button", { name: "Start" }),
	);

describe("NodeCard: the start password", () => {
	it("asks for a password, and generates one on request", async () => {
		const user = userEvent.setup();
		const { onStart } = renderCard(makeNode("stopped"));

		await user.click(screen.getByRole("button", { name: "Start" }));
		const field = screen.getByLabelText("Node password");
		expect(field).toHaveValue("");

		await user.click(screen.getByRole("button", { name: "Generate" }));

		// 32 characters of `crypto.getRandomValues`, not a placeholder the user
		// then has to edit: the point is that nothing has to be typed.
		expect((field as HTMLInputElement).value).toHaveLength(32);

		const generated = (field as HTMLInputElement).value;
		await submitStart(user);
		expect(onStart).toHaveBeenCalledWith("n1", generated);
	});

	// The password is 32 random characters typed by hand on a phone. Throwing it
	// away on the one outcome where it is still needed is how this used to work.
	it("keeps the sheet and the password when the start fails", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("stopped"), {
			onStart: vi.fn().mockResolvedValue(false),
		});

		await user.click(screen.getByRole("button", { name: "Start" }));
		await user.type(screen.getByLabelText("Node password"), "hunter2hunter2");
		await submitStart(user);

		await waitFor(() =>
			expect(screen.getByLabelText("Node password")).toHaveValue(
				"hunter2hunter2",
			),
		);
	});

	// The card's error outlives whatever raised it, and a stale card still
	// offers Start. Echoing a refused *cleanup* into a freshly opened Start
	// sheet would announce a failure for something the user has not done yet.
	it("does not open carrying an error from an action that was not a start", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("stale"), {
			error: "Could not clean up this node: permission denied",
		});

		await user.click(screen.getByRole("button", { name: "Start" }));

		const sheet = within(screen.getByRole("dialog"));
		expect(sheet.queryByText(/permission denied/)).not.toBeInTheDocument();

		// And the card's own copy is untouched: it is still the node's last
		// failure, it is just not this sheet's news to break.
		expect(screen.getByRole("alert")).toHaveTextContent("permission denied");
	});

	// The counterpart: the sheet stays open over the card, so the reason is
	// behind it, and a start that failed would look like nothing happened at all.
	it("repeats a failed start's reason inside the sheet it kept open", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("stopped"), {
			error: "Could not start this node: invalid password",
			onStart: vi.fn().mockResolvedValue(false),
		});

		await user.click(screen.getByRole("button", { name: "Start" }));
		await user.type(screen.getByLabelText("Node password"), "wrong-password");
		await submitStart(user);

		expect(
			await within(screen.getByRole("dialog")).findByText(/invalid password/),
		).toBeInTheDocument();
	});

	// The generated password exists nowhere else and the field is masked, so a
	// clipboard that refuses would otherwise lose a secret the user needs again
	// to sign in to the server it starts.
	it("shows the password to be written down when the clipboard refuses", async () => {
		const user = userEvent.setup();
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: {
				writeText: () => Promise.reject(new Error("not a secure context")),
			},
		});
		renderCard(makeNode("stopped"));

		await user.click(screen.getByRole("button", { name: "Start" }));
		await user.click(screen.getByRole("button", { name: "Generate" }));
		const generated = (
			screen.getByLabelText("Node password") as HTMLInputElement
		).value;
		await user.click(screen.getByRole("button", { name: "Copy" }));

		expect(await screen.findByText(generated)).toBeInTheDocument();
	});

	it("says so and reveals nothing when the copy works", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("stopped"));

		await user.click(screen.getByRole("button", { name: "Start" }));
		await user.click(screen.getByRole("button", { name: "Generate" }));
		const generated = (
			screen.getByLabelText("Node password") as HTMLInputElement
		).value;
		await user.click(screen.getByRole("button", { name: "Copy" }));

		expect(await screen.findByText("Copied")).toBeInTheDocument();
		expect(screen.queryByText(generated)).not.toBeInTheDocument();
		expect(await navigator.clipboard.readText()).toBe(generated);
	});
	// Outside a secure context — where a self-hosted cluster is often reached —
	// there is no clipboard at all, so a Copy could only ever fail. The field
	// itself becomes the way out: unmasked, it can be selected and copied.
	describe("with no clipboard", () => {
		it("offers Show in place of Copy, and reveals a generated password at once", async () => {
			const user = userEvent.setup();
			removeClipboard();
			renderCard(makeNode("stopped"));

			await user.click(screen.getByRole("button", { name: "Start" }));
			expect(
				screen.queryByRole("button", { name: "Copy" }),
			).not.toBeInTheDocument();
			const field = screen.getByLabelText("Node password");
			expect(field).toHaveAttribute("type", "password");

			await user.click(screen.getByRole("button", { name: "Generate" }));

			expect(field).toHaveAttribute("type", "text");
			expect(screen.getByRole("button", { name: "Hide" })).toHaveAttribute(
				"aria-pressed",
				"true",
			);
		});

		it("keeps a typed password masked until asked, and masks it again", async () => {
			const user = userEvent.setup();
			removeClipboard();
			renderCard(makeNode("stopped"));

			await user.click(screen.getByRole("button", { name: "Start" }));
			const field = screen.getByLabelText("Node password");
			await user.type(field, "hunter2hunter2");
			expect(field).toHaveAttribute("type", "password");

			await user.click(screen.getByRole("button", { name: "Show" }));
			expect(field).toHaveAttribute("type", "text");

			await user.click(screen.getByRole("button", { name: "Hide" }));
			expect(field).toHaveAttribute("type", "password");
			expect(screen.getByRole("button", { name: "Show" })).toHaveAttribute(
				"aria-pressed",
				"false",
			);
		});
	});
});

describe("NodeCard: the meta line", () => {
	const agoISO = (ms: number) => new Date(Date.now() - ms).toISOString();
	const running = (extra: Partial<NodeWithStatus["status"]>) =>
		makeNode("running", { local_url: "http://localhost:9870", ...extra });

	it("joins port and uptime with a separator", () => {
		renderCard(
			running({ port: 9870, started_at: agoISO(2 * 3600_000 + 14 * 60_000) }),
		);

		expect(screen.getByText("Port 9870 · up 2h 14m")).toBeInTheDocument();
	});

	// Not "· up 14m": a separator has to go with the part it separated, which is
	// why this is one joined string rather than two spans and a gap.
	it("drops the separator along with the half it separated", () => {
		renderCard(running({ port: undefined, started_at: agoISO(14 * 60_000) }));

		expect(screen.getByText("up 14m")).toBeInTheDocument();
	});

	// A port of 0 is an absent port, not a port. Rendered with `&&` it reached
	// the card as a bare "0", and a running node reporting neither fact left an
	// empty line holding the card's spacing open.
	it("says nothing at all when there is nothing to say", () => {
		renderCard(running({ port: 0 }));

		expect(screen.queryByText("0")).not.toBeInTheDocument();
		expect(screen.queryByText(/Port|up /)).not.toBeInTheDocument();
	});
});

describe("NodeCard: leaving a confirmation", () => {
	// Two words on adjacent sheets, and they mean different things: Back hands
	// the menu back, Cancel drops the whole thing. They were once one behaviour
	// wearing both labels.
	it("returns to the menu from Back", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("running", { local_url: "http://localhost:9870" }));

		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Stop" }));
		await user.click(screen.getByRole("button", { name: "Back" }));

		expect(screen.getByRole("button", { name: "Edit" })).toBeInTheDocument();
	});

	it("closes outright from Cancel", async () => {
		const user = userEvent.setup();
		renderCard(makeNode("stopped"));

		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Delete" }));
		await user.click(screen.getByRole("button", { name: "Cancel" }));

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});
});

describe("NodeCard: Restart", () => {
	const running = (version: string | undefined = "0.16.0") =>
		makeNode("running", { local_url: "http://localhost:9870", version });

	async function openFromMenu(user: ReturnType<typeof userEvent.setup>) {
		await openMenu(user);
		await user.click(screen.getByRole("button", { name: "Restart" }));
		return screen.findByRole("dialog", { name: "Restart my-app?" });
	}

	it("is in the menu of a current node too, first", async () => {
		const user = userEvent.setup();
		renderCard(running("0.17.0"));

		await openMenu(user);
		const items = within(screen.getByRole("dialog")).getAllByRole("button");
		expect(items.map((b) => b.textContent)).toEqual(
			expect.arrayContaining(["Restart", "Stop"]),
		);
		expect(items.findIndex((b) => b.textContent === "Restart")).toBeLessThan(
			items.findIndex((b) => b.textContent === "Stop"),
		);
	});

	it("is withheld from the menu when the installed file does not run", async () => {
		const user = userEvent.setup();
		renderCard(running(), { installedState: installedState(null) });

		await openMenu(user);
		expect(
			within(screen.getByRole("dialog")).queryByRole("button", {
				name: "Restart",
			}),
		).not.toBeInTheDocument();
	});

	it.each([
		["0.16.0", "0.17.0", "comes back running 0.17.0 (now 0.16.0)"],
		[
			"0.17.0",
			"0.17.0",
			"restarts with the same version, password and options",
		],
		["dev", "0.17.0", "restarts with the same password and options"],
		["0.16.0", undefined, "restarts into the installed version"],
	])(
		"says what happens: running %s, installed %s",
		async (version, target, copy) => {
			const user = userEvent.setup();
			renderCard(running(version), {
				installedState:
					target === undefined
						? {
								read: { kind: "failed", message: "x" },
								last: null,
								landed: 0,
								forcing: false,
								refresh: () => 0,
							}
						: installedState(target),
			});

			const sheet = await openFromMenu(user);
			expect(sheet).toHaveTextContent(copy);
			expect(sheet).toHaveTextContent(
				"Any AI turn running in it is stopped — its session and history are kept",
			);
		},
	);

	it("goes Back to the menu it came from", async () => {
		const user = userEvent.setup();
		renderCard(running());

		const sheet = await openFromMenu(user);
		await user.click(within(sheet).getByRole("button", { name: "Back" }));
		expect(
			await screen.findByRole("dialog", { name: "my-app" }),
		).toBeInTheDocument();
	});

	it("waits for the installed read it started before it can be confirmed", async () => {
		const user = userEvent.setup();
		renderCard(running(), {
			installedState: { ...installedState(), refresh: () => 1 },
		});

		const sheet = await openFromMenu(user);
		expect(
			within(sheet).getByRole("button", { name: "Restart" }),
		).toBeDisabled();
	});

	it("closes when another device restarts the node first", async () => {
		const user = userEvent.setup();
		const props = {
			onDismissError: vi.fn(),
			onEdit: vi.fn(),
			onDelete: vi.fn(),
			onStart: vi.fn(),
			onStop: vi.fn(),
			onCleanup: vi.fn(),
			onRestart: vi.fn(),
			onRestartOlder: vi.fn(),
			onLoginTicket: vi.fn(),
			installedState: installedState(),
			versionKind: "outdated" as const,
			older: false,
			lan: WIFI,
		};
		const { rerender } = render(<NodeCard node={running()} {...props} />);
		await user.click(screen.getByRole("button", { name: "Restart" }));
		expect(await screen.findByRole("dialog")).toBeInTheDocument();

		rerender(
			<NodeCard
				node={makeNode("restarting", {
					restart_requested_at: new Date().toISOString(),
				})}
				{...props}
				versionKind={null}
			/>,
		);
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
	});

	it("hands an older node to its stop-and-start sheet", async () => {
		const user = userEvent.setup();
		const handlers = renderCard(running(undefined), {
			versionKind: "older",
			older: true,
		});

		await user.click(screen.getByRole("button", { name: "Restart" }));
		expect(handlers.onRestartOlder).toHaveBeenCalled();
		expect(handlers.onRestart).not.toHaveBeenCalled();
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});
});

describe("NodeCard: while restarting", () => {
	const restarting = () =>
		makeNode("restarting", {
			restart_requested_at: new Date(Date.now() - 12_000).toISOString(),
		});

	it("offers no Open and no Start, and counts the wait", () => {
		renderCard(restarting());

		expect(
			screen.getByText("Restarting", { selector: ".sr-only" }),
		).toBeInTheDocument();
		expect(screen.getByText(/Restarting\.\.\. 0:1\d/)).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "Restarting..." }),
		).toBeDisabled();
		expect(
			screen.queryByRole("link", { name: "Open" }),
		).not.toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Start" }),
		).not.toBeInTheDocument();
	});

	it("disables the menu", () => {
		renderCard(restarting());

		expect(
			screen.getByRole("button", { name: "More options for my-app" }),
		).toBeDisabled();
	});
});
