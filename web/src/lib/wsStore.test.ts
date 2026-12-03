import {
	type AuthCredential,
	LIVENESS_IDLE_MS,
	LIVENESS_SILENCE_MS,
	UPDATE_BUDGET_MS,
	UPDATE_RPC_TIMEOUT_MS,
} from "@pockode/shared";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TYPE_CHANGE_DIFF } from "../test/gitFixtures";
import { authActions, useAuthStore } from "./authStore";
import { worktreeActions } from "./worktreeStore";
import {
	AGENT_START_RPC_TIMEOUT_MS,
	CLOUD_UNLINK_RPC_TIMEOUT_MS,
	COMMIT_DRAFT_RPC_TIMEOUT_MS,
	isRPCTimeout,
	RPC_TIMEOUT_MS,
	reconnectWebSocket,
	resetWSStore,
	useWSStore,
	wsActions,
} from "./wsStore";

// Mock config module
vi.mock("../utils/config", () => ({
	getWebSocketUrl: vi.fn(() => "ws://localhost/ws"),
}));

const TEST_PASSWORD: AuthCredential = {
	kind: "password",
	value: "test-password",
};
const TEST_SESSION_TOKEN = "test-session-token";

// Mirrors RECONNECT_MAX_DELAY_MS in wsStore; not exported, since the ceiling is
// an implementation detail everywhere except here.
const RECONNECT_MAX_DELAY = 30000;

// Track created WebSocket instances
let mockWsInstances: MockWebSocket[] = [];
let currentMockWs: MockWebSocket | null = null;

// Mock WebSocket as a proper class
class MockWebSocket {
	static OPEN = 1;
	static CLOSED = 3;
	static CONNECTING = 0;
	static CLOSING = 2;

	url: string;
	readyState: number = MockWebSocket.CONNECTING;
	onopen: (() => void) | null = null;
	onclose: (() => void) | null = null;
	onerror: (() => void) | null = null;
	onmessage: ((event: { data: string }) => void) | null = null;

	// Methods whose replies the test releases by hand, so that a request can be
	// left in flight while the app sends the next one.
	deferredMethods = new Set<string>();
	// Every deferred request ever sent, in order. Entries are kept after being
	// released, so the list doubles as the record of what was asked for.
	deferred: Array<{
		id: number;
		method: string;
		params: Record<string, string>;
	}> = [];

	send = vi.fn((data: string) => {
		// Auto-respond to JSON-RPC requests with success (synchronous for testing)
		const parsed = JSON.parse(data);
		if (parsed.id !== undefined && this.deferredMethods.has(parsed.method)) {
			this.deferred.push(parsed);
			return;
		}
		if (parsed.id !== undefined) {
			// It's a request, send a response synchronously via queueMicrotask
			queueMicrotask(() => {
				let result: Record<string, unknown> = {};
				if (parsed.method === "auth") {
					result = { version: "test", session_token: TEST_SESSION_TOKEN };
				} else if (parsed.method === "chat.messages.subscribe") {
					result = {
						id: "sub-1",
						history: [],
						turn: { phase: "idle", open: false, since: "" },
					};
				}
				this.simulateMessage({
					jsonrpc: "2.0",
					id: parsed.id,
					result,
				});
			});
		}
	});
	close = vi.fn(() => {
		this.readyState = MockWebSocket.CLOSED;
		this.onclose?.();
	});

	constructor(url: string) {
		this.url = url;
		mockWsInstances.push(this);
		currentMockWs = this;
	}

	// Test helpers
	simulateOpen() {
		this.readyState = MockWebSocket.OPEN;
		this.onopen?.();
	}
	// A browser delivers nothing once close() has been called.
	simulateMessage(data: unknown) {
		if (this.readyState !== MockWebSocket.OPEN) return;
		this.onmessage?.({ data: JSON.stringify(data) });
	}
	simulateError() {
		this.onerror?.();
	}
	simulateClose() {
		this.readyState = MockWebSocket.CLOSED;
		this.onclose?.();
	}
	// The socket is up but nothing ever answers: what a browser sees when the
	// cloud accepts its connection while the relay tunnel behind it is dead.
	mockNoResponse() {
		this.send = vi.fn();
	}
	// The server is alive but working on what it was asked: it answers the
	// liveness probe, which it handles beside any long request, and nothing else.
	mockBusy() {
		const send = this.send;
		this.send = vi.fn((data: string) => {
			if (JSON.parse(data).method === "ping") send(data);
		});
	}
	// close() is not instant in a browser: it starts a handshake, and against a
	// dead relay onclose lands seconds later. The default mock fires it
	// synchronously, which hides every bug that needs a socket to outlive its
	// own close() call.
	mockSlowClose() {
		this.close = vi.fn(() => {
			this.readyState = MockWebSocket.CLOSING;
		});
	}
	finishClose() {
		this.readyState = MockWebSocket.CLOSED;
		this.onclose?.();
	}
	deferMethod(method: string) {
		this.deferredMethods.add(method);
	}
	releaseDeferred(index: number, result: Record<string, unknown>) {
		this.simulateMessage({
			jsonrpc: "2.0",
			id: this.deferred[index].id,
			result,
		});
	}
	mockAuthFailure(
		reason = "invalid_password",
		extra: Record<string, unknown> = {},
	) {
		this.send = vi.fn((data: string) => {
			const parsed = JSON.parse(data);
			if (parsed.id !== undefined && parsed.method === "auth") {
				queueMicrotask(() => {
					this.simulateMessage({
						jsonrpc: "2.0",
						id: parsed.id,
						error: {
							code: -32600,
							message: "refused",
							data: { reason, ...extra },
						},
					});
				});
			}
		});
	}
	simulateNotification(method: string, params: unknown) {
		this.simulateMessage({
			jsonrpc: "2.0",
			method,
			params,
		});
	}
}

const OriginalWebSocket = globalThis.WebSocket;

beforeEach(() => {
	vi.useFakeTimers();
	mockWsInstances = [];
	currentMockWs = null;
	globalThis.WebSocket = MockWebSocket as unknown as typeof WebSocket;
});

afterEach(async () => {
	// A case can end with an auth reply already delivered but the continuation
	// that acts on it still queued; settle it first, or it lands after the
	// reset below and connects the next case's store.
	await vi.advanceTimersByTimeAsync(0);
	resetWSStore();
	// The store under test now writes the session token it is handed straight
	// into authStore, which is module state and outlives one case.
	authActions.logout();

	vi.restoreAllMocks();

	vi.useRealTimers();
	globalThis.WebSocket = OriginalWebSocket;
});

// What vi.runAllTimersAsync() would do, had a connected store not always got a
// timer armed: the liveness check probes an idle connection for as long as it
// is up, so "every timer" never runs out. This runs everything due within the
// longest wait the store arms, a reconnect backoff at its ceiling with jitter.
async function runTimers() {
	await vi.advanceTimersByTimeAsync(RECONNECT_MAX_DELAY * 1.2);
}

function getMockWs() {
	return currentMockWs;
}

function setVisibility(state: "visible" | "hidden") {
	Object.defineProperty(document, "visibilityState", {
		value: state,
		configurable: true,
	});
}

function fireRecoveryEvents() {
	window.dispatchEvent(new Event("online"));
	setVisibility("visible");
	document.dispatchEvent(new Event("visibilitychange"));
}

