import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { GitDetail } from "../../types/overlay";
import GitWorkspace from "./GitWorkspace";

const layout = vi.hoisted(() => ({ expanded: false }));

vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	useIsExpanded: () => layout.expanded,
}));
vi.mock("../../hooks/useOpenSessionUnread", () => ({
	useOpenSessionUnread: () => false,
}));
// Has tests of its own (hooks/useGitSync.test.tsx).
vi.mock("../../hooks/useGitSync", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../hooks/useGitSync")>()),
	useAutoFetch: () => {},
}));

// Every way back goes up from the layer on screen; where that lands is the
// hook's (hooks/useGoToParent.test.tsx).
const goToParent = vi.hoisted(() => vi.fn());
vi.mock("../../hooks/useGoToParent", () => ({
	useGoToParent: () => goToParent,
}));
vi.mock("../../hooks/useRouteState", () => ({
	useCurrentWorktree: () => "A",
}));
const upFrom = (overlay: GitDetail) => ({ worktree: "A", overlay });

// What is under test is which detail is on screen and that its ways back go
// up; the pages themselves have tests of their own.
// The app shell's; it has the prefill handoff's own tests behind it.
vi.mock("../../hooks/useBranchMergeHandoff", () => ({
	useSharedMergeHandoff: () => ({
		handingOff: null,
		error: null,
		dismissError: () => {},
		start: () => {},
	}),
}));
const TOPIC_ROW = { key: "local:topic", label: "topic", remote: false };
vi.mock("./BranchDetail", async () => {
	const Page = page("branch");
	return {
		default: ({
			onBack,
			holdsFailures,
			onBranchDeleted,
		}: {
			onBack: () => void;
			holdsFailures: boolean;
			onBranchDeleted: (row: typeof TOPIC_ROW) => void;
		}) => (
			<>
				<Page onBack={onBack} />
				{holdsFailures && <div>branch page holds failures</div>}
				<button type="button" onClick={() => onBranchDeleted(TOPIC_ROW)}>
					topic deleted
				</button>
			</>
		),
	};
});
const page = vi.hoisted(
	() =>
		(name: string) =>
		({ onBack, actionsAt }: { onBack?: () => void; actionsAt?: string }) => (
			<div>
				{name} page
				{actionsAt && (
					<span>
						{name} actions {actionsAt}
					</span>
				)}
				{onBack && (
					<button type="button" onClick={onBack}>
						{name} back
					</button>
				)}
			</div>
		),
);
const diffMounts = vi.hoisted(() => ({ count: 0 }));
vi.mock("./DiffView", async () => {
	const { useEffect } = await import("react");
	const Page = page("diff");
	return {
		// The review leaves by itself.
		default: ({ actionsAt }: { actionsAt?: string }) => {
			useEffect(() => {
				diffMounts.count++;
			}, []);
			return <Page actionsAt={actionsAt} />;
		},
	};
});
vi.mock("./OperationBanner", () => ({
	default: ({
		compact,
		onSelectFile,
	}: {
		compact: boolean;
		onSelectFile: (path: string) => void;
	}) => (
		<button type="button" onClick={() => onSelectFile("src/c.ts")}>
			{compact ? "one-line banner" : "full banner"}
		</button>
	),
}));
vi.mock("./CommitView", () => ({ default: page("commit") }));
vi.mock("./CommitDiffView", () => ({ default: page("commit diff") }));
vi.mock("./CommitFileView", () => ({ default: page("commit file") }));

function renderWorkspace(
	detail: GitDetail,
	{ keyboardUp = false, listShown = false } = {},
) {
	const props = {
		onSelectFile: vi.fn(),
		onSelectCommit: vi.fn(),
		onRepointBranch: vi.fn(),
	};
	const view = render(
		<GitWorkspace
			detail={detail}
			keyboardUp={keyboardUp}
			listShown={listShown}
			{...props}
		/>,
	);
	return { ...props, ...view };
}

const DIFF: GitDetail = { type: "diff", path: "src/a.ts", staged: false };
const TOPIC: GitDetail = { type: "branch", ref: "topic", remote: false };
const COMMIT: GitDetail = {
	type: "commit",
	hash: "abc1234",
	branch: { ref: "origin/topic", remote: true },
};

