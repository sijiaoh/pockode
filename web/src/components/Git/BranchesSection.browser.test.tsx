import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import type { BranchMergeHandoff } from "../../hooks/useBranchMergeHandoff";
import { makeBranch, makeBranches } from "../../test/gitFixtures";
import type { GitBranches } from "../../types/git";
import BranchesSection from "./BranchesSection";

// What jsdom cannot say: that a hovered branch row's fill is the whole row's,
// `⋯` included, since `:hover` is not something jsdom computes.

let branches: GitBranches;
vi.mock("../../hooks/useGitBranches", () => ({
	useGitBranches: () => ({ data: branches, isLoading: false, error: null }),
	useGitBranchActions: () => ({
		checkoutMutation: { mutateAsync: vi.fn() },
		createMutation: { mutateAsync: vi.fn() },
		deleteMutation: { mutateAsync: vi.fn() },
	}),
}));
vi.mock("../../hooks/useGitStatus", () => ({
	useGitStatus: () => ({ data: undefined }),
}));

const mergeHandoff: BranchMergeHandoff = {
	handingOff: null,
	error: null,
	dismissError: () => {},
	start: () => {},
};

const LONG = "feature/a-branch-name-long-enough-to-be-cut-in-any-column";

beforeEach(() => {
	branches = makeBranches({
		local: [
			makeBranch("main", { current: true }),
			makeBranch(LONG, { vs_default: { ahead: 3, behind: 12 } }),
			makeBranch("fix", { vs_default: { ahead: 1, behind: 0 } }),
			makeBranch("plain"),
		],
	});
});

function renderAt(width: number) {
	render(
		<div className="flex flex-col" style={{ width, height: 600 }}>
			<BranchesSection
				mergeHandoff={mergeHandoff}
				activeKey={null}
				onSelectBranch={() => {}}
				onBranchDeleted={() => {}}
			/>
		</div>,
	);
}

describe("branch row hover", () => {
	/** The row around a branch's button: the element that carries its fill. */
	function rowOf(name: string) {
		return screen.getByTitle(name).closest("button")
			?.parentElement as HTMLElement;
	}
	const fill = (el: Element) => getComputedStyle(el).backgroundColor;

	// One fill across the row, `⋯` slot included, so the `⋯` reads as the
	// row's own and the row does not go dark under the pointer on its way there.
	it("fills the whole row, and keeps it while its ⋯ is hovered", async () => {
		renderAt(400);
		const idle = fill(rowOf("plain"));

		await page
			.getByRole("button", { name: `More actions for ${LONG}` })
			.hover();
		await expect.poll(() => fill(rowOf(LONG))).not.toBe(idle);

		await page.getByTitle("fix").hover();
		await expect.poll(() => fill(rowOf("fix"))).not.toBe(idle);
		await expect.poll(() => fill(rowOf(LONG))).toBe(idle);
		// The fill is the row's, not the button's, so it reaches past it.
		expect(fill(rowOf("fix").querySelector("button") as Element)).toBe(
			"rgba(0, 0, 0, 0)",
		);
	});
});
