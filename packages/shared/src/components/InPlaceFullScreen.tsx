import {
	type ReactNode,
	type RefObject,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
} from "react";
import { flushSync } from "react-dom";
import { useLockBodyScroll } from "../hooks/useLockBodyScroll.ts";
import { showModalBelowOverlays } from "../hooks/useOverlayRoot.ts";
import {
	CoverLayerContext,
	useCoverPage,
	useIsDrawnOver,
} from "../hooks/usePageCover.ts";
import { useCloseWhenCovered } from "./CoveredSurface.tsx";

export interface InPlaceFullScreenProps {
	/** Whether the content is drawn over the whole viewport. */
	fullScreen: boolean;
	/**
	 * The dialog closed without the caller asking — Escape, Back, the surface
	 * being covered, the browser itself. Set `fullScreen` false here; it is
	 * the one way the caller hears of it. A ✕ of the caller's own just sets
	 * `fullScreen` false.
	 */
	onClose: () => void;
	/** The full screen dialog's accessible name. */
	label: string;
	/**
	 * Where focus goes on going full screen instead of the dialog itself, as
	 * `Sheet`'s `initialFocusRef`.
	 */
	initialFocusRef?: RefObject<HTMLElement | null>;
	/**
	 * On the dialog in both states. The full screen look is styled with
	 * Tailwind's `[&:modal]:` variant, which follows what the dialog actually
	 * is rather than the prop — the two differ for the moment between the
	 * browser closing it and the caller re-rendering.
	 */
	className?: string;
	children: ReactNode;
}

const DIALOG_CLASSES =
	// Inline: an ordinary block in the flow, none of the UA's dialog box.
	// `block` also outranks the UA's `dialog:not([open]) { display: none }`,
	// so the closed dialog is drawn inline, and stays drawn for the instant
	// between the render that drops the inline style below and `showModal()`.
	"static m-0 block h-auto max-h-none w-full max-w-none overflow-visible border-0 bg-transparent p-0 text-inherit outline-none " +
	// Full screen: the whole viewport, opaque — the look of `Sheet`'s
	// `fullScreen`. The UA tint behind it would be invisible anyway.
	"[&:modal]:fixed [&:modal]:inset-0 [&:modal]:size-full [&:modal]:overflow-hidden [&:modal]:bg-th-bg-secondary backdrop:bg-transparent";

/**
 * Draws its children in place and, while `fullScreen`, over the whole
 * viewport — the same nodes, never moved or remounted, so an iframe inside
 * keeps its document: a video plays on, a form keeps what was typed, a
 * scroll position stays where it was.
 *
 * The children sit in a `<dialog>`. Inline it is closed and drawn anyway, as
 * a plain block, and carries `role="none"`, so a card is not announced as a
 * dialog. Not opened by its attribute (nor `show()`, which would move focus
 * into it on every mount): an open dialog registers a close watcher, and
 * Android Firefox hands the back gesture of a page holding one to it as a
 * close request instead of going back — a card on the page would stop Back
 * working there.
 * Full screen is `showModal()` — through `showModalBelowOverlays`, so a sheet
 * opened over it is drawn above it — which lifts the same element into the
 * top layer where it is. `position: fixed` in place was the alternative and
 * is not one: any `contain`, `transform` or `filter` on an ancestor makes it
 * fixed to that ancestor instead of the viewport, silently.
 *
 * While full screen it is what every other layer is: a layer of
 * `useCoverPage` (Back closes it), under the shared scroll lock, closed when
 * its `CoveredSurface` is, and the owner of Escape unless something has been
 * drawn over it. Its children get its layer as `CoverLayerContext`, so a
 * `useIsDrawnOver` inside — a page's frame shield — does not take the full
 * screen itself for something drawn over it; inline they get the context
 * from around, as if this were not here.
 *
 * State follows the dialog, not the other way round. The browser closes a
 * modal dialog on its own — Escape, Android's back — and a `cancel` refused
 * with `preventDefault` is closed anyway the second time, so every way out
 * goes through `close()` and is noticed as the `open` attribute dropping,
 * before anything is painted: the dialog goes back inline and `onClose` tells
 * the caller. Android's back arrives that way too, rather than as Back; the
 * caller's `fullScreen` going false then takes the layer's history entry back,
 * which leaves the history where Back would have. Focus needs nothing:
 * closing a modal dialog hands it back to what had it before `showModal()`.
 *
 * While full screen a box of the inline height holds its place in the flow,
 * so nothing around it moves and it comes back to where it was.
 *
 * What it asks of the caller:
 *
 * - **Nothing around it may be hidden while it is full screen.** The top
 *   layer takes an element out of its ancestors' boxes but not out of their
 *   styles: `display: none`, `hidden` or `visibility: hidden` on any ancestor
 *   hides the full screen dialog too. Whatever the caller hides — a view
 *   swapped for another — goes *inside* the children, not around this.
 *   An ancestor made `inert` would leave it drawn and out of reach, so that
 *   one it watches for and closes on.
 * - **An Escape taken by something inside is marked with `preventDefault`**,
 *   not only stopped: an unmarked Escape is also the browser's close request
 *   to the modal dialog. This listens on `document` and stands down for a key
 *   already marked. A key pressed inside an iframe reaches neither, so with
 *   focus in a frame only Back or the caller's ✕ closes it — as with `Sheet`.
 * - **What opened it stays mounted**, inside or outside the children: it is
 *   what focus goes back to, and an opener swapped for a ✕ while full screen
 *   leaves focus on the body. A toggle that changes only its label keeps it.
 * - **`onClose` sets `fullScreen` false.** Unmounting while full screen
 *   simply closes it.
 */
