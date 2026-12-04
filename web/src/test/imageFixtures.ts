import { vi } from "vitest";

/**
 * Replaces the suite's inert `IntersectionObserver` with one that reports
 * everything it is given as on screen. The global stub never reports anything,
 * so an image gated on visibility would never be read.
 */
export function reportEverythingInView(): void {
	globalThis.IntersectionObserver = class {
		callback: IntersectionObserverCallback;
		constructor(callback: IntersectionObserverCallback) {
			this.callback = callback;
		}
		observe(target: Element) {
			this.callback(
				[{ isIntersecting: true, target } as IntersectionObserverEntry],
				this as unknown as IntersectionObserver,
			);
		}
		unobserve() {}
		disconnect() {}
	} as unknown as typeof globalThis.IntersectionObserver;
}

/**
 * `fetch`, answering every request with a few bytes — what a probe of an
 * image that failed to load hears from a URL that is served.
 */
export function stubImageFetch() {
	const fetchMock = vi.fn(async () => new Response("bytes"));
	vi.stubGlobal("fetch", fetchMock);
	return fetchMock;
}
