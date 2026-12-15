import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
	createFakeCliAuth,
	type FakeCliAuth,
	makeOverview,
	resetCliLoginStore,
} from "../../../test/cliAuthFixtures";
import type { CliAuthStatus } from "../../../types/cliAuth";
import type { CliQuota } from "../../../types/cliQuota";
import CliSignInSection from "./CliSignInSection";

const ws = vi.hoisted(() => ({ actions: {} as Record<string, unknown> }));

vi.mock("../../../lib/wsStore", () => {
	const state = () => ({ status: "connected", actions: ws.actions });
	return {
		useWSStore: Object.assign(
			(selector: (s: ReturnType<typeof state>) => unknown) => selector(state()),
			{ getState: state },
		),
	};
});

let server: FakeCliAuth;

beforeEach(() => {
	resetCliLoginStore();
	server = createFakeCliAuth();
	ws.actions = server.actions;
});

const MIN = 60 * 1000;
// Thirty seconds short of the minute, so the time left, rounded up, is still
// the one named by the time the line is drawn.
const inMins = (mins: number) =>
	new Date(Date.now() + mins * MIN - 30_000).toISOString();

const FIVE_HOUR = 300;
const WEEK = 10080;

function signedIn(email = "ada@example.com"): Omit<CliAuthStatus, "agent"> {
	return { state: "signed_in", account: { email, plan: "max" } };
}

/** The one-account cards: Claude as given, Codex signed out unless given. */
function renderCards(
	claude: Omit<CliAuthStatus, "agent">,
	codex: Omit<CliAuthStatus, "agent"> = { state: "signed_out" },
) {
	server.setStatuses([
		{ agent: "claude", ...claude },
		{ agent: "codex", ...codex },
	]);
	return render(<CliSignInSection />);
}

async function card(name: string) {
	const heading = await screen.findByRole("heading", { name });
	const item = heading.closest("li");
	if (!item) throw new Error(`no card for ${name}`);
	return within(item);
}

const summary = (scope: Awaited<ReturnType<typeof card>>, text: string) =>
	scope.findByRole("button", { name: `${text}, Plan usage details` });