beforeEach(() => {
	layout.expanded = false;
	goToParent.mockReset();
});

describe("GitWorkspace", () => {
	// Every way back goes up from the detail on screen, at every width.
	it.each([false, true])(
		"goes up from each detail (expanded: %s)",
		async (expanded) => {
			const user = userEvent.setup();
			layout.expanded = expanded;
			const { rerender, ...props } = renderWorkspace(TOPIC);
			for (const [detail, name] of [
				[TOPIC, "branch"],
				[COMMIT, "commit"],
			] as const) {
				rerender(<GitWorkspace detail={detail} {...props} />);
				await user.click(screen.getByRole("button", { name: `${name} back` }));
				expect(goToParent).toHaveBeenLastCalledWith(upFrom(detail));
			}
		},
	);

	// A detail has no room for the whole banner over its content; the whole
	// banner, and its actions, are the sidebar's.
	it("draws the operation banner in one line, opening the conflicted file", async () => {
		const user = userEvent.setup();
		const { onSelectFile } = renderWorkspace(COMMIT);

		await user.click(screen.getByRole("button", { name: "one-line banner" }));
		// The conflicted file's working-tree side: what its review shows.
		expect(onSelectFile).toHaveBeenCalledWith("src/c.ts", false);
	});

	// Whichever surface it was pressed in: the route is the workspace's to
	// correct, and only if that branch's detail is still the one open.
	it("asks to leave a deleted branch's detail", async () => {
		const user = userEvent.setup();
		const { onRepointBranch } = renderWorkspace(TOPIC);

		await user.click(screen.getByRole("button", { name: "topic deleted" }));
		expect(onRepointBranch).toHaveBeenCalledWith(
			{ ref: "topic", remote: false },
			null,
			"",
		);
	});

	// The composer is under a detail, so below `expanded` its bar stands
	// above it — and gives way to the soft keyboard, which leaves no room for
	// three bars.
	it("puts a detail's actions above the composer, and away for the keyboard", () => {
		const details = [
			[DIFF, "diff"],
			[{ type: "commit-diff", hash: "abc1234", path: "a.ts" }, "commit diff"],
			[{ type: "commit-file", hash: "abc1234", path: "a.ts" }, "commit file"],
		] as const;
		const { rerender, ...props } = renderWorkspace(DIFF);
		for (const [detail, name] of details) {
			rerender(<GitWorkspace detail={detail} {...props} />);
			expect(screen.getByText(`${name} actions bottom`)).toBeInTheDocument();
			rerender(<GitWorkspace detail={detail} keyboardUp {...props} />);
			expect(screen.getByText(`${name} actions hidden`)).toBeInTheDocument();
		}
	});

	// At `expanded` the bottom is the composer's alone, keyboard or not.
	it("puts a detail's actions at its top at expanded", () => {
		layout.expanded = true;
		renderWorkspace(DIFF, { keyboardUp: true });
		expect(screen.getByText("diff actions top")).toBeInTheDocument();
	});

	// While the sidebar's list is on screen — the column, or the drawer over
	// the detail — its pinned area shows the failures; otherwise a press in
	// the detail would fail in silence. Only one of the two is ever on screen.
	it("leaves a branch's failures to the list only while it is on screen", () => {
		const { rerender, ...props } = renderWorkspace(TOPIC, {
			listShown: true,
		});
		expect(screen.queryByText("branch page holds failures")).toBeNull();

		rerender(<GitWorkspace detail={TOPIC} {...props} />);
		expect(screen.getByText("branch page holds failures")).toBeInTheDocument();
	});

	// Rotating a tablet changes where the list is; the diff itself — its
	// scroll, its state — must not start over.
	it("keeps the open diff mounted across a resize", () => {
		diffMounts.count = 0;
		const { rerender, ...props } = renderWorkspace(DIFF);

		layout.expanded = true;
		rerender(<GitWorkspace detail={DIFF} {...props} />);

		expect(screen.getByText("diff page")).toBeVisible();
		expect(diffMounts.count).toBe(1);
	});
});
