import { describe, expect, it } from "vitest";
import { type QuotaWindow, quotaWindowName } from "./cliQuota";

const window = (duration_mins: number, scope?: string): QuotaWindow => ({
	duration_mins,
	scope,
	used_percent: 0,
	reached: false,
});

describe("quotaWindowName", () => {
	it.each([
		[300, "5h", "5-hour"],
		[10080, "Week", "Weekly"],
		[4320, "3d", "3-day"],
		[120, "2h", "2-hour"],
		[90, "90m", "90-minute"],
	])("%d minutes is %s / %s", (mins, short, long) => {
		expect(quotaWindowName(window(mins), "short")).toBe(short);
		expect(quotaWindowName(window(mins), "long")).toBe(long);
	});

	it("names a scoped window's model", () => {
		expect(quotaWindowName(window(10080, "Opus"), "short")).toBe("Week (Opus)");
		expect(quotaWindowName(window(10080, "Opus"), "long")).toBe(
			"Weekly · Opus",
		);
	});
});
