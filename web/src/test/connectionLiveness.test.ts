import {
	type ConnectionLiveness,
	LIVENESS_IDLE_MS,
	LIVENESS_RESUME_SILENCE_MS,
	LIVENESS_SILENCE_MS,
	watchConnectionLiveness,
} from "@pockode/shared";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// watchConnectionLiveness lives in packages/shared, which has no test runner of
// its own; web is where it is consumed, so it is verified from here.

function setVisibility(state: "visible" | "hidden") {
	Object.defineProperty(document, "visibilityState", {
		value: state,
		configurable: true,
	});
	document.dispatchEvent(new Event("visibilitychange"));
}

describe("watchConnectionLiveness", () => {
	let probe: ReturnType<typeof vi.fn<() => Promise<unknown>>>;
	let onDead: ReturnType<typeof vi.fn<() => void>>;
	let buffered: number;
	let monitor: ConnectionLiveness;

	beforeEach(() => {
		vi.useFakeTimers();
		// Never settles: the monitor reads answers through alive(), not the
		// probe's promise.
		probe = vi.fn(() => new Promise<unknown>(() => {}));
		onDead = vi.fn();
		buffered = 0;
		monitor = watchConnectionLiveness({
			probe,
			bufferedAmount: () => buffered,
			onDead,
		});
	});

	afterEach(() => {
		monitor.stop();
		Object.defineProperty(document, "visibilityState", {
			value: "visible",
			configurable: true,
		});
		vi.useRealTimers();
	});

	it("probes a connection once it has been idle", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS - 1);
		expect(probe).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(probe).toHaveBeenCalledTimes(1);
	});

	it("does not probe a connection that is receiving traffic", () => {
		for (let i = 0; i < 10; i++) {
			vi.advanceTimersByTime(LIVENESS_IDLE_MS - 1000);
			monitor.alive();
		}
		expect(probe).not.toHaveBeenCalled();
	});

	it("declares the connection dead when a probe meets silence", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS);
		vi.advanceTimersByTime(LIVENESS_SILENCE_MS - 1);
		expect(onDead).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("takes any reply after a probe as life, and probes again only when idle", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS);
		vi.advanceTimersByTime(1000);
		monitor.alive();
		vi.advanceTimersByTime(LIVENESS_SILENCE_MS);
		expect(onDead).not.toHaveBeenCalled();
		expect(probe).toHaveBeenCalledTimes(2);
	});

	// The pong queues behind whatever the server already has for this
	// connection; each of those frames arriving is the link still delivering.
	it("does not mistake frames queued ahead of the reply for death", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS);
		for (let i = 0; i < 5; i++) {
			vi.advanceTimersByTime(LIVENESS_SILENCE_MS - 1000);
			monitor.alive();
		}
		expect(onDead).not.toHaveBeenCalled();
	});

	it("waits for an upload ahead of the probe while it is still draining", () => {
		buffered = 10_000_000;
		vi.advanceTimersByTime(LIVENESS_IDLE_MS);
		buffered = 4_000_000;
		vi.advanceTimersByTime(LIVENESS_SILENCE_MS);
		expect(onDead).not.toHaveBeenCalled();
		buffered = 0;
		vi.advanceTimersByTime(LIVENESS_SILENCE_MS);
		expect(onDead).not.toHaveBeenCalled();
		// Drained, and still nothing back.
		vi.advanceTimersByTime(LIVENESS_SILENCE_MS);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("does not wait for an upload that has stopped moving", () => {
		buffered = 10_000_000;
		vi.advanceTimersByTime(LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("declares the connection dead when the probe cannot be sent", async () => {
		probe.mockRejectedValueOnce(new Error("WebSocket is not connected"));
		await vi.advanceTimersByTimeAsync(LIVENESS_IDLE_MS);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("probes at once when the page comes back into view", () => {
		setVisibility("hidden");
		setVisibility("visible");
		expect(probe).toHaveBeenCalledTimes(1);
	});

	// Nothing was sent while the page was away, so nothing queues ahead of the
	// reply, and a socket that died meanwhile is the likely case.
	it("gives the probe on return only a short window", () => {
		setVisibility("hidden");
		setVisibility("visible");
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS - 1);
		expect(onDead).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	// A backlog the server held while the page was away arrives first.
	it("takes traffic on return as life, and goes back to idle probing", () => {
		setVisibility("hidden");
		setVisibility("visible");
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS - 1000);
		monitor.alive();
		vi.advanceTimersByTime(LIVENESS_IDLE_MS - 1);
		expect(onDead).not.toHaveBeenCalled();
		expect(probe).toHaveBeenCalledTimes(1);
		vi.advanceTimersByTime(1);
		expect(probe).toHaveBeenCalledTimes(2);
		vi.advanceTimersByTime(LIVENESS_SILENCE_MS - 1);
		expect(onDead).not.toHaveBeenCalled();
	});

	// Chrome does not reliably follow a resume from a freeze with a
	// visibilitychange.
	it("probes on return from a freeze", () => {
		document.dispatchEvent(new Event("resume"));
		expect(probe).toHaveBeenCalledTimes(1);
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("probes on return from the back/forward cache, and only then", () => {
		window.dispatchEvent(
			new PageTransitionEvent("pageshow", { persisted: false }),
		);
		expect(probe).not.toHaveBeenCalled();
		window.dispatchEvent(
			new PageTransitionEvent("pageshow", { persisted: true }),
		);
		expect(probe).toHaveBeenCalledTimes(1);
	});

	it("probes once when several signals announce the same return", () => {
		setVisibility("hidden");
		vi.advanceTimersByTime(60_000);
		setVisibility("visible");
		document.dispatchEvent(new Event("resume"));
		window.dispatchEvent(
			new PageTransitionEvent("pageshow", { persisted: true }),
		);
		window.dispatchEvent(new Event("online"));
		vi.advanceTimersByTime(1000);
		document.dispatchEvent(new Event("resume"));
		expect(probe).toHaveBeenCalledTimes(1);
		// Nor did any of them restart its clock.
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS - 1000);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	// The signals are separate tasks, and an answer can land between them.
	it("does not probe again for a return already found alive", () => {
		setVisibility("hidden");
		setVisibility("visible");
		monitor.alive();
		document.dispatchEvent(new Event("resume"));
		window.dispatchEvent(
			new PageTransitionEvent("pageshow", { persisted: true }),
		);
		expect(probe).toHaveBeenCalledTimes(1);
	});

	it("does not restart the clock of a probe already out when back online", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS - 1000);
		window.dispatchEvent(new Event("online"));
		expect(probe).toHaveBeenCalledTimes(1);
		vi.advanceTimersByTime(1000);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("probes afresh on each return", () => {
		setVisibility("hidden");
		setVisibility("visible");
		vi.advanceTimersByTime(1000);
		setVisibility("hidden");
		setVisibility("visible");
		expect(probe).toHaveBeenCalledTimes(2);
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS - 1);
		expect(onDead).not.toHaveBeenCalled();
	});

	it("declares the connection dead the moment the browser goes offline", () => {
		window.dispatchEvent(new Event("offline"));
		expect(onDead).toHaveBeenCalledTimes(1);
		expect(probe).not.toHaveBeenCalled();
	});

	// No timer reads this, so there is no suspension to mistake for it; the
	// reconnect is better already under way when the user comes back.
	it("declares the connection dead going offline while hidden too", () => {
		setVisibility("hidden");
		window.dispatchEvent(new Event("offline"));
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	it("probes at once when the browser comes back online", () => {
		window.dispatchEvent(new Event("online"));
		expect(probe).toHaveBeenCalledTimes(1);
	});

	it("does nothing while the page is hidden", () => {
		setVisibility("hidden");
		window.dispatchEvent(new Event("online"));
		vi.advanceTimersByTime(10 * (LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS));
		expect(probe).not.toHaveBeenCalled();
		expect(onDead).not.toHaveBeenCalled();
	});

	// iOS freezes the page with the probe in flight; its silence was the
	// suspension's, not the connection's.
	it("gives a probe pending across a suspension a fresh window on return", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS - 1000);
		setVisibility("hidden");
		vi.setSystemTime(Date.now() + 10 * 60_000);
		setVisibility("visible");
		expect(probe).toHaveBeenCalledTimes(2);
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS - 1);
		expect(onDead).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	// A laptop lid or a frozen tab that never fired visibilitychange: the timer
	// simply runs late.
	it("probes afresh rather than dying when its timer ran late", () => {
		vi.advanceTimersByTime(LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS - 1000);
		vi.setSystemTime(Date.now() + 10 * 60_000);
		vi.advanceTimersByTime(1000);
		expect(onDead).not.toHaveBeenCalled();
		expect(probe).toHaveBeenCalledTimes(2);
		// Coming back from it is a return like any other.
		vi.advanceTimersByTime(LIVENESS_RESUME_SILENCE_MS);
		expect(onDead).toHaveBeenCalledTimes(1);
	});

	// Letting go of a socket rejects its pending probe; that is not a death to
	// report on top of whatever let it go.
	it("is silent once stopped", async () => {
		let reject = (_error: Error) => {};
		probe.mockReturnValueOnce(
			new Promise((_resolve, r) => {
				reject = r;
			}),
		);
		vi.advanceTimersByTime(LIVENESS_IDLE_MS);
		monitor.stop();
		reject(new Error("Connection lost"));
		window.dispatchEvent(new Event("online"));
		window.dispatchEvent(new Event("offline"));
		document.dispatchEvent(new Event("resume"));
		await vi.advanceTimersByTimeAsync(LIVENESS_IDLE_MS + LIVENESS_SILENCE_MS);
		expect(probe).toHaveBeenCalledTimes(1);
		expect(onDead).not.toHaveBeenCalled();
	});
});
