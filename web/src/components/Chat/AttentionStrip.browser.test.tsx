import { render, screen } from "@testing-library/react";
import type { CSSProperties } from "react";
import { beforeAll, expect, it, vi } from "vitest";
import type { Message } from "../../types/message";
import AttentionStrip from "./AttentionStrip";

// The first draw in a document only starts the font's download, so it would be
// measured in the machine's fallback font, whose widths differ by machine.
beforeAll(async () => {
	expect(await document.fonts.load('12px "Geist Variable"')).not.toEqual([]);
});

const messages = (workflow: string, title: string): Message[] => [
	{
		id: "m",
		role: "assistant",
		status: "streaming",
		createdAt: new Date(),
		parts: [
			{
				type: "tool_call",
				id: "part-wf",
				tool: {
					id: "wf",
					name: "Workflow",
					input: {},
					status: "background",
					workflow: { name: workflow },
				},
			},
			{
				type: "workflow_phase",
				id: "part-p",
				phase: {
					launchId: "wf",
					index: 1,
					title,
					workflow,
					agents: Array.from({ length: 120 }, (_, i) => ({
						index: i,
						label: `agent-${i}`,
						state: i < 100 ? "done" : "running",
					})),
				},
			},
		],
	},
];

function draw(
	width: number,
	workflow: string,
	title: string,
	textSize?: string,
) {
	render(
		<div
			data-testid="column"
			style={{ width, "--text-xs": textSize } as CSSProperties}
		>
			<AttentionStrip
				turn={{
					phase: "blocked",
					open: true,
					since: "2026-01-01T00:00:00Z",
					blockers: [{ kind: "background", raised_at: "2026-01-01T00:00:00Z" }],
				}}
				onJumpToRequest={vi.fn()}
				messages={messages(workflow, title)}
			/>
		</div>,
	);
	const box = (el: Element) => el.getBoundingClientRect();
	const line = box(screen.getByText("Waiting on"));
	const phrase = box(screen.getByText("· nothing to answer."));
	return {
		column: box(screen.getByTestId("column")),
		line,
		count: screen.getByText("100/120"),
		name: screen.getByText(workflow),
		title: screen.getByText(title),
		details: box(screen.getByRole("button", { name: "Details" })),
		// Wrapped below the line, where the overflow hides it.
		phraseShown: phrase.top < line.bottom - 1,
	};
}

const isCut = (el: Element) => el.scrollWidth > el.clientWidth;

// docs/tool-call-ui.md#the-strip
it.each([
	["the app's font", undefined],
	// `text-xs` is 12px: about 6% wider, as another phone's font may be.
	["somewhat wider text", "12.75px"],
])(
	"drops the reassurance on a phone rather than the workflow's name or phase, in %s",
	(_, textSize) => {
		const drawn = draw(360, "review-changes", "Verify", textSize);
		expect(drawn.phraseShown).toBe(false);
		expect(isCut(drawn.name)).toBe(false);
		expect(isCut(drawn.title)).toBe(false);
	},
);

it("keeps it where there is room", () => {
	const drawn = draw(680, "review-changes", "Fix what the reviewers found");
	expect(drawn.phraseShown).toBe(true);
	expect(isCut(drawn.title)).toBe(false);
});

it("cuts a long phase rather than a short workflow's name", () => {
	const drawn = draw(
		360,
		"review",
		"Fix everything the reviewers found in this change",
	);
	expect(isCut(drawn.name)).toBe(false);
	expect(isCut(drawn.title)).toBe(true);
});

it.each([320, 360, 680])(
	"cuts long names and never the count or Details at %ipx",
	(width) => {
		const drawn = draw(
			width,
			"review-every-change-in-this-repository-with-many-agents-at-once",
			"Fix everything the reviewers found in this change, one agent each",
		);
		expect(isCut(drawn.name)).toBe(true);
		expect(isCut(drawn.title)).toBe(true);
		expect(drawn.name.clientWidth).toBeGreaterThan(24);
		expect(isCut(drawn.count)).toBe(false);
		const count = drawn.count.getBoundingClientRect();
		expect(count.right).toBeLessThanOrEqual(drawn.details.left);
		expect(count.top).toBeLessThan(drawn.line.bottom);
		expect(drawn.details.right).toBeLessThanOrEqual(drawn.column.right);
	},
);
