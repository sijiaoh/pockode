import { act, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { resetShellStore } from "../../lib/shellStore";
import type { ShellListItem } from "../../types/shell";
import ShellSection from "./ShellSection";

const shells: ShellListItem[] = Array.from({ length: 8 }, (_, i) => ({
	id: `s${i}`,
	created_at: "2026-12-10T09:00:00Z",
	process: "ready",
	ended: false,
	cwd: `/repo/dir-${i}`,
}));

function Section({
	currentShellId,
	shown = true,
}: {
	currentShellId: string | null;
	shown?: boolean;
}) {
	return (
		// Hidden as the closed drawer is: `display: none` on an ancestor.
		<div style={{ width: 280, display: shown ? "block" : "none" }}>
			<ShellSection
				shells={shells}
				error={null}
				currentShellId={currentShellId}
				isStale={false}
				onRetry={() => {}}
				onSelect={() => {}}
				onCreate={async () => {}}
				onDelete={async () => {}}
			/>
		</div>
	);
}

const body = () =>
	screen.getByRole("button", { name: /^Shells/ }).getAttribute("aria-controls");

const bodyElement = () => {
	const id = body();
	if (!id) throw new Error("no body");
	const element = document.getElementById(id);
	if (!element) throw new Error("no body element");
	return element;
};

/** Whether `shellId`'s row lies wholly inside the body's view. */
const rowInView = (shellId: string) => {
	const row = document.querySelector(`[data-shell-id="${shellId}"]`);
	if (!row) throw new Error("no row");
	const view = bodyElement().getBoundingClientRect();
	const { top, bottom } = row.getBoundingClientRect();
	return top >= view.top - 0.5 && bottom <= view.bottom + 0.5;
};

// docs/shell-ui.md#open-and-closed: the open Shell's row is scrolled into the
// body's view when its page opens and whenever the body is drawn open.
describe("the Shells section's lit row", () => {
	beforeEach(() => {
		localStorage.clear();
		resetShellStore();
	});

	it("is scrolled into view when its page opens", async () => {
		render(<Section currentShellId="s7" />);

		await waitFor(() => expect(rowInView("s7")).toBe(true));
		expect(bodyElement().scrollTop).toBeGreaterThan(0);
	});

	it("is scrolled into view once a hidden sidebar is shown", async () => {
		const { rerender } = render(<Section currentShellId="s7" shown={false} />);
		await act(
			() =>
				new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
		);

		rerender(<Section currentShellId="s7" shown />);
		await waitFor(() => expect(rowInView("s7")).toBe(true));
	});
});
