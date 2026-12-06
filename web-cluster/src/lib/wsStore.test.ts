import {
	type AuthCredential,
	LIVENESS_IDLE_MS,
	LIVENESS_SILENCE_MS,
} from "@pockode/shared";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
// Every case loads the store fresh, since its connection state lives in the
// module. Importing it here as well pays the transform, which survives
// resetModules, in the untimed import phase instead of in the first case's
// or a hook's timeout.
import "./wsStore";

vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	getWebSocketUrl: () => "ws://localhost/ws",
}));

const TEST_PASSWORD: AuthCredential = {
	kind: "password",
	value: "test-password",
};
const TEST_SESSION_TOKEN = "test-session-token";
// The version the cluster answers auth with. "test" is this build's own
// (vitest.config.ts); a case that restarts into another version changes it.
let serverVersion = "test";
const TEST_REMOTE_URL = "https://abc123.cloud.pockode.com";

let mockWsInstances: MockWebSocket[] = [];
let currentMockWs: MockWebSocket | null = null;

// Minimal WebSocket stand-in that auto-answers the auth RPC so connect() can
// reach the "connected" state without a real server, and the liveness probe
// as a live cluster does.
class MockWebSocket {
	static CONNECTING = 0;
	static OPEN = 1;
	static CLOSING = 2;
	static CLOSED = 3;

	url: string;
	readyState = MockWebSocket.CONNECTING;
	onopen: (() => void) | null = null;
	onclose: (() => void) | null = null;
	onerror: (() => void) | null = null;
	onmessage: ((event: { data: string }) => void) | null = null;

	send = vi.fn((data: string) => {
		const parsed = JSON.parse(data);
		if (parsed.id !== undefined && parsed.method === "auth") {
			queueMicrotask(() => {
				this.simulateMessage({
					jsonrpc: "2.0",
					id: parsed.id,
					result: {
						version: serverVersion,
						session_token: TEST_SESSION_TOKEN,
						remote_url: TEST_REMOTE_URL,
					},
				});
			});
		}
		if (parsed.id !== undefined && parsed.method === "ping") {
			queueMicrotask(() => {
				this.simulateMessage({ jsonrpc: "2.0", id: parsed.id, ...this.pong });
			});
		}
	});
	pong: Record<string, unknown> = { result: "pong" };
	close = vi.fn(() => {
		this.readyState = MockWebSocket.CLOSED;
		this.onclose?.();
	});

	constructor(url: string) {
		this.url = url;
		mockWsInstances.push(this);
		currentMockWs = this;
	}

