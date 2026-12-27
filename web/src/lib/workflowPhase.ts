import type { WorkflowAgent, WorkflowPhase } from "../types/message";
import { formatTokens } from "../utils/tokens";
import { toolUsesLabel } from "./toolRun";

/*
 * How a workflow's phases and their agents are read
 * (docs/tool-call-ui.md#a-workflows-agents-the-phase-cards): what a card, and
 * anything naming the same agents elsewhere, says about them.
 */

/** Names one phase of one run. */
export function phaseKey(phase: WorkflowPhase): string {
	return `${phase.launchId}:${phase.index}`;
}

/**
 * Done, failed or cut short. Not an agent that never started: it is one the
 * run never got to, and `ended / known` says how much of the work was done.
 */
export function hasAgentEnded(agent: WorkflowAgent): boolean {
	return (
		agent.state === "done" ||
		agent.state === "failed" ||
		agent.state === "interrupted"
	);
}

/** How many of a phase's agents ended, of those known so far. */
export function phaseProgress(phase: WorkflowPhase): {
	ended: number;
	known: number;
} {
	return {
		ended: phase.agents.filter(hasAgentEnded).length,
		known: phase.agents.length,
	};
}

/**
 * The phase that says how far a run is: the newest one, by its card's place,
 * with an unfinished agent, and between phases the newest one. Undefined before
 * the run's first agent.
 */
export function currentPhase(
	phases: readonly WorkflowPhase[],
): WorkflowPhase | undefined {
	return (
		phases.findLast((phase) =>
			phase.agents.some((agent) => !hasAgentEnded(agent)),
		) ?? phases.at(-1)
	);
}

/**
 * Whether the agent's work can be asked for: it has started, and the id its
 * record goes by was kept. The record may still be gone.
 */
export function hasAgentRecord(agent: WorkflowAgent): boolean {
	return (
		agent.agentId !== undefined &&
		(agent.state === "running" || hasAgentEnded(agent))
	);
}

export const isRunningAgent = (agent: WorkflowAgent) =>
	agent.state === "running";

/** How many entries a phase takes in a list of what is running. */
const PLACES = 5;

/**
 * Which agents of a phase an open list of what is running shows, by `index`
 * and in the order of their places (docs/tool-call-ui.md#the-running-agents-chip).
 */
export interface HeldAgents {
	places: readonly number[];
	/** Those of them no longer running, the first to settle first. */
	settled: readonly number[];
}

/**
 * The places after the phase changed: an agent keeps its own, settled or not,
 * until a newly running one needs it. Hands back `held` when nothing moved.
 * So an agent running without a place means every place is a running one's.
 */
export function holdAgents(
	held: HeldAgents | undefined,
	agents: readonly WorkflowAgent[],
): HeldAgents | undefined {
	const running = agents.filter(isRunningAgent).map((agent) => agent.index);
	if (!held && running.length === 0) return undefined;
	const isRunning = new Set(running);
	const places = [...(held?.places ?? [])];
	const known = held?.settled ?? [];
	const settled = [
		...known.filter((index) => !isRunning.has(index)),
		...places.filter(
			(index) => !isRunning.has(index) && !known.includes(index),
		),
	];
	for (const index of running) {
		if (places.includes(index)) continue;
		if (places.length < PLACES) {
			places.push(index);
			continue;
		}
		const oldest = settled.shift();
		if (oldest === undefined) break;
		places[places.indexOf(oldest)] = index;
	}
	const same = (a: readonly number[], b: readonly number[]) =>
		a.length === b.length && a.every((index, i) => index === b[i]);
	return held && same(held.places, places) && same(held.settled, settled)
		? held
		: { places, settled };
}

/** One entry a phase takes in a list of what is running. */
export type PhaseEntry =
	| {
			type: "workflow_agent";
			/** Its place, which outlives the agent in it. */
			key: string;
			phase: WorkflowPhase;
			agent: WorkflowAgent;
	  }
	/** The running agents that have no place. */
	| { type: "more_running"; key: string; phase: WorkflowPhase; count: number };

