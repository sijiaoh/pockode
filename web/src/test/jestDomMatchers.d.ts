import "vitest";

/**
 * Both test entries' setup imports `@testing-library/jest-dom/vitest`, and its
 * matchers are the ones that run — in jsdom, and in the real browsers too,
 * where they replace Vitest's own on `expect` and `expect.element` alike.
 *
 * The types disagree: a `*.browser.test.*` file that imports `vitest/browser`
 * declares Vitest's matchers on the same `Assertion`, and one such import
 * anywhere in this program is enough for the two to meet. Where they differ
 * Vitest's wins, and since Vitest 5 its `toHaveTextContent` is an exact match
 * that takes no RegExp (partial matching moved to `toMatchTextContent`).
 * Restated here, jest-dom's signature is the one every test is checked against
 * — the one its call actually reaches.
 */
declare module "vitest" {
	interface Assertion<R, T> {
		toHaveTextContent(
			text: string | RegExp,
			options?: { normalizeWhitespace: boolean },
		): R;
	}
}