	simulateOpen() {
		this.readyState = MockWebSocket.OPEN;
		this.onopen?.();
	}
	simulateMessage(data: unknown) {
		this.onmessage?.({ data: JSON.stringify(data) });
	}
	simulateClose() {
		this.readyState = MockWebSocket.CLOSED;
		this.onclose?.();
	}
	// close() is not instant in a browser: it starts a handshake, and against a
	// dead cluster onclose lands seconds later. The default mock fires it
	// synchronously, which hides every bug that needs a socket to outlive its
	// own close() call.
	// Answers auth with a refusal carrying the machine-readable reason clients
	// branch on.
	mockAuthFailure(reason: string, extra: Record<string, unknown> = {}) {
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
	mockSlowClose() {
		this.close = vi.fn(() => {
			this.readyState = MockWebSocket.CLOSING;
		});
	}
	finishClose() {
		this.readyState = MockWebSocket.CLOSED;
		this.onclose?.();
	}
}

const OriginalWebSocket = globalThis.WebSocket;

beforeEach(() => {
	vi.resetModules();
	// authStore is module state the connection layer writes the issued session
	// token into; a fresh module reads this back on import.
	localStorage.clear();
	vi.useFakeTimers();
	mockWsInstances = [];
	currentMockWs = null;
	serverVersion = "test";
	globalThis.WebSocket = MockWebSocket as unknown as typeof WebSocket;
	return () => {
		// Each case's store is a module of its own, and its window listeners
		// outlive the case: left connected or reconnecting, it would answer a
		// later case's online or offline event with sockets of its own.
		loadedStore?.getState().actions.disconnect();
		loadedStore = null;
		vi.useRealTimers();
		globalThis.WebSocket = OriginalWebSocket;
	};
});

let loadedStore: Awaited<ReturnType<typeof getStore>> | null = null;

async function getStore() {
	const module = await import("./wsStore");
	loadedStore = module.useWSStore;
	return module.useWSStore;
}

// What vi.runAllTimersAsync() would do, had a connected store not always got a
// timer armed: the liveness check probes an idle connection for as long as it
// is up, so "every timer" never runs out. This runs everything due within the
// longest wait the store arms, the auth timeout or a reconnect backoff at its
// ceiling (both 30 s).
async function runTimers() {
	await vi.advanceTimersByTimeAsync(31_000);
}

async function connectAndAuth(credential: AuthCredential = TEST_PASSWORD) {
	const useWSStore = await getStore();
	useWSStore.getState().actions.connect(credential);
	currentMockWs?.simulateOpen();
	await vi.advanceTimersByTimeAsync(0);
	expect(useWSStore.getState().status).toBe("connected");
	return useWSStore;
}

describe("wsStore credentials", () => {
	// The password is meant to leave the browser once and never be needed again;
	// a reconnect that still reached for it would be the whole exchange undone.
	it("swaps the password for the session token it is given", async () => {
		const useWSStore = await connectAndAuth();
		const { useAuthStore } = await import("./authStore");

		expect(useAuthStore.getState()).toMatchObject({
			sessionToken: TEST_SESSION_TOKEN,
			password: null,
		});

		currentMockWs?.simulateClose();
		await vi.advanceTimersByTimeAsync(3000);
		const reconnected = currentMockWs;
		reconnected?.simulateOpen();

		const frame = JSON.parse(String(reconnected?.send.mock.calls[0][0]));
		expect(frame.params).toEqual({ session_token: TEST_SESSION_TOKEN });
		expect(useWSStore.getState().status).toBe("reconnecting");
	});

	// Nothing the user did is wrong, so this must not land on the terminal
	// "auth_failed" screen the way a bad password does.
	it("drops an expired session quietly rather than failing auth", async () => {
		const useWSStore = await getStore();
		const { authActions, useAuthStore } = await import("./authStore");
		authActions.rememberSession("stale-session");

		useWSStore
			.getState()
			.actions.connect({ kind: "session_token", value: "stale-session" });
		currentMockWs?.mockAuthFailure("session_expired");
		currentMockWs?.simulateOpen();
		await runTimers();

		expect(useAuthStore.getState().sessionToken).toBeNull();
		expect(useWSStore.getState().status).toBe("disconnected");
	});

	// Every password is refused until the wait is over, so retrying on our own
	// would only spend attempts that cannot succeed: the user goes back to the
	// password screen, told when to try again.
	it("returns to the password screen with the retry time when rate limited", async () => {
		vi.setSystemTime(1_000_000);
		const useWSStore = await getStore();
		const { authActions, useAuthStore } = await import("./authStore");
		authActions.login("hunter2");

		useWSStore.getState().actions.connect(TEST_PASSWORD);
		currentMockWs?.mockAuthFailure("rate_limited", { retry_after_ms: 4000 });
		currentMockWs?.simulateOpen();
		await runTimers();

		expect(useAuthStore.getState().password).toBeNull();
		expect(useWSStore.getState()).toMatchObject({
			status: "disconnected",
			authRetryAt: 1_004_000,
		});
		expect(mockWsInstances.length).toBe(1);
	});
});

describe("wsStore reconnect", () => {
	it("shows connecting on the initial connect", async () => {
		const useWSStore = await getStore();
		useWSStore.getState().actions.connect(TEST_PASSWORD);
		expect(useWSStore.getState().status).toBe("connecting");
	});

	it("goes to reconnecting (not disconnected) when a connected socket closes", async () => {
		const useWSStore = await connectAndAuth();

		currentMockWs?.simulateClose();

		// "disconnected" would make App auto-reconnect via connect() and flash the
		// spinner; the connected UI must stay mounted during automatic reconnects.
		expect(useWSStore.getState().status).toBe("reconnecting");
	});

	it("keeps reconnecting (not connecting) while re-establishing the socket", async () => {
		const useWSStore = await connectAndAuth();
		currentMockWs?.simulateClose();
		expect(mockWsInstances.length).toBe(1);

		// Fire the scheduled reconnect: a new socket opens but the status must not
		// flip to "connecting", which would remount NodeList and flash the spinner.
		await vi.advanceTimersByTimeAsync(3000);
		expect(mockWsInstances.length).toBe(2);
		expect(useWSStore.getState().status).toBe("reconnecting");

		currentMockWs?.simulateOpen();
		await runTimers();
		expect(useWSStore.getState().status).toBe("connected");
	});

	it("ignores a re-entrant connect while already connecting", async () => {
		const useWSStore = await getStore();

		// Simulates React StrictMode double-invoking App's connect effect: the
		// second call must be a no-op, not open a second socket that orphans and
		// leaks the first while flashing the UI.
		useWSStore.getState().actions.connect(TEST_PASSWORD);
		useWSStore.getState().actions.connect(TEST_PASSWORD);
		expect(mockWsInstances.length).toBe(1);

		currentMockWs?.simulateOpen();
		await runTimers();

		expect(useWSStore.getState().status).toBe("connected");
		// A single clean socket, no stray reconnect timer from a superseded one.
		expect(mockWsInstances.length).toBe(1);
	});

	it("ignores a connect while already connected", async () => {
		const useWSStore = await connectAndAuth();

		useWSStore.getState().actions.connect(TEST_PASSWORD);

		expect(mockWsInstances.length).toBe(1);
		expect(useWSStore.getState().status).toBe("connected");
	});

	// A relay outage lasts far longer than a handful of quick retries: the server
	// alone needs ~20s to notice the tunnel is dead. Giving up would leave the
	// page on the error screen until the user acts.
	it("keeps retrying through a long outage and recovers on its own", async () => {
		const useWSStore = await connectAndAuth();

		for (let i = 0; i < 10; i++) {
			currentMockWs?.simulateClose();
			expect(useWSStore.getState().status).toBe("reconnecting");
			// Longer than the capped backoff, so every attempt gets to fire.
			await vi.advanceTimersByTimeAsync(60000);
		}
		expect(mockWsInstances.length).toBe(11);

		currentMockWs?.simulateOpen();
		await runTimers();
		expect(useWSStore.getState().status).toBe("connected");
	});

	// The cloud can accept the browser's socket while the tunnel behind it is
	// dead, so auth is sent and never answered. That is a network problem, not a
	// credential problem: "auth_failed" would put the user on the password screen.
	it("retries when auth is never answered instead of failing auth", async () => {
		const useWSStore = await getStore();

		useWSStore.getState().actions.connect(TEST_PASSWORD);
		if (currentMockWs) {
			currentMockWs.send = vi.fn();
		}
		currentMockWs?.simulateOpen();

		// Past the RPC timeout.
		await vi.advanceTimersByTimeAsync(30000);

		expect(useWSStore.getState().status).toBe("reconnecting");
		await vi.advanceTimersByTimeAsync(1000);
		expect(mockWsInstances.length).toBe(2);
	});

	// The unreachable screen's Retry button stays on screen for the whole
	// reconnect, so connect() can land while an attempt is still opening its
	// socket. That socket has to be dropped rather than orphaned: still attached,
	// its eventual close would clear the newer connection's state and schedule a
	// reconnect on top of it.
	it("drops an in-flight socket when connect() supersedes it", async () => {
		const useWSStore = await connectAndAuth();

		currentMockWs?.simulateClose();
		await vi.advanceTimersByTimeAsync(1000);
		const superseded = currentMockWs;
		expect(mockWsInstances.length).toBe(2);

		useWSStore.getState().actions.connect(TEST_PASSWORD);
		expect(superseded?.close).toHaveBeenCalled();
		expect(mockWsInstances.length).toBe(3);

		currentMockWs?.simulateOpen();
		await runTimers();
		expect(useWSStore.getState().status).toBe("connected");

		// The superseded socket giving up later must not disturb the live one.
		superseded?.simulateClose();
		await runTimers();
		expect(useWSStore.getState().status).toBe("connected");
		expect(mockWsInstances.length).toBe(3);
	});

	// disconnect() drops its socket reference before the close handshake
	// finishes, so a socket closed against a dead cluster can still be closing
	// when the next connect() opens its replacement. It must not take that
	// replacement down when it finally lands.
	it("ignores the close of a socket that has already been replaced", async () => {
		const useWSStore = await connectAndAuth();

		const superseded = currentMockWs;
		superseded?.mockSlowClose();

		useWSStore.getState().actions.disconnect();
		useWSStore.getState().actions.connect(TEST_PASSWORD);

		const replacement = currentMockWs;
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

	it("does not reconnect after an intentional disconnect", async () => {
		const useWSStore = await connectAndAuth();

		const seenStatuses: string[] = [];
		const unsubscribe = useWSStore.subscribe((state) => {
			seenStatuses.push(state.status);
		});

		useWSStore.getState().actions.disconnect();
		unsubscribe();

		// disconnect() must go straight to "disconnected". Closing the socket
		// before setting the status would make onclose see "connected" and briefly
		// schedule a reconnect ("reconnecting" + a stray no-op timer).
		expect(seenStatuses).not.toContain("reconnecting");
		expect(useWSStore.getState().status).toBe("disconnected");

		// No stray reconnect timer should remain.
		await vi.advanceTimersByTimeAsync(3000);
		expect(mockWsInstances.length).toBe(1);
		expect(useWSStore.getState().status).toBe("disconnected");
	});

	// Its answer could only come down the socket disconnect() let go of, and
	// that socket's onclose is ignored, so nothing else would settle it. No
	// timer is advanced: the rejection must come from disconnect() itself.
	it("rejects pending requests on disconnect", async () => {
		const useWSStore = await connectAndAuth();

		const pending = useWSStore.getState().actions.listNodes();
		const rejection = expect(pending).rejects.toThrow("Connection lost");

		useWSStore.getState().actions.disconnect();

		await rejection;
	});

	// Nothing answers a node RPC but the socket it went down, and node RPCs carry
	// no timeout. No timer is advanced in either case: the rejection must come
	// from the close or the replacement itself.
	it("rejects pending requests when the socket closes unexpectedly", async () => {
		const useWSStore = await connectAndAuth();

		const pending = useWSStore.getState().actions.listNodes();
		const rejection = expect(pending).rejects.toThrow("Connection lost");

		currentMockWs?.simulateClose();

		await rejection;
	});

	it("rejects pending requests of a socket a new connection replaces", async () => {
		const useWSStore = await connectAndAuth();

		const pending = useWSStore.getState().actions.listNodes();
		const rejection = expect(pending).rejects.toThrow("Connection lost");

		useWSStore.getState().actions.retryNow();

		await rejection;
	});
});

// The banner escalates from "Reconnecting…" to "can't reach it, here is a
// Retry" on this number, so it has to be a piece of state a component can
// subscribe to rather than a counter kept beside the socket.
describe("wsStore reconnect attempts", () => {
	it("counts the failures since the last connection that worked", async () => {
		const useWSStore = await connectAndAuth();
		expect(useWSStore.getState().reconnectAttempts).toBe(0);

		currentMockWs?.simulateClose();
		expect(useWSStore.getState().reconnectAttempts).toBe(1);

		await vi.advanceTimersByTimeAsync(3000);
		currentMockWs?.simulateClose();
		expect(useWSStore.getState().reconnectAttempts).toBe(2);

		await vi.advanceTimersByTimeAsync(5000);
		currentMockWs?.simulateOpen();
		await runTimers();
		expect(useWSStore.getState().status).toBe("connected");
		expect(useWSStore.getState().reconnectAttempts).toBe(0);
	});

	// Pressing Retry skips the wait, not the backoff: an immediate attempt that
	// also fails resumes where the series was, or a user tapping the button
	// during a real outage would hammer the cluster at one second forever.
	it("does not restart the backoff when the user retries by hand", async () => {
		const useWSStore = await connectAndAuth();
		currentMockWs?.simulateClose();
		await vi.advanceTimersByTimeAsync(3000);
		currentMockWs?.simulateClose();
		expect(useWSStore.getState().reconnectAttempts).toBe(2);

		useWSStore.getState().actions.retryNow();
		const socketsBefore = mockWsInstances.length;
		currentMockWs?.simulateClose();

		expect(useWSStore.getState().reconnectAttempts).toBe(3);
		// And the pending timer was disarmed rather than left to open a second
		// socket on top of the one retryNow just made.
		await vi.advanceTimersByTimeAsync(30_000);
		expect(mockWsInstances.length).toBe(socketsBefore + 1);
	});

	// A phone wakes with the tab already in front; the user should not watch a
	// stale screen until the backoff happens to elapse.
	it("retries at once when a hidden tab becomes visible again", async () => {
		await connectAndAuth();
		const setVisibility = (value: DocumentVisibilityState) => {
			Object.defineProperty(document, "visibilityState", {
				value,
				configurable: true,
			});
			document.dispatchEvent(new Event("visibilitychange"));
		};
		setVisibility("hidden");
		currentMockWs?.simulateClose();
		expect(mockWsInstances.length).toBe(1);

		setVisibility("visible");

		expect(mockWsInstances.length).toBe(2);
	});
});

// The monitor's own rules are in web's src/test/connectionLiveness.test.ts;
// these hold what the store does with its verdict.
describe("wsStore liveness", () => {
	const UNTIL_DEAD = LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS;

	it("replaces a connection that stops answering", async () => {
		const useWSStore = await connectAndAuth();
		const dead = currentMockWs;
		dead?.mockSlowClose();
		if (dead) dead.send = vi.fn();
		// Node RPCs carry no timeout: only letting go of the socket can fail it.
		const pending = useWSStore
			.getState()
			.actions.listNodes()
			.catch((error) => error);

		await vi.advanceTimersByTimeAsync(UNTIL_DEAD);

		// Let go of rather than waited on: closing a dead socket drags on.
		expect(dead?.close).toHaveBeenCalled();
		expect(await pending).toMatchObject({ message: "Connection lost" });
		expect(useWSStore.getState().status).toBe("reconnecting");
		// At once, not after a backoff.
		expect(mockWsInstances.length).toBe(2);
		currentMockWs?.simulateOpen();
		await vi.advanceTimersByTimeAsync(0);
		expect(useWSStore.getState().status).toBe("connected");

		// The dead socket's close landing at last must not disturb the new one.
		dead?.finishClose();
		await runTimers();
		expect(useWSStore.getState().status).toBe("connected");
		expect(mockWsInstances.length).toBe(2);
	});

	// The attempt made while still offline fails into the backoff; coming back
	// online cuts that short.
	it("replaces the connection when the browser goes offline", async () => {
		const useWSStore = await connectAndAuth();
		const dropped = currentMockWs;

		window.dispatchEvent(new Event("offline"));

		expect(dropped?.close).toHaveBeenCalled();
		expect(useWSStore.getState().status).toBe("reconnecting");
		const offlineAttempt = currentMockWs;
		expect(offlineAttempt).not.toBe(dropped);
		offlineAttempt?.simulateClose();
		expect(mockWsInstances.length).toBe(2);

		window.dispatchEvent(new Event("online"));
		expect(mockWsInstances.length).toBe(3);
		currentMockWs?.simulateOpen();
		await vi.advanceTimersByTimeAsync(0);
		expect(useWSStore.getState().status).toBe("connected");
	});

	it("keeps a connection whose cluster answers the probe with an error", async () => {
		const useWSStore = await connectAndAuth();
		const socket = currentMockWs;
		if (socket) {
			socket.pong = { error: { code: -32601, message: "method not found" } };
		}

		await vi.advanceTimersByTimeAsync(UNTIL_DEAD * 2);

		expect(sentRequest(socket, "ping")).toBeDefined();
		expect(currentMockWs).toBe(socket);
		expect(useWSStore.getState().status).toBe("connected");
	});
});

function sentRequest(ws: MockWebSocket | null, method: string) {
	const frames = (ws?.send.mock.calls ?? []).map((call) =>
		JSON.parse(String(call[0])),
	);
	return frames.find((frame) => frame.method === method);
}

describe("wsStore version reload", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	function stubReload() {
		const reload = vi.fn();
		vi.stubGlobal("location", { ...window.location, reload });
		return reload;
	}

	// A restart into a newly installed version, from here or anywhere else:
	// the page running the old frontend against the new cluster is the worse
	// failure.
	it("reloads when the cluster reports another version than this build", async () => {
		const reload = stubReload();
		const useWSStore = await connectAndAuth();
		expect(reload).not.toHaveBeenCalled();

		serverVersion = "0.17.0";
		currentMockWs?.simulateClose();
		await vi.advanceTimersByTimeAsync(3000);
		currentMockWs?.simulateOpen();
		await vi.advanceTimersByTimeAsync(0);

		expect(reload).toHaveBeenCalledTimes(1);
		expect(useWSStore.getState().status).toBe("reconnecting");
	});
});

describe("wsStore restartServer", () => {
	async function requestRestart() {
		const useWSStore = await connectAndAuth();
		const ws = currentMockWs;
		const pending = useWSStore.getState().actions.restartServer();
		await vi.advanceTimersByTimeAsync(0);
		const request = sentRequest(ws, "server.restart");
		expect(request).toBeDefined();
		return { useWSStore, ws, request, pending };
	}

	function refuse(
		ws: MockWebSocket | null,
		id: unknown,
		reason: string,
		message: string,
	) {
		ws?.simulateMessage({
			jsonrpc: "2.0",
			id,
			error: { code: -32011, message, data: { reason } },
		});
	}

	it("remembers the accepted restart until the next connection", async () => {
		const { useWSStore, ws, request, pending } = await requestRestart();
		ws?.simulateMessage({ jsonrpc: "2.0", id: request.id, result: {} });
		await pending;
		expect(useWSStore.getState().restartRequestedAt).not.toBeNull();

		// The cluster closes with 1012 after its reply; the reconnect is ordinary.
		ws?.simulateClose();
		expect(useWSStore.getState().status).toBe("reconnecting");
		expect(useWSStore.getState().restartRequestedAt).not.toBeNull();

		await vi.advanceTimersByTimeAsync(3000);
		currentMockWs?.simulateOpen();
		await vi.advanceTimersByTimeAsync(0);
		expect(useWSStore.getState().status).toBe("connected");
		expect(useWSStore.getState().restartRequestedAt).toBeNull();
	});

	it("rejects a refusal with the cluster's message and remembers nothing", async () => {
		const { useWSStore, ws, request, pending } = await requestRestart();
		const rejection = expect(pending).rejects.toThrow(
			"The installed pockode at /x didn't run",
		);
		refuse(
			ws,
			request.id,
			"not_runnable",
			"The installed pockode at /x didn't run",
		);
		await rejection;
		expect(useWSStore.getState().restartRequestedAt).toBeNull();
	});

	// Another device or `kill -USR1` got there first: the page waits on it as
	// if it had asked.
	it("takes a restart already under way as accepted", async () => {
		const { useWSStore, ws, request, pending } = await requestRestart();
		refuse(
			ws,
			request.id,
			"already_restarting",
			"The cluster is already restarting.",
		);
		await pending;
		expect(useWSStore.getState().restartRequestedAt).not.toBeNull();
	});

	// The banner's "hasn't come back" runs from the first acceptance; a second
	// press before the drop must not push it back.
	it("keeps the first acceptance's time when pressed again", async () => {
		vi.setSystemTime(1_000_000);
		const { useWSStore, ws, request, pending } = await requestRestart();
		ws?.simulateMessage({ jsonrpc: "2.0", id: request.id, result: {} });
		await pending;

		vi.setSystemTime(1_005_000);
		const again = useWSStore.getState().actions.restartServer();
		await vi.advanceTimersByTimeAsync(0);
		const frames = (ws?.send.mock.calls ?? []).map((call) =>
			JSON.parse(String(call[0])),
		);
		const second = frames.filter((f) => f.method === "server.restart")[1];
		refuse(
			ws,
			second.id,
			"already_restarting",
			"The cluster is already restarting.",
		);
		await again;

		expect(useWSStore.getState().restartRequestedAt).toBe(1_000_000);
	});

	// Through the relay the reply may not arrive before the tunnel goes.
	it("takes a reply lost with the connection as accepted", async () => {
		const { useWSStore, ws, pending } = await requestRestart();
		ws?.simulateClose();
		await pending;
		expect(useWSStore.getState().restartRequestedAt).not.toBeNull();
	});

	it("remembers nothing when the user logged out while it was out", async () => {
		const { useWSStore, pending } = await requestRestart();
		useWSStore.getState().actions.disconnect();
		await pending;
		expect(useWSStore.getState().restartRequestedAt).toBeNull();
	});
});

/** Answers the last `method` request the socket sent with `result`. */
function answerSubscribe(method: string, result: unknown) {
	const ws = currentMockWs;
	const calls = ws?.send.mock.calls ?? [];
	const frame = calls
		.map(([data]) => JSON.parse(String(data)))
		.findLast((f) => f.method === method);
	ws?.simulateMessage({ jsonrpc: "2.0", id: frame.id, result });
	return frame.params.id as string;
}

describe("wsStore cloud_link subscription", () => {
	it("routes cloud_link.changed to the subscription it names, and only while its connection lives", async () => {
		const useWSStore = await connectAndAuth();
		const callback = vi.fn();
		const subscribed = useWSStore
			.getState()
			.actions.cloudLinkSubscribe(callback);
		const id = answerSubscribe("cloud_link.subscribe", {
			status: { credential: "none" },
		});
		await expect(subscribed).resolves.toEqual({
			id,
			status: { credential: "none" },
		});

		const changed = { id, status: { credential: "linked" } };
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "cloud_link.changed",
			params: changed,
		});
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "cloud_link.changed",
			params: { id: "someone-else", status: { credential: "none" } },
		});
		expect(callback).toHaveBeenCalledTimes(1);
		expect(callback).toHaveBeenCalledWith(changed);

		// The subscription died with the socket: a late notification for it on
		// the next connection is nobody's.
		currentMockWs?.simulateClose();
		await vi.advanceTimersByTimeAsync(3000);
		currentMockWs?.simulateOpen();
		await runTimers();
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "cloud_link.changed",
			params: changed,
		});
		expect(callback).toHaveBeenCalledTimes(1);
	});
});

