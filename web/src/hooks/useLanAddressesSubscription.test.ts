import type {
	LanAddresses,
	LanAddressesChangedNotification,
} from "@pockode/shared";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useWSStore } from "../lib/wsStore";
import { useLanAddressesSubscription } from "./useLanAddressesSubscription";

const lanAddressesSubscribe = vi.fn();
const lanAddressesUnsubscribe = vi.fn();

const WIFI: LanAddresses = {
	addresses: [{ ip: "192.168.1.5", interface: "en0", kind: "lan" }],
	port: 9870,
};
const ETHERNET: LanAddresses = {
	addresses: [{ ip: "10.0.0.7", interface: "en7", kind: "lan" }],
	port: 9870,
};

function notify(params: LanAddressesChangedNotification) {
	const callback = lanAddressesSubscribe.mock.calls.at(-1)?.[0];
	act(() => callback(params));
}

beforeEach(() => {
	vi.clearAllMocks();
	lanAddressesUnsubscribe.mockResolvedValue(undefined);
	lanAddressesSubscribe.mockResolvedValue({ id: "sub-1", initial: WIFI });
	useWSStore.setState((s) => ({
		status: "connected",
		actions: { ...s.actions, lanAddressesSubscribe, lanAddressesUnsubscribe },
	}));
});

// Restores the console spy even when an assertion throws first.
afterEach(() => vi.restoreAllMocks());

describe("useLanAddressesSubscription", () => {
	it("follows the machine onto another network without asking again", async () => {
		const { result } = renderHook(() => useLanAddressesSubscription(true));
		await waitFor(() =>
			expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI }),
		);

		notify({ id: "sub-1", ...ETHERNET });

		// The subscription id is the wire's, not part of what the screen shows.
		expect(result.current.read).toEqual({ kind: "addresses", lan: ETHERNET });
	});

	// A dropped socket says nothing about the addresses; the screen keeps
	// showing them until the next snapshot.
	it("keeps the addresses through a disconnect", async () => {
		const { result } = renderHook(() => useLanAddressesSubscription(true));
		await waitFor(() =>
			expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI }),
		);

		act(() => useWSStore.setState({ status: "disconnected" }));

		expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI });
	});

	it("reports a failed read, and reads again on retry", async () => {
		lanAddressesSubscribe.mockRejectedValueOnce(
			new Error("list network interfaces: boom"),
		);
		const { result } = renderHook(() => useLanAddressesSubscription(true));
		await waitFor(() =>
			expect(result.current.read).toEqual({
				kind: "failed",
				error: "list network interfaces: boom",
			}),
		);

		act(() => result.current.retry());

		await waitFor(() =>
			expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI }),
		);
	});

	it("stays reading when a retry fails only because the socket is down", async () => {
		const { result } = renderHook(() => useLanAddressesSubscription(true));
		await waitFor(() =>
			expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI }),
		);
		act(() => useWSStore.setState({ status: "disconnected" }));
		const quiet = vi.spyOn(console, "error").mockImplementation(() => {});
		lanAddressesSubscribe.mockRejectedValueOnce(new Error("Not connected"));

		act(() => result.current.retry());

		await waitFor(() => expect(quiet).toHaveBeenCalled());
		expect(result.current.read).toEqual({ kind: "reading" });
	});
});
