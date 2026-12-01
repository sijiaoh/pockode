import {
	createContext,
	type ReactNode,
	type RefObject,
	useContext,
	useEffect,
	useId,
	useLayoutEffect,
	useRef,
} from "react";
import { createPortal } from "react-dom";
import { useLockBodyScroll } from "../hooks/useLockBodyScroll.ts";
import { useOverlayRoot } from "../hooks/useOverlayRoot.ts";
import { CoverLayerContext, useCoverPage } from "../hooks/usePageCover.ts";
import { useIsExpanded } from "../hooks/useResponsive.ts";
import { useCloseWhenCovered } from "./CoveredSurface.tsx";

export interface SheetProps {
	title: string;
	/** Under the title, inside the header: what the sheet is about, in full. */
	subtitle?: ReactNode;
	onClose: () => void;
	/**
	 * Set false while an operation is in flight: the backdrop, Escape and the
	 * close button stop dismissing, so a slow relay link cannot leave the user
	 * unsure whether the operation was cancelled.
	 */
	dismissible?: boolean;
	/**
	 * Wraps the body and footer in a form, so Enter submits and a footer button
	 * can be type="submit".
	 */
	onSubmit?: (e: React.FormEvent) => void;
	footer?: ReactNode;
	/**
	 * Take the whole viewport at every width, for content that is read rather
	 * than answered — a whole file, a long diff — and that a drawer's 90% or a
	 * modal's `max-w-md` would cut down to the size it was opened to escape.
	 */
	fullScreen?: boolean;
	/**
	 * Where focus goes on open instead of the dialog itself: a scroller that
	 * the keys should move at once, which the dialog element would leave dead.
	 * Landing inside the dialog still announces its name.
	 */
	initialFocusRef?: RefObject<HTMLElement | null>;
	children: ReactNode;
}

const InSheetContext = createContext(false);

/**
 * Whether this is rendered inside a `Sheet`, for something that would open a
 * sheet of its own: sheets do not nest — both listen for Escape on `document`,
 * so one press would close both — and inside one it has to offer something
 * else, or nothing.
 */
export function useIsInSheet(): boolean {
	return useContext(InSheetContext);
}

/**
 * Moves focus into the sheet on open and hands it back on close, to the
 * `opener` read before the sheet's overlay root could take focus itself.
 *
 * Focus goes to the dialog element itself (or to `initialFocusRef`, which is
 * inside it), not to the first focusable element.
 * First in the DOM is the close button, so the alternative opens every sheet
 * on "Close" — no information, and one stray Enter from dismissing it. The
 * dialog element is the one carrying `aria-labelledby`, so landing there reads
 * the title before anything else, and Tab then walks into the body.
 * `preventScroll` because `focus()` otherwise asks for a scroll into view, and
 * nothing should move behind a sheet that has just locked the page.
 *
 * The opener may be gone from the document by then — sheets replace one
 * another (a menu closes as a confirm sheet opens), and the row that opened
 * the first one can unmount with it. That needs no check: the DOM refuses focus
 * to a detached node, so the handback is a no-op. Focus is already on the
 * body by then, dropped there when the sheet holding it unmounted — not by
 * this call — and a sheet taking over claims it from there.
 */
function useSheetFocus(
	ref: RefObject<HTMLElement | null>,
	opener: RefObject<Element | null>,
	initialFocusRef?: RefObject<HTMLElement | null>,
): void {
	useEffect(() => {
		const sheet = ref.current;
		if (!sheet) return;

		(initialFocusRef?.current ?? sheet).focus({ preventScroll: true });

		return () => {
			if (opener.current instanceof HTMLElement) {
				opener.current.focus({ preventScroll: true });
			}
		};
	}, [ref, opener, initialFocusRef]);
}

const FOCUSABLE_SELECTOR = [
	"a[href]",
	"button:not([disabled])",
	"input:not([disabled])",
	"select:not([disabled])",
	"textarea:not([disabled])",
	'[tabindex]:not([tabindex="-1"])',
].join(",");

