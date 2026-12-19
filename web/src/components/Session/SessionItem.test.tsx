import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useSessionStore } from "../../lib/sessionStore";
import { useWorkStore } from "../../lib/workStore";
import { makeSessionListItem } from "../../test/sessionFixtures";
import type { SessionTurn, TurnBlocker } from "../../types/message";
import type { WorkListItem, WorkStatus, WorkWait } from "../../types/work";
import SessionItem from "./SessionItem";

const AT = "2026-01-02T14:02:00Z";

function turn(
	phase: SessionTurn["phase"],
	blockers?: TurnBlocker["kind"][],
): SessionTurn {
	return {
		phase,
		open: phase !== "idle",
		since: AT,
		blockers: blockers?.map((kind) => ({
			kind,
			request_id: kind,
			raised_at: AT,
		})),
	};
}

const WORK_ID = "w1";

function seedWork(status: WorkStatus, wait?: WorkWait) {
	const work: WorkListItem = {
		id: WORK_ID,
		type: "task",
		title: "Rewire the lifecycle",
		status,
		wait,
		// A session row derives its own activity from the turn and the work's
		// wait; the row the server computed is for the work list.
		activity: "idle",
		session_id: "s1",
		updated_at: AT,
	};
	useWorkStore.getState().setWorks([work]);
}

function renderRow(
	overrides: Partial<ReturnType<typeof makeSessionListItem>> = {},
	props: Partial<React.ComponentProps<typeof SessionItem>> = {},
) {
	return render(
		<SessionItem
			session={makeSessionListItem({
				id: "s1",
				title: "Chat",
				// The row names its own work; nothing scans the work list for one
				// that names this session any more.
				work_id: WORK_ID,
				...overrides,
			})}
			isActive={false}
			onSelect={vi.fn()}
			onDelete={vi.fn()}
			{...props}
		/>,
	);
}

beforeEach(() => {
	useWorkStore.getState().reset();
	useSessionStore.getState().reset();
});

