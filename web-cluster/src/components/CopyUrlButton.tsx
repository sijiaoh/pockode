import { canWriteClipboard, useCopyToClipboard } from "@pockode/shared";

/** How long the result stays on the button before it offers Copy again. */
const RESULT_MS = 2000;

/**
 * Connect's copy control for a URL: an icon beside the URL it copies, saying
 * on itself how the copy went, as web's `CopyButton` does.
 *
 * Absent where the page has no clipboard — a cluster opened over plain HTTP on
 * the LAN — rather than drawn to fail; the URL beside it is whole and
 * selectable (docs/cli-login-ui.md#copying). A failure needs nothing more for
 * the same reason.
 */
export function CopyUrlButton({ url }: { url: string }) {
	const { state, copy } = useCopyToClipboard({ resetAfterMs: RESULT_MS });

	if (!canWriteClipboard()) return null;

	return (
		<button
			type="button"
			onClick={() => copy(url)}
			aria-label={
				state === "copied"
					? "Copied"
					: state === "failed"
						? "Copy failed"
						: "Copy URL"
			}
			className="touch-target flex size-6 shrink-0 items-center justify-center rounded text-th-text-muted hover:bg-th-overlay-hover focus:outline-none focus-visible:ring-2 focus-visible:ring-th-accent"
		>
			<svg
				className="h-3.5 w-3.5"
				fill="none"
				stroke="currentColor"
				strokeWidth={2}
				strokeLinecap="round"
				strokeLinejoin="round"
				viewBox="0 0 24 24"
				aria-hidden="true"
			>
				{state === "copied" ? (
					<path d="M20 6 9 17l-5-5" />
				) : state === "failed" ? (
					<path d="M18 6 6 18M6 6l12 12" />
				) : (
					<>
						<rect width="14" height="14" x="8" y="8" rx="2" ry="2" />
						<path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
					</>
				)}
			</svg>
		</button>
	);
}
