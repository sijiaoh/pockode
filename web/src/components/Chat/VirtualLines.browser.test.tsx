import { render } from "@testing-library/react";
import { useRef } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { LINE_INDEX_ATTR, VirtualLines } from "./VirtualLines";

/**
 * Lines whose wrapped heights differ from the estimate and from each other,
 * so measuring a row moves every row below it — what the place is kept
 * across. `from` numbers them in the whole output.
 */
function makeLines(count: number, from = 0): string[] {
	return Array.from({ length: count }, (_, i) => {
		const n = from + i;
		return `line ${n} ${"word ".repeat((n * 7) % 23)}`;
	});
}

interface ViewProps {
	lines: string[];
	firstLine?: number;
	wrap?: boolean;
	fromEnd?: boolean;
}

function View({ lines, firstLine, wrap = true, fromEnd = false }: ViewProps) {
	const scrollerRef = useRef<HTMLDivElement>(null);
	return (
		<div
			ref={scrollerRef}
			data-testid="scroller"
			className="relative h-60 w-60 overflow-auto p-3 text-xs"
		>
			<p>Above the lines</p>
			<VirtualLines
				scrollerRef={scrollerRef}
				count={lines.length}
				lines={lines}
				firstLine={firstLine}
				estimateRowHeight={16}
				wrap={wrap}
				columns={Math.max(...lines.map((line) => line.length))}
				fromEnd={fromEnd}
				renderRow={(index) => lines[index]}
			/>
		</div>
	);
}

const nextFrame = () =>
	new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));

/**
 * Frames enough for rows to be measured, corrections written and their scroll
 * events delivered — and for WebKit's wheel hold (150ms) to have passed, and
 * any scroll still animating to have stopped: Linux WebKit glides a wheel's
 * distance over a few hundred milliseconds.
 */
async function settle() {
	await new Promise((resolve) => setTimeout(resolve, 300));
	let still = 0;
	let last = scroller().scrollTop;
	// A glide lasts a few hundred milliseconds; one still going after two
	// seconds is the view being pulled back and forth, not coming to rest.
	for (let frames = 0; still < 5; frames++) {
		if (frames > 120) throw new Error("the scroller never came to rest");
		await nextFrame();
		const top = scroller().scrollTop;
		still = top === last ? still + 1 : 0;
		last = top;
	}
}

function scroller(): HTMLElement {
	return document.querySelector('[data-testid="scroller"]') as HTMLElement;
}

/** The drawn row of the line `text` starts with, by its text. */
function rowOf(line: string): HTMLElement {
	const row = [
		...scroller().querySelectorAll<HTMLElement>(`[${LINE_INDEX_ATTR}]`),
	].find((element) => element.textContent?.startsWith(`${line} `));
	if (!row) throw new Error(`"${line}" is not drawn`);
	return row;
}

/** Where a line's row starts, from the scroller's top edge. */
function topOf(line: string): number {
	return (
		rowOf(line).getBoundingClientRect().top -
		scroller().getBoundingClientRect().top
	);
}

/** The line whose row the scroller's top edge is in. */
function lineAtTop(): string {
	const top = scroller().getBoundingClientRect().top;
	const row = [
		...scroller().querySelectorAll<HTMLElement>(`[${LINE_INDEX_ATTR}]`),
	].find((element) => {
		const box = element.getBoundingClientRect();
		return box.top <= top + 1 && box.bottom > top + 1;
	});
	if (!row?.textContent) throw new Error("no row at the top");
	return row.textContent.split(" ").slice(0, 2).join(" ");
}

/** How far the view is from the end it can scroll to. */
function fromBottom(): number {
	const el = scroller();
	return el.scrollHeight - el.scrollTop - el.clientHeight;
}

/**
 * Scrolls as a reader does, with the wheel, one notch at a time, each left to
 * come to rest: Linux WebKit glides a notch, and one sent mid-glide restarts
 * it from where the last had got to (docs/testing.md#red-on-one-platform-only).
 */
async function wheel(y: number, times = 1) {
	for (let i = 0; i < times; i++) {
		await userEvent.wheel(scroller(), { delta: { y } });
		await settle();
	}
}

// A pixel of tolerance: the browsers round scroll offsets to whole (WebKit)
// or device pixels.
const SAME_PLACE = 1.5;

