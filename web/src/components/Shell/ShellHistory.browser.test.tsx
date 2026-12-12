import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { ShellView } from "../../lib/shellStore";
import { rest, settle } from "../../test/transcriptFixture";
import type { BlockRecord, ShellLive } from "../../types/shell";
import ShellHistory from "./ShellHistory";

const ROOT = "/Users/me/pockode";
/** Under three of these screens, so the newest block is drawn whole. */
const HEIGHT = 400;

const lines = (count: number, prefix: string) =>
	Array.from({ length: count }, (_, i) => `${prefix} ${i + 1}`);

const block = (seq: number, outputLines: number): BlockRecord => ({
	type: "block",
	seq,
	run_id: `r${seq}`,
	command: `cmd${seq}`,
	cwd: ROOT,
	submitted_at: "2026-12-10T09:00:59Z",
	started_at: "2026-12-10T09:01:00Z",
	ended_at: "2026-12-10T09:01:07Z",
	outcome: "exited",
	exit_code: 0,
	output: lines(outputLines, `out${seq}`),
});

const live = (extra: Partial<ShellLive> = {}): ShellLive => ({
	process: "ready",
	ended: false,
	shell: "zsh",
	cwd: ROOT,
	queued: [],
	masked_input: false,
	full_screen: false,
	...extra,
});

/** A view with `run` running, its output `outputLines` long. */
const running = (
	run: string,
	outputLines: number,
): Pick<ShellView, "live" | "output" | "runningSeenAt"> => ({
	live: live({
		process: "busy",
		running: {
			run_id: run,
			command: run,
			cwd: ROOT,
			started_at: "2026-12-10T09:02:00Z",
		},
	}),
	output: {
		run_id: run,
		head_end: outputLines,
		tail_start: outputLines,
		total: outputLines,
		lines: lines(outputLines, run),
	},
	runningSeenAt: Date.now(),
});

const view = (extra: Partial<ShellView> = {}): ShellView => ({
	shellId: "s1",
	status: "ready",
	error: null,
	unsupported: false,
	shell: null,
	live: live(),
	output: null,
	records: [],
	hasMore: false,
	runningSeenAt: null,
	deleted: false,
	olderLoading: false,
	olderError: null,
	pages: 0,
	snapshots: 1,
	...extra,
});

function Page({ v }: { v: ShellView }) {
	return (
		<div className="flex flex-col" style={{ height: HEIGHT }}>
			<ShellHistory view={v} root={ROOT} />
		</div>
	);
}

async function draw(v: ShellView) {
	const result = render(<Page v={v} />);
	await settle();
	return async (next: ShellView) => {
		result.rerender(<Page v={next} />);
		await settle();
	};
}

const scroller = () => screen.getByRole("log", { name: "Shell history" });

/** The history row holding the block that ran `command`. */
function rowOf(command: string): HTMLElement {
	const row = screen
		.getByRole("article", { name: command })
		.closest<HTMLElement>("[data-scroll-anchor]");
	if (!row) throw new Error(`no row for ${command}`);
	return row;
}
const viewTopOf = (command: string) =>
	rowOf(command).getBoundingClientRect().top -
	scroller().getBoundingClientRect().top;

function expectAtTopOf(command: string) {
	expect(Math.abs(viewTopOf(command))).toBeLessThanOrEqual(1);
}
function expectAtEnd() {
	const el = scroller();
	expect(el.scrollHeight - el.clientHeight - el.scrollTop).toBeLessThanOrEqual(
		1,
	);
}

