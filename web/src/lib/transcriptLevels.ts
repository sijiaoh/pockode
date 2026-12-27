import type { Message, WorkflowAgent, WorkflowPhase } from "../types/message";
import { subagentPath } from "./subagentRun";
import { phasesByLaunch } from "./turnOverview";
import { phaseKey } from "./workflowPhase";

/*
 * What a level of the transcript layer is named by: a subagent by its call's
 * `tool_use_id`, a workflow's agent, which has no call of its own, by a key
 * made here (docs/tool-call-ui.md#a-workflow-agents-transcript).
 */

const AGENT_KEY = /^workflow_agent:(.*:\d+):(\d+)$/;

/** Names one agent of a workflow run, through every retry. */
export function workflowAgentKey(
	phase: WorkflowPhase,
	agent: WorkflowAgent,
): string {
	return `workflow_agent:${phaseKey(phase)}:${agent.index}`;
}

/** The phase card an agent's key says it is in; undefined for a subagent's id. */
export function keyedPhase(levelId: string): string | undefined {
	return AGENT_KEY.exec(levelId)?.[1];
}

export interface PhaseAgent {
	phase: WorkflowPhase;
	agent: WorkflowAgent;
}

/** The loaded agent `levelId` names. */
export function findWorkflowAgent(
	messages: Message[],
	levelId: string,
): PhaseAgent | undefined {
	const match = AGENT_KEY.exec(levelId);
	if (!match) return undefined;
	const [, key, index] = match;
	const launchId = key.slice(0, key.lastIndexOf(":"));
	const phase = phasesByLaunch(messages)
		.get(launchId)
		?.find((candidate) => phaseKey(candidate) === key);
	const agent = phase?.agents.find(
		(candidate) => candidate.index === Number(index),
	);
	return phase && agent ? { phase, agent } : undefined;
}

/**
 * The levels from the chat down to `levelId`, outermost first. A workflow is no
 * level: its agents are under the subagent that launched it, if one did.
 */
export function levelPath(messages: Message[], levelId: string): string[] {
	const key = keyedPhase(levelId);
	if (key === undefined) return subagentPath(messages, levelId);
	const launchId = key.slice(0, key.lastIndexOf(":"));
	return [...subagentPath(messages, launchId).slice(0, -1), levelId];
}
