import { formatCount } from "../../lib/hugeContent";
import { sgrPlainText } from "../../lib/sgr";
import type { BlockRecord, RunningOutput } from "../../types/shell";

/** Where: the usual signal numbers, which are the same on Linux and macOS. */
const SIGNALS: Record<number, string> = {
	1: "hung up",
	2: "interrupted",
	9: "killed",
	15: "terminated",
};

/** How a finished block's status badge is drawn (docs/shell-ui.md#outcomes). */
export type OutcomeKind = "succeeded" | "failed" | "signal" | "other";

/**
 * The outcome as the status badge words it (docs/shell-ui.md#outcomes), or
 * null for an exit with no code, which has nothing to say. `failed` is what is
 * drawn in the error colour, with the output's last lines: a death by signal
 * is not one.
 */
export function outcomeMeta(
	record: Pick<BlockRecord, "outcome" | "exit_code">,
): { kind: OutcomeKind; text: string } | null {
	switch (record.outcome) {
		case "exited": {
			const code = record.exit_code;
			if (code === undefined) return null;
			if (code === 0) return { kind: "succeeded", text: "Succeeded" };
			if (code >= 129 && code <= 159) {
				const signal = code - 128;
				return {
					kind: "signal",
					text: `Exit ${code} · ${SIGNALS[signal] ?? `signal ${signal}`}`,
				};
			}
			return { kind: "failed", text: `Exit ${code}` };
		}
		case "not_run":
		case "dropped":
			return { kind: "other", text: "Not run" };
		case "shell_exited":
			return { kind: "other", text: "Shell exited" };
		case "stopped":
			return { kind: "other", text: "Stopped" };
	}
}

/** The muted line a block ends with, for the outcomes that need saying. */
export function outcomeNote(record: BlockRecord): string | null {
	switch (record.outcome) {
		case "not_run":
			return "The shell didn't run this line — a syntax error, or an unfinished quote that was cancelled. Its message, if any, isn't kept.";
		case "dropped":
			return "Dropped from the queue — the shell stopped before it ran.";
		case "stopped":
			return "Stopped by Pockode — a restart, a shutdown, or this Shell being deleted.";
		default:
			return null;
	}
}

/**
 * What a screen reader is told once when a block finishes: its own words, not
 * the badge's, whose `·` reads badly aloud.
 */
export function spokenFinish(record: BlockRecord): string {
	const what = record.command ?? "A line typed into the previous command";
	switch (record.outcome) {
		case "exited": {
			const code = record.exit_code;
			if (code === undefined || code === 0) return `${what} finished`;
			const signal = code >= 129 && code <= 159 ? code - 128 : null;
			if (signal === null) return `${what} finished, exit ${code}`;
			return `${what} finished, exit ${code}, ${SIGNALS[signal] ?? `signal ${signal}`}`;
		}
		case "not_run":
			return `${what} was not run`;
		case "dropped":
			return `${what} was dropped from the queue`;
		case "shell_exited":
			return `${what} ended, and the shell exited`;
		case "stopped":
			return `${what} was stopped by Pockode`;
	}
}

/** The text that stands in for lines the server did not keep. */
export function omittedText(lines: number): string {
	return `·· ${formatCount(lines, "line")} not kept ··`;
}

/** A block's kept lines and where lines were cut out of them. */
export interface KeptOutput {
	lines: string[];
	/** `lines[after]` is the first line after the cut. */
	omitted?: { after: number; lines: number };
	/**
	 * The number of the last line, for lines that are the end of a longer
	 * output — what the history draws of huge output.
	 */
	lastNumber?: number;
}

/**
 * The output line number of `lines[index]`: what a drawn line is keyed by, so
 * a line keeps its node and its parse while the cut slides and the lines
 * before it in the array change.
 */
export function lineNumber(output: KeptOutput, index: number): number {
	if (output.lastNumber !== undefined) {
		return output.lastNumber - (output.lines.length - 1 - index);
	}
	const { omitted } = output;
	return omitted && index >= omitted.after ? index + omitted.lines : index;
}

export function recordOutput(record: {
	output?: string[];
	omitted?: { after: number; lines: number };
}): KeptOutput {
	return { lines: record.output ?? [], omitted: record.omitted };
}

/** The running block's lines: `[0, head_end)` then `[tail_start, total)`. */
export function runningOutput(output: RunningOutput | null): KeptOutput {
	if (!output) return { lines: [] };
	const cut = output.tail_start - output.head_end;
	return {
		lines: output.lines,
		omitted:
			cut > 0
				? {
						after: Math.min(output.head_end, output.lines.length),
						lines: cut,
					}
				: undefined,
	};
}

/**
 * The kept lines as one text, the omitted-lines marker its own line: raw for
 * the full-screen viewer, which parses the SGR itself, or plain for a copy.
 */
export function outputText(
	{ lines, omitted }: KeptOutput,
	plain: boolean,
): string {
	const out = plain ? lines.map(sgrPlainText) : lines.slice();
	if (omitted) out.splice(omitted.after, 0, omittedText(omitted.lines));
	return out.join("\n");
}