export function InPlaceFullScreen({
	fullScreen,
	onClose,
	label,
	initialFocusRef,
	className = "",
	children,
}: InPlaceFullScreenProps) {
	const placeRef = useRef<HTMLDivElement>(null);
	const dialogRef = useRef<HTMLDialogElement>(null);
	// Read when the dialog closes, which is after any render that asked it to.
	const fullScreenRef = useRef(fullScreen);
	const onCloseRef = useRef(onClose);
	const drawnOverRef = useRef(false);
	const inlineHeightRef = useRef<number | null>(null);

	const requestClose = useCallback(() => {
		const dialog = dialogRef.current;
		if (dialog?.matches(":modal")) dialog.close();
	}, []);

	// Back closes it the way Escape does: through the dialog.
	const layer = useCoverPage(fullScreen, { onBack: requestClose });
	const drawnOver = useIsDrawnOver(layer);
	const around = useContext(CoverLayerContext);
	useLayoutEffect(() => {
		fullScreenRef.current = fullScreen;
		onCloseRef.current = onClose;
		drawnOverRef.current = drawnOver;
	});

	// Every close — the caller's, Escape's, the browser's own — ends here.
	useLayoutEffect(() => {
		const dialog = dialogRef.current;
		const place = placeRef.current;
		if (!dialog || !place) return;
		const observer = new MutationObserver(() => {
			if (dialog.open) return;
			place.style.height = "";
			// Rendered now rather than when React gets to it: the dialog is
			// already inline, and a frame painted before the caller's render
			// would show its full screen layout in the card's place.
			if (fullScreenRef.current) flushSync(() => onCloseRef.current());
		});
		observer.observe(dialog, { attributes: true, attributeFilter: ["open"] });
		// The height last drawn inline. Read when going full screen rather than
		// measured then: the commit that asks for full screen may already have
		// drawn the children's full screen layout — a toolbar of its own — in
		// the place, before the effect below could measure it.
		const sizes = new ResizeObserver(() => {
			if (!dialog.matches(":modal")) {
				inlineHeightRef.current = place.getBoundingClientRect().height;
			}
		});
		sizes.observe(place);
		return () => {
			observer.disconnect();
			sizes.disconnect();
			// Closed before it leaves the document: a removed dialog sends no
			// `close`, and the overlay root would stay raised over nothing.
			if (dialog.matches(":modal")) dialog.close();
		};
	}, []);

	useLayoutEffect(() => {
		const dialog = dialogRef.current;
		const place = placeRef.current;
		if (!fullScreen || !dialog || !place || dialog.matches(":modal")) return;
		// The modal dialog leaves the flow and its place collapses to nothing.
		const height =
			inlineHeightRef.current ?? place.getBoundingClientRect().height;
		place.style.height = `${height}px`;
		showModalBelowOverlays(dialog);
		// `showModal()` focuses the first control; the dialog itself carries
		// the name, so landing there announces it (as `Sheet` does).
		(initialFocusRef?.current ?? dialog).focus({ preventScroll: true });
		return () => {
			if (dialog.matches(":modal")) dialog.close();
		};
	}, [fullScreen, initialFocusRef]);

	// After the effect above, which it would otherwise run ahead of: a surface
	// covered from the commit that asks for full screen closes what that
	// effect has just opened, before anything is painted.
	useCloseWhenCovered(requestClose);

	// Made inert from around — a panel drawn over the surface it is in, which
	// puts that surface out of reach — it closes, as when covered: the top
	// layer takes it out of its ancestors' boxes but not out of their
	// inertness, and it would be left on the screen with nothing reaching it.
	useLayoutEffect(() => {
		const dialog = dialogRef.current;
		if (!fullScreen || !dialog) return;
		const closeIfInert = () => {
			if (dialog.parentElement?.closest("[inert]")) requestClose();
		};
		closeIfInert();
		const observer = new MutationObserver(closeIfInert);
		observer.observe(document.documentElement, {
			subtree: true,
			attributes: true,
			attributeFilter: ["inert"],
		});
		return () => observer.disconnect();
	}, [fullScreen, requestClose]);

	// Claimed as `Sheet` claims it, so a surface below that also reads Escape
	// — the chat's answer panel, on `window` — is not put away with it.
	useEffect(() => {
		if (!fullScreen) return;
		const onKeyDown = (e: KeyboardEvent) => {
			if (e.key !== "Escape" || e.defaultPrevented) return;
			// A sheet opened over it listens on `document` too, after this one.
			if (drawnOverRef.current) return;
			e.stopPropagation();
			e.preventDefault();
			requestClose();
		};
		document.addEventListener("keydown", onKeyDown);
		return () => document.removeEventListener("keydown", onKeyDown);
	}, [fullScreen, requestClose]);

	return (
		<div ref={placeRef}>
			<dialog
				ref={dialogRef}
				// No `open`: inline it is closed (see above), and the attribute is
				// `showModal()`'s alone. The inline `display` is `block`'s again,
				// for where no stylesheet is loaded (jsdom), which would hide the
				// card; inline only, so a caller's `[&:modal]:` display is theirs.
				style={fullScreen ? undefined : { display: "block" }}
				role={fullScreen ? undefined : "none"}
				aria-label={fullScreen ? label : undefined}
				tabIndex={fullScreen ? -1 : undefined}
				className={`${DIALOG_CLASSES} ${className}`}
			>
				<CoverLayerContext.Provider value={fullScreen ? layer : around}>
					{children}
				</CoverLayerContext.Provider>
			</dialog>
			{fullScreen && <LockBodyScroll />}
		</div>
	);
}

/** The shared lock, which counts mounts, for as long as this is mounted. */
function LockBodyScroll() {
	useLockBodyScroll();
	return null;
}