describe("plan usage, the one-account card", () => {
	it("sums up the all-models windows and opens the detail", async () => {
		server.setQuota("claude", "", {
			state: "ok",
			windows: [
				{
					duration_mins: FIVE_HOUR,
					used_percent: 12.7,
					resets_at: inMins(138),
					reached: false,
				},
				{ duration_mins: WEEK, used_percent: 3, reached: false },
				{
					duration_mins: WEEK,
					scope: "Opus",
					used_percent: 40,
					reached: false,
				},
			],
		});
		renderCards(signedIn());
		const claude = await card("Claude");

		// A scoped window under 75% stays off the line.
		const line = await summary(claude, "5h 12% · Week 3%");
		await userEvent.click(line);

		const sheet = within(await screen.findByRole("dialog", { name: "Claude" }));
		const bar = sheet.getByRole("progressbar", { name: "5-hour" });
		expect(bar).toHaveAttribute("aria-valuenow", "12.7");
		expect(bar).toHaveAttribute("aria-valuemax", "100");
		expect(bar).toHaveAttribute("aria-valuetext", "12% used, resets in 2h 18m");
		expect(sheet.getByText("Resets in 2h 18m")).toBeInTheDocument();
		expect(
			sheet.getByRole("progressbar", { name: "Weekly · Opus" }),
		).toBeInTheDocument();
		expect(sheet.getByText("Updated just now")).toBeInTheDocument();

		await userEvent.click(sheet.getByRole("button", { name: "Refresh" }));
		await vi.waitFor(() =>
			expect(server.actions.cliQuotaRead).toHaveBeenCalledTimes(2),
		);
		expect(server.actions.cliQuotaRead).toHaveBeenLastCalledWith("claude", "");
	});

	it("draws only the windows reported: weekly alone has no 5h", async () => {
		server.setQuota("claude", "", {
			state: "ok",
			windows: [{ duration_mins: WEEK, used_percent: 3, reached: false }],
		});
		renderCards(signedIn());
		const claude = await card("Claude");

		expect(await summary(claude, "Week 3%")).toBeInTheDocument();
		expect(claude.queryByText(/5h/)).not.toBeInTheDocument();
	});

	it("names the reached window and when it resets, in the error colour", async () => {
		server.setQuota("claude", "", {
			state: "ok",
			windows: [
				{ duration_mins: FIVE_HOUR, used_percent: 40, reached: false },
				{
					duration_mins: WEEK,
					used_percent: 100,
					resets_at: inMins(180),
					reached: true,
				},
			],
		});
		renderCards(signedIn());
		const claude = await card("Claude");

		const line = await summary(claude, "Week limit reached · resets in 3h");
		expect(line).toHaveClass("text-th-error");

		await userEvent.click(line);
		const sheet = within(await screen.findByRole("dialog", { name: "Claude" }));
		expect(sheet.getByText("Limit reached · resets in 3h")).toBeInTheDocument();
		expect(sheet.getByRole("progressbar", { name: "Weekly" })).toHaveAttribute(
			"aria-valuetext",
			"100% used, limit reached, resets in 3h",
		);
	});

	it("holds a skeleton until the read lands", async () => {
		let answer: (quota: CliQuota) => void = () => {};
		server.actions.cliQuotaRead.mockImplementationOnce(
			() => new Promise<CliQuota>((resolve) => (answer = resolve)),
		);
		renderCards(signedIn());
		const claude = await card("Claude");

		expect(
			await claude.findByRole("status", { name: "Reading Claude plan usage" }),
		).toBeInTheDocument();
		answer({ state: "not_applicable" });
		expect(await summary(claude, "No plan usage limits")).toBeInTheDocument();
	});

	it.each([
		[{ state: "ok" } as CliQuota, "No usage limits reported"],
		[{ state: "not_applicable" } as CliQuota, "No plan usage limits"],
	])("says when there is nothing to draw (%o)", async (quota, text) => {
		server.setQuota("claude", "", quota);
		renderCards(signedIn());
		expect(await summary(await card("Claude"), text)).toBeInTheDocument();
	});

	it("says a failed read failed, and the detail offers Retry", async () => {
		server.setQuota("claude", "", {
			state: "unavailable",
			error: "get_usage: unknown subtype",
		});
		renderCards(signedIn());
		const claude = await card("Claude");

		await userEvent.click(await summary(claude, "Couldn't read usage limits"));
		const sheet = within(await screen.findByRole("dialog", { name: "Claude" }));
		expect(sheet.getByText("get_usage: unknown subtype")).toBeInTheDocument();

		server.setQuota("claude", "", {
			state: "ok",
			windows: [{ duration_mins: WEEK, used_percent: 5, reached: false }],
		});
		await userEvent.click(sheet.getByRole("button", { name: "Retry" }));
		expect(
			await sheet.findByRole("progressbar", { name: "Weekly" }),
		).toBeInTheDocument();
		expect(await summary(claude, "Week 5%")).toBeInTheDocument();
	});

	it("shows Codex's credits", async () => {
		server.setQuota("codex", "", {
			state: "ok",
			windows: [{ duration_mins: FIVE_HOUR, used_percent: 1, reached: false }],
			credits: { balance: "120", unlimited: false },
		});
		renderCards({ state: "signed_out" }, signedIn());
		await userEvent.click(await summary(await card("Codex"), "5h 1%"));

		const sheet = within(await screen.findByRole("dialog", { name: "Codex" }));
		expect(sheet.getByText("Credits")).toBeInTheDocument();
		expect(sheet.getByText("120")).toBeInTheDocument();
	});

	it("says a workspace stopped the account, and who can lift it", async () => {
		server.setQuota("codex", "", {
			state: "ok",
			windows: [
				{ duration_mins: FIVE_HOUR, used_percent: 31, reached: false },
				{ duration_mins: WEEK, used_percent: 8, reached: false },
			],
			workspace_limit: { kind: "credits", role: "member" },
		});
		renderCards({ state: "signed_out" }, signedIn());
		const codex = await card("Codex");

		const line = await summary(codex, "Workspace out of credits");
		expect(line).toHaveClass("text-th-error");

		await userEvent.click(line);
		const sheet = within(await screen.findByRole("dialog", { name: "Codex" }));
		expect(sheet.getByText("Workspace out of credits")).toHaveClass(
			"text-th-error",
		);
		expect(
			sheet.getByText("Ask your workspace owner to add credits."),
		).toBeInTheDocument();
		// The windows are still drawn as read, none of them reached for it.
		expect(sheet.getByRole("progressbar", { name: "5-hour" })).toHaveAttribute(
			"aria-valuetext",
			"31% used",
		);
		expect(sheet.queryByText(/Limit reached/)).not.toBeInTheDocument();
	});

	it("says nothing of missing windows under a workspace limit", async () => {
		server.setQuota("codex", "", {
			state: "ok",
			workspace_limit: { kind: "usage", role: "owner" },
		});
		renderCards({ state: "signed_out" }, signedIn());
		await userEvent.click(
			await summary(await card("Codex"), "Workspace usage limit reached"),
		);

		const sheet = within(await screen.findByRole("dialog", { name: "Codex" }));
		expect(
			sheet.getByText("Raise the workspace's usage limit to continue."),
		).toBeInTheDocument();
		expect(
			sheet.queryByText("No usage limits reported."),
		).not.toBeInTheDocument();
	});

	it("draws no line for an account that is not signed in", async () => {
		renderCards({ state: "signed_out" });
		const claude = await card("Claude");

		await claude.findByText("Not signed in");
		expect(
			claude.queryByRole("button", { name: /Plan usage details/ }),
		).not.toBeInTheDocument();
		expect(
			claude.queryByRole("status", { name: /plan usage/ }),
		).not.toBeInTheDocument();
		expect(server.actions.cliQuotaRead).not.toHaveBeenCalled();
	});

	// The store keeps what it read through an update; the row hides it.
	it("hides the line while the CLI is being updated", async () => {
		renderCards(signedIn());
		const claude = await card("Claude");
		await summary(claude, "No usage limits reported");

		server.setStatuses([
			{ agent: "claude", state: "updating" },
			{ agent: "codex", state: "signed_out" },
		]);
		document.dispatchEvent(new Event("visibilitychange"));

		expect(
			await claude.findByText("Wait for the update to finish."),
		).toBeInTheDocument();
		expect(
			claude.queryByRole("button", { name: /Plan usage details/ }),
		).not.toBeInTheDocument();
	});
});

