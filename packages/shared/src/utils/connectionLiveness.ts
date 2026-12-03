/**
 * Notices a WebSocket that is dead while still reporting OPEN — what a phone
 * leaves behind after sleeping, a network switch, or a relay tunnel dropping.
 * A browser cannot see WebSocket control frames, so the check is an
 * application-level probe: the `ping` RPC.
 *
 * Any inbound message is proof of life, so a busy connection is never probed;
 * an idle one is probed every LIVENESS_IDLE_MS, and any connection is probed at
 * once when the page returns to the foreground or the browser back online — the
 * moments a socket has most likely died unseen. Going offline is taken as death
 * outright.
 *
 * Dead means a probe went unanswered by *silence*, not by a missing pong: the
 * pong queues behind every frame the server already has for this connection
 * (a large `file.get` reply, a burst of chat deltas), and each of those
 * arriving resets the clock. A slow link that is still delivering is therefore
 * never taken for a dead one, which is the mistake docs/code/relay-system.md
 * §Liveness records.
 */

/** How long a connection may go without inbound traffic before it is probed. */
export const LIVENESS_IDLE_MS = 30_000;

/**
 * How long a probe may go unanswered by any inbound message before the
 * connection is declared dead.
 *
 * 30 s is the window both ends already hold every message to: the server
 * closes a connection that cannot take one message in that long (its
 * `writeTimeout` in server/ws/stream.go), and the client stops waiting on an
 * ordinary request after as long (RPC_TIMEOUT_MS in web's wsStore). What
 * queues ahead of the pong is mostly such replies, to requests sent before the
 * probe; one still on its way 30 s on has been given up on already, so
 * declaring death after it costs nothing that had not been lost. That bound is
 * the server's, not the browser's — buffers between the two can hold the tail
 * of a large message a little longer — and the 5 s on top is the room for
 * those and for the probe's own way there.
 */
export const LIVENESS_SILENCE_MS = 30_000 + 5_000;

/**
 * The silence allowed a probe sent as the page returns to the foreground.
 *
 * The steady-state argument does not hold then: nothing was sent while the
 * page was away, so no replies queue ahead of the pong, and a socket that died
 * meanwhile is the likely case. Mistaking a live one for dead costs a single
 * reconnect; waiting out LIVENESS_SILENCE_MS on a dead one stalls everything
 * the user does on return. A backlog the server held for us still arrives as
 * inbound messages, each of which clears the probe. 10 s is Ably's probe
 * timeout, and leaves room for a mobile radio waking up plus the relay's round
 * trip.
 */
export const LIVENESS_RESUME_SILENCE_MS = 10_000;

/**
 * A timer that fires this much later than it was due slept through a
 * suspension — a frozen tab, a laptop lid, iOS putting the page away without a
 * visibilitychange first. Silence measured across that says nothing about the
 * connection, so the clock starts again with a fresh probe instead.
 */
const SUSPENSION_LATENESS_MS = 5_000;

export interface ConnectionLivenessOptions {
	/**
	 * Sends the probe. Resolves on any reply, an error reply included — an older
	 * server without `ping` still answers — and rejects only when the transport
	 * failed to carry it, which counts as death.
	 */
	probe: () => Promise<unknown>;
	/**
	 * The socket's `bufferedAmount`: an upload in flight holds the probe behind
	 * it in the browser's send buffer, and its silence is not the server's.
	 */
	bufferedAmount: () => number;
	/** Called at most once; the monitor has stopped by then. */
	onDead: () => void;
}

export interface ConnectionLiveness {
	/** Report an inbound message. Cheap enough to call on every one. */
	alive: () => void;
	stop: () => void;
}

/**
 * Watch one connection from the moment it is usable until `stop()`; a new
 * connection gets a new monitor.
 *
 * No timer runs while the page is hidden: a backgrounded tab's timers are
 * throttled or frozen, and the check that matters is the one on return.
 */