describe("wsStore lan_addresses subscription", () => {
	const WIFI = { ip: "192.168.1.5", interface: "en0", kind: "lan" };
	const ETHERNET = { ip: "10.0.0.7", interface: "en7", kind: "lan" };

	it("routes lan_addresses.changed to its subscription and stops after unsubscribe", async () => {
		const useWSStore = await connectAndAuth();
		const callback = vi.fn();
		const subscribed = useWSStore
			.getState()
			.actions.lanAddressesSubscribe(callback);
		const id = answerSubscribe("lan_addresses.subscribe", {
			addresses: [WIFI],
			port: 9871,
		});
		await expect(subscribed).resolves.toEqual({
			id,
			lan: { addresses: [WIFI], port: 9871 },
		});

		const changed = { id, addresses: [ETHERNET, WIFI], port: 9871 };
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "lan_addresses.changed",
			params: changed,
		});
		// The two namespaces do not cross, even under the same id.
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "cloud_link.changed",
			params: { id, status: { credential: "none" } },
		});
		expect(callback).toHaveBeenCalledTimes(1);
		expect(callback).toHaveBeenCalledWith(changed);

		void useWSStore.getState().actions.lanAddressesUnsubscribe(id);
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "lan_addresses.changed",
			params: changed,
		});
		expect(callback).toHaveBeenCalledTimes(1);
	});
});

