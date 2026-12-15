import { describe, expect, it } from "vitest";
import type { CliQuota, QuotaWindow } from "../types/cliQuota";
import {
	formatQuotaPercent,
	formatResetTime,
	quotaLevel,
	quotaSummary,
	workspaceLimitWords,
} from "./cliQuota";

// Thursday. Every case names its zone, as dateTime.test.ts explains.
const NOW = new Date("2026-10-22T12:00:00Z");
const ZONE = "UTC";

const FIVE_HOURS: QuotaWindow = {
	duration_mins: 300,
	used_percent: 12.4,
	resets_at: "2026-10-22T14:18:00Z",
	reached: false,
};
const WEEK: QuotaWindow = {
	duration_mins: 10080,
	used_percent: 3,
	resets_at: "2026-10-26T09:00:00Z",
	reached: false,
};
const OPUS: QuotaWindow = {
	duration_mins: 10080,
	scope: "Opus",
	used_percent: 40,
	resets_at: "2026-10-26T09:00:00Z",
	reached: false,
};

const ok = (...windows: QuotaWindow[]): CliQuota => ({ state: "ok", windows });
const summary = (quota: CliQuota) => quotaSummary(quota, NOW, ZONE);

describe("formatQuotaPercent", () => {
	it.each([
		[12.9, "12%"],
		[99.6, "99%"],
		[0, "0%"],
		[130, "130%"],
	])("%d reads %s", (used_percent, expected) => {
		expect(formatQuotaPercent({ ...WEEK, used_percent })).toBe(expected);
	});
});

describe("quotaLevel", () => {
	it.each([
		[74.9, "normal"],
		[75, "warning"],
		[89.9, "warning"],
		[90, "error"],
	])("%d%% is %s", (used_percent, expected) => {
		expect(quotaLevel({ ...WEEK, used_percent })).toBe(expected);
	});

	it("is an error once reached, whatever the figure", () => {
		expect(quotaLevel({ ...WEEK, used_percent: 30, reached: true })).toBe(
			"error",
		);
	});
});

describe("formatResetTime", () => {
	it.each([
		["2026-10-22T14:18:00Z", "in 2h 18m"],
		["2026-10-22T12:45:00Z", "in 45m"],
		["2026-10-23T11:59:00Z", "in 23h 59m"],
		["2026-10-23T12:00:00Z", "Fri 12:00"],
		["2026-10-26T09:00:00Z", "Mon 09:00"],
	])("%s reads %s", (iso, expected) => {
		expect(formatResetTime(iso, NOW, ZONE)).toBe(expected);
	});

	it("leaves a missing or unreadable time out", () => {
		expect(formatResetTime(undefined, NOW, ZONE)).toBeUndefined();
		expect(formatResetTime("soon", NOW, ZONE)).toBeUndefined();
	});
});

describe("quotaSummary", () => {
	it("lists the all-models windows in the server's order", () => {
		expect(summary(ok(FIVE_HOURS, WEEK, OPUS))).toEqual({
			text: "5h 12% · Week 3%",
			reached: false,
		});
	});

	it("names no 5h window when only the weekly one is reported", () => {
		expect(summary(ok(WEEK)).text).toBe("Week 3%");
	});

	it("adds a scoped window from 75%", () => {
		expect(summary(ok(WEEK, { ...OPUS, used_percent: 74.9 })).text).toBe(
			"Week 3%",
		);
		expect(summary(ok(WEEK, { ...OPUS, used_percent: 81.2 })).text).toBe(
			"Week 3% · Week (Opus) 81%",
		);
	});

	it("still says something when every window is scoped", () => {
		expect(summary(ok(OPUS)).text).toBe("Week (Opus) 40%");
	});

	it("is the reached window alone", () => {
		expect(
			summary(ok(FIVE_HOURS, { ...WEEK, used_percent: 100, reached: true })),
		).toEqual({ text: "Week limit reached · resets Mon 09:00", reached: true });
	});

	it("names a scoped window when it is the one reached", () => {
		expect(summary(ok(WEEK, { ...OPUS, reached: true })).text).toBe(
			"Week (Opus) limit reached · resets Mon 09:00",
		);
	});

	it("prefers an all-models window to a scoped one", () => {
		const opusLater = {
			...OPUS,
			reached: true,
			resets_at: "2026-10-27T09:00:00Z",
		};
		expect(
			summary(ok({ ...FIVE_HOURS, reached: true }, WEEK, opusLater)).text,
		).toBe("5h limit reached · resets in 2h 18m");
	});

	it("picks the reached window that resets last", () => {
		expect(
			summary(ok({ ...FIVE_HOURS, reached: true }, { ...WEEK, reached: true }))
				.text,
		).toBe("Week limit reached · resets Mon 09:00");
	});

	it("leaves the reset out when it is not known", () => {
		expect(
			summary(ok({ ...WEEK, resets_at: undefined, reached: true })).text,
		).toBe("Week limit reached");
	});

	it("takes the server's word for reached, not the figure", () => {
		expect(summary(ok({ ...WEEK, used_percent: 100 })).text).toBe("Week 100%");
		expect(summary(ok({ ...FIVE_HOURS, reached: true })).text).toBe(
			"5h limit reached · resets in 2h 18m",
		);
	});

	it("is the workspace limit alone, over a reached window", () => {
		expect(
			summary({
				...ok(FIVE_HOURS, { ...WEEK, reached: true }),
				workspace_limit: { kind: "credits", role: "member" },
			}),
		).toEqual({ text: "Workspace out of credits", reached: true });
	});

	it("names a workspace limit even with no window to draw", () => {
		expect(
			summary({
				state: "ok",
				workspace_limit: { kind: "usage", role: "owner" },
			}),
		).toEqual({ text: "Workspace usage limit reached", reached: true });
	});

	it.each<[CliQuota, string]>([
		[{ state: "ok" }, "No usage limits reported"],
		[{ state: "ok", windows: [] }, "No usage limits reported"],
		[{ state: "not_applicable" }, "No plan usage limits"],
		[{ state: "unavailable", error: "boom" }, "Couldn't read usage limits"],
	])("says what %o came to", (quota, text) => {
		expect(summary(quota)).toEqual({ text, reached: false });
	});
});

describe("workspaceLimitWords", () => {
	it.each([
		[
			"credits",
			"owner",
			"Workspace out of credits",
			"Add credits to the workspace to continue.",
		],
		[
			"credits",
			"member",
			"Workspace out of credits",
			"Ask your workspace owner to add credits.",
		],
		[
			"usage",
			"owner",
			"Workspace usage limit reached",
			"Raise the workspace's usage limit to continue.",
		],
		[
			"usage",
			"member",
			"Workspace usage limit reached",
			"Ask your workspace owner to raise your limit.",
		],
	] as const)(
		"%s / %s: who can lift it decides the advice",
		(kind, role, title, advice) => {
			expect(workspaceLimitWords({ kind, role })).toEqual({ title, advice });
		},
	);
});