/**
 * Bottom drawer below the expanded tier, centered modal at and above it.
 *
 * That one decision is read once, from `useIsExpanded`, and drives both the
 * class strings and the drag handle. It deliberately has no `lg:` twin: a
 * width prefix saying the same thing would be a second copy of the threshold,
 * and the two would drift the moment either is edited.
 *
 * The body scrolls between a fixed header and footer; it has no padding of its
 * own so a sheet can put full-bleed rows in it.
 *
 * Both layouts cap the content box against the viewport. Without a cap the
 * column is as tall as its content, so the body's overflow never has anything
 * to scroll and a long list (dozens of branches) runs off both edges of a
 * centered modal, taking the footer with it.
 */
export function Sheet({
	title,
	subtitle,
	onClose,
	dismissible = true,
	onSubmit,
	footer,
	fullScreen = false,
	initialFocusRef,
	children,
}: SheetProps) {
	const isExpanded = useIsExpanded();
	const titleId = useId();
	const asDrawer = !isExpanded && !fullScreen;
	const sheetRef = useRef<HTMLDivElement>(null);

	// Read before `useOverlayRoot`, whose layout effect can raise the root into
	// the top layer — and `showModal()` moves focus into it, so by the time a
	// passive effect asks, the opener is gone from `activeElement`.
	const openerRef = useRef<Element | null>(null);
	useLayoutEffect(() => {
		openerRef.current = document.activeElement;
	}, []);
	const overlayRoot = useOverlayRoot();

	// Claims the press, as `ConfirmDialog` does. A surface below a sheet that
	// also reads Escape as its own dismissal sees the key only if nothing above
	// it took it, and one genuinely sits below: the chat's answer panel, which
	// listens on `window` precisely so that it is asked after every `document`
	// listener has had the press (docs/answering-ui.md §4, "Who owns Escape").
	// Without the claim, one press puts away both the sheet and a panel holding
	// answers the user was part-way through.
	//
	// Claimed even while refusing, which is the one place the claim and the
	// close come apart. The backdrop is drawn whether or not it dismisses, so a
	// press meant for a sheet mid-operation is swallowed rather than handed
	// down; a key that fell through instead would answer "cancel this" by
	// putting away the surface behind, which is the sheet refusing on its own
	// behalf and consenting on someone else's.
	//
	// `stopPropagation` keeps the press from `window`. It does not silence a
	// sibling listener on `document` itself, which is why a dialog raised
	// inside a sheet still closes together with it. `preventDefault` as well,
	// because the browser reads that one: over a dialog shown with
	// `showModalBelowOverlays` the sheet sits in a modal overlay root, and an
	// unmarked Escape is also a close request to that root.
	useEffect(() => {
		const handleEscape = (e: KeyboardEvent) => {
			if (e.key !== "Escape") return;
			e.stopPropagation();
			e.preventDefault();
			if (!dismissible) return;
			onClose();
		};

		document.addEventListener("keydown", handleEscape);
		return () => document.removeEventListener("keydown", handleEscape);
	}, [onClose, dismissible]);

	useLockBodyScroll();
	// Back closes the sheet as ✕ does, and is refused while ✕ is.
	const layer = useCoverPage(true, { onBack: onClose, refuse: !dismissible });
	useSheetFocus(sheetRef, openerRef, initialFocusRef);
	// This sheet is portalled out of its opener's DOM, so nothing the opener
	// does to put itself away reaches it. Closing with the surface it was raised
	// from is the sheet's own job, and the only one it can be (CoveredSurface).
	useCloseWhenCovered(onClose);

	/**
	 * Keeps Tab inside the sheet. The backdrop already swallows every tap meant
	 * for the page behind, so Tab would otherwise be the one way left to reach
	 * and drive a surface the sheet is covering.
	 */
	const handleTab = (e: React.KeyboardEvent) => {
		if (e.key !== "Tab") return;
		const sheet = sheetRef.current;
		if (!sheet) return;
		// A sheet can hold a dialog that portals out of its DOM yet stays a React
		// child, so that dialog's keys bubble into this handler anyway; the
		// force-push confirmation in `web`'s `SyncSheet` does exactly that. The
		// trap answers only for its own subtree — whatever is drawn on top of
		// the sheet owns its own keys.
		if (e.target instanceof Node && !sheet.contains(e.target)) return;

		const stops = Array.from(
			sheet.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
		);
		// A sheet whose every control is disabled still traps: focus stays on the
		// box rather than escaping to the page behind.
		if (stops.length === 0) {
			e.preventDefault();
			return;
		}

		const first = stops[0];
		const last = stops[stops.length - 1];
		const active = document.activeElement;

		if (e.shiftKey) {
			// The box sits ahead of every stop, so backwards from it wraps too.
			if (active === first || active === sheet) {
				e.preventDefault();
				last.focus();
			}
		} else if (active === last) {
			e.preventDefault();
			first.focus();
		}
	};

	const body = (
		<>
			<div className="min-h-0 flex-1 overflow-y-auto">
				<InSheetContext.Provider value={true}>
					<CoverLayerContext.Provider value={layer}>
						{children}
					</CoverLayerContext.Provider>
				</InSheetContext.Provider>
			</div>
			{footer && (
				<div className="flex shrink-0 gap-3 border-t border-th-border p-4">
					{footer}
				</div>
			)}
		</>
	);

	return createPortal(
		<div
			// outline-none: this element takes focus on open only to announce the
			// sheet, and a ring around the whole viewport would read as a control.
			className={`fixed inset-0 z-50 flex justify-center bg-th-bg-overlay outline-none ${
				asDrawer ? "items-end" : "items-center"
			}`}
			role="dialog"
			aria-modal="true"
			aria-labelledby={titleId}
			ref={sheetRef}
			tabIndex={-1}
			onKeyDown={handleTab}
		>
			{/* Backdrop */}
			{/* biome-ignore lint/a11y/useKeyWithClickEvents lint/a11y/noStaticElementInteractions: Overlay backdrop - Escape key handled in useEffect */}
			<div
				className="absolute inset-0"
				onClick={dismissible ? onClose : undefined}
			/>

			{/* Content */}
			<div
				className={`relative flex w-full flex-col bg-th-bg-secondary shadow-xl ${
					fullScreen
						? "h-dvh overflow-hidden"
						: asDrawer
							? "max-h-[90dvh] rounded-t-2xl"
							: "mx-4 max-h-[85dvh] max-w-md rounded-xl"
				}`}
			>
				{/* Drag handle - drawer only */}
				{asDrawer && (
					<div className="flex shrink-0 justify-center pt-3">
						<div className="h-1 w-10 rounded-full bg-th-text-muted/30" />
					</div>
				)}

				{/* Header. The close button is 36px of box with a 44px hit area laid
				    over it (touch-target) and negative margins that let it eat into
				    the header's padding, so a thumb gets its 44px without the header
				    growing to fit a 44px box. `touch-target` is a project `@utility`,
				    so every stylesheet compiling this package has to declare it — an
				    undeclared one keeps the class and emits nothing, leaving the
				    button at 36px in that project only. Pinned by
				    web/tests/responsiveTokens.test.ts. */}
				<div
					className={`flex shrink-0 justify-between gap-2 border-b border-th-border px-4 ${
						subtitle ? "items-start py-2" : "items-center py-3"
					}`}
				>
					<div className="min-w-0 flex-1">
						<h2
							id={titleId}
							className="truncate text-base font-bold text-th-text-primary"
						>
							{title}
						</h2>
						{subtitle}
					</div>
					<button
						type="button"
						onClick={onClose}
						disabled={!dismissible}
						className="touch-target -my-1.5 -mr-1 flex size-9 shrink-0 items-center justify-center rounded text-th-text-muted hover:bg-th-bg-tertiary hover:text-th-text-primary disabled:cursor-not-allowed disabled:opacity-50"
						aria-label="Close"
					>
						{/* Inline rather than an icon component: shared's peer deps are
						    React/ReactDOM/Zustand only, and an icon library pulled in here
						    would land in both frontends' bundles. */}
						<svg
							className="h-5 w-5"
							fill="none"
							stroke="currentColor"
							strokeWidth={2}
							strokeLinecap="round"
							strokeLinejoin="round"
							viewBox="0 0 24 24"
							aria-hidden="true"
						>
							<path d="M18 6 6 18M6 6l12 12" />
						</svg>
					</button>
				</div>

				{onSubmit ? (
					<form onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
						{body}
					</form>
				) : (
					body
				)}
			</div>
		</div>,
		overlayRoot,
	);
}
