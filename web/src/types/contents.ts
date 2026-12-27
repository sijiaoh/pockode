/**
 * `link` is a symlink that cannot be followed (`Link.state` says why). A link
 * that can be followed has its target's type, and `link` beside it.
 */
export type EntryType = "file" | "dir" | "link";

/** What following a symlink leads to; the server decides (docs/symlinks.md). */
export type LinkState =
	| "ok"
	| "cycle"
	| "broken"
	| "loop"
	| "outside"
	| "unsupported";

export interface Link {
	/** The link's own content, verbatim; sent even for `outside`. */
	target: string;
	state: LinkState;
	/** Project-relative real path, only for `ok` and `cycle`; may be `""`. */
	resolved?: string;
}
/**
 * `none` means the server sent no content; `omitted` says why. `http` means
 * the content is media — a raster image, audio or video — whose bytes are read
 * over HTTP: a raster image from the `raw_path` beside it, audio and video
 * through a raw capability asked for its `ContentOrigin`. Kept off the
 * WebSocket so one file cannot hold up every other message behind it.
 */
export type Encoding = "text" | "http" | "none";
/**
 * Why a response carries no content. Shared with the content blocks an agent
 * produces (`FileBlock.omitted`), which is the same statement about the same
 * kind of thing — one vocabulary rather than two that drift.
 */
export type OmitReason =
	| "too_large"
	| "binary"
	| "unavailable"
	| "not_fetched"
	| "not_loaded";

export interface Entry {
	name: string;
	type: EntryType;
	path: string;
	/** Set on every symlink and on nothing else. */
	link?: Link;
}

/**
 * What `file.get` answers for a symlink that cannot be followed: the link
 * itself, with no content. An answer, not an error.
 */
export interface LinkResult extends Entry {
	type: "link";
	link: Link;
}

export interface FileContent {
	name: string;
	type: "file";
	path: string;
	size: number;
	/** Detected from the file's bytes, not its extension. Always present. */
	mime: string;
	/** Empty unless `encoding` is `text`. */
	content: string;
	encoding: Encoding;
	omitted?: OmitReason;
	/** Size ceiling that kept the content out; only sent with `too_large`. */
	limit?: number;
	/** Set when the path asked for is a symlink followed to this file. */
	link?: Link;
	/**
	 * A work-directory file's version (mtime and size), the same for as long as
	 * the file is unchanged. Absent for attachments and commit files, which
	 * never change.
	 */
	version?: string;
	/**
	 * Where an `<img>` loads a raster image from: a raw capability path on this
	 * server, scoped to this one file (or this attachment store) and carrying
	 * `version` in its query, so an edited file is a new URL. Load it with
	 * `apiUrl`. Only on `http`-encoded raster images.
	 */
	raw_path?: string;
}

/**
 * Where a `FileContent` came from, which is also where its bytes are read —
 * directly for an `http` image, through a raw capability for anything a
 * browser element loads by itself: the server sends no URL, so the reader
 * names the same thing over HTTP that it asked about over the WebSocket.
 */
export type ContentOrigin =
	/** A file in the work directory, as `file.get` describes it. */
	| { kind: "file"; path: string }
	/** A file as a commit left it, as `git.show.file` describes it. */
	| { kind: "commit"; hash: string; path: string }
	/**
	 * Content a chat event references, as `attachment.get` or — for a
	 * transcript read from outside its worktree — `session_view.attachment`
	 * describes it. `worktree` is the one it was described from, fixed then:
	 * the session lives there, and a read that starts after a worktree switch
	 * must not go looking for it in the new one.
	 */
	| { kind: "attachment"; sessionId: string; id: string; worktree: string };

/**
 * Content with a tree around it — a work directory or a commit — which is what
 * a page needs for its assets and a root capability reaches. An
 * attachment store is flat.
 */
export type TreeOrigin = Exclude<ContentOrigin, { kind: "attachment" }>;

export type ContentsResponse = Entry[] | FileContent | LinkResult;

export function isFileContent(
	response: ContentsResponse,
): response is FileContent {
	return !Array.isArray(response) && response.type === "file";
}

export function isLinkResult(
	response: ContentsResponse,
): response is LinkResult {
	return !Array.isArray(response) && response.type === "link";
}
