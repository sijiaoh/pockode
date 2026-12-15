// Mirrors server/cliauth's Quota and its parts; the contract is in
// docs/cli-quota-ui.md#the-rpc.

export type CliQuotaState = "ok" | "not_applicable" | "unavailable";

export interface QuotaWindow {
	/** What the window is; its name is written from this (`quotaWindowName`). */
	duration_mins: number;
	/** The model the limit is for ("Opus"); absent for the all-models window. */
	scope?: string;
	/** The figure to show, not clamped: it can go past 100. */
	used_percent: number;
	resets_at?: string;
	/** The CLI's own signal. Never inferred from `used_percent`. */
	reached: boolean;
}

export interface QuotaCredits {
	/** The CLI's string, shown as given. */
	balance?: string;
	unlimited: boolean;
}

/**
 * A business workspace stopping the account as a whole — no window is
 * `reached` for it.
 */
export interface WorkspaceLimit {
	/** The workspace's credits ran out, or a usage limit it sets was reached. */
	kind: "credits" | "usage";
	/** The signed-in user's place in the workspace: who can lift the limit. */
	role: "owner" | "member";
}

export interface CliQuota {
	state: CliQuotaState;
	/**
	 * ok: only the windows the CLI reported, in the order to draw them — the
	 * all-models ones shortest first, then the scoped ones.
	 */
	windows?: QuotaWindow[];
	/** Codex, when above zero or unlimited. */
	credits?: QuotaCredits;
	/** Codex, ok: the account's business workspace stops it. */
	workspace_limit?: WorkspaceLimit;
	/** unavailable */
	error?: string;
}

export interface CliQuotaReadResult {
	quota: CliQuota;
}

/** `short` for the summary line, `long` for the detail sheet. */
export type QuotaNameForm = "short" | "long";

const HOUR_MINS = 60;
const DAY_MINS = 24 * HOUR_MINS;
const WEEK_MINS = 7 * DAY_MINS;

function durationName(mins: number, form: QuotaNameForm): string {
	if (mins === WEEK_MINS) return form === "short" ? "Week" : "Weekly";
	const [count, short, long] =
		mins % DAY_MINS === 0
			? [mins / DAY_MINS, "d", "day"]
			: mins % HOUR_MINS === 0
				? [mins / HOUR_MINS, "h", "hour"]
				: [mins, "m", "minute"];
	return form === "short" ? `${count}${short}` : `${count}-${long}`;
}

/**
 * The window's name, written here and only here so the summary line and the
 * sheet cannot drift: `5h` / `5-hour`, `Week` / `Weekly`, and a scoped window
 * `Week (Opus)` / `Weekly · Opus`. The server sends no name, so the two CLIs'
 * words for the same window cannot disagree on screen.
 */
export function quotaWindowName(
	window: QuotaWindow,
	form: QuotaNameForm,
): string {
	const name = durationName(window.duration_mins, form);
	if (!window.scope) return name;
	return form === "short"
		? `${name} (${window.scope})`
		: `${name} · ${window.scope}`;
}
