import { createContext, type MouseEvent, useContext, useRef } from "react";
import { keyedPhase, type PhaseAgent } from "../../lib/transcriptLevels";
import { hasAgentRecord } from "../../lib/workflowPhase";
import type { WorkflowAgent } from "../../types/message";

/**
 * Opens an agent's work as a transcript of its own, over the chat's
 * (docs/subagent-transcript-ui.md). `levelId` is a subagent's `tool_use_id` or
 * a workflow agent's key (`lib/transcriptLevels`); `opener` is what was
 * pressed, for focus to come back to.
 */
export type OpenSubagentTranscript = (
	levelId: string,
	opener: HTMLElement,
) => void;

/**
 * A context because the ⤢ is in a row inside a memoized bubble, and the layer
 * is the chat's. Null where there is no layer to open: outside a chat, where a
 * Process heading offers no ⤢.
 */
export const SubagentTranscriptContext =
	createContext<OpenSubagentTranscript | null>(null);

export function useOpenSubagentTranscript(): OpenSubagentTranscript | null {
	return useContext(SubagentTranscriptContext);
}

/**
 * Whether the records of this chat's workflow agents can be asked for. Not in
 * a view of another worktree's session: they are read through the worktree the
 * client is on.
 */
export const WorkflowRecordsContext = createContext(false);

/** Opens a workflow agent's transcript; null where its row opens nothing. */
export function useOpenWorkflowAgent(
	agent: WorkflowAgent | undefined,
): OpenSubagentTranscript | null {
	const open = useOpenSubagentTranscript();
	const readable = useContext(WorkflowRecordsContext);
	return readable && agent && hasAgentRecord(agent) ? open : null;
}

/**
 * The press on a list entry whose place can pass to another agent: it is for
 * the agent that was there as it went down
 * (docs/tool-call-ui.md#the-running-agents-chip).
 */
export function usePressedAgent(
	current: PhaseAgent | undefined,
	onPress: (pressed: PhaseAgent | undefined, button: HTMLElement) => void,
) {
	const pressedRef = useRef<PhaseAgent | undefined>(undefined);
	const onPointerDown = () => {
		pressedRef.current = current;
	};
	const onClick = (event: MouseEvent<HTMLButtonElement>) => {
		// A click of the keyboard's has no `detail` and followed no press.
		const pressed = event.detail > 0 ? pressedRef.current : undefined;
		pressedRef.current = undefined;
		onPress(pressed ?? current, event.currentTarget);
	};
	return { onPointerDown, onClick };
}

/**
 * Marks an opener with the level it opens — a ⤢, an agents-list entry, a strip
 * task — so focus coming back can find what now stands for that agent when the
 * opener itself is gone: its bubble was redrawn under the layer, or its list
 * closed meanwhile.
 */
export const SUBAGENT_OPENER_ATTR = "data-subagent-opener";

function shown(el: HTMLElement): boolean {
	return el.closest("[hidden]") === null;
}

/**
 * Where focus goes back to from level `levelId`: `opener` itself, unless its
 * place has passed to another agent; or, when it has gone, the opener in
 * `within` now standing for the same agent; or, when that one is in a body that
 * is closed — and an opener from outside the row, such as an agents-list entry,
 * never needed it open — the run's row, or a workflow agent's card.
 */
export function openerOrSuccessor(
	opener: HTMLElement,
	levelId: string,
	within: ParentNode | null | undefined,
): HTMLElement | undefined {
	const standsFor = opener.getAttribute(SUBAGENT_OPENER_ATTR);
	if (opener.isConnected && (standsFor === null || standsFor === levelId)) {
		return opener;
	}
	if (!within) return undefined;
	const find = (selector: string, matches: (el: HTMLElement) => boolean) =>
		Array.from(within.querySelectorAll<HTMLElement>(selector)).find(
			(el) => matches(el) && shown(el),
		);
	const successor = find(
		`[${SUBAGENT_OPENER_ATTR}]`,
		(el) => el.getAttribute(SUBAGENT_OPENER_ATTR) === levelId,
	);
	if (successor) return successor;
	const phase = keyedPhase(levelId);
	if (phase !== undefined) {
		return find(
			"[data-workflow-phase]",
			(el) => el.dataset.workflowPhase === phase,
		);
	}
	return (
		find(
			"[data-tool-use-id]",
			(el) => el.dataset.toolUseId === levelId,
		)?.querySelector<HTMLElement>("button") ?? undefined
	);
}
