import { MEDIA_QUERIES } from "@pockode/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { BranchMergeHandoff } from "../../hooks/useBranchMergeHandoff";
import { gitCheckoutActions } from "../../lib/gitCheckoutStore";
import { gitSyncActions } from "../../lib/gitSyncStore";
import {
	makeBranch,
	makeBranches,
	makeHead,
	makeRemoteBranch,
	makeSync,
} from "../../test/gitFixtures";
import type { GitBranches, GitStatus } from "../../types/git";
import BranchBar from "./BranchBar";

const pull = vi.fn();
const checkout = vi.fn();
const createBranch = vi.fn();
const wsState = {
	actions: {
		fetchRemote: vi.fn(),
		pull,
		push: vi.fn(),
		checkout,
		createBranch,
		deleteBranch: vi.fn(),
	},
};
vi.mock("../../lib/wsStore", () => ({
	useWSStore: Object.assign(
		(selector: (state: unknown) => unknown) => selector(wsState),
		{ getState: () => wsState },
	),
}));

let status: GitStatus | undefined;
vi.mock("../../hooks/useGitStatus", () => ({
	useGitStatus: () => ({ data: status }),
}));

let branches: GitBranches | undefined;
vi.mock("../../hooks/useGitBranches", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../hooks/useGitBranches")>()),
	useGitBranches: () => ({ data: branches, isLoading: false, error: null }),
}));

const dismissHandoffError = vi.fn();
let mergeHandoff: Pick<
	BranchMergeHandoff,
	"error" | "dismissError" | "handingOff"
>;

function bar(branchFailureSurface = false) {
	return (
		<QueryClientProvider client={new QueryClient()}>
			<BranchBar
				branchFailureSurface={branchFailureSurface}
				mergeHandoff={mergeHandoff}
			/>
		</QueryClientProvider>
	);
}

function renderBar(branchFailureSurface = false) {
	return render(bar(branchFailureSurface));
}

/** A pull that has already failed, as the store holds it afterwards. */
async function failedPull() {
	await gitSyncActions.start(
		"",
		"pull",
		() => Promise.reject(new Error("fatal: could not read from remote")),
		() => "Pull failed.",
	);
}

beforeEach(() => {
	status = undefined;
	dismissHandoffError.mockReset();
	mergeHandoff = {
		error: null,
		dismissError: dismissHandoffError,
		handingOff: null,
	};
	gitSyncActions.reset();
	gitCheckoutActions.reset();
});

