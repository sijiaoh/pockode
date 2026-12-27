import { useSyncExternalStore } from "react";

function subscribe(onChange: () => void): () => void {
	document.addEventListener("visibilitychange", onChange);
	return () => document.removeEventListener("visibilitychange", onChange);
}

/** Whether the page is on screen, rather than in a tab or an app behind another. */
export function usePageVisible(): boolean {
	return useSyncExternalStore(
		subscribe,
		() => document.visibilityState === "visible",
	);
}
