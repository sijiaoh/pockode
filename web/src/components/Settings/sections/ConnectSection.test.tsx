import type { LanAddresses } from "@pockode/shared";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useWSStore } from "../../../lib/wsStore";
import { removeClipboard } from "../../../test/clipboard";
import ConnectSection from "./ConnectSection";

const lanAddressesSubscribe = vi.fn();
const lanAddressesUnsubscribe = vi.fn();

const REMOTE = "https://abc123.cloud.pockode.com";
const WIFI: LanAddresses = {
	addresses: [{ ip: "192.168.1.5", interface: "en0", kind: "lan" }],
	port: 9870,
};
const LAN_URL = "http://192.168.1.5:9870";

beforeEach(() => {
	vi.clearAllMocks();
	lanAddressesUnsubscribe.mockResolvedValue(undefined);
	lanAddressesSubscribe.mockResolvedValue({ id: "sub-1", initial: WIFI });
	useWSStore.setState((s) => ({
		status: "connected",
		remoteUrl: REMOTE,
		actions: { ...s.actions, lanAddressesSubscribe, lanAddressesUnsubscribe },
	}));
});

afterEach(() => {
	vi.unstubAllEnvs();
});

// Vitest runs with `import.meta.env.DEV` true; left alone, every test here
// would be testing the dev line.
describe("ConnectSection in a production build", () => {
	beforeEach(() => {
		vi.stubEnv("DEV", false);
	});

	it("lists the remote URL and the LAN addresses, each with its copy", async () => {
		const user = userEvent.setup();
		const writeText = vi.spyOn(navigator.clipboard, "writeText");
		render(<ConnectSection />);

		expect(await screen.findByText(LAN_URL)).toBeInTheDocument();
		expect(screen.getByText(REMOTE)).toBeInTheDocument();
		expect(lanAddressesSubscribe).toHaveBeenCalledTimes(1);

		const copies = screen.getAllByRole("button", { name: "Copy URL" });
		expect(copies).toHaveLength(2);
		await user.click(copies[1]);
		expect(writeText).toHaveBeenCalledWith(LAN_URL);
	});

	it("leaves copy out where the page has no clipboard", async () => {
		removeClipboard();
		render(<ConnectSection />);

		expect(await screen.findByText(LAN_URL)).toBeInTheDocument();
		expect(screen.getByText(REMOTE)).toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: "Copy URL" }),
		).not.toBeInTheDocument();
	});
});

describe("ConnectSection in a dev build", () => {
	it("does not follow the LAN addresses, and still offers the remote URL", () => {
		render(<ConnectSection />);

		expect(
			screen.getByText(/Local network links don't open the development build/),
		).toBeInTheDocument();
		expect(screen.getByText(REMOTE)).toBeInTheDocument();
		expect(lanAddressesSubscribe).not.toHaveBeenCalled();
	});
});
