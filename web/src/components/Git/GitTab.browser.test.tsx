import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import {
	gitBranchesQueryKey,
	gitLogQueryKey,
	gitStatusQueryKey,
} from "../../hooks/gitQueries";
import { gitOperationActions } from "../../lib/gitOperationStore";
import { makeBranch, makeBranches, makeHead } from "../../test/gitFixtures";
import type { GitCommit, GitLogResult, GitStatus } from "../../types/git";
import type { GitLayer } from "../../types/overlay";
import GitTab, { type GitNavigation } from "./GitTab";
import GitWorkspace from "./GitWorkspace";
import { pinnedHeight } from "./revealRow";

// What jsdom cannot say: how the drawer's Git tab and the `/git` page share a
// phone's height while an operation is in progress. The whole operation
// banner is taller than they leave the list, so its details give way — they
// scroll between its header and its actions — and the list keeps about three
// rows on screen, below what it pins and above the commit bar. And at a 320px
// phone's 264px drawer, that the segments, the banner's two ways out and
// History's header still fit across.

vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	useIsExpanded: () => false,
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
	...(await importOriginal<typeof import("@tanstack/react-router")>()),
	useNavigate: () => vi.fn(),
}));
vi.mock("../../hooks/useRouteState", () => ({
	useRouteState: () => ({ worktree: "", sessionId: null }),
	useCurrentWorktree: () => "",
}));
vi.mock("../../hooks/useGoToParent", () => ({
	useGoToParent: () => () => {},
}));
vi.mock("../Layout", () => ({
	useSidebarRefresh: () => ({ isActive: true }),
}));
vi.mock("../../hooks/useBranchMergeHandoff", () => ({
	useSharedMergeHandoff: () => ({
		handingOff: null,
		error: null,
		dismissError: () => {},
		start: () => {},
	}),
}));
vi.mock("../../hooks/useGitSync", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../hooks/useGitSync")>()),
	useAutoFetch: () => {},
}));
vi.mock("../../hooks/usePrefillComposer", () => ({
	usePrefillComposer: () => ({
		prefill: vi.fn(),
		isPending: false,
		error: null,
		dismissError: () => {},
	}),
}));
// Every read is seeded below; nothing here is meant to reach a server.
vi.mock("../../lib/wsStore", async (importOriginal) => {
	const actions = new Proxy({}, { get: () => () => new Promise(() => {}) });
	const state = { actions };
	return {
		...(await importOriginal<typeof import("../../lib/wsStore")>()),
		useWSStore: Object.assign(
			(selector: (s: unknown) => unknown) => selector(state),
			{ getState: () => state },
		),
	};
});
// Built with `createElement`: JSX here would read the JSX runtime's import
// from a factory hoisted above it.
vi.mock("./BranchBar", async (importOriginal) => {
	const { createElement } = await import("react");
	return {
		...(await importOriginal<typeof import("./BranchBar")>()),
		default: () =>
			createElement("div", { className: "h-[45px] shrink-0" }, "branch bar"),
	};
});
vi.mock("../Layout/PageHeader", async (importOriginal) => {
	const { createElement } = await import("react");
	return {
		...(await importOriginal<typeof import("../Layout/PageHeader")>()),
		default: () =>
			createElement(
				"div",
				{ "data-testid": "page-header", className: "h-[44px] shrink-0" },
				"Git",
			),
	};
});
// A detail is its own scroll box, as the real ones are.
vi.mock("./DiffView", async () => {
	const { createElement } = await import("react");
	return {
		default: () =>
			createElement(
				"div",
				{ className: "min-h-0 flex-1 overflow-y-auto" },
				createElement("div", { style: { height: 3000 } }, "diff"),
			),
	};
});
vi.mock("./CommitBar", async () => {
	const { createElement } = await import("react");
	return {
		default: () =>
			createElement(
				"div",
				{ "data-testid": "commit-bar", className: "h-[79px] shrink-0" },
				"commit bar",
			),
	};
});

/** The drawer's two rows above the tab: the worktree switcher and the tabs. */
const DRAWER_HEAD = 97;
const CONFLICTED = ["a.go", "b.go", "c.go", "d.go", "e.go"];

