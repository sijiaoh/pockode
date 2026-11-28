import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { GitLayer, GitSegment } from "../../types/overlay";
import GitTab, { type GitNavigation } from "./GitTab";

const layout = vi.hoisted(() => ({ expanded: true }));
vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	useIsExpanded: () => layout.expanded,
}));

let tabActive: boolean;
vi.mock("../Layout", () => ({
	useSidebarRefresh: () => ({ isActive: tabActive }),
}));

vi.mock("../../hooks/useBranchMergeHandoff", () => ({
	useSharedMergeHandoff: () => ({
		handingOff: null,
		error: null,
		dismissError: () => {},
		start: () => {},
	}),
}));
// Has tests of its own (hooks/useGitSync.test.tsx).
vi.mock("../../hooks/useGitSync", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../hooks/useGitSync")>()),
	useAutoFetch: () => {},
}));
// What is under test is which list the tab stands at, what it lights and which
// presses take the drawer down; the bar, the banner and the lists have tests
// of their own.
vi.mock("./BranchBar", async (importOriginal) => ({
	...(await importOriginal<typeof import("./BranchBar")>()),
	default: () => <div>branch bar</div>,
}));
vi.mock("./OperationBanner", () => ({
	default: ({
		compact,
		onSelectFile,
	}: {
		compact: boolean;
		onSelectFile: (path: string) => void;
	}) => (
		<div>
			{compact ? "compact banner" : "whole banner"}
			<button type="button" onClick={() => onSelectFile("merge.go")}>
				banner conflict merge.go
			</button>
		</div>
	),
}));
vi.mock("./GitSegmentList", async (importOriginal) => ({
	...(await importOriginal<typeof import("./GitSegmentList")>()),
	default: ({
		segment,
		history,
		activeFile,
		activeHash,
		activeBranchKey,
		reveal,
		onSelectSegment,
		onSelectFile,
		onSelectCommit,
		onSelectBranch,
		onShowHistory,
		onShowFileHistory,
		onOpenedFile,
	}: {
		segment: GitSegment;
		history: { q?: string; file?: string };
		activeFile: { path: string } | null;
		activeHash: string | null;
		activeBranchKey: string | null;
		reveal?: () => void;
		onSelectSegment: (segment: GitSegment) => void;
		onSelectFile: (path: string, staged: boolean) => void;
		onSelectCommit: (hash: string) => void;
		onSelectBranch: (branch: { ref: string; remote: boolean }) => void;
		onShowHistory?: (next: { scope: "current"; q: string }) => void;
		onShowFileHistory?: (path: string) => void;
		onOpenedFile?: () => void;
	}) => (
		<div>
			<div>
				{segment} list{history.q ? ` matching ${history.q}` : ""}
				{history.file ? ` of ${history.file}` : ""}, lit{" "}
				{[activeFile?.path, activeHash, activeBranchKey]
					.filter(Boolean)
					.join(" ") || "none"}
			</div>
			{(["changes", "history", "branches"] as const).map((s) => (
				<button key={s} type="button" onClick={() => onSelectSegment(s)}>
					segment {s}
				</button>
			))}
			<button type="button" onClick={() => onSelectFile("src/a.ts", false)}>
				open file row
			</button>
			<button type="button" onClick={() => onSelectCommit("abc1234")}>
				open commit
			</button>
			<button
				type="button"
				onClick={() => onSelectBranch({ ref: "topic", remote: false })}
			>
				open branch
			</button>
			<button type="button" onClick={() => onOpenedFile?.()}>
				open file from menu
			</button>
			{onShowHistory && (
				<button
					type="button"
					onClick={() => onShowHistory({ scope: "current", q: "fix" })}
				>
					search fix in place
				</button>
			)}
			{onShowFileHistory && (
				<button type="button" onClick={() => onShowFileHistory("src/a.ts")}>
					history of src/a.ts in place
				</button>
			)}
			{reveal && (
				<button type="button" onClick={reveal}>
					reveal lit row
				</button>
			)}
		</div>
	),
}));

function makeNavigation(): GitNavigation {
	return {
		onSelectSegment: vi.fn(),
		onSelectFile: vi.fn(),
		onCloseFile: vi.fn(),
		onSelectCommit: vi.fn(),
		onSelectBranch: vi.fn(),
		onRepointBranch: vi.fn(),
	};
}

