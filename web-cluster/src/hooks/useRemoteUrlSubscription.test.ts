import type { RemoteUrlChangedNotification } from "@pockode/shared";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useWSStore } from "../lib/wsStore";
import { useRemoteUrlSubscription } from "./useRemoteUrlSubscription";

const remoteUrlSubscribe = vi.fn();
const remoteUrlUnsubscribe = vi.fn();

const OLD_URL = "https://abc123.cloud.pockode.com";
const NEW_URL = "https://def456.cloud.pockode.com";

function lastCallback(): (params: RemoteUrlChangedNotification) => void {
	return remoteUrlSubscribe.mock.calls.at(-1)?.[0];
}

beforeEach(() => {
	vi.clearAllMocks();
	remoteUrlUnsubscribe.mockResolvedValue(undefined);
	remoteUrlSubscribe.mockResolvedValue({ id: "sub-1", remoteUrl: OLD_URL });
	useWSStore.setState((s) => ({
		status: "connected",
		remoteUrl: "",
		remoteUrlRead: { kind: "following" },
		actions: { ...s.actions, remoteUrlSubscribe, remoteUrlUnsubscribe },
	}));
});

// Restores the console spies even when an assertion throws first.
afterEach(() => vi.restoreAllMocks());

describe("useRemoteUrlSubscription", () => {
	it("follows the relay to a new subdomain, and to the end of remote access", async () => {
		renderHook(() => useRemoteUrlSubscription());
		await waitFor(() => expect(useWSStore.getState().remoteUrl).toBe(OLD_URL));

		act(() => lastCallback()({ id: "sub-1", remote_url: NEW_URL }));
		expect(useWSStore.getState().remoteUrl).toBe(NEW_URL);

		act(() => lastCallback()({ id: "sub-1", remote_url: "" }));
		expect(useWSStore.getState().remoteUrl).toBe("");
	});

	// Notified while the reply was on its way: the snapshot is older, so the
	// change goes on top of it rather than under it.
	it("keeps a change notified before the snapshot arrived", async () => {
		remoteUrlSubscribe.mockImplementationOnce(async (callback) => {
			callback({ id: "sub-1", remote_url: NEW_URL });
			return { id: "sub-1", remoteUrl: OLD_URL };
		});
		renderHook(() => useRemoteUrlSubscription());

		await waitFor(() => expect(useWSStore.getState().remoteUrl).toBe(NEW_URL));
	});

	// A dropped socket says nothing about the relay; the URL stays until the
	// reconnect's snapshot replaces it.
	it("keeps the URL through a disconnect and reads it again on reconnect", async () => {
		renderHook(() => useRemoteUrlSubscription());
		await waitFor(() => expect(useWSStore.getState().remoteUrl).toBe(OLD_URL));

		act(() => useWSStore.setState({ status: "reconnecting" }));
		expect(useWSStore.getState().remoteUrl).toBe(OLD_URL);
		expect(remoteUrlUnsubscribe).toHaveBeenCalledWith("sub-1");

		remoteUrlSubscribe.mockResolvedValueOnce({
			id: "sub-2",
			remoteUrl: NEW_URL,
		});
		act(() => useWSStore.setState({ status: "connected" }));
		await waitFor(() => expect(useWSStore.getState().remoteUrl).toBe(NEW_URL));
	});

	it("keeps the URL when the subscribe fails, says why, and retries", async () => {
		useWSStore.setState({ remoteUrl: OLD_URL });
		remoteUrlSubscribe.mockRejectedValueOnce(new Error("relay gone"));
		vi.spyOn(console, "error").mockImplementation(() => {});
		renderHook(() => useRemoteUrlSubscription());

		await waitFor(() =>
			expect(useWSStore.getState().remoteUrlRead).toEqual({
				kind: "failed",
				error: "relay gone",
			}),
		);
		expect(useWSStore.getState().remoteUrl).toBe(OLD_URL);

		let release: (value: unknown) => void = () => {};
		remoteUrlSubscribe.mockReturnValueOnce(
			new Promise((resolve) => {
				release = resolve;
			}),
		);
		act(() => useWSStore.getState().retryRemoteUrl?.());
		expect(useWSStore.getState().remoteUrlRead).toEqual({ kind: "reading" });

		await act(async () => release({ id: "sub-2", remoteUrl: NEW_URL }));
		expect(useWSStore.getState().remoteUrlRead).toEqual({ kind: "following" });
		expect(useWSStore.getState().remoteUrl).toBe(NEW_URL);
	});
});
