import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { WorkflowAgent, WorkflowPhase } from "../../types/message";
import { WorkflowPhaseCard } from "./WorkflowPhaseCard";

function phase(
	agents: WorkflowAgent[],
	fields: Partial<WorkflowPhase> = {},
): WorkflowPhase {
	return {
		launchId: "wf",
		index: 1,
		title: "Verify",
		workflow: "review-changes",
		agents,
		...fields,
	};
}

const done = (count: number): WorkflowAgent[] =>
	Array.from({ length: count }, (_, i) => ({
		index: i + 1,
		label: `agent-${i + 1}`,
		state: "done",
	}));

const rows = () => screen.getAllByRole("listitem");

describe("WorkflowPhaseCard", () => {
	it("lists a phase's agents under its name, its workflow's and how many ended", () => {
		render(
			<WorkflowPhaseCard
				phase={phase([
					{ index: 1, label: "verify:api", state: "done", durationMs: 122_000 },
					{ index: 2, label: "verify:web", state: "running", toolUses: 5 },
					{ index: 3, label: "verify:docs", state: "not_started" },
				])}
			/>,
		);
		const card = screen.getByRole("group", {
			name: "Verify, review-changes workflow",
		});
		expect(within(card).getByText("1 of 3 agents ended")).toBeInTheDocument();
		expect(rows()).toHaveLength(3);
		expect(rows()[0]).toHaveTextContent("Subagent verify:api2m 2sDone");
		expect(
			within(rows()[1]).getByRole("img", { name: "running" }),
		).toBeInTheDocument();
		// Nothing here opens, and nothing is announced as it changes.
		expect(within(card).queryByRole("button")).toBeNull();
		expect(within(card).queryByRole("status")).toBeNull();
	});

	it("is one row saying where it belongs until a second agent appears", () => {
		const first: WorkflowAgent = { index: 1, label: "scan", state: "running" };
		const { rerender } = render(<WorkflowPhaseCard phase={phase([first])} />);
		const row = rows()[0];
		expect(row).toHaveTextContent("Verify · review-changes");
		expect(screen.queryByText("0 of 1 agents ended")).toBeNull();

		rerender(
			<WorkflowPhaseCard
				phase={phase([first, { index: 2, label: "more", state: "queued" }])}
			/>,
		);
		expect(screen.getByText("0 of 2 agents ended")).toBeInTheDocument();
		expect(rows()[0]).toBe(row);
		expect(row).not.toHaveTextContent("Verify · review-changes");
	});

	it("names a workflow without phases once", () => {
		render(
			<WorkflowPhaseCard
				phase={phase(done(2), { index: 0, title: undefined })}
			/>,
		);
		expect(
			screen.getByRole("group", { name: "review-changes workflow" }),
		).toBeInTheDocument();
		expect(screen.getAllByText("review-changes")).toHaveLength(1);
	});

	it("counts what it does not list, and lists it fifty at a time", async () => {
		const user = userEvent.setup();
		const agents: WorkflowAgent[] = [
			...done(58),
			{ index: 59, label: "bad", state: "failed", error: "boom" },
			{ index: 60, label: "busy", state: "running" },
		];
		render(<WorkflowPhaseCard phase={phase(agents)} />);
		const folded = rows().length;
		expect(rows().at(-1)).toHaveTextContent("busy");
		const rest = 60 - folded;
		await user.click(
			screen.getByRole("button", {
				name: `Show ${rest} more agents: ${rest} done`,
			}),
		);
		expect(rows()).toHaveLength(50);
		await user.click(screen.getByText("Show 10 more"));
		expect(rows()).toHaveLength(60);
		expect(screen.queryByText(/^Show \d+ more$/)).toBeNull();
		await user.click(screen.getByText("Show fewer"));
		expect(rows()).toHaveLength(folded);
	});
});