describe("wsStore remote_url", () => {
	const NEW_URL = "https://def456.cloud.pockode.com";

	// What the page has before any subscription answers, and what a
	// disconnect puts away with the connection.
	it("takes the URL from auth and forgets it on disconnect", async () => {
		const useWSStore = await connectAndAuth();
		expect(useWSStore.getState().remoteUrl).toBe(TEST_REMOTE_URL);

		useWSStore.getState().actions.disconnect();
		expect(useWSStore.getState().remoteUrl).toBe("");
	});

	it("routes remote_url.changed to its subscription and stops after unsubscribe", async () => {
		const useWSStore = await connectAndAuth();
		const callback = vi.fn();
		const subscribed = useWSStore
			.getState()
			.actions.remoteUrlSubscribe(callback);
		const id = answerSubscribe("remote_url.subscribe", {
			remote_url: TEST_REMOTE_URL,
		});
		await expect(subscribed).resolves.toEqual({
			id,
			remoteUrl: TEST_REMOTE_URL,
		});

		const changed = { id, remote_url: NEW_URL };
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "remote_url.changed",
			params: changed,
		});
		expect(callback).toHaveBeenCalledTimes(1);
		expect(callback).toHaveBeenCalledWith(changed);

		void useWSStore.getState().actions.remoteUrlUnsubscribe(id);
		currentMockWs?.simulateMessage({
			jsonrpc: "2.0",
			method: "remote_url.changed",
			params: changed,
		});
		expect(callback).toHaveBeenCalledTimes(1);
	});
});