describe("BranchBar sync feedback", () => {
	beforeEach(() => {
		branches = makeBranches({ sync: makeSync({ behind: 2 }) });
		pull.mockReset();
	});

	// The sheet the pull was started from may be long gone by the time it fails,
	// and a failure nobody is told about is the one outcome the panel must not
	// have.
	it("reports a failure whose sheet has been closed under the branch bar", async () => {
		const user = userEvent.setup();
		await failedPull();
		renderBar();

		const banner = screen.getByRole("alert");
		expect(banner).toHaveTextContent("Pull failed.");

		await user.click(screen.getByRole("button", { name: "Dismiss error" }));
		expect(screen.queryByRole("alert")).toBeNull();
	});

	// One outcome, shown wherever the user is: the sheet already says it, so the
	// banner would be saying it twice.
	it("hands the same failure back to the sheet when it is reopened", async () => {
		const user = userEvent.setup();
		await failedPull();
		renderBar();

		await user.click(screen.getByRole("button", { name: /Sync with remote/ }));

		expect(screen.getByRole("alert")).toHaveTextContent(
			"fatal: could not read from remote",
		);
		expect(screen.queryByRole("button", { name: "Dismiss error" })).toBeNull();

		await user.click(screen.getByRole("button", { name: "Close" }));
		expect(screen.getByRole("alert")).toHaveTextContent("Pull failed.");
	});

	// The sheet only holds the message while it is really on screen. Once
	// git.branches stops answering there is no sheet to render, and a failure
	// suppressed by a sheet that is not there is a silent failure.
	it("takes a failure back from a sheet that has stopped rendering", async () => {
		const user = userEvent.setup();
		await failedPull();
		const { rerender } = renderBar();

		await user.click(screen.getByRole("button", { name: /Sync with remote/ }));
		expect(screen.queryByRole("button", { name: "Dismiss error" })).toBeNull();

		branches = undefined;
		rerender(bar());

		expect(screen.getByText("Branch unavailable")).toBeInTheDocument();
		expect(screen.getByRole("alert")).toHaveTextContent("Pull failed.");
	});

	// The chip is where the sync was started from, so it is where a run that
	// outlived its sheet reports that it is still going.
	it("shows the running operation on the chip", async () => {
		pull.mockReturnValue(new Promise(() => {}));
		gitSyncActions.start(
			"",
			"pull",
			() => pull(),
			() => "Pull failed.",
		);
		renderBar();

		expect(
			screen.getByRole("button", { name: "Sync with remote, pulling…" }),
		).toBeInTheDocument();
	});

	// Nobody asked for the automatic fetch, so its failure interrupts nobody:
	// it waits on the chip until the user opens the sheet to see why.
	it("marks a failed automatic fetch on the chip and explains it in the sheet", async () => {
		const user = userEvent.setup();
		await gitSyncActions.startAutoFetch("", () =>
			Promise.reject(new Error("fatal: unable to access 'origin'")),
		);
		renderBar();

		expect(screen.queryByRole("alert")).toBeNull();
		await user.click(
			screen.getByRole("button", {
				name: "Sync with remote, 2 to pull, automatic fetch failed",
			}),
		);

		const reason = screen.getByRole("alert");
		expect(reason).toHaveTextContent("Automatic fetch failed.");
		expect(reason).toHaveTextContent("fatal: unable to access 'origin'");

		// Seeing it does not make the counts fresh.
		await user.click(screen.getByRole("button", { name: "Close" }));
		expect(screen.queryByRole("alert")).toBeNull();
		expect(
			screen.getByRole("button", { name: /automatic fetch failed/ }),
		).toBeInTheDocument();
	});
});

/** A switch that has already failed, as the store holds it afterwards. */
async function failedSwitch() {
	await gitCheckoutActions.start("", "topic", () =>
		Promise.reject(new Error("error: would be overwritten by checkout")),
	);
}

describe("BranchBar switch feedback", () => {
	beforeEach(() => {
		branches = makeBranches();
	});

	// The switch was walked away from mid-run; the user is somewhere else in the
	// workspace, believing it happened unless something says otherwise.
	it("reports a switch that failed off the Branches segment under the bar", async () => {
		const user = userEvent.setup();
		await failedSwitch();
		renderBar();

		expect(screen.getByRole("alert")).toHaveTextContent(
			"Could not switch to topic. Commit or discard these changes first.",
		);

		await user.click(screen.getByRole("button", { name: "Dismiss error" }));
		expect(screen.queryByRole("alert")).toBeNull();
	});

	// One failure in one place: on the segment, its pinned area holds it.
	it("leaves the failure to the Branches segment while it is on screen", async () => {
		await failedSwitch();
		const { rerender } = renderBar(true);

		expect(screen.queryByRole("alert")).toBeNull();

		rerender(bar(false));
		expect(screen.getByRole("alert")).toHaveTextContent(
			"Could not switch to topic.",
		);
	});

	// The pinned area is part of the list; with no list to draw, the segment
	// cannot hold the failure, so the bar keeps it.
	it("keeps the failure under the bar when the Branches segment has no list", async () => {
		await failedSwitch();
		branches = undefined;
		renderBar(true);

		expect(screen.getByRole("alert")).toHaveTextContent(
			"Could not switch to topic.",
		);
	});

	// Two sources, two banners: neither may hide the other's failure.
	it("shows a sync failure and a switch failure side by side", async () => {
		await failedSwitch();
		await gitSyncActions.start(
			"",
			"pull",
			() => Promise.reject(new Error("fatal: could not read from remote")),
			() => "Pull failed.",
		);
		renderBar();

		const banners = screen.getAllByRole("alert");
		expect(banners).toHaveLength(2);
		expect(banners[0]).toHaveTextContent("Pull failed.");
		expect(banners[1]).toHaveTextContent("Could not switch to topic.");
	});

	// A delete's confirm closes when the user leaves; a failure that settles
	// after that follows the switch's rule, beside it rather than in its place.
	it("reports a delete that failed off the Branches segment, beside a switch's", async () => {
		await failedSwitch();
		await gitCheckoutActions.startDelete("", "spike", () =>
			Promise.reject(new Error("error: cannot lock ref")),
		);
		const { rerender } = renderBar(true);
		expect(screen.queryByRole("alert")).toBeNull();

		rerender(bar(false));
		const banners = screen.getAllByRole("alert");
		expect(banners).toHaveLength(2);
		expect(banners[1]).toHaveTextContent("Could not delete spike.");
	});

	// The user can move to another segment while the merge's new chat is
	// being created; its failure then has nowhere else to go.
	it("reports a merge handoff that failed off the Branches segment", async () => {
		const user = userEvent.setup();
		mergeHandoff = {
			error: { summary: "Couldn't start a new chat", detail: null },
			dismissError: dismissHandoffError,
			handingOff: null,
		};
		const { rerender } = renderBar(true);
		expect(screen.queryByRole("alert")).toBeNull();

		rerender(bar(false));
		expect(screen.getByRole("alert")).toHaveTextContent(
			"Couldn't start a new chat",
		);
		await user.click(screen.getByRole("button", { name: "Dismiss error" }));
		expect(dismissHandoffError).toHaveBeenCalled();
	});

	// A switch is about the worktree it was started in.
	it("keeps another worktree's failed switch out of this one", async () => {
		await gitCheckoutActions.start("feature", "topic", () =>
			Promise.reject(new Error("boom")),
		);
		renderBar();

		expect(screen.queryByRole("alert")).toBeNull();
	});
});

