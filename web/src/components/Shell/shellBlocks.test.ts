import { describe, expect, it } from "vitest";
import type { BlockRecord } from "../../types/shell";
import {
	lineNumber,
	outcomeMeta,
	outputText,
	runningOutput,
	spokenFinish,
} from "./shellBlocks";

describe("outcomeMeta", () => {
	it("marks a success quietly, and says nothing of an exit with no code", () => {
		expect(outcomeMeta({ outcome: "exited", exit_code: 0 })).toEqual({
			kind: "succeeded",
			text: "Succeeded",
		});
		expect(outcomeMeta({ outcome: "exited" })).toBeNull();
	});

	it("calls an ordinary non-zero exit a failure", () => {
		expect(outcomeMeta({ outcome: "exited", exit_code: 1 })).toEqual({
			kind: "failed",
			text: "Exit 1",
		});
		expect(outcomeMeta({ outcome: "exited", exit_code: 255 })?.kind).toBe(
			"failed",
		);
	});

	it("names a death by signal without calling it a failure", () => {
		expect(outcomeMeta({ outcome: "exited", exit_code: 130 })).toEqual({
			kind: "signal",
			text: "Exit 130 · interrupted",
		});
		expect(outcomeMeta({ outcome: "exited", exit_code: 137 })?.text).toBe(
			"Exit 137 · killed",
		);
		expect(outcomeMeta({ outcome: "exited", exit_code: 134 })?.text).toBe(
			"Exit 134 · signal 6",
		);
	});

	it("says what happened to a block that did not exit", () => {
		expect(outcomeMeta({ outcome: "dropped" })).toEqual({
			kind: "other",
			text: "Not run",
		});
		expect(outcomeMeta({ outcome: "stopped" })?.text).toBe("Stopped");
	});
});

describe("runningOutput", () => {
	it("marks the lines cut between the head and the tail", () => {
		const kept = runningOutput({
			run_id: "r",
			head_end: 2,
			tail_start: 10,
			total: 12,
			lines: ["a", "b", "y", "z"],
		});
		expect(kept.omitted).toEqual({ after: 2, lines: 8 });
		expect(outputText(kept, true)).toBe("a\nb\n·· 8 lines not kept ··\ny\nz");
	});

	it("marks nothing while nothing was cut", () => {
		const kept = runningOutput({
			run_id: "r",
			head_end: 3,
			tail_start: 3,
			total: 3,
			lines: ["a", "b", "c"],
		});
		expect(kept.omitted).toBeUndefined();
	});
});

describe("outputText", () => {
	it("keeps SGR for the viewer and drops it for a copy", () => {
		const kept = { lines: ["\x1b[31mred\x1b[0m"] };
		expect(outputText(kept, false)).toBe("\x1b[31mred\x1b[0m");
		expect(outputText(kept, true)).toBe("red");
	});
});

describe("lineNumber", () => {
	it("numbers the lines after a cut past the lines cut", () => {
		const kept = { lines: ["a", "b", "y"], omitted: { after: 2, lines: 8 } };
		expect([0, 1, 2].map((i) => lineNumber(kept, i))).toEqual([0, 1, 10]);
	});

	it("numbers the end of an output back from its last line", () => {
		const kept = { lines: ["y", "z"], lastNumber: 41 };
		expect([0, 1].map((i) => lineNumber(kept, i))).toEqual([40, 41]);
	});
});

describe("spokenFinish", () => {
	const record = (extra: Partial<BlockRecord>): BlockRecord => ({
		type: "block",
		seq: 1,
		run_id: "r",
		command: "npm test",
		cwd: "/p",
		outcome: "exited",
		...extra,
	});

	it("says the outcome in words, without the meta line's signs", () => {
		expect(spokenFinish(record({ exit_code: 0 }))).toBe("npm test finished");
		expect(spokenFinish(record({ exit_code: 130 }))).toBe(
			"npm test finished, exit 130, interrupted",
		);
		expect(spokenFinish(record({ outcome: "not_run" }))).toBe(
			"npm test was not run",
		);
	});
});
