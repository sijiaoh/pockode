/**
 * Where one input's sent history lives, newest first. Each input that keeps a
 * history has its own, so what is sent in one is never offered in another.
 */
export interface HistoryStore {
	load: () => string[];
	save: (history: string[]) => void;
}

/** A history kept across reloads, under `key`. */
export function localStorageHistory(key: string): HistoryStore {
	return {
		load: () => {
			try {
				const raw = localStorage.getItem(key);
				if (!raw) return [];
				const parsed = JSON.parse(raw);
				if (!Array.isArray(parsed)) return [];
				return parsed.filter((item) => typeof item === "string");
			} catch {
				return [];
			}
		},
		save: (history) => {
			try {
				localStorage.setItem(key, JSON.stringify(history));
			} catch {
				/* ignored */
			}
		},
	};
}

/**
 * A history kept only while the app runs, for an input whose text may be a
 * secret that must not reach `localStorage`. `clear` is for test resets.
 */
export function memoryHistory(): HistoryStore & { clear: () => void } {
	let kept: string[] = [];
	return {
		load: () => kept,
		save: (history) => {
			kept = history;
		},
		clear: () => {
			kept = [];
		},
	};
}

/** The chat composer's. */
export const chatInputHistory = localStorageHistory("input_history");
