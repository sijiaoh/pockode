import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	createFakeCliAuth,
	type FakeCliAuth,
	makeOverview,
	resetCliLoginStore,
} from "../test/cliAuthFixtures";
import type { CliAuthStatus } from "../types/cliAuth";
import type { CliQuota } from "../types/cliQuota";
import {
	cliQuotaActions,
	QUOTA_REUSE_MS,
	useCliQuotaStore,
} from "./cliQuotaStore";

const ws = vi.hoisted(() => ({ actions: {} as Record<string, unknown> }));

vi.mock("./wsStore", () => ({
	useWSStore: { getState: () => ({ actions: ws.actions }) },
}));

const WORK = "p-work";

const WEEK: CliQuota = {
	state: "ok",
	windows: [{ duration_mins: 10080, used_percent: 3, reached: false }],
};

let server: FakeCliAuth;

beforeEach(() => {
	resetCliLoginStore();
	server = createFakeCliAuth();
	ws.actions = server.actions;
});

/** A sign-in read landing where a row draws it (CliStatusCard). */
function land(status: CliAuthStatus) {
	cliQuotaActions.followSignIn(status);
}

function signedIn(
	agent: CliAuthStatus["agent"],
	email = "ada@example.com",
	profileId?: string,
): CliAuthStatus {
	return {
		agent,
		...(profileId ? { profile_id: profileId } : {}),
		state: "signed_in",
		account: { email },
	};
}

function read(agent: CliAuthStatus["agent"], profileId = "") {
	return useCliQuotaStore.getState().reads[agent]?.[profileId];
}

/** A quota read that answers when the test says. */
function holdQuotaRead() {
	let answer: (quota: CliQuota) => void = () => {};
	server.actions.cliQuotaRead.mockImplementationOnce(
		() =>
			new Promise<CliQuota>((resolve) => {
				answer = resolve;
			}),
	);
	return (quota: CliQuota) => answer(quota);
}

