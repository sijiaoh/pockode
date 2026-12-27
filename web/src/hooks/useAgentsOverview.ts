import { useMemo, useRef, useState } from "react";
import { liveResumes, resumedRun } from "../lib/subagentRun";
import type {
	AgentEntry,
	AgentPart,
	AgentsOverview,
	NamedAgent,
} from "../lib/turnOverview";
import { liveIds, topLevelAgentParts } from "../lib/turnOverview";
import { isRunningAgent, phaseEntries, phaseKey } from "../lib/workflowPhase";
import type { Message, ToolRun } from "../types/message";
import { useHeldAgents } from "./useHeldAgents";

/**
 * What the agents chip and the panel's agents section draw from
 * (docs/turn-progress-ui.md#43-the-agents). Held here, beside the
 * transcript, because the line moves between bubbles and slots, which remounts
 * it.
 *
 * While the panel is open (`expanded`, the panel's one flag) it keeps the runs
 * it lists whatever their status since, so an entry that settles stays where
 * it is under a finger. A workflow's phase takes a few places instead, which
 * its agents give up to one another (`useHeldAgents`).
 */
export function useAgentsOverview(
	messages: Message[],
	expanded: boolean,
): AgentsOverview {
	// Each run as its row draws it: a resumed subagent is running again, on the
	// call that resumed it (`resumedRun`), so it counts and is named as live.
	//
	// Kept while every part and every resume is the same object: the reducer
	// leaves a part it did not touch as it was, so a record that changes no agent
	// hands back the same overview, and the tail context it goes into stays put
	// on every streamed record.
	const sourceRef = useRef<{ part: AgentPart; resume?: ToolRun }[]>([]);
	const partsRef = useRef<AgentPart[]>([]);
	const parts = useMemo(() => {
		const resumes = liveResumes(messages);
		const next = topLevelAgentParts(messages).map((part) => ({
			part,
			resume: part.type === "tool_call" ? resumes.get(part.tool.id) : undefined,
		}));
		const prev = sourceRef.current;
		if (
			next.length === prev.length &&
			next.every(
				(entry, index) =>
					entry.part === prev[index].part &&
					entry.resume === prev[index].resume,
			)
		) {
			return partsRef.current;
		}
		sourceRef.current = next;
		partsRef.current = next.map(({ part, resume }) =>
			part.type === "tool_call"
				? { ...part, tool: resumedRun(part.tool, resume) }
				: part,
		);
		return partsRef.current;
	}, [messages]);
	const live = useMemo(
		() =>
			liveIds(
				parts.flatMap((part) => (part.type === "tool_call" ? [part.tool] : [])),
			),
		[parts],
	);
	const phases = useMemo(
		() =>
			parts.flatMap((part) =>
				part.type === "workflow_phase" ? [part.phase] : [],
			),
		[parts],
	);
	const heldAgents = useHeldAgents(phases, expanded);
	// Null while the panel is closed. Kept in step during render, not in an
	// effect after it, so no frame paints the panel open over the wrong list:
	// opening takes the live runs, an agent started while it is open joins and
	// then stays too, and closing lets them all go.
	const [held, setHeld] = useState<ReadonlySet<string> | null>(null);
	if (!expanded) {
		if (held) setHeld(null);
	} else if (!held) {
		setHeld(new Set(live));
	} else if (!live.every((id) => held.has(id))) {
		setHeld(new Set([...held, ...live]));
	}

	return useMemo(() => {
		const liveSet = new Set(live);
		let liveCount = 0;
		let named: NamedAgent | undefined;
		const entries: AgentEntry[] = [];
		for (const part of parts) {
			if (part.type === "workflow_phase") {
				const { phase } = part;
				const running = phase.agents.filter(isRunningAgent);
				liveCount += running.length;
				const agent = running.at(-1);
				if (agent) named = { type: "workflow_agent", phase, agent };
				entries.push(...phaseEntries(phase, heldAgents.get(phaseKey(phase))));
				continue;
			}
			const run = part.tool;
			const isLive = liveSet.has(run.id);
			if (isLive) {
				liveCount += 1;
				named = { type: "subagent", run };
			}
			if (expanded && (isLive || held?.has(run.id))) {
				entries.push({ type: "subagent", run });
			}
		}
		return { liveCount, named, entries };
	}, [parts, live, held, heldAgents, expanded]);
}