describe("BranchBar during a rebase", () => {
	// A rebase detaches HEAD: `detached @ hash` is true, and useless.
	it("names the branch being rebased instead of the detached HEAD", () => {
		branches = makeBranches({
			head: makeHead({ branch: "", detached: true, hash: "4be1f20" }),
		});
		status = {
			staged: [],
			unstaged: [],
			operation: { kind: "rebase", branch: "feature/git-ui" },
		};
		renderBar();

		expect(screen.getByTitle("feature/git-ui")).toBeInTheDocument();
		expect(screen.getByText("· rebasing")).toBeInTheDocument();
		expect(screen.queryByText(/detached/)).toBeNull();
	});
});

/** The sheet's rows, few enough that naming each by role stays cheap. */
function switchSheet() {
	return within(screen.getByRole("dialog", { name: "Switch branch" }));
}

async function openSwitchSheet(user: ReturnType<typeof userEvent.setup>) {
	await user.click(screen.getByRole("button", { name: /^Switch branch,/ }));
	return switchSheet();
}

/** The primary pointer the sheet reads at open; fine unless a test says. */
function usePrimaryPointer(coarse: boolean) {
	const original = window.matchMedia;
	window.matchMedia = (query: string) =>
		query === MEDIA_QUERIES.primaryCoarsePointer
			? ({ ...original(query), matches: coarse } as MediaQueryList)
			: original(query);
	return () => {
		window.matchMedia = original;
	};
}