function seed(queryClient: QueryClient) {
	const status: GitStatus = {
		staged: [],
		unstaged: Array.from({ length: 20 }, (_, i) => ({
			path: `src/file-${i}.ts`,
			status: "M" as const,
		})),
		conflicted: CONFLICTED,
		operation: {
			kind: "rebase",
			commit: { hash: "9".repeat(40), subject: "Add branch bar" },
			branch: "feature/git-ui",
			onto: { hash: "8".repeat(40), subject: "Bump", ref: "main" },
			step: { current: 3, total: 7 },
		},
	};
	const commits: GitCommit[] = Array.from({ length: 30 }, (_, i) => ({
		hash: `${i}`.padStart(40, "a"),
		parents: i === 29 ? [] : [`${i + 1}`.padStart(40, "a")],
		subject: `Commit number ${i}`,
		author: "sijiaoh",
		date: new Date().toISOString(),
	}));
	const log: GitLogResult = { commits, next: null, unpushed_count: 2 };
	queryClient.setQueryData(gitStatusQueryKey, status);
	queryClient.setQueryData(
		gitBranchesQueryKey,
		makeBranches({
			head: makeHead({ branch: "", detached: true }),
			// Past the filter's threshold, so the list pins its filter as well
			// as the notice that switching is paused.
			local: Array.from({ length: 12 }, (_, i) => makeBranch(`topic-${i}`)),
		}),
	);
	queryClient.setQueryData([...gitLogQueryKey, "current", "", "", ""], {
		pages: [log],
		pageParams: [null],
	});
}

const navigation: GitNavigation = {
	onSelectSegment: () => {},
	onSelectFile: () => {},
	onCloseFile: () => {},
	onSelectCommit: () => {},
	onSelectBranch: () => {},
	onRepointBranch: () => {},
};

function renderIn(width: number, height: number, children: ReactNode) {
	const queryClient = new QueryClient({
		defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY } },
	});
	seed(queryClient);
	render(
		<QueryClientProvider client={queryClient}>
			<div
				data-testid="frame"
				className="flex flex-col"
				style={{ width, height }}
			>
				{children}
			</div>
		</QueryClientProvider>,
	);
}

/** The tab as the drawer holds it on a phone of `width` × `height`. */
function renderTab(width: number, height: number) {
	// The drawer's width: the phone's less the 56px strip beside it.
	renderIn(
		width - 56,
		height - DRAWER_HEAD,
		<GitTab isOpen layer={null} navigation={navigation} />,
	);
}

/** The `/git` page as the main area holds it on a phone. */
function renderPage(width: number, height: number, layer: GitLayer) {
	renderIn(
		width,
		height,
		<GitWorkspace
			layer={layer}
			onSelectSegment={() => {}}
			onSelectFile={() => {}}
			onSelectCommit={() => {}}
			onSelectBranch={() => {}}
			onRepointBranch={() => {}}
			onCloseFile={() => {}}
		/>,
	);
}

const banner = () =>
	screen.getByRole("region", { name: "Rebase stopped on conflicts" });
function scrollerOf(el: Element): HTMLElement {
	for (let node = el.parentElement; node; node = node.parentElement) {
		if (getComputedStyle(node).overflowY === "auto") return node;
	}
	throw new Error("no scroller");
}
/** What scrolls once nothing else can give way: the tab's or the page's. */
const column = () => scrollerOf(banner());
/** The banner's details: the scroll box its conflicted files are in. */
const details = () =>
	scrollerOf(screen.getByRole("button", { name: "Review a.go, conflicted" }));
const rect = (el: Element) => el.getBoundingClientRect();
const scrolls = (el: HTMLElement) => el.scrollHeight > el.clientHeight + 1;

/** How many of `rows` are wholly on screen in `list`, below what it pins. */
function visibleRows(list: HTMLElement, rows: Element[]) {
	const top = rect(list).top + pinnedHeight(list);
	const bottom = rect(list).bottom;
	return rows.filter((row) => {
		const r = rect(row);
		return r.height > 0 && r.top >= top - 0.5 && r.bottom <= bottom + 0.5;
	}).length;
}
// By label, not by role: a role query with a name computes every button's.
const fileRows = () => screen.getAllByLabelText(/^Review src\/file-/);
const branchRows = () => screen.getAllByLabelText(/^topic-/);
const commitRows = () => screen.getAllByText(/^Commit number \d+$/);

function expectWithin(inner: Element, outer: Element) {
	const a = rect(inner);
	const b = rect(outer);
	expect(a.top).toBeGreaterThanOrEqual(b.top - 0.5);
	expect(a.bottom).toBeLessThanOrEqual(b.bottom + 0.5);
	expect(a.left).toBeGreaterThanOrEqual(b.left - 0.5);
	expect(a.right).toBeLessThanOrEqual(b.right + 0.5);
}

/** The banner as a phone sees it: details giving way, both ways out whole. */
function expectBannerGivesWay() {
	expect(scrolls(details())).toBe(true);
	expectWithin(screen.getByRole("button", { name: "Abort" }), banner());
	expect(scrolls(banner())).toBe(false);
	expect(scrolls(column())).toBe(false);
}

beforeEach(async () => {
	gitOperationActions.reset();
	await page.viewport(1280, 1100);
});

afterEach(async () => {
	await page.viewport(414, 896);
});

