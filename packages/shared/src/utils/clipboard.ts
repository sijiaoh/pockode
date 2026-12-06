/**
 * Whether this page can write to the clipboard at all.
 *
 * Outside a secure context — Pockode on a LAN address over plain http — the
 * browser does not expose `navigator.clipboard`, so a copy button there can
 * never work: hide it rather than let it fail on press, and keep whatever it
 * would have copied on screen in a form the user can select. Fixed for the
 * page's lifetime, so read it during render; a function rather than a
 * constant so tests can stub `navigator.clipboard`.
 *
 * True does not promise a copy succeeds: `writeText` can still reject
 * (permission, focus), and callers keep handling that.
 */
export function canWriteClipboard(): boolean {
	return (
		typeof navigator !== "undefined" &&
		typeof navigator.clipboard?.writeText === "function"
	);
}
