import { type KeyboardEvent, useCallback, useRef } from "react";
import getCaretCoordinates from "textarea-caret";
import type { HistoryStore } from "../lib/inputHistory";
import { isMac } from "../utils/platform";

const MAX_HISTORY = 100;

/**
 * Stepping through one input's sent history, kept in `store` (newest first, at
 * most `MAX_HISTORY`, the newest never repeated). The first step back sets the
 * field's text aside as the draft, and stepping past the newest returns it;
 * `resetNavigation` starts again from the draft — after a send, or when the
 * draft it set aside no longer belongs to what is on screen.
 */
export function useInputHistory(store: HistoryStore) {
	// -1 means we're at draft (current input), 0 is most recent history
	const indexRef = useRef(-1);
	const draftRef = useRef("");
	// Read from the store each time rather than cached here: a store can be
	// shared by several inputs (every Shell's box), and each must see what
	// another sent.
	const getHistory = useCallback(() => store.load(), [store]);

	const saveToHistory = useCallback(
		(content: string) => {
			const trimmed = content.trim();
			if (!trimmed) return;

			const history = getHistory();
			if (history.length > 0 && history[0] === trimmed) return;

			store.save([trimmed, ...history].slice(0, MAX_HISTORY));
		},
		[getHistory, store],
	);

	const resetNavigation = useCallback(() => {
		indexRef.current = -1;
		draftRef.current = "";
	}, []);

	const getPrevious = useCallback(
		(currentInput: string): string | null => {
			const history = getHistory();
			if (history.length === 0) return null;

			if (indexRef.current === -1) {
				draftRef.current = currentInput;
			}

			const nextIndex = indexRef.current + 1;
			if (nextIndex >= history.length) return null;

			indexRef.current = nextIndex;
			return history[nextIndex];
		},
		[getHistory],
	);

	const getNext = useCallback((): string | null => {
		if (indexRef.current < 0) return null;

		const nextIndex = indexRef.current - 1;
		indexRef.current = nextIndex;

		if (nextIndex === -1) {
			return draftRef.current;
		}

		const history = getHistory();
		return history[nextIndex] ?? null;
	}, [getHistory]);

	return {
		saveToHistory,
		getPrevious,
		getNext,
		resetNavigation,
	};
}

interface HistoryKeysOptions {
	history: Pick<ReturnType<typeof useInputHistory>, "getPrevious" | "getNext">;
	/** The field's text as it is now, set aside as the draft on the first step back. */
	read: () => string;
	/** Puts a history entry (or the draft, stepping past the newest) in the field. */
	write: (text: string) => void;
}

/**
 * The keys that step through a history: ArrowUp / ArrowDown (and Ctrl+P / N
 * on a Mac), but only when the caret is already on the field's first or last
 * visual line — the key is let move the caret first, and keyup reads whether
 * it could. A field that has keys of its own for the arrows (a menu, a palette)
 * claims them before calling `onKeyDown`.
 */
export function useHistoryKeys({ history, read, write }: HistoryKeysOptions) {
	const pendingRef = useRef<{
		direction: "up" | "down";
		key: string;
		caretYBefore: number;
	} | null>(null);
	const { getPrevious, getNext } = history;

	const onKeyDown = useCallback((e: KeyboardEvent<HTMLTextAreaElement>) => {
		const ctrlNav = e.ctrlKey && isMac;
		const isUp = e.key === "ArrowUp" || (ctrlNav && e.key === "p");
		const isDown = e.key === "ArrowDown" || (ctrlNav && e.key === "n");
		if (!isUp && !isDown) return;
		const textarea = e.currentTarget;
		pendingRef.current = {
			direction: isUp ? "up" : "down",
			key: e.key,
			caretYBefore: getCaretCoordinates(textarea, textarea.selectionStart).top,
		};
	}, []);

	const onKeyUp = useCallback(
		(e: KeyboardEvent<HTMLTextAreaElement>) => {
			const pending = pendingRef.current;
			// Only the release of the key that started it.
			if (!pending || e.key !== pending.key) return;
			pendingRef.current = null;

			const textarea = e.currentTarget;
			const caretYAfter = getCaretCoordinates(
				textarea,
				textarea.selectionStart,
			).top;
			// The caret moved a line: the key was the field's, not the history's.
			if (caretYAfter !== pending.caretYBefore) return;

			const text = pending.direction === "up" ? getPrevious(read()) : getNext();
			if (text === null) return;
			write(text);
			requestAnimationFrame(() => {
				const len = textarea.value.length;
				textarea.setSelectionRange(len, len);
			});
		},
		[getPrevious, getNext, read, write],
	);

	return { onKeyDown, onKeyUp };
}
