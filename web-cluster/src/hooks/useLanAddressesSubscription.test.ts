import type {
	LanAddresses,
	LanAddressesChangedNotification,
} from "@pockode/shared";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useWSStore } from "../lib/wsStore";
import { useLanAddressesSubscription } from "./useLanAddressesSubscription";

const lanAddressesSubscribe = vi.fn();
const lanAddressesUnsubscribe = vi.fn();

const WIFI: LanAddresses = {
	addresses: [{ ip: "192.168.1.5", interface: "en0", kind: "lan" }],
	port: 9871,
};
const ETHERNET: LanAddresses = {
	addresses: [{ ip: "10.0.0.7", interface: "en7", kind: "lan" }],
	port: 9871,
};

function lastCallback(): (params: LanAddressesChangedNotification) => void {
	return lanAddressesSubscribe.mock.calls.at(-1)?.[0];
}

beforeEach(() => {
	vi.clearAllMocks();
	lanAddressesUnsubscribe.mockResolvedValue(undefined);
	lanAddressesSubscribe.mockResolvedValue({ id: "sub-1", lan: WIFI });
	useWSStore.setState((s) => ({
		status: "connected",
		actions: { ...s.actions, lanAddressesSubscribe, lanAddressesUnsubscribe },
	}));
});

describe("useLanAddressesSubscription", () => {
	it("follows the machine onto another network without asking again", async () => {
		const { result } = renderHook(() => useLanAddressesSubscription(true));
		await waitFor(() =>
			expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI }),
		);

		act(() => lastCallback()({ id: "sub-1", ...ETHERNET }));

		// The subscription id is the wire's, not part of what is shown.
		expect(result.current.read).toEqual({ kind: "addresses", lan: ETHERNET });
	});

	// Notified while the reply was on its way: the snapshot is older, so the
	// change goes on top of it rather than under it.
	it("keeps a change notified before the snapshot arrived", async () => {
		lanAddressesSubscribe.mockImplementationOnce(async (callback) => {
			callback({ id: "sub-1", ...ETHERNET });
			return { id: "sub-1", lan: WIFI };
		});
		const { result } = renderHook(() => useLanAddressesSubscription(true));

		await waitFor(() =>
			expect(result.current.read).toEqual({
				kind: "addresses",
				lan: ETHERNET,
			}),
		);
	});

	// A dropped socket says nothing about the addresses; they stay shown until
	// the reconnect's snapshot replaces them.
	it("keeps the addresses through a disconnect and reads them again on reconnect", async () => {
		const { result } = renderHook(() => useLanAddressesSubscription(true));
		await waitFor(() =>
			expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI }),
		);

		act(() => useWSStore.setState({ status: "reconnecting" }));
		expect(result.current.read).toEqual({ kind: "addresses", lan: WIFI });
		expect(lanAddressesUnsubscribe).toHaveBeenCalledWith("sub-1");

		lanAddressesSubscribe.mockResolvedValueOnce({ id: "sub-2", lan: ETHERNET });
		act(() => useWSStore.setState({ status: "connected" }));
		await waitFor(() =>
			expect(result.current.read).toEqual({
				kind: "addresses",
				lan: ETHERNET,
			}),
		);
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

	it("subscribes to nothing while disabled", () => {
		const { result } = renderHook(() => useLanAddressesSubscription(false));

		expect(lanAddressesSubscribe).not.toHaveBeenCalled();
		expect(result.current.read).toEqual({ kind: "reading" });
	});
});
