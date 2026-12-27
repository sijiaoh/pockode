import { useState } from "react";
import { type HeldAgents, holdAgents, phaseKey } from "../lib/workflowPhase";
import type { WorkflowPhase } from "../types/message";

type HeldByPhase = ReadonlyMap<string, HeldAgents>;

const NONE: HeldByPhase = new Map();

function advance(
	held: HeldByPhase,
	phases: readonly WorkflowPhase[],
): HeldByPhase {
	const next = new Map<string, HeldAgents>();
	for (const phase of phases) {
		const key = phaseKey(phase);
		const agents = holdAgents(held.get(key), phase.agents);
		if (agents) next.set(key, agents);
	}
	const same =
		next.size === held.size &&
		[...next].every(([key, agents]) => held.get(key) === agents);
	return same ? held : next;
}

/**
 * The agents each of `phases` shows in a list of what is running, by
 * `phaseKey`, for as long as the list is open
 * (docs/tool-call-ui.md#the-running-agents-chip). Kept in step during render,
 * as `useAgentsOverview` keeps the subagents, so no frame shows an agent in a
 * place it has lost.
 */
export function useHeldAgents(
	phases: readonly WorkflowPhase[],
	open: boolean,
): HeldByPhase {
	const [held, setHeld] = useState(NONE);
	const next = open ? advance(held, phases) : NONE;
	if (next !== held) setHeld(next);
	return next;
}
