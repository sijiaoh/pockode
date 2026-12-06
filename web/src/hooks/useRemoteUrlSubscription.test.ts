import type { RemoteUrlChangedNotification } from "@pockode/shared";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useWSStore } from "../lib/wsStore";
import { useRemoteUrlSubscription } from "./useRemoteUrlSubscription";

const remoteUrlSubscribe = vi.fn();
const remoteUrlUnsubscribe = vi.fn();

const AUTH_URL = "https://abc123.cloud.pockode.com";
const NEW_URL = "https://def456.cloud.pockode.com";

function notify(params: RemoteUrlChangedNotification) {
	const callback = remoteUrlSubscribe.mock.calls[0][0];
	act(() => callback(params));
}

beforeEach(() => {
	vi.clearAllMocks();
	remoteUrlUnsubscribe.mockResolvedValue(undefined);
	remoteUrlSubscribe.mockResolvedValue({ id: "sub-1", initial: AUTH_URL });
	// The real store, so what is asserted is what the port preview reads; only
	// the wire is stubbed.
	useWSStore.setState((s) => ({
		status: "connected",
		remoteUrl: AUTH_URL,
		remoteUrlRead: { kind: "following" },
		actions: { ...s.actions, remoteUrlSubscribe, remoteUrlUnsubscribe },
	}));
});

// Restores the console spies even when an assertion throws first.
afterEach(() => vi.restoreAllMocks());

describe("useRemoteUrlSubscription", () => {
	// The URL auth reported can already be stale by the time the subscription
	// opens; the snapshot is the newer of the two.
	it("takes the remote URL from the snapshot", async () => {
		remoteUrlSubscribe.mockResolvedValue({ id: "sub-1", initial: NEW_URL });
		renderHook(() => useRemoteUrlSubscription(true));

		await waitFor(() => expect(useWSStore.getState().remoteUrl).toBe(NEW_URL));
	});

	it("follows the relay to a new subdomain without reconnecting", async () => {
		renderHook(() => useRemoteUrlSubscription(true));
		await waitFor(() => expect(remoteUrlSubscribe).toHaveBeenCalled());

		notify({ id: "sub-1", remote_url: NEW_URL });

		expect(useWSStore.getState().remoteUrl).toBe(NEW_URL);
	});

	// Empty is how the server says remote access has ended for good.
	it("clears the remote URL when remote access ends", async () => {
		renderHook(() => useRemoteUrlSubscription(true));
		await waitFor(() => expect(remoteUrlSubscribe).toHaveBeenCalled());

		notify({ id: "sub-1", remote_url: "" });

		expect(useWSStore.getState().remoteUrl).toBe("");
	});

	// Unlike most subscriptions; why is on `remoteUrl` in wsStore.
	it("keeps the remote URL when the subscription is torn down", async () => {
		remoteUrlSubscribe.mockResolvedValue({ id: "sub-1", initial: NEW_URL });
		const { rerender } = renderHook(
			({ enabled }) => useRemoteUrlSubscription(enabled),
			{ initialProps: { enabled: true } },
		);
		await waitFor(() => expect(useWSStore.getState().remoteUrl).toBe(NEW_URL));

		rerender({ enabled: false });

		await waitFor(() => expect(remoteUrlUnsubscribe).toHaveBeenCalled());
		expect(useWSStore.getState().remoteUrl).toBe(NEW_URL);
	});

	// Nothing else shows the remote URL can't be followed: the socket is up,
	// so no banner appears and nothing subscribes again on its own.
	it("keeps the URL when the subscribe fails, says why, and retries", async () => {
		remoteUrlSubscribe.mockRejectedValueOnce(new Error("relay gone"));
		vi.spyOn(console, "error").mockImplementation(() => {});
		renderHook(() => useRemoteUrlSubscription(true));

		await waitFor(() =>
			expect(useWSStore.getState().remoteUrlRead).toEqual({
				kind: "failed",
				error: "relay gone",
			}),
		);
		expect(useWSStore.getState().remoteUrl).toBe(AUTH_URL);

		let release: (value: unknown) => void = () => {};
		remoteUrlSubscribe.mockReturnValueOnce(
			new Promise((resolve) => {
				release = resolve;
			}),
		);
		act(() => useWSStore.getState().retryRemoteUrl?.());
		expect(useWSStore.getState().remoteUrlRead).toEqual({ kind: "reading" });

		await act(async () => release({ id: "sub-2", initial: NEW_URL }));
		expect(useWSStore.getState().remoteUrlRead).toEqual({ kind: "following" });
		expect(useWSStore.getState().remoteUrl).toBe(NEW_URL);
	});

	// The next sign-in subscribes again; an old failure must not greet it.
	it("forgets a failure when the subscription is torn down", async () => {
		remoteUrlSubscribe.mockRejectedValueOnce(new Error("relay gone"));
		vi.spyOn(console, "error").mockImplementation(() => {});
		const { rerender } = renderHook(
			({ enabled }) => useRemoteUrlSubscription(enabled),
			{ initialProps: { enabled: true } },
		);
		await waitFor(() =>
			expect(useWSStore.getState().remoteUrlRead.kind).toBe("failed"),
		);

		rerender({ enabled: false });

		expect(useWSStore.getState().remoteUrlRead).toEqual({ kind: "following" });
		expect(useWSStore.getState().remoteUrl).toBe(AUTH_URL);
	});
});
