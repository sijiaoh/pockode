import { ImageOff } from "lucide-react";
import type { CSSProperties } from "react";
import {
	useAttachmentContent,
	useAttachmentOrigin,
} from "../../hooks/useAttachmentContent";
import { useImage } from "../../hooks/useImage";
import { useInView } from "../../hooks/useInView";
import type { AttachmentSource, FileBlock } from "../../types/content";
import {
	attachmentDetail,
	attachmentFileName,
	attachmentName,
	omittedLabel,
} from "../../utils/attachment";
import { getFileViewState } from "../../utils/fileView";
import type { MediaItem } from "../Media";
import AttachmentChip from "../ui/AttachmentChip";
import Skeleton from "../ui/Skeleton";
import NotAFileChip from "./NotAFileChip";
import PlayableEntry from "./PlayableEntry";

/** Fallback shape for an image whose dimensions the agent did not report. */
const FALLBACK_ASPECT = 4 / 3;

interface Props {
	file: FileBlock;
	source: AttachmentSource;
	/** Hands over what the media viewer shows for this image. */
	onOpen: (item: MediaItem) => void;
	/** Opens the path in Files, for one that turns out not to be a file. */
	onOpenInFiles?: () => void;
	/**
	 * As wide at least as the box a record's image waits in, which this then
	 * takes the place of (`RecordImageEntry`).
	 */
	wide?: boolean;
}

/** The box's width: from its height, by the image's shape. */
export function thumbStyle(file: FileBlock, wide?: boolean): CSSProperties {
	return {
		aspectRatio:
			file.width && file.height ? file.width / file.height : FALLBACK_ASPECT,
		minWidth: wide ? "6rem" : undefined,
	};
}

/**
 * One image in a tool result's attachment strip.
 *
 * Nothing is read until the thumbnail is scrolled into view — neither the
 * description nor the bytes: paging back through a transcript puts every image
 * the session ever produced into the DOM, and reading them all would spend the
 * connection on pictures nobody looked at.
 *
 * It renders through `<img>`, which is also what keeps an SVG safe: a browser
 * refuses scripts and external references in an image loaded that way, so
 * content from a tool never becomes content of this document. A raster image
 * is loaded from its raw capability URL (`useImage`); every attachment of the
 * session shares one capability, so a transcript of dozens of images spends
 * one, not one each.
 */
function AttachmentThumb({ file, source, onOpen, onOpenInFiles, wide }: Props) {
	const { ref, inView } = useInView<HTMLDivElement>();
	const origin = useAttachmentOrigin(source);
	const { data, error, refetch, notAFile } = useAttachmentContent(
		source,
		inView,
	);
	const view = data ? getFileViewState(data, origin) : null;
	const image = useImage(view?.kind === "image" ? view.source : null, inView);

	const name = attachmentName(file);
	const style = thumbStyle(file, wide);

	if (notAFile) {
		return (
			<NotAFileChip
				name={name}
				notAFile={notAFile}
				onOpenInFiles={onOpenInFiles}
			/>
		);
	}

	if (error || image.status === "failed") {
		// A description that failed is read again; an image that failed is
		// loaded again, which a decode failure answers from the browser's cache.
		const readError = error ?? image.error;
		return (
			<AttachmentChip
				icon={ImageOff}
				iconClassName="text-th-error"
				title={name}
				detail={readError ? "Couldn't load image" : "Image can't be displayed"}
				tooltip={readError?.message}
				action={{
					label: "Retry",
					onClick: error ? () => void refetch() : image.retry,
				}}
			/>
		);
	}

	// A block the agent gave no type for is tried as an image (`previewsAsImage`),
	// and may turn out to be a video or audio. Its box changes shape here, once;
	// a typed block is routed to its own entry before anything loads.
	if (view?.kind === "video" || view?.kind === "audio") {
		return (
			<PlayableEntry
				file={file}
				source={source}
				kind={view.kind}
				onOpen={onOpen}
				onOpenInFiles={onOpenInFiles}
			/>
		);
	}

	// What arrived is not something the strip can draw — too large to send, or
	// not the image the agent's media type claimed. Why is what the reader needs
	// here, so the server's reason wins over the description; and where it sent
	// no reason, saying only its size would read as nothing being wrong. That
	// case is the same as a `binary` omission — content is there and none of it
	// can be drawn — so it is deliberately the same words.
	if (data && view && view.kind !== "image") {
		return (
			<AttachmentChip
				icon={ImageOff}
				title={name}
				detail={omittedLabel(data) ?? "Can't be previewed"}
				tooltip={attachmentDetail(file) || undefined}
			/>
		);
	}

	// The box is the same size in every state below — height from the class,
	// width from the aspect ratio — so the strip does not resize when the bytes
	// land, which is what would move the transcript under the reader. 96px is
	// about as tall as a thumbnail can be before one ordinary read fills half a
	// phone screen; a wider screen can afford 128.
	//
	// The two bounds are for the shapes a screenshot can take: a wide banner
	// would otherwise run to thousands of pixels of horizontal scrolling, and a
	// tall crop would come out a sliver too narrow to tap. Inside them the image
	// is letterboxed rather than cropped, which is what `object-contain` is for.
	//
	// Written out in both branches rather than shared through a constant: the
	// hit-area scan reads the height off the class list at the call site, and a
	// height arriving through a variable is a height it cannot check.
	if (!image.src || view?.kind !== "image") {
		return (
			<div
				ref={ref}
				className="h-24 min-w-11 max-w-full shrink-0 overflow-hidden rounded-lg sm:h-32"
				style={style}
			>
				<Skeleton className="h-full w-full rounded-lg" label={name} />
			</div>
		);
	}

	const loading = image.status === "loading";
	return (
		<button
			type="button"
			onClick={() =>
				onOpen({
					kind: "image",
					name,
					saveAs: attachmentFileName(file),
					mime: view.mime,
					size: view.size,
					source: view.source,
					dimensions:
						file.width && file.height
							? { width: file.width, height: file.height }
							: undefined,
				})
			}
			// Nothing to open until the picture is here: the viewer would only
			// load the same URL a second time over.
			disabled={loading}
			aria-haspopup="dialog"
			aria-label={`View ${name}`}
			// The secondary background is what keeps a transparent PNG legible in
			// both themes; `object-contain` keeps a wide screenshot from being
			// cropped to a square.
			className="relative h-24 min-w-11 max-w-full shrink-0 overflow-hidden rounded-lg border border-th-border bg-th-bg-secondary pointer-fine:cursor-zoom-in sm:h-32"
			style={style}
		>
			<img
				key={image.attempt}
				src={image.src}
				alt={name}
				// The URL is a credential: dragged out, it would hand every
				// attachment of the session to wherever it is dropped.
				draggable={false}
				onLoad={image.onLoad}
				onError={image.onError}
				// Hidden rather than unmounted while it loads: when a browser
				// decodes a `display: none` image is up to the browser.
				className={`h-full w-full object-contain ${loading ? "invisible" : ""}`}
			/>
			{loading && (
				// The button keeps the name; this is decoration.
				<Skeleton className="absolute inset-0 rounded-lg" />
			)}
		</button>
	);
}

export default AttachmentThumb;
