/**
 * Takes the clipboard away, as a page outside a secure context has none.
 * After `userEvent.setup()`, which would otherwise lay a clipboard of its own
 * back over the gap; the setup gives the next test its clipboard again.
 */
export function removeClipboard() {
	Object.defineProperty(navigator, "clipboard", {
		configurable: true,
		value: undefined,
	});
}