describe("what a session row says it is waiting for", () => {
	// The one animating surface in the app, and the one place where liveness is
	// the question being asked (docs/lifecycle-ui.md §1.5).
	it("spins only while a turn is producing output", () => {
		renderRow({ turn: turn("running") });
		expect(screen.getByLabelText("Agent is running")).toBeInTheDocument();
	});

	// The two blockers a turn has, each named for what the user has to do about
	// it — and only one of them is something to do at all. A question is not here:
	// it does not block a turn, and it is drawn as a second indicator beside the
	// activity rather than as one of these (docs/lifecycle-ui.md §1.1).
	it.each<[TurnBlocker["kind"], string]>([
		["permission", "Waiting for your permission"],
		["background", "Waiting on a background task"],
	])("names a %s blocker as %s", (kind, label) => {
		renderRow({ turn: turn("blocked", [kind]) });
		expect(screen.getByLabelText(label)).toBeInTheDocument();
	});

	// The request is still a permission request, but the permission reviewer is
	// the one answering it, so the row says who has it rather than calling the
	// user (docs/unattended-mode-ui.md §6).
	it("names a request under review for the reviewer, not the user", () => {
		renderRow({
			turn: {
				...turn("blocked"),
				blockers: [
					{
						kind: "permission",
						request_id: "r1",
						raised_at: AT,
						reviewing: true,
					},
				],
			},
		});
		expect(
			screen.getByLabelText("Permission reviewer is answering a request"),
		).toBeInTheDocument();
		expect(
			screen.queryByLabelText("Waiting for your permission"),
		).not.toBeInTheDocument();
	});

	it("names a work waiting on its subtasks, which the turn cannot say", () => {
		seedWork("active", "child");
		renderRow({ turn: turn("idle") });
		expect(screen.getByLabelText("Waiting on subtasks")).toBeInTheDocument();
	});

	// A wait is a standing intention, a phase is a fact about this second: an
	// agent that declares a wait and keeps writing is running, and the row says so
	// until the turn settles (docs/lifecycle-ui.md §1.2).
	it("lets a live turn outrank that wait", () => {
		seedWork("active", "child");
		renderRow({ turn: turn("running") });
		expect(screen.getByLabelText("Agent is running")).toBeInTheDocument();
	});

	// A row reading "Stopped" or "Closed" would be reporting the work list's
	// business in a list that cannot act on it.
	it.each<WorkStatus>(["stopped", "closed", "open"])(
		"says nothing about a %s work",
		(status) => {
			seedWork(status);
			renderRow({ turn: turn("idle"), unread: true });
			expect(screen.queryByLabelText(/Waiting|Stopped|Closed|Open/)).toBeNull();
		},
	);

	// Which sessions belong to work is the server's answer, carried on the row.
	// A plain chat session reads nothing off the work list even when an item in
	// it still names the session — a stale `session_id` on a work the engine has
	// moved on from used to put that work's wait on an unrelated row.
	it("ignores a work that names it when the row claims none", () => {
		seedWork("active", "child");
		renderRow({ turn: turn("idle"), work_id: undefined });
		expect(screen.queryByLabelText(/Waiting/)).toBeNull();
	});

	// Precedence collapses to three tiers: anything but idle is the activity,
	// idle falls through to the unread dot, and the question glyph is a second
	// dimension beside all of it.
	it("falls back to the unread mark when nothing is waiting", () => {
		const { container } = renderRow({ turn: turn("idle"), unread: true });
		expect(screen.queryByLabelText(/Waiting|running/)).toBeNull();
		expect(container.querySelector(".bg-th-accent")).toBeInTheDocument();
	});

	// An agent that posts a question carries on running, so the two are true at
	// once and one glyph cannot say both.
	it("draws the questions beside the activity, not instead of it", () => {
		renderRow({ turn: turn("running"), unanswered_questions: 2 });
		expect(screen.getByLabelText("Agent is running")).toBeInTheDocument();
		expect(
			screen.getByLabelText("2 questions waiting for your answer"),
		).toBeInTheDocument();
	});

	// 1 is the common case and the one that most needs the width, so the glyph
	// stands alone — the label says the number either way.
	it("draws one question as a glyph alone", () => {
		renderRow({ turn: turn("idle"), unanswered_questions: 1 });
		const mark = screen.getByLabelText("1 question waiting for your answer");
		expect(mark).toBeInTheDocument();
		expect(mark.textContent).toBe("");
	});

	// The unread dot is the quietest thing a row can say; a question waiting is
	// not, and two marks for one row would be one too many.
	it("lets a waiting question stand in for the unread mark", () => {
		const { container } = renderRow({
			turn: turn("idle"),
			unread: true,
			unanswered_questions: 1,
		});
		expect(container.querySelector(".bg-th-accent")).toBeNull();
	});

	// A chat that started stories and stepped back is still alive: it wakes
	// when one of them moves, so the row must not settle on idle or unread.
	it.each([
		[1, "Watching 1 story"],
		[3, "Watching 3 stories"],
	])("says how many stories it watches (%i)", (watching, label) => {
		const { container } = renderRow({
			turn: turn("idle"),
			work_id: undefined,
			watching,
			unread: true,
		});
		expect(screen.getByLabelText(label)).toBeInTheDocument();
		expect(container.querySelector(".bg-th-accent")).toBeNull();
	});

	// A chat stopped on an error looked exactly like one that finished; the red
	// mark takes the indicator slot, so it stands in for the unread dot too.
	it("says a plain chat's last turn ended on an error", () => {
		const { container } = renderRow({
			turn: { ...turn("idle"), last_outcome: "failed" },
			work_id: undefined,
			unread: true,
		});
		expect(
			screen.getByLabelText("Last turn ended on an error"),
		).toBeInTheDocument();
		expect(container.querySelector(".bg-th-accent")).toBeNull();
	});

	// The engine driving an active work carries on from the failure itself.
	it("leaves an active work's failed turn to the engine", () => {
		seedWork("active");
		renderRow({ turn: { ...turn("idle"), last_outcome: "failed" } });
		expect(screen.queryByLabelText(/error/)).toBeNull();
	});

	it("lets a live turn outrank the watch", () => {
		renderRow({ turn: turn("running"), work_id: undefined, watching: 2 });
		expect(screen.getByLabelText("Agent is running")).toBeInTheDocument();
		expect(screen.queryByLabelText(/Watching/)).toBeNull();
	});
});

// Deleting a session takes away the place an answer would have gone, so the
// engine stops the work behind it. A destructive action has to say the whole of
// what it does (docs/lifecycle-ui.md §8).
describe("deleting a session", () => {
	it("says which work it will stop", async () => {
		const user = userEvent.setup();
		seedWork("active");
		renderRow({ turn: turn("idle") });

		await user.click(screen.getByRole("button", { name: /delete/i }));
		expect(
			screen.getByText(/The work "Rewire the lifecycle" will stop/),
		).toBeInTheDocument();
	});

	it("says nothing about a work the engine has already let go of", async () => {
		const user = userEvent.setup();
		seedWork("closed");
		renderRow({ turn: turn("idle") });

		await user.click(screen.getByRole("button", { name: /delete/i }));
		expect(screen.queryByText(/will stop/)).toBeNull();
	});
});

