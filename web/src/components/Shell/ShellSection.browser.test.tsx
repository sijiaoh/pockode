import { act, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { resetShellStore } from "../../lib/shellStore";
import type { ShellListItem } from "../../types/shell";
import ShellSection from "./ShellSection";

const shells: ShellListItem[] = Array.from({ length: 8 }, (_, i) => ({
	id: `s${i}`,
	created_at: `2026-12-10T09:00:0${i}Z`,
	process: "ready",
	ended: false,
	cwd: `/repo/dir-${i}`,
}));

function Section({
	currentShellId,
	shown = true,
	list = shells,
}: {
	currentShellId: string | null;
	shown?: boolean;
	list?: ShellListItem[];
}) {
	return (
		// Hidden as the closed drawer is: `display: none` on an ancestor.
		<div style={{ width: 280, display: shown ? "block" : "none" }}>
			<ShellSection
				shells={list}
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
		render(<Section currentShellId="s0" />);

		await waitFor(() => expect(rowInView("s0")).toBe(true));
		expect(bodyElement().scrollTop).toBeGreaterThan(0);
	});

	it("is scrolled into view once a hidden sidebar is shown", async () => {
		const { rerender } = render(<Section currentShellId="s0" shown={false} />);
		await act(
			() =>
				new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
		);

		rerender(<Section currentShellId="s0" shown />);
		await waitFor(() => expect(rowInView("s0")).toBe(true));
	});
});

// docs/shell-ui.md#open-and-closed: newest first, as the session list.
describe("the Shells section's rows", () => {
	beforeEach(() => {
		localStorage.clear();
		resetShellStore();
	});

	const order = () =>
		[...document.querySelectorAll<HTMLElement>("[data-shell-id]")].map(
			(row) => row.dataset.shellId,
		);

	it("go newest first", () => {
		render(<Section currentShellId={null} />);

		expect(order()).toEqual(["s7", "s6", "s5", "s4", "s3", "s2", "s1", "s0"]);
	});

	it("are ordered by time, not by the timestamps' text", () => {
		// RFC3339Nano trims trailing zeros: as text, "05.1Z" sorts after
		// "05.12Z", though it is the earlier of the two.
		const at = (id: string, created_at: string): ShellListItem => ({
			...shells[0],
			id,
			created_at,
		});
		render(
			<Section
				currentShellId={null}
				list={[
					at("a", "2026-12-10T09:00:05.1Z"),
					at("b", "2026-12-10T09:00:05.12Z"),
				]}
			/>,
		);

		expect(order()).toEqual(["b", "a"]);
	});
});

// docs/shell-ui.md#the-header: an icon, and a count only of the busy Shells.
describe("the Shells section's header", () => {
	beforeEach(() => {
		localStorage.clear();
		resetShellStore();
	});

	it("counts only the busy Shells", () => {
		const list = shells.map(
			(shell, i): ShellListItem => ({
				...shell,
				process: i < 2 ? "busy" : i < 5 ? "ready" : "none",
			}),
		);
		render(<Section currentShellId={null} list={list} />);

		expect(
			screen.getByRole("button", { name: /^Shells\s*, 2 running$/ }),
		).toBeInTheDocument();
	});

	it("names only the section while nothing is busy", () => {
		render(<Section currentShellId={null} />);

		expect(screen.getByRole("button", { name: "Shells" })).toBeInTheDocument();
	});
});