describe("plan usage, several accounts", () => {
	const WORK = "p-work";
	const SPARE = "p-spare";

	function status(
		profileId: string,
		rest: Omit<CliAuthStatus, "agent" | "profile_id">,
	): CliAuthStatus {
		return {
			agent: "claude",
			...(profileId ? { profile_id: profileId } : {}),
			...rest,
		};
	}

	it("draws a line under each signed-in account, naming it", async () => {
		server.setOverview(
			makeOverview({
				clis: [
					{
						agent: "claude",
						current_profile_id: WORK,
						profiles: [
							{ id: WORK, name: "Work" },
							{ id: SPARE, name: "Spare" },
						],
					},
					{ agent: "codex", profiles: [] },
				],
			}),
		);
		const work = status(WORK, signedIn("ada@work.example"));
		server.setInspections([
			{ status: work },
			{ status: status("", signedIn()) },
			{ status: status(SPARE, { state: "signed_out" }) },
		]);
		server.setStatuses([work, { agent: "codex", state: "signed_out" }]);
		server.setQuota("claude", WORK, {
			state: "ok",
			windows: [{ duration_mins: WEEK, used_percent: 3, reached: false }],
		});
		server.setQuota("claude", "", {
			state: "ok",
			windows: [{ duration_mins: WEEK, used_percent: 60, reached: false }],
		});
		render(<CliSignInSection />);
		const claude = await card("Claude");

		const line = await claude.findByRole("button", {
			name: "Week 3%, Work plan usage details",
		});
		expect(
			await claude.findByRole("button", {
				name: "Week 60%, Default plan usage details",
			}),
		).toBeInTheDocument();
		expect(
			claude.queryByRole("button", { name: /Spare plan usage/ }),
		).not.toBeInTheDocument();

		await userEvent.click(line);
		const sheet = within(
			await screen.findByRole("dialog", { name: "Claude · Work" }),
		);
		expect(sheet.getByText("3%")).toBeInTheDocument();
	});
});