describe("GitTab mid-operation, on a phone", () => {
	it("keeps Changes' rows on screen below its header, the commit bar under them", () => {
		renderTab(375, 667);

		const list = scrollerOf(fileRows()[0]);
		// The group's heading and two files: the floor's "about three rows".
		expect(visibleRows(list, fileRows())).toBeGreaterThanOrEqual(2);
		expect(rect(screen.getByTestId("commit-bar")).top).toBeGreaterThanOrEqual(
			rect(list).bottom - 0.5,
		);
		expectBannerGivesWay();
	});

	it("keeps History's rows on screen under its header", async () => {
		renderTab(375, 667);
		await userEvent.click(screen.getByRole("button", { name: "History" }));
		await screen.findAllByText("Commit number 0");

		const list = scrollerOf(commitRows()[0]);
		expect(visibleRows(list, commitRows())).toBeGreaterThanOrEqual(3);
		expectBannerGivesWay();
	});

	it("keeps Branches' rows on screen below its filter and paused notice", async () => {
		renderTab(375, 667);
		await userEvent.click(screen.getByRole("button", { name: "Branches" }));
		await screen.findByText(/Branch switching is paused/);

		const list = scrollerOf(branchRows()[0]);
		// Under the "Compared with" line and the group's title.
		expect(visibleRows(list, branchRows())).toBeGreaterThanOrEqual(2);
		expectBannerGivesWay();
	});

	it("shows the whole banner where there is room for it", () => {
		renderTab(375, 1100);

		expect(scrolls(details())).toBe(false);
		expect(scrolls(column())).toBe(false);
	});

	it("scrolls the tab, not out of reach, where nothing fits (landscape)", () => {
		renderTab(667, 375);

		// Down to its header and its actions, which stay whole.
		expect(scrolls(banner())).toBe(false);
		expectWithin(screen.getByRole("button", { name: "Abort" }), banner());
		const list = scrollerOf(fileRows()[0]);
		expect(visibleRows(list, fileRows())).toBeGreaterThanOrEqual(2);
		expect(scrolls(column())).toBe(true);
	});
});

describe("The /git page mid-operation, on a phone", () => {
	const list: GitLayer = { type: "git", segment: "changes" };

	it("gives the banner's details way before the list's rows", () => {
		renderPage(375, 667, list);

		const files = scrollerOf(fileRows()[0]);
		expect(visibleRows(files, fileRows())).toBeGreaterThanOrEqual(2);
		expectBannerGivesWay();
	});

	it("scrolls under its header where nothing fits (landscape)", () => {
		renderPage(667, 375, list);

		expect(scrolls(column())).toBe(true);
		// Above what scrolls, so Back stays on screen.
		expect(column().contains(screen.getByTestId("page-header"))).toBe(false);
		expect(scrolls(banner())).toBe(false);
		expectWithin(screen.getByRole("button", { name: "Abort" }), banner());
		const files = scrollerOf(fileRows()[0]);
		expect(visibleRows(files, fileRows())).toBeGreaterThanOrEqual(2);
	});

	it("leaves a detail its own scrolling", () => {
		renderPage(375, 667, {
			type: "diff",
			path: "src/file-0.ts",
			staged: false,
		});

		const diff = scrollerOf(screen.getByText("diff"));
		expect(scrolls(diff)).toBe(true);
		expect(scrolls(scrollerOf(diff))).toBe(false);
	});
});

describe("GitTab in a 320px phone's 264px drawer", () => {
	const fitsAcross = (el: HTMLElement) =>
		expect(el.scrollWidth).toBeLessThanOrEqual(el.clientWidth);
	/** How many lines the text directly in `el` is laid out on. */
	const linesOf = (el: Element) => {
		const tops = new Set<number>();
		for (const node of el.childNodes) {
			if (node.nodeType !== Node.TEXT_NODE) continue;
			const range = document.createRange();
			range.selectNodeContents(node);
			for (const r of range.getClientRects()) tops.add(Math.round(r.top));
		}
		return tops.size;
	};

	it("keeps the segments, the banner's ways out and History's header whole", async () => {
		renderTab(320, 568);

		const segments = screen.getByRole("group", {
			name: "Which part of the repository to show",
		});
		fitsAcross(segments);
		for (const name of ["Changes", "History", "Branches"]) {
			fitsAcross(screen.getByRole("button", { name }));
		}

		const resolve = screen.getByRole("button", { name: /Resolve with agent/ });
		const abort = screen.getByRole("button", { name: "Abort" });
		fitsAcross(resolve);
		expectWithin(abort, banner());
		// Wrapped, not cut, and still inside the 44px row it shares with Abort.
		expect(linesOf(resolve)).toBe(2);
		expect(rect(resolve).height).toBeLessThanOrEqual(44.5);
		expect(rect(resolve).top).toBeCloseTo(rect(abort).top, 0);

		await userEvent.click(screen.getByRole("button", { name: "History" }));
		const search = await screen.findByRole("button", { name: /Search/ });
		const header = search.parentElement;
		if (!header) throw new Error("no History header");
		fitsAcross(header);
		expectWithin(search, header);
	});
});