export function watchConnectionLiveness({
	probe,
	bufferedAmount,
	onDead,
}: ConnectionLivenessOptions): ConnectionLiveness {
	let stopped = false;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let lastInbound = Date.now();
	/**
	 * Set while a probe is outstanding: when its silence clock started, how long
	 * that clock runs, and how much was queued ahead of it in the send buffer at
	 * that moment.
	 */
	let probing: { since: number; silence: number; buffered: number } | null =
		null;
	/**
	 * The page has been probed since it last came back. The resume signals
	 * (visibilitychange, `resume`, `pageshow`, a late timer) tend to arrive
	 * together, and a second probe would only restart the clock the first one
	 * started, or test a connection the first one already found alive. Cleared
	 * when the page goes away again.
	 */
	let probedSinceReturn = false;

	const isHidden = () =>
		typeof document !== "undefined" && document.visibilityState === "hidden";

	const clearTimer = () => {
		clearTimeout(timer);
		timer = undefined;
	};

	const deadline = () =>
		probing ? probing.since + probing.silence : lastInbound + LIVENESS_IDLE_MS;

	// Re-armed from the deadline rather than on every message: alive() runs for
	// each of thousands of streamed deltas and only records the time.
	const schedule = () => {
		clearTimer();
		if (stopped || isHidden()) return;
		const due = Math.max(deadline(), Date.now());
		timer = setTimeout(() => {
			timer = undefined;
			if (Date.now() - due > SUSPENSION_LATENESS_MS) {
				// Coming back from a suspension nothing announced is a resume.
				sendResumeProbe();
				return;
			}
			check();
		}, due - Date.now());
	};

	const die = () => {
		stop();
		onDead();
	};

	const sendProbe = (silence = LIVENESS_SILENCE_MS) => {
		if (stopped) return;
		probing = { since: Date.now(), silence, buffered: bufferedAmount() };
		probe().catch(() => {
			if (!stopped) die();
		});
		schedule();
	};

	const sendResumeProbe = () => {
		probedSinceReturn = true;
		sendProbe(LIVENESS_RESUME_SILENCE_MS);
	};

	const check = () => {
		if (Date.now() < deadline()) {
			schedule();
			return;
		}
		if (!probing) {
			sendProbe();
			return;
		}
		// The send buffer has drained since the probe went in behind it, so the
		// probe may have left only just now: its clock starts again. A buffer
		// that has not moved at all is not progress — a dead socket holds an
		// upload for ever.
		const buffered = bufferedAmount();
		if (buffered < probing.buffered) {
			probing = { ...probing, since: Date.now(), buffered };
			schedule();
			return;
		}
		die();
	};

	/**
	 * Every way the page can tell it is back: visibilitychange, the Page
	 * Lifecycle `resume` after a freeze (Chrome does not reliably follow one
	 * with a visibilitychange), and `pageshow` from the back/forward cache.
	 */
	const onResume = () => {
		if (stopped || isHidden() || probedSinceReturn) return;
		sendResumeProbe();
	};
	const onVisibilityChange = () => {
		if (!isHidden()) {
			onResume();
			return;
		}
		clearTimer();
		// Whatever the page comes back to has to be probed afresh: a clock left
		// running across the absence measured the absence.
		probedSinceReturn = false;
	};
	const onPageShow = (event: PageTransitionEvent) => {
		if (event.persisted) onResume();
	};
	// Not over a probe already out: that one tests the connection as well, and
	// restarting its clock — a resume probe's onto a longer one — only delays
	// the verdict.
	const onOnline = () => {
		if (!isHidden() && !probing) sendProbe();
	};
	// The browser knows the link is gone, so there is nothing to wait for. Hidden
	// or not: this is no timer reading a suspension, and a reconnect already
	// under way is what the user should come back to.
	const onOffline = () => {
		if (!stopped) die();
	};

	const stop = () => {
		stopped = true;
		clearTimer();
		if (typeof window === "undefined") return;
		document.removeEventListener("visibilitychange", onVisibilityChange);
		document.removeEventListener("resume", onResume);
		window.removeEventListener("pageshow", onPageShow);
		window.removeEventListener("online", onOnline);
		window.removeEventListener("offline", onOffline);
	};

	if (typeof window !== "undefined") {
		document.addEventListener("visibilitychange", onVisibilityChange);
		document.addEventListener("resume", onResume);
		window.addEventListener("pageshow", onPageShow);
		window.addEventListener("online", onOnline);
		window.addEventListener("offline", onOffline);
	}
	schedule();

	return {
		alive: () => {
			lastInbound = Date.now();
			probing = null;
		},
		stop,
	};
}