export function phaseEntries(
	phase: WorkflowPhase,
	held: HeldAgents | undefined,
): PhaseEntry[] {
	if (!held) return [];
	const key = phaseKey(phase);
	const byPlace = held.places.flatMap((index, place): PhaseEntry[] => {
		const agent = phase.agents.find((candidate) => candidate.index === index);
		return agent
			? [{ type: "workflow_agent", key: `${key}:${place}`, phase, agent }]
			: [];
	});
	const count = phase.agents.filter(
		(agent) => isRunningAgent(agent) && !held.places.includes(agent.index),
	).length;
	return count > 0
		? [...byPlace, { type: "more_running", key: `${key}:more`, phase, count }]
		: byPlace;
}

const byIndex = (a: WorkflowAgent, b: WorkflowAgent) => a.index - b.index;

/**
 * The agents a folded card lists, in index order: all of them up to one past
 * `limit`, since the line counting the rest would take that one's place, and
 * otherwise `limit`, by what a reader has to see first. A function of the
 * agents alone, so every device and every reload lists the same ones.
 */
export function listedAgents(
	agents: WorkflowAgent[],
	limit: number,
): WorkflowAgent[] {
	if (agents.length <= limit + 1) return agents;
	const inState = (...states: WorkflowAgent["state"][]) =>
		agents.filter((agent) => states.includes(agent.state));
	const running = inState("running");
	// Failures come first, but never take every row from what is moving.
	const kept = Math.min(running.length, limit > 5 ? 3 : 2);
	return [
		...inState("failed").slice(0, limit - kept),
		...running,
		...inState("interrupted"),
		...inState("done").reverse(),
		...inState("queued", "not_started", undefined),
	]
		.slice(0, limit)
		.sort(byIndex);
}

/** One part of what a card says of the agents it does not list. */
export interface AgentCount {
	text: string;
	failed: boolean;
}

const COUNTED = [
	["failed", "failed"],
	["running", "running"],
	["interrupted", "stopped"],
	["done", "done"],
	["queued", "queued"],
	["not_started", "not started"],
] as const;

/**
 * The non-zero counts by state, what matters most first. An agent whose
 * progress has not arrived is in none: nothing is known of it but its name.
 */
export function agentCounts(agents: WorkflowAgent[]): AgentCount[] {
	return COUNTED.flatMap(([state, word]) => {
		const count = agents.filter((agent) => agent.state === state).length;
		return count > 0
			? [{ text: `${count} ${word}`, failed: state === "failed" }]
			: [];
	});
}

const RUN_ENDED = {
	stopped: "Stopped with the workflow",
	failed: "Stopped when the workflow failed",
	completed: "Stopped when the workflow finished",
	process_ended: "Stopped when the CLI process ended",
} as const;

/** An agent's second line. */
export interface AgentLine {
	/** What always stays whole: the attempt and the count of calls. */
	lead: string[];
	/** The rest, which is what gets cut. */
	tail?: string;
	/** The call being made now, in place of `tail`. */
	tool?: { name: string; summary?: string };
}

export function agentLine(agent: WorkflowAgent): AgentLine {
	const attempt = agent.attempt ? [`Attempt ${agent.attempt}`] : [];
	// A count of zero says nothing about an agent that is over.
	const calls = agent.toolUses ? [toolUsesLabel(agent.toolUses)] : [];
	const lead = [...attempt, ...calls];
	switch (agent.state) {
		case undefined:
			return { lead: attempt, tail: "No progress received yet" };
		case "queued":
			return { lead: attempt, tail: "Queued" };
		case "not_started":
			return { lead: attempt, tail: "Not started" };
		case "running":
			return {
				lead: calls.length > 0 ? lead : [...attempt, "No tool uses yet"],
				...(agent.toolName
					? { tool: { name: agent.toolName, summary: agent.toolSummary } }
					: {}),
			};
		case "failed":
			return { lead, tail: agent.error?.split("\n", 1)[0] ?? "Failed" };
		case "interrupted":
			return {
				lead,
				tail:
					(agent.endedWithRun && RUN_ENDED[agent.endedWithRun]) ??
					"Interrupted",
			};
		case "done": {
			if (agent.cached) {
				return { lead: attempt, tail: "Reused from an earlier run" };
			}
			const tokens = agent.totalTokens
				? `${formatTokens(agent.totalTokens)} tokens`
				: undefined;
			return {
				lead,
				tail: tokens ?? (calls.length > 0 ? undefined : "Done"),
			};
		}
		default:
			// A state only a newer server knows.
			return { lead, tail: agent.state };
	}
}
