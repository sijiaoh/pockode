import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { BlockRecord, ShellLive } from "../../types/shell";
import { FullScreenHost } from "../Chat/FullScreenHost";
import { type BlockContext, RunBlock } from "./ShellBlock";

const ROOT = "/w";
const context: BlockContext = { root: ROOT, view: null, commandActions: null };

const live: ShellLive = {
	process: "busy",
	ended: false,
	shell: "zsh",
	cwd: ROOT,
	queued: [],
	masked_input: false,
	full_screen: false,
};

const numbered = (n: number, width = 0) =>
	Array.from({ length: n }, (_, i) => `line ${i + 1}`.padEnd(width, "."));

const record = (output: string[], extra: Partial<BlockRecord> = {}) =>
	({
		type: "block",
		seq: 1,
		run_id: "r1",
		command: "git log",
		cwd: ROOT,
		started_at: "2026-12-10T09:01:00Z",
		ended_at: "2026-12-10T09:01:07Z",
		outcome: "exited",
		exit_code: 0,
		output,
		...extra,
	}) satisfies BlockRecord;

function running(lines: string[]) {
	return {
		head: { run_id: "r1", command: "npm run dev", cwd: ROOT },
		live,
		output: {
			run_id: "r1",
			head_end: lines.length,
			tail_start: lines.length,
			total: lines.length,
			lines,
		},
		seenAt: Date.now(),
	};
}

const line = (n: number) => screen.queryByText(`line ${n}`);
/** The box a failure's last lines are drawn in, in the error colour. */
const failureOf = (el: Element | null) => el?.closest("div.text-th-error");
const opener = (name: string) => screen.getByRole("button", { name });
const precedes = (a: Element | null, b: Element | null) =>
	Boolean(
		a && b && a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING,
	);

describe("BlockOutput past huge", () => {
	it("draws a whole block's head, then the button, then its tail", () => {
		render(
			<FullScreenHost>
				<RunBlock record={record(numbered(10_000))} newest context={context} />
			</FullScreenHost>,
		);
		const button = opener("Open full output, 10,000 lines");
		expect(button).toHaveTextContent("Open full output · 10,000 lines");
		expect(precedes(line(1), line(40))).toBe(true);
		expect(precedes(line(40), button)).toBe(true);
		expect(precedes(button, line(9961))).toBe(true);
		expect(precedes(line(9961), line(10_000))).toBe(true);
		expect(line(41)).toBeNull();
		expect(line(9960)).toBeNull();
		// Drawn whole, never cut: nothing to open in place.
		expect(screen.queryByRole("button", { name: /^Show/ })).toBeNull();
	});

	it("keeps a failure's last lines red in the tail", () => {
		render(
			<FullScreenHost>
				<RunBlock
					record={record(numbered(10_000), { exit_code: 1 })}
					newest
					context={context}
				/>
			</FullScreenHost>,
		);
		expect(failureOf(line(10_000))).toHaveTextContent(
			/^line 9996line 9997.*line 10000$/,
		);
		expect(failureOf(line(9995))).toBeNull();
		expect(failureOf(line(1))).toBeNull();
	});

	it("draws 80 lines or fewer once each: the tail is the rest after the head", () => {
		// Long enough lines to be huge in few of them.
		const lines = numbered(60, 300);
		render(
			<FullScreenHost>
				<RunBlock record={record(lines)} newest context={context} />
			</FullScreenHost>,
		);
		const button = opener("Open full output, 60 lines");
		const drawn = (n: number) => screen.queryAllByText(lines[n - 1]);
		for (let n = 1; n <= 60; n++) expect(drawn(n)).toHaveLength(1);
		expect(precedes(drawn(40)[0], button)).toBe(true);
		expect(precedes(button, drawn(41)[0])).toBe(true);
	});

	it("follows a running block's live end under its head", () => {
		const { rerender } = render(
			<FullScreenHost>
				<RunBlock running={running(numbered(5000))} context={context} />
			</FullScreenHost>,
		);
		expect(line(1)).not.toBeNull();
		expect(line(5000)).not.toBeNull();
		rerender(
			<FullScreenHost>
				<RunBlock running={running(numbered(5100))} context={context} />
			</FullScreenHost>,
		);
		expect(line(1)).not.toBeNull();
		expect(line(5000)).toBeNull();
		expect(line(5100)).not.toBeNull();
		expect(precedes(opener("Open full output, 5,100 lines"), line(5100))).toBe(
			true,
		);
	});

	it("leaves an older block clamped and read from its end", () => {
		render(
			<FullScreenHost>
				<RunBlock
					record={record(numbered(10_000))}
					newest={false}
					context={context}
				/>
			</FullScreenHost>,
		);
		expect(line(1)).toBeNull();
		expect(line(10_000)).not.toBeNull();
		expect(
			precedes(opener("Open full output, 10,000 lines"), line(10_000)),
		).toBe(true);
	});
});
