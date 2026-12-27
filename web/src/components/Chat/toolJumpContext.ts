import { createContext, useContext, useState } from "react";
import { phaseKey } from "../../lib/workflowPhase";
import type { ContentPart } from "../../types/message";

/** A workflow phase's card, and the agent in it to land on when it is listed. */
export interface PhaseTarget {
	phaseKey: string;
	agent?: number;
}

/**
 * A request to bring one tool row, or one phase's card, into sight. A fresh
 * object per press, so the same call asked for twice is two requests.
 */
export type ToolReveal = { toolUseId: string } | PhaseTarget;

interface ToolJump {
	/** The request the transcript is carrying out, until it has landed. */
	reveal: ToolReveal | null;
	/** Opens what hides the row, then moves the view onto it. Stable. */
	goToCall: (toolUseId: string) => void;
	/** The same for an agent of a workflow, or its phase's card. Stable. */
	goToPhase: (target: PhaseTarget) => void;
}

/**
 * The transcript's jump to a tool row (docs/tool-call-ui.md#from-a-file-to-the-calls-that-changed-it).
 * Beside the view context rather than in it: `TranscriptView` is the shape the
 * clamp in `ui` takes, and a request changing would redraw every block that
 * reads the view.
 *
 * What hides a row is local state — a group's open set, a subagent row and its
 * Process — and a body never opened is not mounted, so the request is carried
 * down and each holder on the path opens itself (`useRevealRequest`); the
 * transcript moves once that commit has landed.
 */
export const ToolJumpContext = createContext<ToolJump | null>(null);

/** Null outside a transcript, where there is nothing to go to. */
export function useGoToCall(): ((toolUseId: string) => void) | null {
	return useContext(ToolJumpContext)?.goToCall ?? null;
}

export function useGoToPhase(): ((target: PhaseTarget) => void) | null {
	return useContext(ToolJumpContext)?.goToPhase ?? null;
}

function isRevealed(reveal: ToolReveal, part: ContentPart): boolean {
	return "toolUseId" in reveal
		? part.type === "tool_call" && part.tool.id === reveal.toolUseId
		: part.type === "workflow_phase" &&
				phaseKey(part.phase) === reveal.phaseKey;
}

/**
 * Calls `onReveal` once per request, during render, so the state it sets —
 * and whatever that mounts, which reads the same request as it does — is in
 * the commit the jump measures. `onReveal` is handed what matches the part asked
 * for, and decides whether it is behind what the caller holds; what it opens
 * stays open, as a tap of the user's would.
 */
export function useRevealRequest(
	onReveal: (isTarget: (part: ContentPart) => boolean) => void,
) {
	const reveal = useContext(ToolJumpContext)?.reveal ?? null;
	const [seen, setSeen] = useState<ToolReveal | null>(null);
	if (reveal && reveal !== seen) {
		setSeen(reveal);
		onReveal((part) => isRevealed(reveal, part));
	}
}