describe("BranchBar's branch name", () => {
	beforeEach(() => {
		checkout.mockReset();
		createBranch.mockReset();
		branches = makeBranches({
			head: makeHead({ branch: "feature/x" }),
			local: [
				makeBranch("feature/x", { current: true }),
				makeBranch("topic"),
				makeBranch("main", { worktree: "main worktree" }),
			],
			remote_only: [makeRemoteBranch("release")],
			sync: makeSync({ behind: 2 }),
		});
	});

	// It names the branch and opens the sheet that changes it, the chip's
	// model; it never navigates.
	it("opens the Switch branch sheet", async () => {
		const user = userEvent.setup();
		renderBar();

		const trigger = screen.getByRole("button", {
			name: "Switch branch, current branch feature/x",
		});
		expect(trigger).toHaveAttribute("aria-expanded", "false");
		await user.click(trigger);

		expect(
			screen.getByRole("dialog", { name: "Switch branch" }),
		).toBeInTheDocument();
		expect(trigger).toHaveAttribute("aria-expanded", "true");
	});

	// Opening the sheet was the deliberate step: a row acts on press, and the
	// sheet closes before the switch settles, leaving the bar to report it.
	it("switches on a row's press, closes, and shows the run on the bar", async () => {
		const user = userEvent.setup();
		checkout.mockReturnValue(new Promise(() => {}));
		renderBar();

		const sheet = await openSwitchSheet(user);
		await user.click(sheet.getByRole("button", { name: "topic" }));

		expect(checkout.mock.calls[0]?.[0]).toBe("topic");
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(
			screen.getByRole("button", {
				name: "Switch branch, current branch feature/x, switching to topic",
			}),
		).toBeInTheDocument();
	});

	// The server creates the tracking branch, as from the list's `⋯`.
	it("switches to a remote-only branch by its local name", async () => {
		const user = userEvent.setup();
		checkout.mockResolvedValue(undefined);
		renderBar();

		const sheet = await openSwitchSheet(user);
		await user.click(
			sheet.getByRole("button", {
				name: "origin/release, creates a local release that tracks it",
			}),
		);

		expect(checkout.mock.calls[0]?.[0]).toBe("release");
	});

	// Unavailable rows stay focusable so their reason can be read, and a press
	// on one leaves the sheet up.
	it("holds the current and occupied branches, saying why", async () => {
		const user = userEvent.setup();
		renderBar();

		const sheet = await openSwitchSheet(user);
		const current = sheet.getByRole("button", { name: "feature/x, current" });
		const held = sheet.getByRole("button", {
			name: "main, in main worktree, Checked out in main worktree.",
		});
		expect(current).toHaveAttribute("aria-disabled", "true");
		expect(held).toHaveAttribute("aria-disabled", "true");

		await user.click(current);
		await user.click(held);
		expect(checkout).not.toHaveBeenCalled();
		expect(
			screen.getByRole("dialog", { name: "Switch branch" }),
		).toBeInTheDocument();
	});

	// The reason that holds every row is said once, and `New branch…` stops
	// for it too.
	it("says once why switching is paused during an operation", async () => {
		const user = userEvent.setup();
		status = {
			staged: [],
			unstaged: [],
			operation: { kind: "merge" },
		};
		renderBar();

		const sheet = await openSwitchSheet(user);
		expect(
			sheet.getByText(
				"Branch switching is paused during the merge. Abort it, or let the agent finish it.",
			),
		).toBeInTheDocument();
		const topic = sheet.getByRole("button", { name: /^topic,/ });
		expect(topic).toHaveAttribute("aria-disabled", "true");
		await user.click(topic);
		expect(checkout).not.toHaveBeenCalled();
		expect(sheet.getByRole("button", { name: "New branch…" })).toBeDisabled();
	});

	// Someone who reopens the sheet mid-switch sees where it is going.
	it("names a running switch's target and holds every row", async () => {
		const user = userEvent.setup();
		checkout.mockReturnValue(new Promise(() => {}));
		renderBar();

		await user.click(
			(await openSwitchSheet(user)).getByRole("button", { name: "topic" }),
		);
		const sheet = await openSwitchSheet(user);

		expect(sheet.getByText("Switching to topic…")).toBeInTheDocument();
		expect(
			sheet.getByRole("button", {
				name: /^origin\/release,.*Wait for the branch switch to finish\.$/,
			}),
		).toHaveAttribute("aria-disabled", "true");
	});

	// The one reason a row's state word does not say is said under its name;
	// the rest of the sheet stays switchable.
	it("holds a branch being deleted, saying so on its row", async () => {
		const user = userEvent.setup();
		gitCheckoutActions.startDelete("", "topic", () => new Promise(() => {}));
		renderBar();

		const sheet = await openSwitchSheet(user);
		expect(
			sheet.getByRole("button", {
				name: "topic, Wait for the branch delete to finish.",
			}),
		).toHaveAttribute("aria-disabled", "true");
		expect(
			sheet.getByText("Wait for the branch delete to finish."),
		).toBeInTheDocument();
		expect(
			sheet.getByRole("button", { name: /^origin\/release,/ }),
		).not.toHaveAttribute("aria-disabled");
	});

	it("waits for a merge handoff's new chat", async () => {
		const user = userEvent.setup();
		mergeHandoff = { ...mergeHandoff, handingOff: "local:topic" };
		renderBar();

		const sheet = await openSwitchSheet(user);
		expect(
			sheet.getByText("Wait for the new chat to open."),
		).toBeInTheDocument();
		expect(
			sheet.getByRole("button", { name: /^origin\/release,/ }),
		).toHaveAttribute("aria-disabled", "true");
		expect(sheet.getByRole("button", { name: "New branch…" })).toBeDisabled();
	});

	// Sheets do not nest: the switch sheet gives way to the existing one.
	it("hands New branch… to the New branch sheet", async () => {
		const user = userEvent.setup();
		renderBar();

		const sheet = await openSwitchSheet(user);
		await user.click(sheet.getByRole("button", { name: "New branch…" }));

		expect(screen.queryByRole("dialog", { name: "Switch branch" })).toBeNull();
		expect(
			screen.getByRole("dialog", { name: "New branch" }),
		).toHaveTextContent("Branches from feature/x");
	});

	it("says there is nothing else to switch to", async () => {
		const user = userEvent.setup();
		branches = makeBranches({
			head: makeHead({ branch: "main" }),
			local: [makeBranch("main", { current: true })],
		});
		renderBar();

		const sheet = await openSwitchSheet(user);
		expect(sheet.getByText("No other branches yet.")).toBeInTheDocument();
	});

	// Detached is where a switch is most useful; rebasing opens to say why
	// it cannot.
	it("is pressable on a detached HEAD and during a rebase", () => {
		branches = makeBranches({
			head: makeHead({ branch: "", detached: true, hash: "4be1f20" }),
		});
		const { rerender } = renderBar();
		expect(
			screen.getByRole("button", {
				name: "Switch branch, detached @ 4be1f20",
			}),
		).toBeInTheDocument();

		status = {
			staged: [],
			unstaged: [],
			operation: { kind: "rebase", branch: "feature/git-ui" },
		};
		rerender(bar());
		expect(
			screen.getByRole("button", {
				name: "Switch branch, rebasing feature/git-ui",
			}),
		).toBeInTheDocument();
	});

	it("offers nothing to press while there is no HEAD", () => {
		branches = undefined;
		renderBar();

		expect(screen.getByText("Branch unavailable")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /Switch branch/ })).toBeNull();
	});
});