describe("VirtualLines keeps the reader's place", () => {
	it("across the wrap being switched, both ways", async () => {
		const lines = makeLines(400);
		const { rerender } = render(<View lines={lines} />);
		await settle();
		await wheel(400, 6);
		expect(scroller().scrollTop).toBeGreaterThan(1000);
		const line = lineAtTop();
		const before = topOf(line);

		rerender(<View lines={lines} wrap={false} />);
		await settle();
		expect(Math.abs(topOf(line) - before)).toBeLessThan(SAME_PLACE);

		rerender(<View lines={lines} wrap />);
		await settle();
		expect(Math.abs(topOf(line) - before)).toBeLessThan(SAME_PLACE);
	});

	it("while live output arrives and loses its head", async () => {
		let lines = makeLines(200);
		const { rerender } = render(<View lines={lines} firstLine={0} fromEnd />);
		await settle();
		expect(fromBottom()).toBeLessThan(2);

		await wheel(-300, 3);
		expect(fromBottom()).toBeGreaterThan(300);
		const line = lineAtTop();
		const before = topOf(line);

		// Each arrival adds 20 lines and drops as many from the head: the
		// reader's line moves to a lower index each time.
		for (let dropped = 20; dropped <= 60; dropped += 20) {
			lines = makeLines(200, dropped);
			rerender(<View lines={lines} firstLine={dropped} fromEnd />);
			await settle();
			expect(Math.abs(topOf(line) - before)).toBeLessThan(SAME_PLACE);
		}
	});

	it("across the hand-off from live output to the whole result", async () => {
		const live = makeLines(200, 300);
		const { rerender } = render(<View lines={live} firstLine={300} fromEnd />);
		await settle();
		await wheel(-300, 3);
		expect(fromBottom()).toBeGreaterThan(300);
		const line = lineAtTop();
		const before = topOf(line);

		rerender(<View lines={makeLines(500)} fromEnd />);
		await settle();
		expect(Math.abs(topOf(line) - before)).toBeLessThan(SAME_PLACE);
	});

	it("when the lines change while a wheel is still being corrected for", async () => {
		const lines = makeLines(400);
		const { rerender } = render(<View lines={lines} fromEnd />);
		await settle();
		// Away from the end first, at rest, so the view is off the end however
		// little of the burst below Linux WebKit has glided by the time the
		// lines change.
		await wheel(-300, 2);
		expect(fromBottom()).toBeGreaterThan(300);

		// Up into rows not measured yet, with no pause: each one measured above
		// the view moves the rows, and in WebKit the virtualizer holds those
		// corrections until the wheel has been still for 150ms. Whether the
		// change below lands inside that window depends on how fast the
		// browser answers, so this case is best-effort about the hold; the
		// change landing while the wheel is the latest gesture it always is.
		for (let i = 0; i < 3; i++) {
			await userEvent.wheel(scroller(), { delta: { y: -300 } });
		}
		await nextFrame();
		await nextFrame();
		const line = lineAtTop();
		const before = topOf(line);

		rerender(<View lines={lines} wrap={false} fromEnd />);
		await settle();
		expect(Math.abs(topOf(line) - before)).toBeLessThan(SAME_PLACE);
	});

	it("when the lines change under a finger still on the view", async () => {
		const lines = makeLines(400);
		const { rerender } = render(<View lines={lines} />);
		await settle();
		await wheel(400, 6);
		const line = lineAtTop();
		const before = topOf(line);

		// A finger down, which a fling would follow: the place is put back by
		// writing the scroller itself, never by a scroll command the
		// virtualizer would first stop the fling for.
		scroller().dispatchEvent(
			new PointerEvent("pointerdown", { pointerType: "touch", bubbles: true }),
		);
		rerender(<View lines={lines} wrap={false} />);
		await settle();
		expect(Math.abs(topOf(line) - before)).toBeLessThan(SAME_PLACE);
		window.dispatchEvent(new PointerEvent("pointerup", { bubbles: true }));
	});

	it("follows the end while the reader is there", async () => {
		let lines = makeLines(200);
		const { rerender } = render(<View lines={lines} fromEnd />);
		await settle();
		expect(fromBottom()).toBeLessThan(2);

		for (let more = 220; more <= 300; more += 40) {
			lines = makeLines(more);
			rerender(<View lines={lines} fromEnd />);
			await settle();
			expect(fromBottom()).toBeLessThan(2);
			const last = rowOf(`line ${more - 1}`).getBoundingClientRect();
			expect(last.bottom).toBeLessThanOrEqual(
				scroller().getBoundingClientRect().bottom + 1,
			);
		}
	});
});
