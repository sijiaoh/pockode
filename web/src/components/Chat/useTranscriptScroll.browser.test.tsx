import { act, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { rest, settle } from "../../test/transcriptFixture";
import { anchorCandidateProps } from "./scrollAnchor";
import {
	type TranscriptScroll,
	useTranscriptScroll,
} from "./useTranscriptScroll";

interface Row {
	id: string;
	height: number;
}

/** The hook's latest return, for the test to read and to press the button with. */
let scroll: TranscriptScroll | null = null;

afterEach(() => {
	scroll = null;
});

/**
 * Rows of fixed heights in the layout every transcript uses: a scroller, the
 * track whose height the hook writes, the rows laid on its bottom edge.
 */
function Rows({
	rows,
	stopAt,
}: {
	rows: Row[];
	stopAt?: () => HTMLElement | null;
}) {
	const scrollRef = useRef<HTMLDivElement>(null);
	const trackRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const last = rows.at(-1);
	scroll = useTranscriptScroll({
		scrollRef,
		trackRef,
		contentRef,
		tail: [last?.id, last?.height],
		stopAt,
	});
	return (
		<div className="flex flex-col" style={{ height: 300 }}>
			<div
				ref={scrollRef}
				data-testid="scroller"
				className="h-full overflow-y-auto [overflow-anchor:none]"
			>
				<div ref={trackRef} className="flex min-h-full flex-col justify-end">
					<div ref={contentRef} className="flex shrink-0 flex-col py-3">
						{rows.map((row) => (
							<div
								key={row.id}
								{...anchorCandidateProps}
								data-row={row.id}
								style={{ height: row.height }}
							>
								{row.id}
							</div>
						))}
					</div>
				</div>
			</div>
		</div>
	);
}

const rowEl = (id: string) => {
	const el = document.querySelector<HTMLElement>(`[data-row="${id}"]`);
	if (!el) throw new Error(`no row ${id}`);
	return el;
};
/** The stop is whichever row `current` names, as the Shell's current row is. */
let current = "";
const stopAtCurrent = () =>
	document.querySelector<HTMLElement>(`[data-row="${current}"]`);

const scroller = () => screen.getByTestId("scroller");
const viewTopOf = (id: string) =>
	rowEl(id).getBoundingClientRect().top -
	scroller().getBoundingClientRect().top;
const distanceToEnd = () => {
	const el = scroller();
	return el.scrollHeight - el.clientHeight - el.scrollTop;
};

function expectAtTopOf(id: string) {
	expect(Math.abs(viewTopOf(id))).toBeLessThanOrEqual(1);
}
function expectAtEnd() {
	expect(distanceToEnd()).toBeLessThanOrEqual(1);
}

async function draw(rows: Row[], stopAt?: () => HTMLElement | null) {
	const result = render(<Rows rows={rows} stopAt={stopAt} />);
	await settle();
	/** Commits `next`, and nothing after: what the first paint would show. */
	const commit = (next: Row[]) =>
		act(() => result.rerender(<Rows rows={next} stopAt={stopAt} />));
	return {
		commit,
		update: async (next: Row[]) => {
			commit(next);
			await settle();
		},
	};
}

describe("useTranscriptScroll's stop in a real layout", () => {
	// The view follows the end down until the row's top reaches the view's top,
	// and stops there: on screen the row only ever moves up to the top edge.
	it("follows until the stop row's top reaches the view's top, and stops there", async () => {
		current = "b";
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 50 },
			],
			stopAtCurrent,
		);
		expectAtEnd();

		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 150 },
		]);
		expectAtEnd();
		const before = viewTopOf("b");
		expect(before).toBeGreaterThan(0);

		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 900 },
		]);
		expectAtTopOf("b");
		expect(scroll?.isFollowing()).toBe(false);
		expect(scroll?.showScrollButton).toBe(true);

		// Output below the reader brings the dot and moves nothing.
		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 1200 },
		]);
		expectAtTopOf("b");
		expect(scroll?.hasUnseen).toBe(true);
	});

	it("stops at a tall row in the same commit it appears", async () => {
		current = "b";
		const { commit, update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 50 },
			],
			stopAtCurrent,
		);
		current = "c";
		const rows = [
			{ id: "a", height: 400 },
			{ id: "b", height: 50 },
			{ id: "c", height: 900 },
		];
		commit(rows);
		expectAtTopOf("c");
		await update(rows);
		expectAtTopOf("c");
	});

	it("follows a stop row to its end once the reader goes past its top", async () => {
		current = "b";
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 900 },
			],
			stopAtCurrent,
		);
		expectAtTopOf("b");

		act(() => scroll?.scrollToBottom());
		await settle();
		expectAtEnd();
		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 1200 },
		]);
		expectAtEnd();
		expect(scroll?.isFollowing()).toBe(true);

		// The next row is read from its start again.
		current = "c";
		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 1200 },
			{ id: "c", height: 900 },
		]);
		expectAtTopOf("c");
	});

	it("still stops at a row that fitted when the reader went back to the end", async () => {
		current = "b";
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 100 },
			],
			stopAtCurrent,
		);
		const el = scroller();
		el.scrollTop -= 200;
		await settle();
		expect(scroll?.isFollowing()).toBe(false);

		act(() => scroll?.scrollToBottom());
		await settle();
		expectAtEnd();
		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 900 },
		]);
		expectAtTopOf("b");
	});

	it("releases the stop row when the reader scrolls down to the end past its top", async () => {
		current = "b";
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 900 },
			],
			stopAtCurrent,
		);
		const el = scroller();
		el.scrollTop = el.scrollHeight;
		await settle();
		expect(scroll?.isFollowing()).toBe(true);

		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 1200 },
		]);
		expectAtEnd();
	});

	// A press that moves nothing — the history tapped to put the keyboard away —
	// is not the reader leaving.
	it("keeps following, and stopping, through a tap", async () => {
		current = "b";
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 50 },
			],
			stopAtCurrent,
		);
		const el = scroller();
		el.dispatchEvent(
			new PointerEvent("pointerdown", { bubbles: true, pointerType: "mouse" }),
		);
		window.dispatchEvent(
			new PointerEvent("pointerup", { bubbles: true, pointerType: "mouse" }),
		);
		await rest();
		expect(scroll?.isFollowing()).toBe(true);

		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 900 },
		]);
		expectAtTopOf("b");
	});

	// A row opening its clamped output asks for the press to be held where it
	// was; at the end, that is the tail's to place, which stops at the row.
	it("stops at the row when a place the end shows is held while following", async () => {
		current = "b";
		await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 100 },
				{ id: "c", height: 20 },
			],
			stopAtCurrent,
		);
		const offset = viewTopOf("c");
		// Grown without a commit, as a block measuring itself open does.
		rowEl("b").style.height = "900px";
		act(() => scroll?.view.holdAt(rowEl("c"), offset));
		expectAtTopOf("b");
		expect(scroll?.isFollowing()).toBe(false);
	});

	it("follows the end when the stop row has left the history", async () => {
		let gone: HTMLElement | null = null;
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 50 },
			],
			() => gone,
		);
		gone = rowEl("b");
		await update([
			{ id: "a", height: 400 },
			{ id: "c", height: 900 },
		]);
		expect(gone.isConnected).toBe(false);
		expectAtEnd();
		expect(scroll?.isFollowing()).toBe(true);
	});

	it("follows the end past any row without a stop", async () => {
		const { update } = await draw([
			{ id: "a", height: 400 },
			{ id: "b", height: 50 },
		]);
		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 900 },
		]);
		expectAtEnd();
		expect(scroll?.isFollowing()).toBe(true);
	});

	// A soft keyboard shrinks the view until the row overflows, and it stops;
	// put away, the row fits again and is followed, not left anchored unseen.
	it("follows again once the view grows back and the stop row fits", async () => {
		current = "b";
		const { update } = await draw(
			[
				{ id: "a", height: 400 },
				{ id: "b", height: 200 },
			],
			stopAtCurrent,
		);
		const box = scroller().parentElement as HTMLElement;
		box.style.height = "150px";
		await rest();
		expectAtTopOf("b");
		expect(scroll?.isFollowing()).toBe(false);

		box.style.height = "300px";
		await rest();
		expect(scroll?.isFollowing()).toBe(true);
		await update([
			{ id: "a", height: 400 },
			{ id: "b", height: 240 },
		]);
		expectAtEnd();
	});
});
