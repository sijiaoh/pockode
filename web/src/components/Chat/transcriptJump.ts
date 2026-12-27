import { useCallback, useEffect, useRef } from "react";
import type { ToolReveal } from "./toolJumpContext";

const HIGHLIGHT_DURATION_MS = 1500;
const HIGHLIGHT_CLASS = "jump-highlight";

const SELECTORS = {
	permissionRequestId: "[data-permission-request-id]",
	toolUseId: "[data-tool-use-id]",
	workflowPhase: "[data-workflow-phase]",
} as const;

/**
 * The element marked with this id under `root`, laid out rather than merely
 * mounted: a row folded into a group is only `hidden`, and measures as sitting
 * at the very top. An attribute lookup rather than a `[data-...="id"]`
 * selector, so ids never need CSS escaping.
 */
export function findShown(
	root: HTMLElement,
	attribute: keyof typeof SELECTORS,
	id: string,
): HTMLElement | null {
	for (const el of root.querySelectorAll<HTMLElement>(SELECTORS[attribute])) {
		if (el.dataset[attribute] === id && !el.closest("[hidden]")) return el;
	}
	return null;
}

/**
 * What a reveal request lands on: the call's row, or for a workflow's agent its
 * own row while its card lists it and the card otherwise.
 */
export function findRevealed(
	root: HTMLElement,
	reveal: ToolReveal,
): HTMLElement | null {
	if ("toolUseId" in reveal) {
		return findShown(root, "toolUseId", reveal.toolUseId);
	}
	const card = findShown(root, "workflowPhase", reveal.phaseKey);
	return (
		card?.querySelector<HTMLElement>(
			`[data-workflow-agent="${reveal.agent}"]`,
		) ?? card
	);
}

/**
 * What landing on a card or a row does in a transcript: `moveTo` puts it in
 * view by the transcript's own rules, then it is ringed for a moment and takes
 * focus: its first button, or itself where it is marked to.
 */
export function useLanding(
	moveTo: (target: HTMLElement) => void,
): (target: HTMLElement) => void {
	const highlightRef = useRef<{
		card: HTMLElement;
		timer: ReturnType<typeof setTimeout>;
	} | null>(null);

	// Both the class and its removal timer have to go together: dropping only the
	// timer would strand the ring on that card for good.
	const clearHighlight = useCallback(() => {
		const current = highlightRef.current;
		if (!current) return;
		clearTimeout(current.timer);
		current.card.classList.remove(HIGHLIGHT_CLASS);
		highlightRef.current = null;
	}, []);

	useEffect(() => clearHighlight, [clearHighlight]);

	return useCallback(
		(target: HTMLElement) => {
			moveTo(target);

			clearHighlight();
			target.classList.add(HIGHLIGHT_CLASS);
			highlightRef.current = {
				card: target,
				timer: setTimeout(() => {
					target.classList.remove(HIGHLIGHT_CLASS);
					highlightRef.current = null;
				}, HIGHLIGHT_DURATION_MS),
			};

			// preventScroll: the browser's own focus scroll would move the view off
			// the position the move just took it to.
			//
			// The first button is the row that opens the target — a permission
			// card's is as close as it has to a header. Without moving the focus,
			// the jump is one a keyboard user cannot perceive — and a focus into an
			// `inert` subtree is dropped without a word, so a caller jumping out
			// from under something that covers the transcript has to let the cover
			// go first (`ChatPanel.handleJumpToRequest`).
			//
			// A workflow's card and its agents' rows open nothing, so they are
			// focusable themselves; a button inside one is some other control.
			const focusable = target.hasAttribute("tabindex")
				? target
				: target.querySelector<HTMLElement>("button");
			focusable?.focus({ preventScroll: true });
		},
		[clearHighlight, moveTo],
	);
}
