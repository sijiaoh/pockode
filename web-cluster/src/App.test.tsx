import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { authActions } from "./lib/authStore";

const wsState = {
	status: "disconnected",
	errorMessage: null as string | null,
	version: null as string | null,
	authRetryAt: null as number | null,
	actions: {
		connect: vi.fn(),
		disconnect: vi.fn(),
		listNodes: vi.fn(),
		// The node list reads the installed version and checks for releases on
		// connect; nothing here is about either.
		serverVersion: vi.fn(() => new Promise(() => {})),
		serverUpdateCheck: vi.fn(() => new Promise(() => {})),
		// Followed by App once connected; nothing here is about it.
		remoteUrlSubscribe: vi.fn(() => new Promise(() => {})),
		remoteUrlUnsubscribe: vi.fn(),
	},
};
const authState = {
	sessionToken: null as string | null,
	password: null as string | null,
};

vi.mock("./lib/wsStore", () => ({
	useWSStore: Object.assign(
		(select?: (state: typeof wsState) => unknown) =>
			select ? select(wsState) : wsState,
		{
			getState: () => wsState,
			// App's remote URL hook registers its retry; nothing here reads it.
			setState: () => {},
		},
	),
}));
vi.mock("./lib/authStore", () => ({
	useAuthStore: (selector: (s: typeof authState) => unknown) =>
		selector(authState),
	selectCredential: (s: typeof authState) =>
		s.sessionToken
			? { kind: "session_token", value: s.sessionToken }
			: s.password
				? { kind: "password", value: s.password }
				: null,
	authActions: { login: vi.fn(), logout: vi.fn() },
}));

afterEach(() => {
	wsState.status = "disconnected";
	wsState.authRetryAt = null;
	authState.sessionToken = null;
	authState.password = null;
	// The URL is shared by every case in the file, and one of them writes to it.
	window.history.replaceState({}, "", "/");
	vi.clearAllMocks();
});

describe("the password screen", () => {
	// A cluster password is long and random and usually typed on a phone
	// keyboard. Typing it blind is the single worst moment in this product, and
	// a wrong character is only discoverable by being turned away.
	it("lets the password be read back", async () => {
		const user = userEvent.setup();
		render(<App />);

		const field = screen.getByLabelText("Password");
		expect(field).toHaveAttribute("type", "password");

		await user.click(screen.getByRole("button", { name: "Show" }));
		expect(field).toHaveAttribute("type", "text");

		await user.click(screen.getByRole("button", { name: "Hide" }));
		expect(field).toHaveAttribute("type", "password");
	});

	// Asserted through the field's accessible description rather than as loose
	// text on the page: the answer is only useful to someone who is being asked
	// the question, and the wiring that delivers it is the part that rots.
	it("says where the password comes from", () => {
		render(<App />);

		expect(screen.getByLabelText("Password")).toHaveAccessibleDescription(
			/-password/,
		);
	});

	// The password the user types is the one thing that must never outlive the
	// tab: it is exchanged for a session token and dropped. The screen is
	// reached on the strength of there being no credential at all, so a stored
	// token — and only a stored token — is what skips it.
	it("is skipped once a session token is held", () => {
		authState.sessionToken = "stored-session";
		wsState.status = "connected";

		render(<App />);

		expect(screen.queryByLabelText("Password")).toBeNull();
	});

	// The cluster used to sign a visitor in from a `?password=` (or `?token=`)
	// in the URL; docs/cluster-ui.md says why that was removed. The parameters
	// now mean nothing — including in a bookmark saved while they still worked.
	it("ignores a password in the URL", () => {
		window.history.replaceState({}, "", "/?password=hunter2&token=hunter2");

		render(<App />);

		expect(screen.getByLabelText("Password")).toBeInTheDocument();
		expect(authActions.login).not.toHaveBeenCalled();
	});

	// Every password is refused until the cluster's wait is over, the right one
	// included, so a submit before then would only spend another attempt.
	// fireEvent rather than userEvent: the clock is frozen (see docs/testing.md).
	it("holds off submitting until the rate limit has passed", () => {
		vi.useFakeTimers();
		try {
			wsState.authRetryAt = Date.now() + 2000;
			render(<App />);
			fireEvent.change(screen.getByLabelText("Password"), {
				target: { value: "hunter2" },
			});

			expect(screen.getByText(/try again in 2 seconds/i)).toBeInTheDocument();
			expect(screen.getByRole("button", { name: "Connect" })).toBeDisabled();

			act(() => vi.advanceTimersByTime(2000));
			expect(screen.queryByText(/try again/i)).not.toBeInTheDocument();
			fireEvent.click(screen.getByRole("button", { name: "Connect" }));
			expect(authActions.login).toHaveBeenCalledWith("hunter2");
		} finally {
			vi.useRealTimers();
		}
	});
});

describe("connecting", () => {
	beforeEach(() => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		authState.sessionToken = "cluster-session-token";
		wsState.status = "connecting";
	});

	afterEach(() => {
		vi.useRealTimers();
	});

	// A local cluster answers well inside the delay. A spinner that appears and
	// vanishes within a few frames reads as a glitch, not as progress.
	it("says nothing about a connect that is about to succeed", async () => {
		render(<App />);

		expect(screen.queryByText("Connecting to cluster...")).toBeNull();

		await act(async () => {
			await vi.advanceTimersByTimeAsync(400);
		});
		expect(screen.getByText("Connecting to cluster...")).toBeInTheDocument();
	});
});