describe("cliQuotaStore", () => {
	// A quota read for an account that is not signed in would start a CLI to
	// learn nothing (docs/cli-quota-ui.md, "When it is read").
	it("reads only accounts whose sign-in reads Signed in", async () => {
		const notSignedIn: CliAuthStatus[] = [
			{ agent: "claude", state: "signed_out" },
			{ agent: "codex", state: "external", external: { kind: "api_key" } },
			{ agent: "claude", state: "updating", update_id: "u" },
			{ agent: "codex", state: "unavailable", error: "timed out" },
			{ agent: "claude", state: "not_installed" },
			{ agent: "codex", state: "signing_in", login_id: "l" },
		];
		for (const status of notSignedIn) land(status);
		expect(server.actions.cliQuotaRead).not.toHaveBeenCalled();

		server.setQuota("claude", "", WEEK);
		land(signedIn("claude"));

		await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));
		// Named explicitly, so a switch elsewhere cannot redirect it.
		expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
	});

	it("reads an account of a list by its own id", async () => {
		server.setQuota("codex", WORK, WEEK);

		land(signedIn("codex", "ada@work.example", WORK));

		await vi.waitFor(() => expect(read("codex", WORK)?.quota).toEqual(WEEK));
		expect(server.actions.cliQuotaRead.mock.calls).toEqual([["codex", WORK]]);
	});

	// A slow Codex read must not hold up a fast Claude one.
	it("lands each account's read on its own", async () => {
		const answerCodex = holdQuotaRead();
		server.setQuota("claude", "", WEEK);

		land(signedIn("codex"));
		land(signedIn("claude"));

		await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));
		expect(read("codex")).toMatchObject({ reading: true });
		expect(read("codex")?.quota).toBeUndefined();

		answerCodex({ state: "not_applicable" });
		await vi.waitFor(() =>
			expect(read("codex")?.quota).toEqual({ state: "not_applicable" }),
		);
	});

	describe("re-reads", () => {
		async function readOnce(quota: CliQuota) {
			server.setQuota("claude", "", quota);
			land(signedIn("claude"));
			await vi.waitFor(() => expect(read("claude")?.quota).toEqual(quota));
		}

		// Only an account with nothing read yet shows the skeleton.
		it("keeps what it read while reading again, and stamps what lands", async () => {
			await readOnce(WEEK);

			const answer = holdQuotaRead();
			cliQuotaActions.expireAll();
			land(signedIn("claude"));
			expect(read("claude")).toMatchObject({ quota: WEEK, reading: true });

			const answeredAt = Date.now();
			const later: CliQuota = { ...WEEK, windows: [] };
			answer(later);
			await vi.waitFor(() =>
				expect(read("claude")).toMatchObject({ quota: later, reading: false }),
			);
			expect(
				Date.parse(read("claude")?.receivedAt ?? ""),
			).toBeGreaterThanOrEqual(answeredAt);
		});

		// A stale percentage shown as if current is the failure the rules
		// forbid.
		it("replaces what it read with an unavailable answer", async () => {
			await readOnce(WEEK);
			server.setQuota("claude", "", {
				state: "unavailable",
				error: "get_usage: unknown response",
			});

			await cliQuotaActions.readQuota("claude", "");

			expect(read("claude")?.quota).toEqual({
				state: "unavailable",
				error: "get_usage: unknown response",
			});
		});

		it("reads a failed request as unavailable, with its reason", async () => {
			await readOnce(WEEK);
			server.actions.cliQuotaRead.mockRejectedValueOnce(
				new Error("Request timed out"),
			);

			await cliQuotaActions.readQuota("claude", "");

			expect(read("claude")?.quota).toEqual({
				state: "unavailable",
				error: "Request timed out",
			});
		});

		it("lets the newest read of an account land", async () => {
			await readOnce(WEEK);
			const answerFirst = holdQuotaRead();
			const first = cliQuotaActions.readQuota("claude", "");
			const newest: CliQuota = { state: "ok", windows: [] };
			server.setQuota("claude", "", newest);
			await cliQuotaActions.readQuota("claude", "");

			answerFirst({ state: "unavailable", error: "old" });
			await first;

			expect(read("claude")?.quota).toEqual(newest);
		});
	});

	// docs/cli-quota-ui.md, "How often": a phone flicking between apps brings
	// the page back again and again, and each read starts a CLI that asks the
	// account's usage endpoint, which rate-limits.
	describe("reuse", () => {
		afterEach(() => {
			vi.useRealTimers();
		});

		/**
		 * Reads the account once, then stops the clock at the moment the read
		 * landed — after the wait, since `vi.waitFor` runs a fake clock on.
		 */
		async function readAt(quota: CliQuota) {
			server.setQuota("claude", "", quota);
			land(signedIn("claude"));
			await vi.waitFor(() => expect(read("claude")?.reading).toBe(false));
			vi.useFakeTimers({
				toFake: ["Date"],
				now: Date.parse(read("claude")?.receivedAt ?? ""),
			});
			server.actions.cliQuotaRead.mockClear();
		}

		it("reuses a read under a minute old when the sign-in is read again", async () => {
			await readAt(WEEK);

			vi.advanceTimersByTime(QUOTA_REUSE_MS - 1);
			land(signedIn("claude"));

			expect(server.actions.cliQuotaRead).not.toHaveBeenCalled();
			expect(read("claude")).toMatchObject({ quota: WEEK, reading: false });
		});

		it("reads again when the clock was set back", async () => {
			await readAt(WEEK);

			vi.setSystemTime(Date.now() - 60 * 60_000);
			land(signedIn("claude"));

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		it("reads again once the read is a minute old", async () => {
			await readAt(WEEK);

			vi.advanceTimersByTime(QUOTA_REUSE_MS);
			land(signedIn("claude"));

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		// The section's Refresh.
		it("reads again however recent the read, once expired", async () => {
			await readAt(WEEK);

			vi.advanceTimersByTime(1);
			cliQuotaActions.expireAll();
			land(signedIn("claude"));

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		// The sheet's Refresh and Retry.
		it("reads again whenever asked for one account", async () => {
			await readAt(WEEK);

			await cliQuotaActions.readQuota("claude", "");

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		// A failure may have been passing — a rate limit, a sign-in that was
		// running — and holding it would hide what the next read can show.
		it("never reuses an unavailable read", async () => {
			await readAt({ state: "unavailable", error: "rate limited" });

			land(signedIn("claude"));

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		it("reads an account signed in as someone else, however recent the read", async () => {
			await readAt(WEEK);

			land(signedIn("claude", "grace@example.com"));

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});
	});

	describe("forgetting", () => {
		// Signed in again — perhaps as someone else — the account starts from the
		// skeleton, not from the last sign-in's figures.
		it("drops the quota of an account no longer signed in", async () => {
			const gone: CliAuthStatus[] = [
				{ agent: "claude", state: "signed_out" },
				{ agent: "claude", state: "external", external: { kind: "api_key" } },
				{ agent: "claude", state: "not_installed" },
			];
			server.setQuota("claude", "", WEEK);
			for (const status of gone) {
				land(signedIn("claude"));
				await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));

				land(status);

				expect(read("claude")).toBeUndefined();
			}
		});

		it("drops the quota read for another email", async () => {
			server.setQuota("claude", "", WEEK);
			land(signedIn("claude", "ada@example.com"));
			await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));

			holdQuotaRead();
			land(signedIn("claude", "grace@example.com"));

			expect(read("claude")).toMatchObject({
				reading: true,
				email: "grace@example.com",
			});
			expect(read("claude")?.quota).toBeUndefined();
		});

		it("drops the quota of an account taken off the list", async () => {
			land(signedIn("codex", "ada@work.example", WORK));
			await vi.waitFor(() => expect(read("codex", WORK)?.reading).toBe(false));

			cliQuotaActions.forgetUnlisted(
				makeOverview({
					clis: [
						{ agent: "claude", profiles: [] },
						{ agent: "codex", profiles: [{ id: WORK, name: "Work" }] },
					],
				}),
			);
			expect(read("codex", WORK)?.quota).toBeDefined();

			cliQuotaActions.forgetUnlisted(makeOverview());

			expect(read("codex", WORK)).toBeUndefined();
		});
	});
});
