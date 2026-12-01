/**
 * Whether `el` is what is really drawn at its own centre — for a real-browser
 * test asking if an overlay is above a modal dialog rather than under it.
 */
export function isOnTop(el: Element): boolean {
	const r = el.getBoundingClientRect();
	const hit = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2);
	return hit !== null && (hit === el || el.contains(hit));
}
