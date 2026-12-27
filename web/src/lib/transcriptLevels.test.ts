import { describe, expect, it } from "vitest";
import type { AssistantMessage, WorkflowPhase } from "../types/message";
import {
	findWorkflowAgent,
	keyedPhase,
	levelPath,
	workflowAgentKey,
} from "./transcriptLevels";

const phase = (launchId: string, index: number): WorkflowPhase => ({
	launchId,
	index,
	workflow: "review",
	agents: [{ index: 3, label: "verify:web", agentId: "a3", state: "done" }],
});
const nested = phase("wf:1", 2);
const own = phase("wf2", 0);

const message: AssistantMessage = {
	id: "m",
	role: "assistant",
	status: "complete",
	createdAt: new Date(0),
	parts: [
		{
			type: "tool_call",
			id: "c1",
			tool: {
				id: "sub",
				name: "Agent",
				input: {},
				status: "running",
				children: [
					{
						type: "tool_call",
						id: "c2",
						tool: {
							id: "wf:1",
							name: "Workflow",
							input: {},
							status: "background",
						},
					},
					{ type: "workflow_phase", id: "c3", phase: nested },
				],
			},
		},
		{ type: "workflow_phase", id: "c4", phase: own },
	],
};

describe("a workflow agent's level", () => {
	it("is found by its key, whatever its launch's id holds", () => {
		const key = workflowAgentKey(nested, nested.agents[0]);
		expect(findWorkflowAgent([message], key)).toEqual({
			phase: nested,
			agent: nested.agents[0],
		});
		expect(findWorkflowAgent([message], "sub")).toBeUndefined();
		expect(keyedPhase("sub")).toBeUndefined();
	});

	it("is under the subagent that launched its workflow, and no level for the workflow", () => {
		const under = workflowAgentKey(nested, nested.agents[0]);
		expect(levelPath([message], under)).toEqual(["sub", under]);
		const top = workflowAgentKey(own, own.agents[0]);
		expect(levelPath([message], top)).toEqual([top]);
	});
});