describe("BranchBar's Switch branch filter", () => {
	let restorePointer: () => void = () => {};

	beforeEach(() => {
		checkout.mockReset();
		// Past FILTER_THRESHOLD, so the filter is shown.
		const others = Array.from({ length: 9 }, (_, i) =>
			makeBranch(`spike-${i}`),
		);
		branches = makeBranches({
			head: makeHead({ branch: "main" }),
			local: [
				makeBranch("main", { current: true }),
				makeBranch("topic-held", { worktree: "other" }),
				makeBranch("topic"),
				...others,
			],
		});
	});

	afterEach(() => restorePointer());

	// Type-to-switch for a keyboard; Enter takes the first match it can.
	it("is focused with a fine pointer, and Enter switches to the first available match", async () => {
		const user = userEvent.setup();
		checkout.mockResolvedValue(undefined);
		restorePointer = usePrimaryPointer(false);
		renderBar();

		await openSwitchSheet(user);
		const filter = screen.getByRole("textbox", { name: "Filter branches" });
		expect(filter).toHaveFocus();

		await user.type(filter, "topic{Enter}");
		expect(checkout.mock.calls[0]?.[0]).toBe("topic");
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	// A CJK user confirming a candidate must not move HEAD.
	it("never switches on an Enter that ends an IME composition", async () => {
		const user = userEvent.setup();
		restorePointer = usePrimaryPointer(false);
		renderBar();

		await openSwitchSheet(user);
		const filter = screen.getByRole("textbox", { name: "Filter branches" });
		fireEvent.change(filter, { target: { value: "topic" } });
		fireEvent.keyDown(filter, { key: "Enter", isComposing: true });

		expect(checkout).not.toHaveBeenCalled();
		expect(
			screen.getByRole("dialog", { name: "Switch branch" }),
		).toBeInTheDocument();
	});

	// The keyboard would cover the Recent rows most switches come from.
	it("is not focused with a coarse pointer", async () => {
		const user = userEvent.setup();
		restorePointer = usePrimaryPointer(true);
		renderBar();

		await openSwitchSheet(user);
		expect(
			screen.getByRole("textbox", { name: "Filter branches" }),
		).not.toHaveFocus();
	});
});
