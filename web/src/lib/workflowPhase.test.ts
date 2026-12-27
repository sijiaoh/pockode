import { describe, expect, it } from "vitest";
import type { WorkflowAgent, WorkflowPhase } from "../types/message";
import {
	agentCounts,
	agentLine,
	currentPhase,
	holdAgents,
	listedAgents,
	phaseEntries,
} from "./workflowPhase";

/** Agents numbered from 1, in the states given. */
function agents(...states: WorkflowAgent["state"][]): WorkflowAgent[] {
	return states.map((state, i) => ({
		index: i + 1,
		label: `a${i + 1}`,
		state,
	}));
}

const many = (state: WorkflowAgent["state"], count: number) =>
	Array.from({ length: count }, () => state);

const indexes = (list: WorkflowAgent[]) => list.map((agent) => agent.index);

describe("listedAgents", () => {
	it("lists one past the limit rather than a line counting one", () => {
		expect(listedAgents(agents(...many("done", 6)), 5)).toHaveLength(6);
		expect(listedAgents(agents(...many("done", 7)), 5)).toHaveLength(5);
	});

	it("puts failures first but leaves two places of five to running agents", () => {
		const phase = agents(
			...many("done", 3),
			...many("failed", 6),
			...many("running", 3),
		);
		expect(indexes(listedAgents(phase, 5))).toEqual([4, 5, 6, 10, 11]);
		expect(indexes(listedAgents(phase, 8))).toEqual([
			4, 5, 6, 7, 8, 10, 11, 12,
		]);
	});

	it("gives failures the places no running agent needs", () => {
		const phase = agents(...many("failed", 7), "running");
		expect(indexes(listedAgents(phase, 5))).toEqual([1, 2, 3, 4, 8]);
	});

	it("fills up with the cut short, the latest done, then the queued", () => {
		expect(
			indexes(
				listedAgents(
					agents("done", "done", "done", "interrupted", ...many("queued", 4)),
					5,
				),
			),
		).toEqual([1, 2, 3, 4, 5]);
		expect(
			indexes(listedAgents(agents("running", ...many("done", 9)), 5)),
		).toEqual([1, 7, 8, 9, 10]);
	});
});

it("counts agents by state, failures first, and none it knows nothing of", () => {
	const phase = agents(
		"done",
		"queued",
		"failed",
		"running",
		"done",
		undefined,
	);
	expect(agentCounts(phase).map((count) => count.text)).toEqual([
		"1 failed",
		"1 running",
		"2 done",
		"1 queued",
	]);
});

describe("agentLine", () => {
	const words = (fields: Partial<WorkflowAgent>) => {
		const { lead, tail, tool } = agentLine({ index: 1, label: "a", ...fields });
		return [...lead, tail, tool && `${tool.name} ${tool.summary}`]
			.filter(Boolean)
			.join(" · ");
	};

	it.each<[string, Partial<WorkflowAgent>]>([
		["No progress received yet", {}],
		["Queued", { state: "queued" }],
		["No tool uses yet", { state: "running" }],
		["5 tool uses", { state: "running", toolUses: 5 }],
		[
			"5 tool uses · Bash go test",
			{
				state: "running",
				toolUses: 5,
				toolName: "Bash",
				toolSummary: "go test",
			},
		],
		[
			"12 tool uses · 45.6K tokens",
			{ state: "done", toolUses: 12, totalTokens: 45_600 },
		],
		["45.6K tokens", { state: "done", toolUses: 0, totalTokens: 45_600 }],
		["1 tool use", { state: "done", toolUses: 1 }],
		["Done", { state: "done" }],
		["Reused from an earlier run", { state: "done", cached: true }],
		[
			"4 tool uses · boom",
			{ state: "failed", toolUses: 4, error: "boom\nat line 2" },
		],
		["Attempt 2 · 1 tool use", { state: "running", attempt: 2, toolUses: 1 }],
		[
			"3 tool uses · Stopped with the workflow",
			{ state: "interrupted", toolUses: 3, endedWithRun: "stopped" },
		],
		[
			"Stopped when the workflow failed",
			{ state: "interrupted", endedWithRun: "failed" },
		],
		[
			"Stopped when the workflow finished",
			{ state: "interrupted", endedWithRun: "completed" },
		],
		[
			"Stopped when the CLI process ended",
			{ state: "interrupted", endedWithRun: "process_ended" },
		],
		["3 tool uses · Interrupted", { state: "interrupted", toolUses: 3 }],
		["Not started", { state: "not_started" }],
	])("reads %s", (line, fields) => {
		expect(words(fields)).toBe(line);
	});
});

const phaseOf = (index: number, list: WorkflowAgent[]): WorkflowPhase => ({
	launchId: "wf",
	index,
	workflow: "review",
	agents: list,
});

describe("currentPhase", () => {
	it("is the newest one with an unfinished agent, and otherwise the newest", () => {
		const over = phaseOf(1, agents("done", "failed"));
		const open = phaseOf(2, agents("done", "queued"));
		const newest = phaseOf(3, agents("done"));
		expect(currentPhase([over, open, newest])).toBe(open);
		expect(currentPhase([over, newest])).toBe(newest);
		expect(currentPhase([])).toBeUndefined();
	});
});

describe("holdAgents", () => {
	it("holds nothing for a phase nothing runs in", () => {
		expect(
			holdAgents(undefined, agents("queued", "done", undefined)),
		).toBeUndefined();
	});

	it("takes five running agents and counts the others", () => {
		const phase = phaseOf(1, agents("queued", ...many("running", 7)));
		const held = holdAgents(undefined, phase.agents);
		expect(held?.places).toEqual([2, 3, 4, 5, 6]);
		expect(phaseEntries(phase, held).at(-1)).toMatchObject({
			type: "more_running",
			count: 2,
		});
	});

	it("keeps a settled agent until a newly running one needs its place, the first settled going first", () => {
		const start = holdAgents(undefined, agents(...many("running", 5)));
		const one = holdAgents(
			start,
			agents("running", "running", "running", "done", "running"),
		);
		expect(one?.places).toEqual([1, 2, 3, 4, 5]);
		const two = holdAgents(
			one,
			agents("running", "failed", "running", "done", "running"),
		);
		expect(two?.settled).toEqual([4, 2]);
		const three = holdAgents(
			two,
			agents("running", "failed", "running", "done", "running", "running"),
		);
		expect(three).toEqual({ places: [1, 2, 3, 6, 5], settled: [2] });
	});

	it("keeps the place of an agent that runs again, and is the same when nothing moved", () => {
		const start = holdAgents(undefined, agents("running", "running"));
		const done = holdAgents(start, agents("done", "running"));
		expect(holdAgents(done, agents("done", "running"))).toBe(done);
		expect(holdAgents(done, agents("running", "running"))).toEqual(start);
	});
});