async function connectAndAuth(credential: AuthCredential = TEST_PASSWORD) {
	wsActions.connect(credential);
	getMockWs()?.simulateOpen();
	await runTimers();
	expect(useWSStore.getState().status).toBe("connected");
}

describe("wsStore", () => {
	describe("connect", () => {
		it("sets status to connecting then connected after auth", async () => {
			const statusChanges: string[] = [];

			useWSStore.subscribe((state) => {
				statusChanges.push(state.status);
			});

			wsActions.connect(TEST_PASSWORD);
			expect(statusChanges).toContain("connecting");

			getMockWs()?.simulateOpen();
			// After open, auth is sent and should auto-respond
			await runTimers();
			expect(useWSStore.getState().status).toBe("connected");
		});

		it("sends auth RPC request on open", () => {
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.simulateOpen();

			expect(getMockWs()?.send).toHaveBeenCalled();
			const ws = getMockWs();
			const sentData = JSON.parse(ws?.send.mock.calls[0][0] ?? "{}");
			expect(sentData.jsonrpc).toBe("2.0");
			expect(sentData.method).toBe("auth");
			expect(sentData.params).toEqual({ password: TEST_PASSWORD.value });
		});

		it("sets status to auth_failed on auth failure", async () => {
			wsActions.connect(TEST_PASSWORD);
			const ws = getMockWs();
			ws?.mockAuthFailure();
			ws?.simulateOpen();

			await runTimers();
			expect(useWSStore.getState().status).toBe("auth_failed");
		});

		// The password is meant to leave the browser once and never be needed
		// again; a reconnect that still reached for it would be the whole point of
		// the exchange undone.
		it("swaps the password for the session token it is given", async () => {
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.simulateOpen();
			await runTimers();

			expect(useAuthStore.getState()).toMatchObject({
				sessionToken: TEST_SESSION_TOKEN,
				password: null,
			});

			getMockWs()?.simulateClose();
			await runTimers();
			const reconnected = getMockWs();
			reconnected?.simulateOpen();

			const frame = JSON.parse(reconnected?.send.mock.calls[0][0] ?? "{}");
			expect(frame.params).toEqual({ session_token: TEST_SESSION_TOKEN });
		});

		// Opening a port preview needs no connection, so the header's entry must
		// not vanish and come back with every reconnect.
		it("keeps the relay address through a disconnect", async () => {
			const remoteUrl = "https://abc123.cloud.pockode.com";
			wsActions.connect(TEST_PASSWORD);
			const ws = getMockWs() as MockWebSocket;
			ws.deferMethod("auth");
			ws.simulateOpen();
			ws.releaseDeferred(0, { version: "test", remote_url: remoteUrl });
			await vi.advanceTimersByTimeAsync(0);
			expect(useWSStore.getState().remoteUrl).toBe(remoteUrl);

			ws.simulateClose();
			await vi.advanceTimersByTimeAsync(0);

			expect(useWSStore.getState().status).toBe("reconnecting");
			expect(useWSStore.getState().remoteUrl).toBe(remoteUrl);
		});

		// Nothing the user did is wrong, so this must not land on the terminal
		// "auth_failed" screen the way a bad password does.
		it("drops an expired session quietly rather than failing auth", async () => {
			authActions.rememberSession("stale-session");

			wsActions.connect({ kind: "session_token", value: "stale-session" });
			const ws = getMockWs();
			ws?.mockAuthFailure("session_expired");
			ws?.simulateOpen();
			await runTimers();

			expect(useAuthStore.getState().sessionToken).toBeNull();
			expect(useWSStore.getState().status).toBe("disconnected");
		});

		describe("with a login ticket", () => {
			function connectWithTicket(sessionToken?: string) {
				if (sessionToken) authActions.rememberSession(sessionToken);
				authActions.holdLoginTicket("the-ticket");
				const credential = authActions.getCredential();
				if (!credential) throw new Error("no credential");
				wsActions.connect(credential);
				return getMockWs() as MockWebSocket;
			}

			function authFrames() {
				return mockWsInstances.flatMap((ws) =>
					ws.send.mock.calls
						.map(([data]) => JSON.parse(data))
						.filter((frame) => frame.method === "auth")
						.map((frame) => frame.params),
				);
			}

			// The server spends the ticket and keeps a live session, so trying
			// the session first would only cost a round trip.
			it("sends it once, beside the stored session", async () => {
				const ws = connectWithTicket("stored-session");
				ws.simulateOpen();
				await runTimers();
				expect(useWSStore.getState().status).toBe("connected");

				ws.simulateClose();
				await runTimers();
				getMockWs()?.simulateOpen();
				await runTimers();

				expect(authFrames()).toEqual([
					{ login_ticket: "the-ticket", session_token: "stored-session" },
					{ session_token: TEST_SESSION_TOKEN },
				]);
				expect(authActions.getCredential()).toEqual({
					kind: "session_token",
					value: TEST_SESSION_TOKEN,
				});
			});

			it("keeps the session a ticket alone was exchanged for", async () => {
				connectWithTicket().simulateOpen();
				await runTimers();

				expect(authFrames()).toEqual([{ login_ticket: "the-ticket" }]);
				expect(localStorage.getItem("auth_session_token")).toBe(
					TEST_SESSION_TOKEN,
				);
			});

			// The ticket expired before the tab got to use it: the user did
			// nothing wrong, so no "wrong password" screen.
			it("falls back to the password screen quietly when refused", async () => {
				const ws = connectWithTicket("dead-session");
				ws.mockAuthFailure("invalid_ticket");
				ws.simulateOpen();
				await runTimers();

				expect(useWSStore.getState().status).toBe("disconnected");
				expect(authActions.getCredential()).toBeNull();
				expect(mockWsInstances).toHaveLength(1);
			});

			// The refused attempt spent the ticket, so the retry against main
			// has only the session that came with it.
			it("does not resend it on the worktree retry", async () => {
				worktreeActions.setCurrent("gone");
				try {
					const ws = connectWithTicket("stored-session");
					ws.mockAuthFailure("worktree_not_found");
					ws.simulateOpen();
					await runTimers();
					getMockWs()?.simulateOpen();
					await runTimers();

					expect(authFrames()).toEqual([
						{
							login_ticket: "the-ticket",
							session_token: "stored-session",
							worktree: "gone",
						},
						{ session_token: "stored-session" },
					]);
				} finally {
					worktreeActions.reset();
				}
			});
		});

		// Every password is refused until the wait is over, so retrying on our
		// own would only spend attempts that cannot succeed; the user is told
		// when to try again instead.
		it("fails auth with the server's retry time when rate limited", async () => {
			vi.setSystemTime(1_000_000);

			wsActions.connect(TEST_PASSWORD);
			const ws = getMockWs();
			ws?.mockAuthFailure("rate_limited", { retry_after_ms: 4000 });
			ws?.simulateOpen();
			await runTimers();

			expect(useWSStore.getState().status).toBe("auth_failed");
			expect(useWSStore.getState().authRetryAt).toBe(1_004_000);
			expect(mockWsInstances.length).toBe(1);
		});

		// The password screen reads a retry time as "rate limited", so one left
		// over from an earlier refusal would hide that this password was wrong.
		it("drops the retry time when a later refusal is a wrong password", async () => {
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.mockAuthFailure("rate_limited", { retry_after_ms: 4000 });
			getMockWs()?.simulateOpen();
			await runTimers();

			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.mockAuthFailure("invalid_password");
			getMockWs()?.simulateOpen();
			await runTimers();

			expect(useWSStore.getState().status).toBe("auth_failed");
			expect(useWSStore.getState().authRetryAt).toBeNull();
		});

		// The two halves of one rule: a refusal that names the worktree is retried
		// against main, and a refusal that names the credential is not — retrying
		// the latter would throw away the worktree the user was in and fail again
		// anyway. The pair is here because the retry is triggered by a positive
		// match on the reason, and nothing else in the file would notice if that
		// match started answering the wrong cases.
		it.each([
			{ reason: "worktree_not_found", retries: true },
			{ reason: "invalid_password", retries: false },
		])("retries against main only for $reason", async ({ reason, retries }) => {
			worktreeActions.setCurrent("gone");

			try {
				wsActions.connect(TEST_PASSWORD);
				const ws = getMockWs();
				ws?.mockAuthFailure(reason);
				ws?.simulateOpen();
				await runTimers();

				expect(mockWsInstances.length).toBe(retries ? 2 : 1);
			} finally {
				worktreeActions.reset();
			}
		});

		it("cancels the worktree retry on disconnect()", async () => {
			worktreeActions.setCurrent("gone");

			try {
				wsActions.connect(TEST_PASSWORD);
				const ws = getMockWs();
				ws?.mockAuthFailure("worktree_not_found");
				ws?.simulateOpen();
				// Let the refusal land and arm the retry, without firing it.
				await vi.advanceTimersByTimeAsync(0);

				wsActions.disconnect();
				await runTimers();

				expect(mockWsInstances.length).toBe(1);
			} finally {
				worktreeActions.reset();
			}
		});

		it("sets status to error when the credential is empty", () => {
			wsActions.connect({ kind: "password", value: "" });

			expect(useWSStore.getState().status).toBe("error");
		});

		it("ignores connect() when already connecting", () => {
			wsActions.connect(TEST_PASSWORD);
			const firstWs = getMockWs();

			wsActions.connect(TEST_PASSWORD);
			// Should not create a new WebSocket
			expect(mockWsInstances.length).toBe(1);
			expect(firstWs?.close).not.toHaveBeenCalled();
		});

		it("ignores connect() when already connected", async () => {
			await connectAndAuth();
			const connectedWs = getMockWs();

			wsActions.connect(TEST_PASSWORD);

			// Should not create a new WebSocket
			expect(mockWsInstances.length).toBe(1);
			expect(connectedWs?.close).not.toHaveBeenCalled();
		});

		it("ignores connect() when in error state", () => {
			// Force error state by calling connect with empty token
			wsActions.connect({ kind: "password", value: "" });
			expect(useWSStore.getState().status).toBe("error");

			// Attempting to connect should be ignored
			wsActions.connect(TEST_PASSWORD);
			expect(useWSStore.getState().status).toBe("error");
			expect(mockWsInstances.length).toBe(0);
		});

		it("resets reconnect attempts on successful connection", async () => {
			// First connection closes
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.simulateOpen();
			await runTimers();
			getMockWs()?.simulateClose();

			// Auto-reconnect triggers (uses stored token)
			vi.advanceTimersByTime(3000);
			getMockWs()?.simulateOpen();
			await runTimers();

			// Should have reset attempts - can reconnect again if needed
			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(3000);
			expect(mockWsInstances.length).toBe(3);
		});
	});

	describe("disconnect", () => {
		it("closes WebSocket and sets status to disconnected", async () => {
			await connectAndAuth();
			const ws = getMockWs();

			wsActions.disconnect();

			expect(ws?.close).toHaveBeenCalled();
			expect(useWSStore.getState().status).toBe("disconnected");
		});

		it("cancels pending reconnect", async () => {
			await connectAndAuth();
			getMockWs()?.simulateClose();

			// Reconnect scheduled but not yet executed
			wsActions.disconnect();
			vi.advanceTimersByTime(3000);

			// Should not have reconnected
			expect(mockWsInstances.length).toBe(1);
		});

		it("cancels the reconnect a failed worktree switch arms", async () => {
			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("no socket");
			ws.deferMethod("worktree.switch");

			try {
				worktreeActions.setCurrent("b");
				await vi.advanceTimersByTimeAsync(0);
				ws.simulateMessage({
					jsonrpc: "2.0",
					id: ws.deferred[0].id,
					error: { code: -32603, message: "switch failed" },
				});
				await vi.advanceTimersByTimeAsync(0);
				// The failure landed and the fallback reconnect is under way.
				expect(ws.close).toHaveBeenCalled();

				wsActions.disconnect();
				await runTimers();

				expect(mockWsInstances.length).toBe(1);
			} finally {
				worktreeActions.reset();
			}
		});

		it("does not retry a refused credential when a switch sent mid-auth fails", async () => {
			wsActions.connect(TEST_PASSWORD);
			const ws = getMockWs();
			if (!ws) throw new Error("no socket");
			// Leaves worktree.switch unanswered until the refused socket closes.
			ws.mockAuthFailure();
			ws.simulateOpen();

			try {
				worktreeActions.setCurrent("b");
				await runTimers();

				expect(useWSStore.getState().status).toBe("auth_failed");
				expect(mockWsInstances.length).toBe(1);
			} finally {
				worktreeActions.reset();
			}
		});

		it("leaves the replacement alone when a switch dies with the socket it replaced", async () => {
			await connectAndAuth();
			getMockWs()?.simulateClose();
			await vi.runOnlyPendingTimersAsync();
			const midAuth = getMockWs();
			if (!midAuth) throw new Error("no socket");
			midAuth.deferMethod("auth");
			midAuth.deferMethod("worktree.switch");
			midAuth.simulateOpen();

			try {
				worktreeActions.setCurrent("b");
				await vi.advanceTimersByTimeAsync(0);
				wsActions.retryNow();
				const replacement = getMockWs();
				await runTimers();

				expect(replacement).not.toBe(midAuth);
				expect(replacement?.close).not.toHaveBeenCalled();
				expect(mockWsInstances.length).toBe(3);
			} finally {
				worktreeActions.reset();
			}
		});
	});

	describe("RPC methods", () => {
		it("sendMessage sends RPC request", async () => {
			await connectAndAuth();
			getMockWs()?.send.mockClear();

			await wsActions.sendMessage("test-session", "m-1", "hello");

			expect(getMockWs()?.send).toHaveBeenCalled();
			const ws = getMockWs();
			const sentData = JSON.parse(ws?.send.mock.calls[0][0] ?? "{}");
			expect(sentData.method).toBe("chat.message");
			expect(sentData.params).toEqual({
				session_id: "test-session",
				message_id: "m-1",
				content: "hello",
			});
		});

		it("throws when not connected", async () => {
			await expect(
				wsActions.sendMessage("test", "m-1", "hello"),
			).rejects.toThrow("Not connected");
		});
	});

	// docs/restart-ui.md, "While it restarts": the page remembers a restart it
	// asked for until the next connection says what came back.
	describe("restartServer", () => {
		async function requestRestart() {
			await connectAndAuth();
			const ws = getMockWs();
			ws?.deferMethod("server.restart");
			const pending = wsActions.restartServer();
			await vi.advanceTimersByTimeAsync(0);
			return { ws, pending };
		}

		function refuse(ws: MockWebSocket | null, reason: string, message: string) {
			const request = ws?.deferred[0];
			ws?.simulateMessage({
				jsonrpc: "2.0",
				id: request?.id,
				error: { code: -32011, message, data: { reason } },
			});
		}

		it("remembers the accepted restart until the next connection", async () => {
			const { ws, pending } = await requestRestart();
			ws?.releaseDeferred(0, {});
			await pending;
			expect(useWSStore.getState().restartRequestedAt).not.toBeNull();

			// The server closes with 1012 after its reply; the reconnect is ordinary.
			ws?.simulateClose();
			expect(useWSStore.getState().status).toBe("reconnecting");
			expect(useWSStore.getState().restartRequestedAt).not.toBeNull();

			await vi.advanceTimersByTimeAsync(RECONNECT_MAX_DELAY);
			getMockWs()?.simulateOpen();
			await vi.advanceTimersByTimeAsync(0);
			expect(useWSStore.getState().status).toBe("connected");
			expect(useWSStore.getState().restartRequestedAt).toBeNull();
		});

		it("rejects a refusal with the server's message and remembers nothing", async () => {
			const { ws, pending } = await requestRestart();
			const rejection = expect(pending).rejects.toThrow(
				"The installed pockode at /x didn't run",
			);
			refuse(ws, "not_runnable", "The installed pockode at /x didn't run");
			await rejection;
			expect(useWSStore.getState().restartRequestedAt).toBeNull();
		});

		it("waits on a restart already under way as if it had asked", async () => {
			const { ws, pending } = await requestRestart();
			refuse(ws, "already_restarting", "Pockode is already restarting.");
			await pending;
			expect(useWSStore.getState().restartRequestedAt).not.toBeNull();
		});

		it("forgets a restart whose page logged out while it was out", async () => {
			const { pending } = await requestRestart();
			wsActions.disconnect();
			await pending;
			expect(useWSStore.getState().restartRequestedAt).toBeNull();
		});

		// Through the relay the reply may not arrive before the tunnel goes; the
		// reconnect's version decides, not a failure shown for a restart that ran.
		it("waits for the reconnect when the connection drops before the reply", async () => {
			const { ws, pending } = await requestRestart();
			ws?.simulateClose();
			await pending;
			expect(useWSStore.getState().restartRequestedAt).not.toBeNull();
		});
	});

	// docs/self-update-ui.md, "Installing, and after": the install is a request
	// in flight, so the store holds it and sends the restart that follows it.
	describe("updateServer", () => {
		const candidate = {
			channel: "latest" as const,
			version: "0.25.0",
			notes_url: "https://github.com/sijiaoh/pockode/releases/tag/v0.25.0",
		};

		async function requestUpdate() {
			await connectAndAuth();
			const ws = getMockWs();
			ws?.deferMethod("server.update");
			ws?.deferMethod("server.restart");
			const pending = wsActions.updateServer(candidate);
			await vi.advanceTimersByTimeAsync(0);
			return { ws, pending };
		}

		function methods(ws: MockWebSocket | null) {
			return ws?.deferred.map((r) => r.method);
		}

		function fail(ws: MockWebSocket | null, reason: string, message: string) {
			ws?.simulateMessage({
				jsonrpc: "2.0",
				id: ws?.deferred[0].id,
				error: { code: -32012, message, data: { reason } },
			});
		}

		it("installs, then restarts once with no second question", async () => {
			const { ws, pending } = await requestUpdate();
			expect(useWSStore.getState().serverUpdate).toMatchObject({
				phase: "installing",
				candidate,
			});
			expect(ws?.deferred[0].params).toEqual({ version: "0.25.0" });

			ws?.releaseDeferred(0, {});
			await vi.advanceTimersByTimeAsync(0);
			expect(methods(ws)).toEqual(["server.update", "server.restart"]);
			ws?.releaseDeferred(1, {});
			await pending;

			expect(useWSStore.getState().serverUpdate).toBeNull();
			expect(useWSStore.getState().restartRequestedAt).not.toBeNull();
		});

		it("waits out the install's budget, then gives up without restarting", async () => {
			const { ws, pending } = await requestUpdate();
			await vi.advanceTimersByTimeAsync(UPDATE_BUDGET_MS);
			expect(useWSStore.getState().serverUpdate?.phase).toBe("installing");

			await vi.advanceTimersByTimeAsync(
				UPDATE_RPC_TIMEOUT_MS - UPDATE_BUDGET_MS,
			);
			await pending;
			expect(useWSStore.getState().serverUpdate).toMatchObject({
				phase: "lost",
				cause: "timeout",
			});
			expect(methods(ws)).toEqual(["server.update"]);
		});

		it("gives the check longer than the ordinary timeout", async () => {
			await connectAndAuth();
			getMockWs()?.deferMethod("server.update_check");
			const check = wsActions.serverUpdateCheck({});
			let settled = false;
			check.then(
				() => {
					settled = true;
				},
				() => {
					settled = true;
				},
			);
			await vi.advanceTimersByTimeAsync(RPC_TIMEOUT_MS + 5_000);
			expect(settled).toBe(false);
			getMockWs()?.releaseDeferred(0, { candidates: [] });
			await expect(check).resolves.toEqual({ candidates: [] });
		});

		it("remembers a failure, and restarts nothing", async () => {
			const { ws, pending } = await requestUpdate();
			fail(ws, "checksum_mismatch", "pockode-linux-amd64 does not match");
			await pending;

			expect(useWSStore.getState().serverUpdate).toMatchObject({
				phase: "failed",
				reason: "checksum_mismatch",
				message: "pockode-linux-amd64 does not match",
			});
			expect(methods(ws)).toEqual(["server.update"]);
			expect(useWSStore.getState().restartRequestedAt).toBeNull();
		});

		it("keeps the message of a failure no reason describes", async () => {
			const { ws, pending } = await requestUpdate();
			fail(ws, "", "something new");
			await pending;
			expect(useWSStore.getState().serverUpdate).toMatchObject({
				phase: "failed",
				reason: null,
				message: "something new",
			});
		});

		// The install runs on; a restart nobody is watching is not sent blind.
		it("never restarts after a connection lost during the install", async () => {
			const { ws, pending } = await requestUpdate();
			ws?.simulateClose();
			await pending;
			expect(useWSStore.getState().serverUpdate).toMatchObject({
				phase: "lost",
				cause: "connection",
			});

			await vi.advanceTimersByTimeAsync(RECONNECT_MAX_DELAY);
			const next = getMockWs();
			next?.simulateOpen();
			await vi.advanceTimersByTimeAsync(0);
			expect(useWSStore.getState().status).toBe("connected");

			const sent = next?.send.mock.calls.map(
				([data]) => JSON.parse(data as string).method,
			);
			expect(sent).not.toContain("server.restart");
			expect(useWSStore.getState().serverUpdate?.phase).toBe("lost");
		});

		it("says the file was installed when the restart is refused", async () => {
			const { ws, pending } = await requestUpdate();
			ws?.releaseDeferred(0, {});
			await vi.advanceTimersByTimeAsync(0);
			ws?.simulateMessage({
				jsonrpc: "2.0",
				id: ws?.deferred[1].id,
				error: {
					code: -32011,
					message: "Pockode is shutting down.",
					data: { reason: "shutting_down" },
				},
			});
			await pending;

			expect(useWSStore.getState().serverUpdate).toMatchObject({
				phase: "restart_refused",
				message: "Pockode is shutting down.",
			});
			expect(useWSStore.getState().restartRequestedAt).toBeNull();
		});

		it("forgets an install whose page logged out while it was out", async () => {
			const { ws, pending } = await requestUpdate();
			wsActions.disconnect();
			ws?.releaseDeferred(0, {});
			await pending;
			expect(useWSStore.getState().serverUpdate).toBeNull();
		});

		it("ignores a second press while one is out", async () => {
			const { ws } = await requestUpdate();
			void wsActions.updateServer({ ...candidate, version: "0.26.0" });
			await vi.advanceTimersByTimeAsync(0);
			expect(methods(ws)).toEqual(["server.update"]);
		});
	});

	// The monitor's own rules are in src/test/connectionLiveness.test.ts; these
	// hold what the store does with its verdict.
	describe("liveness", () => {
		const UNTIL_DEAD = LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS;

		it("replaces a connection that stops answering", async () => {
			await connectAndAuth();
			const dead = getMockWs();
			dead?.mockSlowClose();
			dead?.mockNoResponse();
			// Its own timeout is longer than the wait for death, so only letting go
			// of the socket can fail it in time.
			expect(AGENT_START_RPC_TIMEOUT_MS).toBeGreaterThan(UNTIL_DEAD);
			const pending = wsActions.startWork("work-1").catch((error) => error);

			await vi.advanceTimersByTimeAsync(UNTIL_DEAD);

			// Let go of rather than waited on: closing a dead socket drags on.
			expect(dead?.close).toHaveBeenCalled();
			const failure = await pending;
			expect(failure).toBeInstanceOf(Error);
			expect(isRPCTimeout(failure)).toBe(false);
			expect(useWSStore.getState().status).toBe("reconnecting");
			await vi.advanceTimersByTimeAsync(100);
			expect(getMockWs()).not.toBe(dead);
			getMockWs()?.simulateOpen();
			await vi.advanceTimersByTimeAsync(0);
			expect(useWSStore.getState().status).toBe("connected");
		});

		// The attempt made while still offline fails into the backoff; coming
		// back online cuts that short.
		it("replaces the connection when the browser goes offline", async () => {
			await connectAndAuth();
			const dropped = getMockWs();

			window.dispatchEvent(new Event("offline"));

			expect(dropped?.close).toHaveBeenCalled();
			expect(useWSStore.getState().status).toBe("reconnecting");
			await vi.advanceTimersByTimeAsync(100);
			const offlineAttempt = getMockWs();
			expect(offlineAttempt).not.toBe(dropped);
			offlineAttempt?.simulateClose();

			window.dispatchEvent(new Event("online"));
			expect(getMockWs()).not.toBe(offlineAttempt);
			getMockWs()?.simulateOpen();
			await vi.advanceTimersByTimeAsync(0);
			expect(useWSStore.getState().status).toBe("connected");
		});

		// A server from before `ping` answers it with "method not found".
		it("takes an error reply to the probe as an answer", async () => {
			await connectAndAuth();
			const socket = getMockWs();
			socket?.deferMethod("ping");

			await vi.advanceTimersByTimeAsync(LIVENESS_IDLE_MS);
			const probe = socket?.deferred.find((r) => r.method === "ping");
			expect(probe).toBeDefined();
			socket?.simulateMessage({
				jsonrpc: "2.0",
				id: probe?.id,
				error: { code: -32601, message: "method not found" },
			});
			await vi.advanceTimersByTimeAsync(LIVENESS_SILENCE_MS);

			expect(getMockWs()).toBe(socket);
			expect(useWSStore.getState().status).toBe("connected");
		});
	});

	describe("unanswered requests", () => {
		it("fails them as soon as the socket closes", async () => {
			await connectAndAuth();
			getMockWs()?.mockNoResponse();

			const pending = wsActions.getFile("big.png");
			const rejection = expect(pending).rejects.toThrow("Connection lost");
			// The agent-start requests wait on their own, much longer clock, so they
			// have the most to lose from being left to time out — and they only escape
			// that because they share the underlying client whose pending requests are
			// rejected here.
			const pendingSend = wsActions.sendMessage("session-1", "m-1", "hello");
			const sendRejection =
				expect(pendingSend).rejects.toThrow("Connection lost");
			const pendingStart = wsActions.startWork("work-1");
			const startRejection =
				expect(pendingStart).rejects.toThrow("Connection lost");

			// Their answer could only have come down this socket, so waiting out the
			// timeout would just be a slower way of failing.
			getMockWs()?.simulateClose();
			await rejection;
			await sendRejection;
			await startRejection;
		});

		it("marks a request the client gave up on as a timeout", async () => {
			await connectAndAuth();
			getMockWs()?.mockNoResponse();

			const caught = wsActions.getFile("big.png").catch((error) => error);
			await vi.advanceTimersByTimeAsync(RPC_TIMEOUT_MS);

			// Callers use this to tell "we stopped waiting" — where the server may
			// still be working and a retry would duplicate it — from a real failure.
			expect(isRPCTimeout(await caught)).toBe(true);
		});

		it("waits longer on agent-starting requests than on other requests", async () => {
			await connectAndAuth();
			getMockWs()?.mockBusy();

			const otherRequest = wsActions.getFile("big.png").catch((error) => error);
			const agentStarters = [
				wsActions.sendMessage("session-1", "m-1", "hello"),
				wsActions.startWork("work-1"),
			].map((pending) => {
				const settled = { done: false };
				const caught = pending.catch((error) => error);
				void caught.then(() => {
					settled.done = true;
				});
				return { caught, settled };
			});

			await vi.advanceTimersByTimeAsync(RPC_TIMEOUT_MS);
			expect(isRPCTimeout(await otherRequest)).toBe(true);
			// An agent CLI starts on these requests' path, and the server spends its
			// whole start budget on that before answering. Giving up here would throw
			// away the reply that says which startup step stalled.
			for (const { settled } of agentStarters) {
				expect(settled.done).toBe(false);
			}

			await vi.advanceTimersByTimeAsync(
				AGENT_START_RPC_TIMEOUT_MS - RPC_TIMEOUT_MS,
			);
			for (const { caught } of agentStarters) {
				expect(isRPCTimeout(await caught)).toBe(true);
			}
		});

		// The server answers a draft only once the CLI has, for up to 90s, and
		// gives up with a `timeout` of its own. Stop waiting first and that
		// answer is thrown away while the paid run goes on.
		it("waits out the server's own draft deadline on a commit draft", async () => {
			await connectAndAuth();
			getMockWs()?.mockBusy();

			const settled = { done: false };
			const caught = wsActions
				.draftCommitMessage({
					draftId: "d1",
					agentType: "claude",
					model: "",
					effort: "",
					amend: false,
				})
				.catch((error) => error)
				.finally(() => {
					settled.done = true;
				});

			await vi.advanceTimersByTimeAsync(90000);
			expect(settled.done).toBe(false);

			await vi.advanceTimersByTimeAsync(COMMIT_DRAFT_RPC_TIMEOUT_MS - 90000);
			expect(isRPCTimeout(await caught)).toBe(true);
		});

		// An unlink may wait for an approved flow to save before it revokes, each
		// bounded by the cloud client's 30s. Giving up at the default reports a
		// failure the server is about to turn into success.
		it("waits longer on an unlink than on other requests", async () => {
			await connectAndAuth();
			getMockWs()?.mockBusy();

			const settled = { done: false };
			const caught = wsActions
				.cloudLinkUnlink()
				.catch((error) => error)
				.finally(() => {
					settled.done = true;
				});

			await vi.advanceTimersByTimeAsync(RPC_TIMEOUT_MS);
			expect(settled.done).toBe(false);

			await vi.advanceTimersByTimeAsync(
				CLOUD_UNLINK_RPC_TIMEOUT_MS - RPC_TIMEOUT_MS,
			);
			expect(isRPCTimeout(await caught)).toBe(true);
		});
	});

	describe("notification handling", () => {
		it("handles invalid JSON gracefully", async () => {
			await connectAndAuth();

			// Send raw invalid JSON - should not throw
			getMockWs()?.onmessage?.({ data: "not json" });
		});
	});

	describe("subscriptions", () => {
		it("unsubscribe removes listener", async () => {
			const listener = vi.fn();

			const unsubscribe = useWSStore.subscribe(listener);
			wsActions.connect(TEST_PASSWORD);
			expect(listener).toHaveBeenCalled();

			listener.mockClear();
			unsubscribe();

			getMockWs()?.simulateOpen();
			await runTimers();
			expect(listener).not.toHaveBeenCalled();
		});

		it("multiple listeners all receive updates", () => {
			const listener1 = vi.fn();
			const listener2 = vi.fn();

			useWSStore.subscribe(listener1);
			useWSStore.subscribe(listener2);

			wsActions.connect(TEST_PASSWORD);

			expect(listener1).toHaveBeenCalled();
			expect(listener2).toHaveBeenCalled();
		});
	});

	// The server registers a subscription before it reads the snapshot it replies
	// with, so it can notify while the reply is still in flight. The subscription
	// id travels in the request for exactly this reason: the callback is in place
	// before anything can be sent back.
	describe("client-chosen subscription ids", () => {
		const sessionDetail = { id: "s1", title: "during subscribe" };

		it("delivers a notification that arrives before the subscribe reply", async () => {
			const callback = vi.fn();

			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");

			let sentId: string | undefined;
			ws.send = vi.fn((data: string) => {
				const parsed = JSON.parse(data);
				if (parsed.method !== "session.detail.subscribe") return;
				sentId = parsed.params.id;
				ws.simulateNotification("session.detail.changed", {
					id: sentId,
					session: sessionDetail,
				});
				queueMicrotask(() => {
					ws.simulateMessage({
						jsonrpc: "2.0",
						id: parsed.id,
						result: { session: sessionDetail },
					});
				});
			});

			const pending = wsActions.sessionDetailSubscribe("s1", callback);

			// Before the reply has been answered, let alone awaited.
			expect(callback).toHaveBeenCalledTimes(1);

			await runTimers();
			const result = await pending;
			expect(result.id).toBe(sentId);
		});

		it("gives each subscription an id of its own", async () => {
			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");

			const ids: string[] = [];
			ws.send = vi.fn((data: string) => {
				const parsed = JSON.parse(data);
				if (parsed.method !== "session.detail.subscribe") return;
				ids.push(parsed.params.id);
				queueMicrotask(() => {
					ws.simulateMessage({
						jsonrpc: "2.0",
						id: parsed.id,
						result: { session: sessionDetail },
					});
				});
			});

			await Promise.all([
				wsActions.sessionDetailSubscribe("s1", vi.fn()),
				wsActions.sessionDetailSubscribe("s2", vi.fn()),
			]);

			expect(ids).toHaveLength(2);
			expect(new Set(ids).size).toBe(2);
		});

		// The id is reserved before the request, so a refused subscribe has to take
		// it back — otherwise the entry sits in the routing table forever, with no
		// id ever returned for anyone to unsubscribe it by.
		it("forgets the callback when the subscribe is refused", async () => {
			const callback = vi.fn();

			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");

			let sentId: string | undefined;
			const unsubscribed: string[] = [];
			ws.send = vi.fn((data: string) => {
				const parsed = JSON.parse(data);
				if (parsed.method === "session.detail.unsubscribe") {
					unsubscribed.push(parsed.params.id);
					return;
				}
				if (parsed.method !== "session.detail.subscribe") return;
				sentId = parsed.params.id;
				queueMicrotask(() => {
					ws.simulateMessage({
						jsonrpc: "2.0",
						id: parsed.id,
						error: { code: -32602, message: "session not found" },
					});
				});
			});

			// Settled via a handler attached now rather than awaited later: the
			// rejection lands while the timers run, and nothing watching it then
			// would surface as an unhandled rejection.
			const settled = wsActions.sessionDetailSubscribe("s1", callback).then(
				() => "resolved",
				(err: Error) => err.message,
			);
			await runTimers();
			expect(await settled).toBe("session not found");

			ws.simulateNotification("session.detail.changed", {
				id: sentId,
				session: sessionDetail,
			});
			expect(callback).not.toHaveBeenCalled();
			// And nothing is cancelled: a refusal is an answer, and the one refusal
			// that names an id already in use names someone else's live
			// subscription — unsubscribing it would kill a view that is working.
			expect(unsubscribed).toEqual([]);
		});

		// A timeout is not an answer: the server may have registered the
		// subscription and be notifying an id nobody here is listening to, for as
		// long as the connection lasts. Naming it ourselves is what makes it
		// cancellable at all — the id used to come back only in the reply that
		// never came.
		it("cancels a subscribe its own clock gave up on", async () => {
			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");

			let sentId: string | undefined;
			const unsubscribed: string[] = [];
			ws.send = vi.fn((data: string) => {
				const parsed = JSON.parse(data);
				if (parsed.method === "session.detail.subscribe") {
					// Never answered: what a server still working on the request looks
					// like from here.
					sentId = parsed.params.id;
					return;
				}
				if (parsed.method === "session.detail.unsubscribe") {
					unsubscribed.push(parsed.params.id);
					queueMicrotask(() => {
						ws.simulateMessage({ jsonrpc: "2.0", id: parsed.id, result: {} });
					});
				}
			});

			const settled = wsActions.sessionDetailSubscribe("s1", vi.fn()).then(
				() => "resolved",
				(err: Error) => err.message,
			);
			await runTimers();

			expect(await settled).toBe("Request timed out");
			expect(unsubscribed).toEqual([sentId]);
		});
	});

	describe("fs watch callbacks", () => {
		// The id the client sent with fs.subscribe, and the reply it gets back —
		// which carries no id of its own, because the client already named it.
		function answerFsRequests(ws: MockWebSocket): { sentId?: string } {
			const sent: { sentId?: string } = {};
			ws.send = vi.fn((data: string) => {
				const parsed = JSON.parse(data);
				if (
					parsed.method !== "fs.subscribe" &&
					parsed.method !== "fs.unsubscribe"
				) {
					return;
				}
				if (parsed.method === "fs.subscribe") {
					sent.sentId = parsed.params.id;
				}
				queueMicrotask(() => {
					ws.simulateMessage({ jsonrpc: "2.0", id: parsed.id, result: {} });
				});
			});
			return sent;
		}

		it("calls callback when fs.changed notification is received", async () => {
			const callback = vi.fn();

			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");
			const sent = answerFsRequests(ws);

			const result = await wsActions.fsSubscribe("/test/path", callback);
			expect(result.id).toBe(sent.sentId);

			ws.simulateNotification("fs.changed", { id: result.id });

			expect(callback).toHaveBeenCalledTimes(1);
		});

		it("ignores fs.changed for unknown ID", async () => {
			const callback = vi.fn();

			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");
			answerFsRequests(ws);

			await wsActions.fsSubscribe("/test/path", callback);

			ws.simulateNotification("fs.changed", { id: "f_unknown" });

			expect(callback).not.toHaveBeenCalled();
		});

		it("ignores fs.changed after unsubscribe", async () => {
			const callback = vi.fn();

			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");
			answerFsRequests(ws);

			const result = await wsActions.fsSubscribe("/test/path", callback);
			await wsActions.fsUnsubscribe(result.id);

			ws.simulateNotification("fs.changed", { id: result.id });

			expect(callback).not.toHaveBeenCalled();
		});
	});

	describe("git diff watch", () => {
		// The viewer reads one file's patch and throws on a second section, so a
		// type change must never reach it in the two-section form git writes.
		it("hands on a type change as one file's patch, first and on each change", async () => {
			const callback = vi.fn();
			await connectAndAuth();
			const ws = getMockWs();
			if (!ws) throw new Error("WebSocket not found");
			ws.send = vi.fn((data: string) => {
				const parsed = JSON.parse(data);
				if (parsed.method !== "git.diff.subscribe") return;
				queueMicrotask(() => {
					ws.simulateMessage({
						jsonrpc: "2.0",
						id: parsed.id,
						result: TYPE_CHANGE_DIFF,
					});
				});
			});

			const { id, initial } = await wsActions.gitDiffSubscribe(
				"a.txt",
				false,
				false,
				callback,
			);
			ws.simulateNotification("git.diff.changed", { ...TYPE_CHANGE_DIFF, id });

			const sections = (diff: string) => diff.match(/^diff --git /gm)?.length;
			expect(sections(initial?.diff ?? "")).toBe(1);
			const notified = callback.mock.calls[0][0];
			expect(notified.id).toBe(id);
			expect(sections(notified.diff)).toBe(1);
		});
	});

	describe("auto-reconnect", () => {
		// Jitter is spread around the delay, so pinning Math.random to the middle
		// of its range makes the backoff exact. See "spreads each delay" below for
		// the jitter itself.
		function withoutJitter() {
			vi.spyOn(Math, "random").mockReturnValue(0.5);
		}

		// Drives the store into a backoff long enough that only an explicit retry
		// would end it, and returns the number of sockets opened so far.
		async function waitOutALongBackoff(): Promise<number> {
			await connectAndAuth();
			withoutJitter();
			for (let i = 0; i < 5; i++) {
				getMockWs()?.simulateClose();
				vi.advanceTimersByTime(RECONNECT_MAX_DELAY);
			}
			getMockWs()?.simulateClose();
			return mockWsInstances.length;
		}

		it("backs off exponentially and never stops trying", async () => {
			await connectAndAuth();
			withoutJitter();

			// More rounds than the retry limit this store used to have: a drop
			// lasting longer than a fixed count of attempts must not be terminal.
			const delays = [1000, 2000, 4000, 8000, 16000, 30000, 30000];

			for (const [round, delay] of delays.entries()) {
				getMockWs()?.simulateClose();
				expect(useWSStore.getState().status).toBe("reconnecting");

				vi.advanceTimersByTime(delay - 1);
				expect(mockWsInstances.length).toBe(round + 1);

				vi.advanceTimersByTime(1);
				expect(mockWsInstances.length).toBe(round + 2);
			}
		});

		// Every client of a restarting server begins its backoff at the same
		// instant; without jitter they would all retry in the same millisecond.
		it("spreads each delay with jitter", async () => {
			await connectAndAuth();

			vi.spyOn(Math, "random").mockReturnValue(0);
			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(799);
			expect(mockWsInstances.length).toBe(1);
			vi.advanceTimersByTime(1);
			expect(mockWsInstances.length).toBe(2);

			vi.spyOn(Math, "random").mockReturnValue(1);
			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(2399);
			expect(mockWsInstances.length).toBe(2);
			vi.advanceTimersByTime(1);
			expect(mockWsInstances.length).toBe(3);
		});

		it("restarts the backoff after a connection succeeds", async () => {
			await connectAndAuth();
			withoutJitter();

			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(1000);
			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(2000);

			getMockWs()?.simulateOpen();
			await runTimers();
			expect(useWSStore.getState().status).toBe("connected");

			const opened = mockWsInstances.length;
			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(1000);
			expect(mockWsInstances.length).toBe(opened + 1);
		});

		// "reconnecting" looks the same after one second and after an hour, so the
		// attempt count is what lets the UI escalate from a blip to an outage.
		it("counts consecutive failures and clears the count on success", async () => {
			await connectAndAuth();
			withoutJitter();
			expect(useWSStore.getState().reconnectAttempts).toBe(0);

			getMockWs()?.simulateClose();
			expect(useWSStore.getState().reconnectAttempts).toBe(1);
			vi.advanceTimersByTime(1000);
			getMockWs()?.simulateClose();
			expect(useWSStore.getState().reconnectAttempts).toBe(2);

			vi.advanceTimersByTime(2000);
			getMockWs()?.simulateOpen();
			await runTimers();
			expect(useWSStore.getState().reconnectAttempts).toBe(0);
		});

		// Waiting out the rest of a 30 second backoff is pointless once the
		// browser has told us the network is back.
		it("retries at once when connectivity returns", async () => {
			const waiting = await waitOutALongBackoff();

			window.dispatchEvent(new Event("online"));

			expect(mockWsInstances.length).toBe(waiting + 1);
		});

		// Otherwise a user flipping between tabs on a dead network resets the
		// budget on every flip, and the "backoff" degenerates into a tight retry
		// loop driven by how often they switch.
		it("resumes the backoff where it left off after an immediate retry", async () => {
			const waiting = await waitOutALongBackoff();

			window.dispatchEvent(new Event("online"));
			expect(mockWsInstances.length).toBe(waiting + 1);

			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(RECONNECT_MAX_DELAY - 1);
			expect(mockWsInstances.length).toBe(waiting + 1);
			vi.advanceTimersByTime(1);
			expect(mockWsInstances.length).toBe(waiting + 2);
		});

		// A phone wakes with the tab already in front; the user should not watch a
		// stale screen until the backoff happens to elapse.
		it("retries at once when a hidden tab becomes visible again", async () => {
			const waiting = await waitOutALongBackoff();

			setVisibility("hidden");
			document.dispatchEvent(new Event("visibilitychange"));
			expect(mockWsInstances.length).toBe(waiting);

			setVisibility("visible");
			document.dispatchEvent(new Event("visibilitychange"));
			expect(mockWsInstances.length).toBe(waiting + 1);
		});

		it("ignores recovery events while connected", async () => {
			await connectAndAuth();

			fireRecoveryEvents();

			expect(mockWsInstances.length).toBe(1);
		});

		// The state with teeth: connect() lets "auth_failed" through, and the
		// token survives the rejection, so nothing but the listeners' own guard
		// stops a waking browser from re-offering a token the server refused —
		// once per tab switch, indefinitely.
		it("ignores recovery events after auth was rejected", async () => {
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.mockAuthFailure();
			getMockWs()?.simulateOpen();
			await runTimers();
			expect(useWSStore.getState().status).toBe("auth_failed");

			fireRecoveryEvents();

			expect(mockWsInstances.length).toBe(1);
		});

		// The cloud can accept the browser's socket while the tunnel behind it is
		// dead, so auth is sent and never answered. That is a network problem, not
		// a credential problem: classifying it as auth_failed would strand the
		// user on a terminal error screen that only a refresh clears.
		it("retries when auth is never answered instead of failing auth", async () => {
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.mockNoResponse();
			getMockWs()?.simulateOpen();

			// Past the RPC timeout.
			await vi.advanceTimersByTimeAsync(30000);

			expect(useWSStore.getState().status).toBe("reconnecting");
			await vi.advanceTimersByTimeAsync(RECONNECT_MAX_DELAY);
			expect(mockWsInstances.length).toBe(2);
		});

		it("handles socket error by letting onclose manage state", () => {
			wsActions.connect(TEST_PASSWORD);
			// onerror is always followed by onclose; onerror does not change status
			getMockWs()?.simulateError();
			expect(useWSStore.getState().status).toBe("connecting");

			// onclose triggers reconnection attempt
			getMockWs()?.simulateClose();
			expect(useWSStore.getState().status).toBe("reconnecting");
		});

		// reconnectWebSocket() — the fallback when worktree.switch fails, which is
		// exactly when the tunnel is sick — closes the socket and opens its
		// replacement 100ms later, while a close handshake against a dead relay
		// drags on for seconds. The superseded socket must not take the live
		// connection down with it when it finally lands.
		it("ignores the close of a socket that has already been replaced", async () => {
			await connectAndAuth();

			const superseded = getMockWs();
			superseded?.mockSlowClose();

			reconnectWebSocket();
			await vi.advanceTimersByTimeAsync(100);
			const replacement = getMockWs();
			expect(replacement).not.toBe(superseded);

			replacement?.simulateOpen();
			await runTimers();
			expect(useWSStore.getState().status).toBe("connected");

			superseded?.finishClose();
			await runTimers();

			expect(useWSStore.getState().status).toBe("connected");
			// No reconnect was scheduled on top of the healthy connection.
			expect(mockWsInstances.length).toBe(2);
		});

		// "reconnecting" is also the status of an attempt whose socket is open and
		// still waiting on its auth reply, so a recovery event can start a second
		// attempt on top of one that is not dead yet. Whichever socket the store
		// holds, a reply that came down the other one must change nothing.
		describe("when a retry replaces an attempt awaiting its auth reply", () => {
			async function replaceAnAttemptMidAuth() {
				await connectAndAuth();
				getMockWs()?.simulateClose();
				await vi.advanceTimersByTimeAsync(RECONNECT_MAX_DELAY);

				const replaced = getMockWs() as MockWebSocket;
				replaced.deferMethod("auth");
				replaced.simulateOpen();
				expect(useWSStore.getState().status).toBe("reconnecting");

				fireRecoveryEvents();
				const replacement = getMockWs() as MockWebSocket;
				expect(replacement).not.toBe(replaced);
				replacement.deferMethod("auth");
				return { replaced, replacement };
			}

			it("does not connect on the replaced socket's reply", async () => {
				const { replaced, replacement } = await replaceAnAttemptMidAuth();

				replaced.releaseDeferred(0, { version: "test", title: "stale" });
				await vi.advanceTimersByTimeAsync(0);

				expect(useWSStore.getState().status).toBe("reconnecting");
				expect(replaced.close).toHaveBeenCalled();

				replacement.simulateOpen();
				replacement.releaseDeferred(0, { version: "test", title: "live" });
				await vi.advanceTimersByTimeAsync(0);
				expect(useWSStore.getState().status).toBe("connected");
				expect(useWSStore.getState().projectTitle).toBe("live");
			});

			// Every socket's client numbers its requests from 1, so the replaced
			// socket's auth reply carries the very id the replacement's auth is
			// waiting on.
			it("does not answer the replacement's auth with the replaced socket's reply", async () => {
				const { replaced, replacement } = await replaceAnAttemptMidAuth();
				replacement.simulateOpen();

				replaced.releaseDeferred(0, { version: "test", title: "stale" });
				await vi.advanceTimersByTimeAsync(0);
				expect(useWSStore.getState().status).toBe("reconnecting");

				replacement.releaseDeferred(0, { version: "test", title: "live" });
				await vi.advanceTimersByTimeAsync(0);
				expect(useWSStore.getState().status).toBe("connected");
				expect(useWSStore.getState().projectTitle).toBe("live");
			});
		});

		it("does not reconnect on auth failure", async () => {
			wsActions.connect(TEST_PASSWORD);
			getMockWs()?.mockAuthFailure();
			getMockWs()?.simulateOpen();

			await runTimers();
			expect(useWSStore.getState().status).toBe("auth_failed");

			// Simulate server closing connection
			getMockWs()?.simulateClose();
			vi.advanceTimersByTime(3000);

			// Should not have reconnected
			expect(mockWsInstances.length).toBe(1);
		});
	});

	describe("worktree switch", () => {
		// The connection has exactly one bound worktree, and the server answers
		// each request on its own goroutine, so two switches in flight can finish
		// in either order. A slow switch to "b" (a worktree the server still has
		// to open) landing after a fast switch to "c" used to leave the connection
		// bound to "b" while the app showed "c" — the subscriptions reopened by
		// the switch-end then came back full of "b"'s sessions, and no refresh
		// recovered it, because every later request was answered against "b" too.
		it("never leaves the connection bound to a superseded worktree", async () => {
			await connectAndAuth();

			const ws = getMockWs();
			if (!ws) throw new Error("no socket");
			ws.deferMethod("worktree.switch");

			let switchEnds = 0;
			const stopListening = worktreeActions.onWorktreeSwitchEnd(() => {
				switchEnds++;
			});

			try {
				worktreeActions.setCurrent("b");
				await vi.advanceTimersByTimeAsync(0);
				expect(ws.deferred.map((r) => r.params.name)).toEqual(["b"]);

				// The user moves on before "b" is answered. "c" must not go out yet.
				worktreeActions.setCurrent("c");
				await vi.advanceTimersByTimeAsync(0);
				expect(ws.deferred.map((r) => r.params.name)).toEqual(["b"]);

				// "b" finally lands, long after the app left it.
				ws.releaseDeferred(0, { work_dir: "/repo/b", worktree_name: "b" });
				await vi.advanceTimersByTimeAsync(0);

				expect(switchEnds).toBe(0);
				expect(useWSStore.getState().workDir).not.toBe("/repo/b");
				expect(ws.deferred.map((r) => r.params.name)).toEqual(["b", "c"]);

				ws.releaseDeferred(1, { work_dir: "/repo/c", worktree_name: "c" });
				await vi.advanceTimersByTimeAsync(0);

				expect(switchEnds).toBe(1);
				expect(useWSStore.getState().workDir).toBe("/repo/c");
			} finally {
				stopListening();
				// reset(), not resetWorktreeStore(): the listener sets are registered
				// once when wsStore is imported, so clearing them would leave every
				// later test in this file without a switch handler.
				worktreeActions.reset();
			}
		});
	});
});
