import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, Download, ExternalLink, Globe } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { renewRawPath } from "../../hooks/useImage";
import { saveRawFile } from "../../hooks/useRawMediaSource";
import { apiUrl } from "../../lib/api";
import { saveBlob } from "../../lib/fileDownload";
import {
	isDeadCapability,
	probeRaw,
	saveCheckedUrl,
	saveProbedUrl,
} from "../../lib/rawProbe";
import { errorMessage } from "../../utils/errorMessage";
import {
	formatExternalImageCaption,
	formatMediaCaption,
	type ImageSource,
} from "../../utils/fileView";
import { FileStateCard, headerButtonClass, Sheet, Spinner } from "../ui";
import { loadedStage, loadStage } from "./stages";
import type {
	MediaItem,
	MediaKind,
	MediaMetadata,
	StageComponent,
	StageKeyHandler,
} from "./types";

export interface MediaViewerProps {
	item: MediaItem;
	/**
	 * Opens the item's work-directory file in Files. Absent when the item is not
	 * one or the host cannot navigate; the viewer then offers no way over.
	 */
	openInFiles?: () => void;
	onClose: () => void;
}

type StageState =
	| { status: "loading" }
	| { status: "loaded"; Stage: StageComponent }
	| { status: "failed"; error: unknown };

/**
 * The stage for `kind`, loaded on first use. `import()` held in state rather
 * than `React.lazy`: the app has no error boundary, and a rejected lazy import
 * — offline, or a relay link dropped mid-load — would take the whole tree down
 * instead of offering a retry.
 */
function useStage(kind: MediaKind) {
	const [state, setState] = useState<StageState>(() => {
		const Stage = loadedStage(kind);
		return Stage ? { status: "loaded", Stage } : { status: "loading" };
	});
	const [attempt, setAttempt] = useState(0);

	// biome-ignore lint/correctness/useExhaustiveDependencies: `attempt` is what a retry changes
	useEffect(() => {
		const ready = loadedStage(kind);
		if (ready) {
			setState((current) =>
				current.status === "loaded" && current.Stage === ready
					? current
					: { status: "loaded", Stage: ready },
			);
			return;
		}
		let cancelled = false;
		setState({ status: "loading" });
		loadStage(kind).then(
			(Stage) => {
				if (!cancelled) setState({ status: "loaded", Stage });
			},
			(error: unknown) => {
				if (!cancelled) setState({ status: "failed", error });
			},
		);
		return () => {
			cancelled = true;
		};
	}, [kind, attempt]);

	return { state, retry: () => setAttempt((n) => n + 1) };
}

function caption(item: MediaItem, loaded: MediaMetadata | null): string {
	const dimensions = loaded
		? loaded.dimensions
		: item.kind === "html"
			? undefined
			: item.dimensions;
	if (item.kind === "image" && item.source?.kind === "external") {
		return formatExternalImageCaption(item.source.url, dimensions);
	}
	return formatMediaCaption(item.mime, item.size, {
		dimensions,
		duration: loaded
			? loaded.duration
			: item.kind === "video"
				? item.duration
				: undefined,
	});
}

/**
 * Saves the item under `saveAs`. An image goes to disk from the capability URL
 * its `<img>` loaded, once one byte of it is served (`saveImage`); an SVG,
 * whose source is already here, from that. A video goes to disk straight
 * from its capability as it arrives (`saveRawFile`): a long recording does
 * not belong in a Blob. A page is saved from the URL its stage loaded it
 * from, under the root capability it already holds, rather than a second
 * capability for the file alone; only the `.html`, not its assets.
 */
async function saveItem(
	queryClient: QueryClient,
	item: MediaItem,
	stageUrl: string | null,
): Promise<void> {
	switch (item.kind) {
		case "image":
			if (!item.source) throw new Error("the image has not loaded");
			await saveImage(queryClient, item.source, item.saveAs);
			return;
		case "video":
			await saveRawFile(queryClient, item.origin, item.saveAs);
			return;
		case "html":
			if (!stageUrl) throw new Error("the page has not loaded");
			await saveCheckedUrl(stageUrl, item.saveAs);
			return;
	}
}

async function saveImage(
	queryClient: QueryClient,
	source: ImageSource,
	name: string,
): Promise<void> {
	switch (source.kind) {
		case "remote": {
			// The viewer's item is a snapshot of the description, and the image on
			// screen needs no request to stay there: its capability may have died
			// since — a server restart, four hours — so a dead one is renewed
			// once, as a video's is (`saveRawFile`).
			const signal = new AbortController().signal;
			let url = apiUrl(source.rawPath);
			let probe = await probeRaw(url, signal);
			if (isDeadCapability(probe)) {
				const fresh = await renewRawPath(queryClient, source.origin);
				if (fresh) {
					url = apiUrl(fresh);
					probe = await probeRaw(url, signal);
				}
			}
			saveProbedUrl(url, name, probe);
			return;
		}
		case "inline": {
			// The percent-encoded data URL `getImageSource` builds. Untyped:
			// `saveBlob` retypes every Blob it saves.
			const comma = source.src.indexOf(",");
			saveBlob(
				new Blob([decodeURIComponent(source.src.slice(comma + 1))]),
				name,
			);
			return;
		}
		case "external":
			// Its bytes would take a cross-origin `fetch`, which fails on every
			// host that sends no CORS headers; the viewer offers no Save for one.
			throw new Error("an external image cannot be saved from here");
	}
}