function renderTab(
	layer: GitLayer | null,
	{
		isOpen = true,
		onOpenInMainArea,
	}: { isOpen?: boolean; onOpenInMainArea?: () => void } = {},
) {
	const navigation = makeNavigation();
	const onListShownChange = vi.fn();
	const client = new QueryClient();
	const tab = (layer: GitLayer | null, isOpen: boolean) => (
		<QueryClientProvider client={client}>
			<GitTab
				isOpen={isOpen}
				layer={layer}
				navigation={navigation}
				onOpenInMainArea={onOpenInMainArea}
				onListShownChange={onListShownChange}
			/>
		</QueryClientProvider>
	);
	const { rerender } = render(tab(layer, isOpen));
	return {
		navigation,
		onListShownChange,
		route: (next: GitLayer | null) => act(() => rerender(tab(next, isOpen))),
		collapse: () => act(() => rerender(tab(layer, false))),
		setOpen: (next: GitLayer | null, open: boolean) =>
			act(() => rerender(tab(next, open))),
		/** Renders again, as a tab switch would. */
		refresh: () => act(() => rerender(tab(layer, isOpen))),
	};
}

beforeEach(() => {
	tabActive = true;
	layout.expanded = true;
});

describe("GitTab", () => {
	// One shape at every width: the drawer below `expanded` draws what the
	// column does.
	it("is the workspace's list, with the bar and the whole banner over it", () => {
		renderTab(null);
		expect(screen.getByText("branch bar")).toBeInTheDocument();
		expect(screen.getByText("whole banner")).toBeInTheDocument();
		expect(screen.getByText("changes list, lit none")).toBeInTheDocument();
	});

	describe("what takes the drawer down", () => {
		// A press that puts something new in the main area: what it opens is
		// under the drawer.
		it.each([
			["a file row", "open file row"],
			["a commit row", "open commit"],
			["a branch row", "open branch"],
			["a conflicted file in the banner", "banner conflict merge.go"],
			["Open file", "open file from menu"],
		])("is %s", async (_, name) => {
			const user = userEvent.setup();
			const onOpenInMainArea = vi.fn();
			renderTab(null, { onOpenInMainArea });

			await user.click(screen.getByRole("button", { name }));
			expect(onOpenInMainArea).toHaveBeenCalledTimes(1);
		});

		it("opens what the row names before saying so", async () => {
			const user = userEvent.setup();
			const order: string[] = [];
			const { navigation } = renderTab(null, {
				onOpenInMainArea: () => order.push("closed"),
			});
			vi.mocked(navigation.onSelectFile).mockImplementation(() => {
				order.push("opened");
			});

			await user.click(
				screen.getByRole("button", { name: "banner conflict merge.go" }),
			);
			expect(navigation.onSelectFile).toHaveBeenCalledWith("merge.go", false);
			expect(order).toEqual(["opened", "closed"]);
		});

		// A press that changes the list stays in it.
		it("is not turning to another segment, or a search in place", async () => {
			const user = userEvent.setup();
			const onOpenInMainArea = vi.fn();
			renderTab(
				{ type: "diff", path: "src/a.ts", staged: false },
				{ onOpenInMainArea },
			);

			await user.click(screen.getByRole("button", { name: "segment history" }));
			await user.click(
				screen.getByRole("button", { name: "search fix in place" }),
			);
			expect(onOpenInMainArea).not.toHaveBeenCalled();
		});
	});

	it("stands at the route's list and lights what the main area has open", () => {
		const { route } = renderTab({
			type: "diff",
			path: "src/a.ts",
			staged: false,
		});
		expect(screen.getByText("changes list, lit src/a.ts")).toBeInTheDocument();

		route({ type: "commit-file", hash: "abc1234", path: "src/a.ts" });
		expect(screen.getByText("history list, lit abc1234")).toBeInTheDocument();

		route({
			type: "commit",
			hash: "abc1234",
			branch: { ref: "topic", remote: false },
		});
		expect(
			screen.getByText("branches list, lit abc1234 local:topic"),
		).toBeInTheDocument();
	});

	// A session or a file opened from elsewhere is not a reason to lose the
	// reader's place in the list beside it.
	it("stays at the list it was left at once the route names no Git layer", () => {
		const { route } = renderTab({
			type: "git",
			segment: "history",
			history: { scope: "current", q: "fix" },
		});
		route(null);
		expect(
			screen.getByText("history list matching fix, lit none"),
		).toBeInTheDocument();
	});

	describe("turning to another segment", () => {
		// The segment is the sidebar's: whatever the main area has open stays.
		it.each<[string, GitLayer | null]>([
			["a review", { type: "diff", path: "src/a.ts", staged: false }],
			["a commit", { type: "commit", hash: "abc1234" }],
			["no Git layer", null],
		])("leaves %s in the main area", async (_, layer) => {
			const user = userEvent.setup();
			const { navigation } = renderTab(layer);

			await user.click(
				screen.getByRole("button", { name: "segment branches" }),
			);
			expect(screen.getByText(/^branches list/)).toBeInTheDocument();
			expect(navigation.onSelectSegment).not.toHaveBeenCalled();
		});

		// With only the list on screen the URL names it, so Back walks the
		// segments and a reload lands on the one turned to.
		it("moves the list URL along while it is the route", async () => {
			const user = userEvent.setup();
			const { navigation } = renderTab({
				type: "git",
				segment: "changes",
			});

			await user.click(screen.getByRole("button", { name: "segment history" }));
			expect(navigation.onSelectSegment).toHaveBeenCalledWith("history");
			expect(screen.getByText("history list, lit none")).toBeInTheDocument();
		});

		// Below `expanded` the bare list route is the `/git` page under the
		// drawer, and a push from the drawer would take the drawer down.
		it("leaves the URL alone from a phone's drawer over the list page", async () => {
			layout.expanded = false;
			const user = userEvent.setup();
			const { navigation } = renderTab({ type: "git", segment: "changes" });

			await user.click(screen.getByRole("button", { name: "segment history" }));
			expect(navigation.onSelectSegment).not.toHaveBeenCalled();
			expect(screen.getByText("history list, lit none")).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "segment changes" }));
			expect(
				screen.getByRole("button", { name: "history of src/a.ts in place" }),
			).toBeInTheDocument();
		});

		it("keeps the segment while the detail beside it moves on", async () => {
			const user = userEvent.setup();
			const { route } = renderTab({
				type: "diff",
				path: "src/a.ts",
				staged: false,
			});
			await user.click(screen.getByRole("button", { name: "segment history" }));

			route({ type: "diff", path: "src/b.ts", staged: false });
			expect(screen.getByText(/^history list/)).toBeInTheDocument();
			// Back to the chat from the review is not a new place either.
			route({ type: "git", segment: "changes" });
			expect(screen.getByText(/^history list/)).toBeInTheDocument();
		});

		// A search beside a review is the sidebar's too; one on a History
		// layer stays in the URL, which names that list.
		it("keeps History's query in the tab beside a detail of another list", async () => {
			const user = userEvent.setup();
			const { route } = renderTab({
				type: "diff",
				path: "src/a.ts",
				staged: false,
			});
			await user.click(screen.getByRole("button", { name: "segment history" }));
			await user.click(
				screen.getByRole("button", { name: "search fix in place" }),
			);
			expect(
				screen.getByText(/^history list matching fix/),
			).toBeInTheDocument();

			// A commit of the default History arrives at that list, whose
			// query the URL carries from then on.
			route({ type: "commit", hash: "abc1234" });
			expect(screen.getByText("history list, lit abc1234")).toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: "search fix in place" }),
			).toBeNull();
		});

		it("turns to a file's history in the tab beside a review", async () => {
			const user = userEvent.setup();
			const { navigation } = renderTab({
				type: "diff",
				path: "src/a.ts",
				staged: false,
			});
			await user.click(
				screen.getByRole("button", { name: "history of src/a.ts in place" }),
			);
			expect(
				screen.getByText(/^history list of src\/a.ts/),
			).toBeInTheDocument();
			expect(navigation.onSelectSegment).not.toHaveBeenCalled();
		});

		// Beside a commit of the unfiltered History, the filter is the tab's,
		// and a commit picked from the filtered list carries the filter.
		it("opens a commit carrying the filter held in the tab", async () => {
			const user = userEvent.setup();
			const { navigation } = renderTab({
				type: "commit",
				hash: "abc1234",
			});
			await user.click(screen.getByRole("button", { name: "segment changes" }));
			await user.click(
				screen.getByRole("button", { name: "history of src/a.ts in place" }),
			);
			// Not the route's to carry: written there it would be the commit's.
			expect(
				screen.getByRole("button", { name: "search fix in place" }),
			).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "open commit" }));
			expect(navigation.onSelectCommit).toHaveBeenCalledWith("abc1234", {
				history: { scope: "current", file: "src/a.ts" },
			});
		});

		// Back to the chat names the review's list, and a review opened from
		// the chat then names it again: arriving, it turns the tab to its row.
		it("turns back to a detail's list when one is opened from its list URL", async () => {
			const user = userEvent.setup();
			const { route } = renderTab({
				type: "diff",
				path: "src/a.ts",
				staged: false,
			});
			await user.click(screen.getByRole("button", { name: "segment history" }));
			route({ type: "git", segment: "changes" });
			expect(screen.getByText(/^history list/)).toBeInTheDocument();

			route({ type: "diff", path: "src/b.ts", staged: false });
			expect(
				screen.getByText("changes list, lit src/b.ts"),
			).toBeInTheDocument();
		});

		// With only the list on screen there is nothing to keep, and the URL
		// names the list: the lists write it as the page's do.
		it("leaves the URL to the lists while the route is the bare list", () => {
			renderTab({ type: "git", segment: "changes" });
			expect(
				screen.queryByRole("button", { name: "history of src/a.ts in place" }),
			).toBeNull();
			expect(
				screen.queryByRole("button", { name: "search fix in place" }),
			).toBeNull();
		});

		it("comes back to the route's own list at the route's query", async () => {
			const user = userEvent.setup();
			renderTab({
				type: "commit",
				hash: "abc1234",
				history: { scope: "current", q: "fix" },
			});
			await user.click(
				screen.getByRole("button", { name: "segment branches" }),
			);
			await user.click(screen.getByRole("button", { name: "segment history" }));
			expect(
				screen.getByText("history list matching fix, lit abc1234"),
			).toBeInTheDocument();
		});

		it("follows the route again once it opens something in another list", async () => {
			const user = userEvent.setup();
			const { navigation, route } = renderTab({
				type: "diff",
				path: "src/a.ts",
				staged: false,
			});
			await user.click(screen.getByRole("button", { name: "segment history" }));

			route({ type: "branch", ref: "topic", remote: false });
			expect(
				screen.getByText("branches list, lit local:topic"),
			).toBeInTheDocument();

			// A commit picked from the list turned to carries that list.
			await user.click(screen.getByRole("button", { name: "segment history" }));
			await user.click(screen.getByRole("button", { name: "open commit" }));
			expect(navigation.onSelectCommit).toHaveBeenCalledWith("abc1234", {
				history: { scope: "current" },
			});
		});
	});

	// The detail beside it pins its own failures whenever the list cannot.
	it("says whether the list is on screen", () => {
		const { onListShownChange, collapse, refresh } = renderTab(null);
		expect(onListShownChange).toHaveBeenLastCalledWith(true);

		tabActive = false;
		refresh();
		expect(onListShownChange).toHaveBeenLastCalledWith(false);

		tabActive = true;
		refresh();
		collapse();
		expect(onListShownChange).toHaveBeenLastCalledWith(false);
	});

	it("opens a commit carrying the list it was picked from", async () => {
		const user = userEvent.setup();
		const { navigation, route } = renderTab({
			type: "git",
			segment: "history",
			history: { scope: "current", q: "fix" },
		});
		route(null);

		await user.click(screen.getByRole("button", { name: "open commit" }));
		expect(navigation.onSelectCommit).toHaveBeenCalledWith("abc1234", {
			history: { scope: "current", q: "fix" },
		});
	});

	describe("bringing the lit row into view", () => {
		const commit: GitLayer = { type: "commit", hash: "abc1234" };
		const revealButton = () =>
			screen.queryByRole("button", { name: "reveal lit row" });
		/** What the list does once it has scrolled to the row. */
		const revealed = () => act(() => revealButton()?.click());

		it("asks for it when a link opens with a detail", () => {
			renderTab(commit);
			expect(revealButton()).toBeInTheDocument();

			revealed();
			expect(revealButton()).toBeNull();
		});

		it("asks for it when a detail is opened from outside the list", () => {
			const { route } = renderTab(null);
			expect(revealButton()).toBeNull();

			route({ type: "diff", path: "src/a.ts", staged: false });
			expect(revealButton()).toBeInTheDocument();
			revealed();

			// The detail stepping on to the next file moves the lit row.
			route({ type: "diff", path: "src/b.ts", staged: false });
			expect(revealButton()).toBeInTheDocument();
		});

		it("does not ask for a row the user just pressed in the list", async () => {
			const user = userEvent.setup();
			const { route } = renderTab({ type: "git", segment: "history" });

			await user.click(screen.getByRole("button", { name: "open commit" }));
			route(commit);
			expect(revealButton()).toBeNull();
		});

		it("drops a request still waiting once the user reaches for the list", () => {
			renderTab(commit);
			act(() => {
				screen
					.getByText(/history list/)
					.dispatchEvent(new WheelEvent("wheel", { bubbles: true }));
			});
			expect(revealButton()).toBeNull();
		});

		// Hidden, the list loses its scroll position; it asks once it can act.
		it("holds the request while the list is off screen, and asks again when it comes back", () => {
			const { setOpen } = renderTab(null, { isOpen: false });
			setOpen(commit, false);
			expect(revealButton()).toBeNull();

			setOpen(commit, true);
			expect(revealButton()).toBeInTheDocument();
			revealed();

			setOpen(commit, false);
			setOpen(commit, true);
			expect(revealButton()).toBeInTheDocument();
		});

		it("asks for nothing while no row is lit", () => {
			const { setOpen } = renderTab(null);
			setOpen(null, false);
			setOpen(null, true);
			expect(revealButton()).toBeNull();
		});
	});
});