describe("ShellHistory following in a real layout", () => {
	it("opens at the top of a last block taller than the view", async () => {
		await draw(view({ records: [block(1, 30), block(2, 60)] }));
		await screen.findByText("out2 60");
		expectAtTopOf("cmd2");
	});

	// Any moment the view spends past the stop on the way there races the
	// scroll event the browser sends for it, which reads as the reader going to
	// the end and lets the stop go: the test above failed that way in CI's WebKit
	// most of the time. A resize observer made after the history's is called
	// after it in the same delivery, so it sees every place opening takes the
	// view to, whichever way the race goes.
	it("opens without taking the view past the stop on the way", async () => {
		render(<Page v={view({ records: [block(1, 30), block(2, 60)] })} />);
		const el = scroller();
		const seen: number[] = [];
		const observer = new ResizeObserver(() => seen.push(el.scrollTop));
		observer.observe(el);
		el.addEventListener("scroll", () => seen.push(el.scrollTop));
		await screen.findByText("out2 60");
		await settle();
		observer.disconnect();
		expectAtTopOf("cmd2");
		expect(seen.length).toBeGreaterThan(0);
		expect(Math.max(...seen)).toBeLessThanOrEqual(el.scrollTop + 1);
	});

	it("opens at the end when the last block fits", async () => {
		await draw(view({ records: [block(1, 60), block(2, 3)] }));
		await screen.findByText("out2 3");
		expectAtEnd();
	});

	// The view is short for a moment when it is first placed — a soft keyboard
	// going away, the page settling around it — so the last row overflows it
	// and following stops at its top. Grown back, the row fits: there was
	// never a reason to stop there.
	it("lands at the end once the view grows back around a last row that fits", async () => {
		const { container } = render(
			<div className="flex flex-col" style={{ height: 100 }}>
				<ShellHistory
					view={view({ records: [block(1, 30), block(2, 10)] })}
					root={ROOT}
				/>
			</div>,
		);
		await screen.findByText("out2 10");
		await settle();
		expectAtTopOf("cmd2");

		const box = container.firstElementChild;
		if (!(box instanceof HTMLElement)) throw new Error("no box");
		box.style.height = `${HEIGHT}px`;
		await settle();
		await rest();
		expectAtEnd();
	});

	it("stays where the reader scrolled to though the row fits again", async () => {
		const { container } = render(
			<div className="flex flex-col" style={{ height: 100 }}>
				<ShellHistory
					view={view({ records: [block(1, 30), block(2, 10)] })}
					root={ROOT}
				/>
			</div>,
		);
		await screen.findByText("out2 10");
		await settle();
		scroller().scrollTop = 0;
		await rest();
		const before = viewTopOf("cmd1");

		const box = container.firstElementChild;
		if (!(box instanceof HTMLElement)) throw new Error("no box");
		box.style.height = `${HEIGHT}px`;
		await settle();
		await rest();
		expect(Math.abs(viewTopOf("cmd1") - before)).toBeLessThanOrEqual(1);
	});

	it("stops at the running block rather than the last record", async () => {
		const update = await draw(
			view({ records: [block(1, 60)], ...running("dev", 2) }),
		);
		await screen.findByText("dev 2");
		expectAtEnd();

		await update(view({ records: [block(1, 60)], ...running("dev", 60) }));
		expectAtTopOf("dev");
	});

	// Following down to the stop and no further: on screen the row only moves up,
	// and comes to rest at the top edge.
	it("never moves the running block down as its output reaches the stop", async () => {
		const records = [block(1, 30)];
		const update = await draw(view({ records, ...running("build", 2) }));
		await screen.findByText("build 2");
		let last = viewTopOf("build");
		for (const count of [6, 10, 14, 18, 22, 40]) {
			await update(view({ records, ...running("build", count) }));
			const now = viewTopOf("build");
			expect(now).toBeLessThanOrEqual(last + 1);
			expect(now).toBeGreaterThanOrEqual(-1);
			last = now;
		}
		expectAtTopOf("build");
	});

	it("lands as on opening when a snapshot replaces a paged history", async () => {
		const update = await draw(
			view({ records: [block(1, 30), block(2, 3)], pages: 1 }),
		);
		await screen.findByText("out2 3");
		scroller().scrollTop = 0;
		await rest();

		await update(
			view({ records: [block(1, 30), block(2, 3), block(3, 60)], pages: 0 }),
		);
		await screen.findByText("out3 60");
		expectAtTopOf("cmd3");
	});

	// The replacing snapshot keeps the row's element (it is keyed by its run),
	// so going past its top before must not carry over.
	it("stops at a row again after a snapshot, though the reader went past it", async () => {
		const records = [block(1, 30), block(2, 60)];
		const update = await draw(view({ records, pages: 1 }));
		await screen.findByText("out2 60");
		expectAtTopOf("cmd2");
		await userEvent.click(
			screen.getByRole("button", { name: /Scroll to bottom/ }),
		);
		await settle();
		expectAtEnd();

		await update(view({ records, pages: 0 }));
		expectAtTopOf("cmd2");
	});
});

// The button only shows away from the end, so the reader is put at the top of
// a running block taller than the view, which is where opening lands.
describe("ShellHistory's scroll button while output arrives", () => {
	const scrollButton = () =>
		screen.findByRole("button", { name: /^Scroll to bottom/ });

	it("says output is arriving for 2 s after each flush, not merely while running", async () => {
		const records = [block(1, 3)];
		const update = await draw(view({ records, ...running("dev", 60) }));
		await screen.findByText("dev 60");
		expectAtTopOf("dev");
		// Opening on output already there is not an arrival.
		expect(await scrollButton()).toHaveAccessibleName("Scroll to bottom");

		await update(view({ records, ...running("dev", 61) }));
		const button = await scrollButton();
		expect(button).toHaveAccessibleName("Scroll to bottom, output arriving");
		// The keyframes really are compiled and applied; the browsers here run
		// without a reduced-motion preference.
		const arrow = button.querySelector("svg");
		if (!arrow) throw new Error("no arrow");
		expect(getComputedStyle(arrow).animationName).toBe("arriving-nudge");
		// Quiet since: back to what arrived since the reader left.
		expect(
			await screen.findByRole("button", {
				name: "Scroll to bottom, new output",
			}),
		).toBeInTheDocument();
	});

	it("stops saying so the moment the block ends, and not for a snapshot", async () => {
		const records = [block(1, 3)];
		const update = await draw(view({ records, ...running("dev", 60) }));
		await screen.findByText("dev 60");

		await update(view({ records, ...running("dev", 60), snapshots: 2 }));
		expect((await scrollButton()).getAttribute("aria-label")).not.toMatch(
			/arriving/,
		);

		await update(view({ records, ...running("dev", 61), snapshots: 2 }));
		expect(await scrollButton()).toHaveAccessibleName(
			"Scroll to bottom, output arriving",
		);
		const ended = { ...block(2, 61), run_id: "dev", command: "dev" };
		await update(view({ records: [...records, ended], snapshots: 2 }));
		expect((await scrollButton()).getAttribute("aria-label")).not.toMatch(
			/arriving/,
		);
	});
});
