import { Image, ImageOff } from "lucide-react";
import {
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
	useSyncExternalStore,
} from "react";
import type { RecordImages } from "../../lib/recordImages";
import type { FileBlock } from "../../types/content";
import {
	attachmentFileName,
	attachmentName,
	typeAndSize,
} from "../../utils/attachment";
import { getFileViewState } from "../../utils/fileView";
import { MediaViewer } from "../Media";
import AttachmentChip from "../ui/AttachmentChip";
import Skeleton from "../ui/Skeleton";
import AttachmentThumb, { thumbStyle } from "./AttachmentThumb";

interface Props {
	file: FileBlock;
	/** The image's name in the record. */
	name: string;
	images: RecordImages;
	sessionId: string;
	/** Opens the file it was read from, when that is one of the work directory's. */
	openInFiles?: () => void;
}

/**
 * An image of a workflow agent's record: a box saying what it is until the
 * reader presses it, and from then on the strip's ordinary thumbnail
 * (docs/tool-call-ui.md#images).
 */
function RecordImageEntry({
	file,
	name,
	images,
	sessionId,
	openInFiles,
}: Props) {
	const boxRef = useRef<HTMLDivElement>(null);
	const heldRef = useRef(false);
	const image = useSyncExternalStore(
		useCallback(
			(onChange: () => void) =>
				images.subscribe(() => {
					// Asked now: by the time the new state is drawn, the element that
					// had the focus is out of the page.
					heldRef.current =
						boxRef.current?.contains(document.activeElement) ?? false;
					onChange();
				}),
			[images],
		),
		useCallback(() => images.get(name), [images, name]),
	);
	// Here rather than in the strip: the viewer is up before there is an image to
	// hand it, and follows the load.
	const [viewing, setViewing] = useState(false);
	useFocusKept(boxRef, heldRef, image?.status, viewing);

	const block: FileBlock = { ...file, omitted: undefined };
	const title = attachmentName(block);
	const loaded = image?.status === "loaded" ? image : null;
	const view = loaded ? getFileViewState(loaded.file, loaded.origin) : null;
	const failure = image?.status === "failed" ? image : null;
	const retry = failure?.canRetry ? () => images.load(name) : undefined;

	const entry = () => {
		if (loaded) {
			return (
				<AttachmentThumb
					file={{ ...block, attachment_id: loaded.attachmentId }}
					source={{ kind: "attachment", sessionId, id: loaded.attachmentId }}
					onOpen={() => setViewing(true)}
					wide
				/>
			);
		}
		if (failure) {
			return (
				<AttachmentChip
					icon={ImageOff}
					iconClassName="text-th-error"
					title={title}
					detail={failure.headline}
					wrapDetail={!failure.canRetry}
					tooltip={failure.reason}
					action={retry && { label: "Retry", onClick: retry }}
				/>
			);
		}
		const facts = typeAndSize(file);
		const loading = image !== undefined;
		return (
			<button
				type="button"
				onClick={() => {
					images.load(name);
					setViewing(true);
				}}
				aria-haspopup="dialog"
				aria-busy={loading}
				aria-label={[
					`View ${file.name || file.path ? title : "image"}`,
					...facts,
					loading ? "loading" : "not loaded",
				].join(", ")}
				className={`h-24 min-w-24 max-w-full shrink-0 overflow-hidden rounded-lg text-th-text-muted text-xs sm:h-32 ${loading ? "" : "border border-th-border border-dashed bg-th-bg-secondary hover:bg-th-bg-tertiary"}`}
				style={thumbStyle(file, true)}
			>
				{loading ? (
					<Skeleton className="h-full w-full rounded-lg" />
				) : (
					<span className="flex h-full flex-col items-center justify-center gap-1 p-1">
						<Image className="size-5" aria-hidden="true" />
						{facts.join(" · ")}
					</span>
				)}
			</button>
		);
	};

	return (
		<>
			<div
				ref={boxRef}
				tabIndex={-1}
				className="flex max-w-full shrink-0 rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-th-accent"
			>
				{entry()}
			</div>
			{viewing && (
				<MediaViewer
					item={{
						kind: "image",
						name: title,
						saveAs: attachmentFileName(block),
						mime: loaded?.file.mime ?? file.mime,
						size: loaded?.file.size ?? file.size ?? 0,
						source: view?.kind === "image" ? view.source : null,
						failure: failure
							? { reason: failure.reason, onRetry: retry }
							: undefined,
						dimensions:
							file.width && file.height
								? { width: file.width, height: file.height }
								: undefined,
					}}
					openInFiles={openInFiles}
					onClose={() => setViewing(false)}
				/>
			)}
		</>
	);
}

/**
 * Keeps the keyboard at the entry while what is in it is replaced: the box that
 * was pressed is another element by the time the viewer hands focus back to it,
 * and one focused as its load settles goes away under the focus.
 */
function useFocusKept(
	boxRef: React.RefObject<HTMLDivElement | null>,
	/** Whether the focus was in the box as its state changed. */
	heldRef: React.RefObject<boolean>,
	status: string | undefined,
	viewing: boolean,
) {
	const claim = useCallback(() => {
		if (document.activeElement !== document.body) return;
		const box = boxRef.current;
		const button = box?.querySelector<HTMLElement>("button:not([disabled])");
		(button ?? box)?.focus({ preventScroll: true });
	}, [boxRef]);

	// biome-ignore lint/correctness/useExhaustiveDependencies: the status is what replaces the element
	useLayoutEffect(() => {
		if (!heldRef.current) return;
		heldRef.current = false;
		claim();
	}, [status, claim, heldRef]);

	const wasViewingRef = useRef(false);
	useEffect(() => {
		if (wasViewingRef.current && !viewing) claim();
		wasViewingRef.current = viewing;
	}, [viewing, claim]);
}

export default RecordImageEntry;
