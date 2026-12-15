import {
	type CliQuota,
	type QuotaWindow,
	quotaWindowName,
} from "../types/cliQuota";
import { formatWeekdayTime, isInstant } from "./dateTime";
import { formatTimeLeft } from "./relativeTime";
import { type UsageLevel, usageLevel } from "./usageThreshold";

// The formatting rules of docs/cli-quota-ui.md#formatting and the summary
// line's composition, shared by the account row and the detail sheet.

const DAY_MS = 24 * 60 * 60 * 1000;

/**
 * The whole percentage, rounded down: rounded up, 99.6% on a window that is
 * not reached would read `100%` beside words saying it is not.
 */
export const quotaPercent = (window: QuotaWindow) =>
	Math.floor(window.used_percent);

export const formatQuotaPercent = (window: QuotaWindow) =>
	`${quotaPercent(window)}%`;

/**
 * usage-display-ui's thresholds on the figure shown, and `error` on a reached
 * window whatever its figure — a workspace limit can stop an account short of
 * 100%.
 */
export const quotaLevel = (window: QuotaWindow): UsageLevel =>
	window.reached ? "error" : usageLevel(quotaPercent(window) / 100);

/**
 * `in 2h 18m` within 24 hours, `Mon 09:00` beyond; undefined when there is no
 * readable time, so the caller leaves its reset words out rather than showing
 * a raw value.
 */
export function formatResetTime(
	resetsAt: string | undefined,
	now: Date = new Date(),
	timeZone?: string,
): string | undefined {
	if (!isInstant(resetsAt)) return undefined;
	return new Date(resetsAt).getTime() - now.getTime() < DAY_MS
		? formatTimeLeft(resetsAt, now)
		: formatWeekdayTime(resetsAt, timeZone);
}

export interface QuotaSummary {
	text: string;
	/** Drawn in the error colour, the line's only colour. */
	reached: boolean;
}

// A reset time that cannot be read sorts as the latest: nothing says the
// account is back before it.
const resetsAtMs = (window: QuotaWindow) =>
	isInstant(window.resets_at)
		? new Date(window.resets_at).getTime()
		: Number.POSITIVE_INFINITY;

/**
 * The reached window the line names: an all-models one over a scoped one, then
 * the one resetting last — when the account can be used again.
 */
function blockingWindow(windows: QuotaWindow[]): QuotaWindow | undefined {
	let pick: QuotaWindow | undefined;
	for (const w of windows) {
		if (!w.reached) continue;
		if (
			!pick ||
			(!w.scope && pick.scope) ||
			(!w.scope === !pick.scope && resetsAtMs(w) > resetsAtMs(pick))
		) {
			pick = w;
		}
	}
	return pick;
}

/**
 * The summary line under a signed-in account row, for a read that has
 * answered (docs/cli-quota-ui.md#the-summary-line).
 */
export function quotaSummary(
	quota: CliQuota,
	now: Date = new Date(),
	timeZone?: string,
): QuotaSummary {
	if (quota.state === "not_applicable") {
		return { text: "No plan usage limits", reached: false };
	}
	if (quota.state === "unavailable") {
		return { text: "Couldn't read usage limits", reached: false };
	}
	const windows = quota.windows ?? [];
	if (windows.length === 0) {
		return { text: "No usage limits reported", reached: false };
	}

	const blocking = blockingWindow(windows);
	if (blocking) {
		const reset = formatResetTime(blocking.resets_at, now, timeZone);
		const name = quotaWindowName(blocking, "short");
		return {
			text: reset
				? `${name} limit reached · resets ${reset}`
				: `${name} limit reached`,
			reached: true,
		};
	}

	// A scoped window joins only once it is close, so a plan with several
	// models does not push the line past a phone's width while nothing is. A
	// CLI reporting scoped windows alone still gets a line rather than none.
	const shown = windows.filter((w) => !w.scope || quotaLevel(w) !== "normal");
	return {
		text: (shown.length > 0 ? shown : windows)
			.map((w) => `${quotaWindowName(w, "short")} ${formatQuotaPercent(w)}`)
			.join(" · "),
		reached: false,
	};
}