// A row only names a worktree when the list spans more than one; the name never
// replaces the timestamp, which is what the list is sorted by.
describe("a row read out of another worktree", () => {
	it("names the worktree beside the time", () => {
		renderRow(
			{ turn: turn("idle"), updated_at: AT },
			{ origin: { worktree: "old-fix", exists: false, label: "old-fix" } },
		);

		expect(screen.getByText("old-fix")).toBeInTheDocument();
		expect(screen.getByText(/·/)).toBeInTheDocument();
	});

	it("says in words that the worktree is gone", () => {
		renderRow(
			{ turn: turn("idle") },
			{ origin: { worktree: "old-fix", exists: false, label: "old-fix" } },
		);

		expect(screen.getByText(", deleted worktree")).toBeInTheDocument();
	});

	// The row is the only delete entrance a session of a deleted worktree has,
	// and it has to say which worktree so the shell can call the right method.
	it("hands its worktree to both handlers", async () => {
		const user = userEvent.setup();
		const onSelect = vi.fn();
		const onDelete = vi.fn();
		renderRow(
			{ turn: turn("idle") },
			{
				origin: { worktree: "old-fix", exists: false, label: "old-fix" },
				onSelect,
				onDelete,
			},
		);

		await user.click(screen.getByText("Chat"));
		expect(onSelect).toHaveBeenCalledWith("s1", "old-fix");

		await user.click(screen.getByRole("button", { name: "Delete Chat" }));
		await user.click(screen.getByRole("button", { name: "Delete" }));
		expect(onDelete).toHaveBeenCalledWith("s1", "old-fix");
	});
});

// The glyph is decoration; what a screen reader hears is the words beside the
// title, and a Chat row says nothing (docs/html-first-session-ui.md §3).
describe("an HTML first row", () => {
	it("says so after the title, before the fork", () => {
		useSessionStore.getState().setSessions({
			sessions: [makeSessionListItem({ id: "p1", title: "Parent" })],
			nextCursor: null,
			hasUnread: false,
		});
		renderRow({
			title: "Compare",
			work_id: undefined,
			html_first: true,
			forked_from: { session_id: "p1" },
		});

		expect(
			screen.getByRole("button", {
				name: /^Compare, HTML first, forked from Parent/,
			}),
		).toBeInTheDocument();
	});

	it("says nothing on a Chat row", () => {
		renderRow({ title: "Compare", work_id: undefined });

		expect(screen.queryByText(/HTML first/)).not.toBeInTheDocument();
	});
});

// Every reviewer has the same title; the subtitle is what tells two apart
// (docs/unattended-mode-ui.md §4).
describe("a permission reviewer row", () => {
	it("names the session it reviews for, read live from the list", () => {
		useSessionStore.getState().setSessions({
			sessions: [makeSessionListItem({ id: "main", title: "Fix login" })],
			nextCursor: null,
			hasUnread: false,
		});
		renderRow({
			title: "Permission reviewer",
			work_id: undefined,
			permission_reviewer_of: "main",
			turn: turn("idle"),
		});

		expect(screen.getByText("for Fix login")).toBeInTheDocument();

		act(() => {
			useSessionStore
				.getState()
				.updateSessions((old) =>
					old.map((s) => (s.id === "main" ? { ...s, title: "Renamed" } : s)),
				);
		});
		expect(screen.getByText("for Renamed")).toBeInTheDocument();
	});

	it("does not claim a name for a main session the list has no row for", () => {
		renderRow({
			title: "Permission reviewer",
			work_id: undefined,
			permission_reviewer_of: "hidden-work-session",
			turn: turn("idle"),
		});

		expect(screen.getByText("for another session")).toBeInTheDocument();
	});
});

// The title already names the feature; the row adds only the kind
// (docs/helper-sessions-ui.md §2.2).
describe("a helper session row", () => {
	it("says it is a helper, in the subtitle and to a screen reader", () => {
		renderRow({
			title: "Commit message draft",
			work_id: undefined,
			helper_for: "commit_draft",
			turn: turn("idle"),
		});

		expect(screen.getByText("Helper")).toBeInTheDocument();
		expect(
			screen.getByRole("button", {
				name: /^Commit message draft, helper session/,
			}),
		).toBeInTheDocument();
	});

	it("is marked the same for a feature this client has no label for", () => {
		renderRow({
			title: "Helper",
			work_id: undefined,
			helper_for: "some_future_feature",
			turn: turn("idle"),
		});

		expect(
			screen.getByRole("button", { name: /^Helper, helper session/ }),
		).toBeInTheDocument();
	});
});
