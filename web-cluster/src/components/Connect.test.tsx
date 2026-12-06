import type { ConnectPanelLan } from "@pockode/shared";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { removeClipboard } from "../test/clipboard";
import { Connect } from "./Connect";

const REMOTE = "https://abc123.cloud.pockode.com";
const LAN_URL = "http://192.168.1.5:9871";

const wsState = {
	remoteUrl: REMOTE,
	remoteUrlRead: { kind: "following" },
	retryRemoteUrl: null,
};

vi.mock("../lib/wsStore", () => ({
	useWSStore: (select: (state: typeof wsState) => unknown) => select(wsState),
}));

const LAN: ConnectPanelLan = {
	kind: "addresses",
	lan: {
		addresses: [{ ip: "192.168.1.5", interface: "en0", kind: "lan" }],
		port: 9871,
	},
};

function renderConnect() {
	render(<Connect lan={LAN} onRetryLan={() => {}} />);
}

async function open(user: ReturnType<typeof userEvent.setup>) {
	await user.click(
		screen.getByRole("button", { name: "Connect another device" }),
	);
	return screen.getByRole("dialog", { name: "Connect" });
}

describe("Connect", () => {
	it("offers the cluster's remote and LAN addresses, and says Open signs into nodes", async () => {
		const user = userEvent.setup();
		renderConnect();
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

		const sheet = await open(user);

		expect(
			within(sheet).getByText(/Open this cluster on your phone/),
		).toBeInTheDocument();
		expect(within(sheet).getByText(REMOTE)).toBeInTheDocument();
		expect(within(sheet).getByText(LAN_URL)).toBeInTheDocument();
		expect(
			within(sheet).getByText(/its own password isn't needed/),
		).toBeInTheDocument();
	});

	it("copies a URL and says so on the button", async () => {
		const user = userEvent.setup();
		renderConnect();
		const sheet = await open(user);

		const [copyRemote] = within(sheet).getAllByRole("button", {
			name: "Copy URL",
		});
		await user.click(copyRemote);

		expect(await navigator.clipboard.readText()).toBe(REMOTE);
		expect(
			await within(sheet).findByRole("button", { name: "Copied" }),
		).toBeInTheDocument();
	});

	it("says a refused copy on the button, the URL still whole beside it", async () => {
		const user = userEvent.setup();
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText: () => Promise.reject(new Error("denied")) },
		});
		renderConnect();
		const sheet = await open(user);

		await user.click(
			within(sheet).getAllByRole("button", { name: "Copy URL" })[0],
		);

		expect(
			await within(sheet).findByRole("button", { name: "Copy failed" }),
		).toBeInTheDocument();
		expect(within(sheet).getByText(REMOTE)).toBeInTheDocument();
	});

	// A cluster opened over plain HTTP on the LAN has no clipboard: a Copy
	// there could only fail (docs/cli-login-ui.md#copying).
	it("draws no copy control where the page has no clipboard", async () => {
		const user = userEvent.setup();
		removeClipboard();
		renderConnect();
		const sheet = await open(user);

		expect(within(sheet).getByText(LAN_URL)).toBeInTheDocument();
		expect(
			within(sheet).queryByRole("button", { name: "Copy URL" }),
		).not.toBeInTheDocument();
	});
});
