import { useLayoutEffect } from "react";

/**
 * The one element every overlay portals into, in place of `document.body`.
 *
 * It is there for the browser's top layer. A modal `<dialog>` (`showModal()`)
 * is drawn above everything z-index can reach and leaves the rest of the
 * document inert, so an overlay portalled to the body under it is invisible and
 * dead while still holding its Back entry and the scroll lock. Nothing gets
 * above a modal dialog but a later top-layer element, and nothing outside the
 * topmost modal dialog takes input — a popover shown over it stays inert — so
 * the overlays' container has to be a modal dialog itself, shown after the one
 * it must cover.
 *
 * Hence a `<dialog>` that is always open, in one of two ways:
 *
 * - **Laid flat** (the usual case) — opened by its attribute, not by `show()`,
 *   which would move focus, and `display: contents`, so it draws no box and its
 *   children's z-indexes go on competing with the page's exactly as they did
 *   from the body. `role="none"` keeps it out of the accessibility tree, where
 *   it would otherwise wrap every overlay in a nameless dialog.
 * - **Raised** — `showModal()`, a transparent box over the whole viewport,
 *   while an overlay is up *and* a dialog shown with `showModalBelowOverlays`
 *   is open. Never otherwise: a raised root, even empty, makes the page under
 *   it inert.
 *
 * One root for every overlay rather than a dialog per overlay, so overlays keep
 * stacking by z-index among themselves, and a sheet open before a dialog went
 * up is raised over it without being moved — moving it would reload any iframe
 * inside and drop focus.
 */
let root: HTMLDialogElement | null = null;

/** Mounted overlays (`useOverlayRoot`) — raising is pointless without one. */
let overlays = 0;

/** Dialogs the overlays are kept above, while each is open modally. */
const belowOverlays = new Set<HTMLDialogElement>();

let raised = false;

/**
 * The element last focused inside the root, for when the browser closes a
 * raised root by itself — by then focus has already been handed back to
 * whatever had it before the root was raised.
 */
let lastFocused: Element | null = null;

const FLAT_CLASSES = "contents text-inherit";
// Overrides the UA's centred, bordered, Canvas-coloured modal box and its
// tinted `::backdrop`: each overlay draws its own backdrop. A modal dialog is
// always a box (blockified), so it is sized to the viewport rather than left
// as `contents`.
const RAISED_CLASSES =
	"fixed inset-0 m-0 block size-full max-h-none max-w-none overflow-visible border-0 bg-transparent p-0 text-inherit outline-none backdrop:bg-transparent";

function getRoot(): HTMLDialogElement {
	if (!root) {
		root = document.createElement("dialog");
		root.setAttribute("role", "none");
		root.setAttribute("open", "");
		root.dataset.overlayRoot = "";
		root.className = FLAT_CLASSES;
		root.addEventListener("focusin", (e) => {
			lastFocused = e.target as Element;
		});
		// Escape on a raised root is a close request aimed at it, never at the
		// dialog below. The shared overlays mark the key handled, which keeps the
		// request from being made at all; this catches a press nobody marked.
		root.addEventListener("cancel", (e) => e.preventDefault());
		// A cancel can only be refused so often: without user activation since
		// the last refusal, Chromium and WebKit close the dialog anyway. A
		// microtask after the attribute drops is before anything is painted, so
		// raising it straight back costs no frame.
		new MutationObserver(() => {
			if (raised && root && !root.open) {
				raised = false;
				sync(lastFocused);
			}
		}).observe(root, { attributes: true, attributeFilter: ["open"] });
	}
	// A test can empty the body under it. Taken out, a raised root leaves the
	// top layer but keeps its attribute and its viewport-sized box, so it
	// comes back flat — otherwise it would sit over the page, catching every
	// press, without being modal.
	if (!root.isConnected) {
		raised = false;
		root.className = FLAT_CLASSES;
		document.body.append(root);
	}
	return root;
}

function hasDialogBelow(): boolean {
	for (const dialog of belowOverlays) {
		if (dialog.isConnected && dialog.matches(":modal")) return true;
		// Closed or removed: forgotten until it is shown through here again.
		belowOverlays.delete(dialog);
		dialog.removeEventListener("close", onDialogClose);
	}
	return false;
}

function onDialogClose() {
	sync(document.activeElement);
}

/**
 * Raises or lays flat the root to match the state. `keepFocus` is an element
 * that should still be focused afterwards, if it is inside the root: going in
 * and out of the top layer moves focus on its own — `showModal()` into the
 * dialog's first control, `close()` back to what had it before.
 *
 * `reraise` puts a raised root back on top, after another dialog went up over
 * it.
 */
function sync(keepFocus: Element | null, reraise = false) {
	const el = getRoot();
	const want = overlays > 0 && belowOverlays.size > 0 && hasDialogBelow();

	if (want && (!raised || reraise)) {
		if (el.open) el.close();
		el.className = RAISED_CLASSES;
		el.showModal();
		raised = true;
	} else if (!want && raised) {
		el.close();
		el.className = FLAT_CLASSES;
		el.setAttribute("open", "");
		raised = false;
	} else {
		return;
	}

	if (keepFocus instanceof HTMLElement && el.contains(keepFocus)) {
		keepFocus.focus({ preventScroll: true });
	}
}

/**
 * Shows `dialog` modally, with every overlay kept above it until it closes —
 * those already open as well as those opened later, from anywhere in the app.
 * Use it in place of `dialog.showModal()` for a dialog that overlays (`Sheet`,
 * `ConfirmDialog`, a panel on `useOverlayRoot`) can be opened over.
 *
 * Close it as usual, with `close()` or Escape; the overlays drop back under
 * the page with it. Close it before taking it out of the document too: a
 * removed dialog sends no `close`, and the overlays stay raised — over a page
 * that is no longer under anything — until they next change.
 */
export function showModalBelowOverlays(dialog: HTMLDialogElement): void {
	// A dialog drawn inside an overlay was opened from it and belongs above
	// it: raising the root over that dialog would put its own overlay on top.
	// Left as a plain modal, it goes up over the root and takes the input.
	if (root?.contains(dialog)) {
		dialog.showModal();
		return;
	}
	const focused = document.activeElement;
	dialog.showModal();
	if (!belowOverlays.has(dialog)) {
		belowOverlays.add(dialog);
		dialog.addEventListener("close", onDialogClose);
	}
	// Focus was in an overlay already up: it stays there, the overlay being on
	// top again, rather than moving into the dialog now beneath it.
	sync(focused, true);
}

/**
 * The container to portal an overlay into, in place of `document.body`, so that
 * it is drawn — and can be used — above a dialog shown with
 * `showModalBelowOverlays`. It counts as an open overlay while `active`; pass
 * false while the caller renders nothing into it.
 *
 * Raising happens in a layout effect, before the caller's passive effects, so
 * an overlay that moves focus into itself on open can. It also moves focus on
 * its own: anything that wants to hand focus back on close has to read the
 * opener before this hook runs (see `Sheet`).
 */
export function useOverlayRoot(active = true): HTMLElement {
	// Created during render, because `createPortal` needs its container then;
	// creating it is idempotent, so a render that is thrown away costs nothing.
	const el = getRoot();

	useLayoutEffect(() => {
		if (!active) return;
		overlays += 1;
		sync(document.activeElement);
		return () => {
			overlays -= 1;
			// Not kept when the last one goes: what is focused is in the overlay
			// being removed, and `close()` hands focus back to where it was
			// before the root was raised, which is where it belongs.
			sync(overlays > 0 ? document.activeElement : null);
		};
	}, [active]);

	return el;
}