/**
 * A piece of media on a screen of its own (docs/media-viewer.md): the chrome
 * every kind shares — title and caption, Save, Open in Files, the frame that
 * holds focus — around the stage for the item's kind.
 *
 * Built on `Sheet fullScreen`, which brings the scroll lock, the Escape claim,
 * the back gesture, the focus trap and closing when covered. Never open one
 * from inside another sheet: both listen for Escape on `document`, and one
 * press would close both.
 */
export function MediaViewer({ item, openInFiles, onClose }: MediaViewerProps) {
	const queryClient = useQueryClient();
	// What the sheet gets: its backdrop passes the click on as an argument.
	const close = () => onClose();

	const frameRef = useRef<HTMLElement>(null);
	const keysRef = useRef<StageKeyHandler | null>(null);
	const saveUrlRef = useRef<string | null>(null);
	const [toolbarStart, setToolbarStart] = useState<HTMLElement | null>(null);
	const [loaded, setLoaded] = useState<MediaMetadata | null>(null);
	const [saveError, setSaveError] = useState<string | null>(null);
	// A save waits on the server before the browser takes it — a capability,
	// the byte it checks first — and a second press meanwhile would save twice.
	const savingRef = useRef(false);
	const { state: stage, retry } = useStage(item.kind);
	// An external image's bytes are only ever the `<img>`'s: reading them for
	// Save would be a cross-origin `fetch`, which fails on every host that sends
	// no CORS headers. Its own server is where to get it instead.
	const externalUrl =
		item.kind === "image" && item.source?.kind === "external"
			? item.source.url
			: null;

	const save = async () => {
		if (savingRef.current) return;
		savingRef.current = true;
		setSaveError(null);
		try {
			await saveItem(queryClient, item, saveUrlRef.current);
		} catch (err) {
			setSaveError(`Couldn't save ${item.name}: ${errorMessage(err)}`);
		} finally {
			savingRef.current = false;
		}
	};

	// The navigation is held until the viewer's history entry is gone
	// (docs/project-ui.md §5.2), so Back from Files lands on the page.
	const openFiles =
		openInFiles &&
		(() => {
			onClose();
			openInFiles();
		});

	return (
		<Sheet
			title={item.name}
			subtitle={
				<div className="truncate text-xs text-th-text-muted">
					{caption(item, loaded)}
				</div>
			}
			onClose={close}
			fullScreen
			initialFocusRef={frameRef}
		>
			<div className="flex h-full flex-col text-xs">
				<div className="flex min-h-10 shrink-0 items-center gap-2 border-b border-th-border px-3 pointer-coarse:min-h-11 sm:px-4">
					{/* The stage's own controls are portalled in here. */}
					<div
						ref={setToolbarStart}
						className="flex min-w-0 flex-1 items-center gap-1 pointer-coarse:gap-2"
					/>
					<div className="flex shrink-0 items-center gap-1 pointer-coarse:gap-2">
						{openFiles && (
							<button
								type="button"
								onClick={openFiles}
								aria-label="Open in Files"
								title="Open in Files"
								className={headerButtonClass("lg")}
							>
								<ExternalLink size={16} aria-hidden="true" />
							</button>
						)}
						{/* Last, nearest the thumb. */}
						{externalUrl ? (
							<a
								href={externalUrl}
								target="_blank"
								rel="noopener noreferrer"
								aria-label="Open original"
								title="Open original"
								className={headerButtonClass("lg")}
							>
								<Globe size={16} aria-hidden="true" />
							</a>
						) : (
							<button
								type="button"
								onClick={save}
								disabled={item.kind === "image" && !item.source}
								aria-label="Save"
								title="Save"
								className={`${headerButtonClass("lg")} disabled:cursor-not-allowed disabled:opacity-50`}
							>
								<Download size={16} aria-hidden="true" />
							</button>
						)}
					</div>
				</div>
				{saveError && (
					<div
						role="alert"
						className="shrink-0 px-3 py-1 text-th-error sm:px-4"
					>
						{saveError}
					</div>
				)}
				{/* The viewer's rather than the stage's, so focus lands on the content
				    at open even before the stage's chunk arrives, and keys reach it
				    without focus moving when it does. */}
				<section
					ref={frameRef}
					// biome-ignore lint/a11y/noNoninteractiveTabindex: the keys drive the stage in it
					tabIndex={0}
					aria-label={item.name}
					onKeyDown={(event) => keysRef.current?.(event)}
					// A mouse press on the image is cancelled by the zoom library
					// (it starts a pan), which also cancels the focus it would
					// move here — leaving it on a toolbar button the keys never
					// reach from.
					onPointerDown={() => frameRef.current?.focus({ preventScroll: true })}
					className="relative min-h-0 flex-1 overflow-hidden outline-none focus-visible:ring-2 focus-visible:ring-th-accent focus-visible:ring-inset"
				>
					{stage.status === "loaded" && (
						<stage.Stage
							item={item}
							toolbarStart={toolbarStart}
							keysRef={keysRef}
							onMetadata={setLoaded}
							saveUrlRef={saveUrlRef}
						/>
					)}
					{stage.status === "loading" && (
						<div className="absolute inset-0 flex items-center justify-center">
							<Spinner variant="current" className="text-th-text-muted" />
						</div>
					)}
					{stage.status === "failed" && (
						<div className="flex size-full items-center justify-center overflow-auto">
							<FileStateCard
								icon={CircleAlert}
								iconClassName="text-th-error"
								title={`Couldn't load the ${item.kind === "html" ? "page" : item.kind} viewer`}
								description={errorMessage(stage.error)}
								action={{ label: "Retry", onClick: retry }}
							/>
						</div>
					)}
				</section>
			</div>
		</Sheet>
	);
}
