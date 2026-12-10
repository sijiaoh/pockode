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

/**
 * The outcome as the meta line words it (docs/shell-ui.md#outcomes), or null
 * for a success, which says nothing. `failed` is what is drawn in the error
 * colour, with the output's last lines: a death by signal is not one.
 */
export function outcomeMeta(
	record: Pick<BlockRecord, "outcome" | "exit_code">,
): { text: string; failed: boolean } | null {
	switch (record.outcome) {
		case "exited": {
			const code = record.exit_code;
			if (code === undefined || code === 0) return null;
			if (code >= 129 && code <= 159) {
				const signal = code - 128;
				return {
					text: `exit ${code} · ${SIGNALS[signal] ?? `signal ${signal}`}`,
					failed: false,
				};
			}
			return { text: `✗ exit ${code}`, failed: true };
		}
		case "not_run":
		case "dropped":
			return { text: "Not run", failed: false };
		case "shell_exited":
			return { text: "Shell exited", failed: false };
		case "stopped":
			return { text: "Stopped", failed: false };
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
 * the meta line's, whose `·` and `✗` read badly aloud.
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
