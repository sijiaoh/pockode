/**
 * usage-display-ui's thresholds: where a level stops being a fact and becomes a
 * warning, then an error. One copy, so the context bar and the plan-usage bars
 * cannot turn colour at different levels (docs/usage-display-ui.md,
 * docs/cli-quota-ui.md#formatting).
 */
const WARNING_RATIO = 0.75;
const ERROR_RATIO = 0.9;

export type UsageLevel = "normal" | "warning" | "error";

/** The level of a ratio of used to available, `0.9` being 90%. */
export function usageLevel(ratio: number): UsageLevel {
	if (ratio >= ERROR_RATIO) return "error";
	if (ratio >= WARNING_RATIO) return "warning";
	return "normal";
}

const TEXT: Record<UsageLevel, string> = {
	normal: "text-th-accent",
	warning: "text-th-warning",
	error: "text-th-error",
};

const FILL: Record<UsageLevel, string> = {
	normal: "bg-th-accent",
	warning: "bg-th-warning",
	error: "bg-th-error",
};

export const usageTextClass = (level: UsageLevel) => TEXT[level];
export const usageFillClass = (level: UsageLevel) => FILL[level];
