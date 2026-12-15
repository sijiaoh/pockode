import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	createFakeCliAuth,
	type FakeCliAuth,
	makeOverview,
	resetCliLoginStore,
} from "../test/cliAuthFixtures";
import type { CliAuthStatus } from "../types/cliAuth";
import type { CliQuota } from "../types/cliQuota";
import { cliLoginActions } from "./cliLoginStore";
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
let stopFollowing: (() => void) | undefined;

beforeEach(() => {
	resetCliLoginStore();
	server = createFakeCliAuth();
	ws.actions = server.actions;
});

afterEach(() => {
	stopFollowing?.();
	stopFollowing = undefined;
});

function follow() {
	stopFollowing = cliQuotaActions.followSignIns();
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
		follow();
		server.setStatuses([
			{ agent: "claude", state: "signed_out" },
			{
				agent: "codex",
				state: "external",
				external: { kind: "api_key" },
			},
		]);
		await cliLoginActions.refreshStatus();
		server.setStatuses([
			{ agent: "claude", state: "updating", update_id: "u" },
			{ agent: "codex", state: "unavailable", error: "timed out" },
		]);
		await cliLoginActions.refreshStatus();
		server.setStatuses([
			{ agent: "claude", state: "not_installed" },
			{ agent: "codex", state: "signing_in", login_id: "l" },
		]);
		await cliLoginActions.refreshStatus();
		expect(server.actions.cliQuotaRead).not.toHaveBeenCalled();

		server.setStatuses([signedIn("claude")]);
		server.setQuota("claude", "", WEEK);
		await cliLoginActions.refreshStatus("claude");

		await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));
		// Named explicitly, so a switch elsewhere cannot redirect it.
		expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
	});

	// Only Settings → AI CLIs shows the quota; the chat's status reads must not
	// start a CLI each for it.
	it("reads nothing while not followed", async () => {
		server.setStatuses([signedIn("claude")]);
		await cliLoginActions.refreshStatus();

		follow();
		stopFollowing?.();
		stopFollowing = undefined;
		await cliLoginActions.refreshStatus();

		expect(server.actions.cliQuotaRead).not.toHaveBeenCalled();
	});

	// A slow Codex read must not hold up a fast Claude one.
	it("lands each account's read on its own", async () => {
		follow();
		const answerCodex = holdQuotaRead();
		server.setStatuses([signedIn("codex"), signedIn("claude")]);
		server.setQuota("claude", "", WEEK);

		await cliLoginActions.refreshStatus();

		await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));
		expect(read("codex")).toMatchObject({ reading: true });
		expect(read("codex")?.quota).toBeUndefined();

		answerCodex({ state: "not_applicable" });
		await vi.waitFor(() =>
			expect(read("codex")?.quota).toEqual({ state: "not_applicable" }),
		);
	});

	it("reads each account of a list, by its own id", async () => {
		follow();
		cliLoginActions.applyProfiles(
			makeOverview({
				clis: [
					{ agent: "claude", profiles: [] },
					{
						agent: "codex",
						current_profile_id: WORK,
						profiles: [{ id: WORK, name: "Work" }],
					},
				],
			}),
		);
		server.setInspections([
			{ status: signedIn("codex", "ada@example.com") },
			{ status: signedIn("codex", "ada@work.example", WORK) },
		]);
		server.setQuota("codex", WORK, WEEK);

		await cliLoginActions.inspectProfiles("codex");

		await vi.waitFor(() => expect(read("codex", WORK)?.quota).toEqual(WEEK));
		expect(read("codex", "")?.quota).toEqual({ state: "ok" });
		expect(server.actions.cliQuotaRead.mock.calls).toEqual(
			expect.arrayContaining([
				["codex", ""],
				["codex", WORK],
			]),
		);
	});

	// Refresh reads the list's current account twice — as the CLI's status and
	// as its row's inspection — and the two can land seconds apart. One CLI
	// started for its quota is enough.
	it("reads a list's current account once on Refresh", async () => {
		follow();
		cliLoginActions.applyProfiles(
			makeOverview({
				clis: [
					{ agent: "claude", profiles: [] },
					{
						agent: "codex",
						current_profile_id: WORK,
						profiles: [{ id: WORK, name: "Work" }],
					},
				],
			}),
		);
		server.setStatuses([signedIn("codex", "ada@work.example", WORK)]);
		server.setInspections([
			{ status: signedIn("codex", "ada@work.example", WORK) },
		]);

		await cliLoginActions.inspectProfile("codex", WORK);
		await vi.waitFor(() => expect(read("codex", WORK)?.reading).toBe(false));
		await cliLoginActions.refreshStatus("codex");

		expect(server.actions.cliQuotaRead.mock.calls).toEqual([["codex", WORK]]);
	});

	// A switch re-reads the sign-in of the account switched to, and the quota
	// follows it.
	it("reads the account a switch made current", async () => {
		follow();
		server.setStatuses([signedIn("codex")]);
		await cliLoginActions.refreshStatus("codex");
		await vi.waitFor(() => expect(read("codex")?.reading).toBe(false));

		server.setStatuses([signedIn("codex", "ada@work.example", WORK)]);
		cliLoginActions.applyProfiles(
			makeOverview({
				clis: [
					{ agent: "claude", profiles: [] },
					{
						agent: "codex",
						current_profile_id: WORK,
						profiles: [{ id: WORK, name: "Work" }],
					},
				],
			}),
		);

		await vi.waitFor(() =>
			expect(server.actions.cliQuotaRead).toHaveBeenLastCalledWith(
				"codex",
				WORK,
			),
		);
	});

	describe("re-reads", () => {
		async function readOnce(quota: CliQuota) {
			follow();
			server.setStatuses([signedIn("claude")]);
			server.setQuota("claude", "", quota);
			await cliLoginActions.refreshStatus("claude");
			await vi.waitFor(() => expect(read("claude")?.quota).toEqual(quota));
		}

		// Only an account with nothing read yet shows the skeleton.
		it("keeps what it read while reading again, and stamps what lands", async () => {
			await readOnce(WEEK);

			const answer = holdQuotaRead();
			cliQuotaActions.expireAll();
			await cliLoginActions.refreshStatus("claude");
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
			follow();
			server.setStatuses([signedIn("claude")]);
			server.setQuota("claude", "", quota);
			await cliLoginActions.refreshStatus("claude");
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
			await cliLoginActions.refreshStatus("claude");

			expect(server.actions.cliQuotaRead).not.toHaveBeenCalled();
			expect(read("claude")).toMatchObject({ quota: WEEK, reading: false });
		});

		it("reads again when the clock was set back", async () => {
			await readAt(WEEK);

			vi.setSystemTime(Date.now() - 60 * 60_000);
			await cliLoginActions.refreshStatus("claude");

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		it("reads again once the read is a minute old", async () => {
			await readAt(WEEK);

			vi.advanceTimersByTime(QUOTA_REUSE_MS);
			await cliLoginActions.refreshStatus("claude");

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		// The section's Refresh.
		it("reads again however recent the read, once expired", async () => {
			await readAt(WEEK);

			vi.advanceTimersByTime(1);
			cliQuotaActions.expireAll();
			await cliLoginActions.refreshStatus("claude");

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

			await cliLoginActions.refreshStatus("claude");

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});

		it("reads an account signed in as someone else, however recent the read", async () => {
			await readAt(WEEK);

			server.setStatuses([signedIn("claude", "grace@example.com")]);
			await cliLoginActions.refreshStatus("claude");

			expect(server.actions.cliQuotaRead.mock.calls).toEqual([["claude", ""]]);
		});
	});

	describe("forgetting", () => {
		// Signed in again — perhaps as someone else — the account starts from the
		// skeleton, not from the last sign-in's figures.
		it("drops the quota of an account signed out", async () => {
			follow();
			server.setStatuses([signedIn("claude")]);
			server.setQuota("claude", "", WEEK);
			await cliLoginActions.refreshStatus("claude");
			await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));

			server.actions.cliAuthLogout.mockResolvedValueOnce({
				agent: "claude",
				state: "signed_out",
			});
			await cliLoginActions.logout("claude");

			expect(read("claude")).toBeUndefined();
		});

		it("drops the quota read for another email", async () => {
			follow();
			server.setStatuses([signedIn("claude", "ada@example.com")]);
			server.setQuota("claude", "", WEEK);
			await cliLoginActions.refreshStatus("claude");
			await vi.waitFor(() => expect(read("claude")?.quota).toEqual(WEEK));

			holdQuotaRead();
			server.setStatuses([signedIn("claude", "grace@example.com")]);
			await cliLoginActions.refreshStatus("claude");

			expect(read("claude")).toMatchObject({
				reading: true,
				email: "grace@example.com",
			});
			expect(read("claude")?.quota).toBeUndefined();
		});

		it("drops the quota of an account taken off the list", async () => {
			follow();
			const withWork = makeOverview({
				clis: [
					{ agent: "claude", profiles: [] },
					{ agent: "codex", profiles: [{ id: WORK, name: "Work" }] },
				],
			});
			cliLoginActions.applyProfiles(withWork);
			server.setInspections([
				{ status: signedIn("codex", "ada@work.example", WORK) },
			]);
			await cliLoginActions.inspectProfile("codex", WORK);
			await vi.waitFor(() => expect(read("codex", WORK)?.reading).toBe(false));

			cliLoginActions.applyProfiles(makeOverview());

			expect(read("codex", WORK)).toBeUndefined();
		});
	});
});
