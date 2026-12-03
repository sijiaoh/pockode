import { isAppPath } from "../lib/routes";
import { relativeToWorkDir, splitNativePath, splitPath } from "./path";

/**
 * What a target written in Markdown names — an image's `src` or a link's
 * `href`, by the one rule both follow (docs/markdown-images-ui.md#where-the-bytes-come-from).
 * `name` is the file name — the last segment of the path or URL — which stands
 * in for an image's missing alt text.
 */
export type MarkdownTarget =
	/** A work-directory file, by its relative path in Pockode's slash form. */
	| { kind: "workspace"; path: string; name: string }
	/** A path that leaves the work directory, which is never read. */
	| { kind: "outside"; name: string }
	| { kind: "external"; url: string; name: string }
	/**
	 * Any scheme but http(s), or no path at all (`""`, `#top`): an image drops
	 * it, never handing it to the DOM.
	 */
	| { kind: "unsupported"; name: string };

const SCHEME = /^([a-z][a-z0-9+.-]*):/i;
/** A Windows absolute path, which would otherwise read as a one-letter scheme. */
const DRIVE = /^[a-z]:[\\/]/i;

function isAbsolute(path: string): boolean {
	return path.startsWith("/") || path.startsWith("\\") || DRIVE.test(path);
}

function lastSegment(path: string): string {
	return splitNativePath(path).at(-1) ?? "";
}

function decode(text: string): string {
	try {
		return decodeURIComponent(text);
	} catch {
		return text;
	}
}

function external(url: string): MarkdownTarget {
	try {
		const parsed = new URL(url);
		return {
			kind: "external",
			url: parsed.href,
			name: lastSegment(decode(parsed.pathname)) || parsed.host,
		};
	} catch {
		return { kind: "unsupported", name: "" };
	}
}

/**
 * `segments` with `.` dropped and `..` applied, or null when a `..` climbs above
 * the first of them — out of the work directory.
 */
function normalize(segments: string[]): string[] | null {
	const result: string[] = [];
	for (const segment of segments) {
		if (segment === ".") continue;
		if (segment === "..") {
			if (result.length === 0) return null;
			result.pop();
		} else {
			result.push(segment);
		}
	}
	return result;
}

/**
 * `target` as written in the Markdown, resolved against `baseDir` — the
 * work-directory-relative directory the text belongs to, empty for the root,
 * null for text that lives outside the work directory, whose relative targets
 * are outside it too.
 *
 * A path's `?query` and `#fragment` are dropped and its percent-escapes decoded
 * first: the Markdown parser escapes a space in `<my shot.png>`, and the file is
 * still called `my shot.png`.
 */
export function resolveMarkdownTarget(
	target: string,
	baseDir: string | null,
	workDir: string,
): MarkdownTarget {
	const raw = target.trim();
	if (raw.startsWith("//")) return external(`https:${raw}`);
	const scheme = DRIVE.test(raw) ? undefined : SCHEME.exec(raw)?.[1];
	if (scheme) {
		const lower = scheme.toLowerCase();
		return lower === "http" || lower === "https"
			? external(raw)
			: { kind: "unsupported", name: "" };
	}

	const path = decode(raw.replace(/[?#][\s\S]*$/, ""));
	const name = lastSegment(path);
	if (isAbsolute(path)) {
		const relative = relativeToWorkDir(path, workDir);
		const segments = relative === null ? null : normalize(relative.split("/"));
		return segments?.length
			? { kind: "workspace", path: segments.join("/"), name }
			: { kind: "outside", name };
	}

	if (path === "") return { kind: "unsupported", name: "" };
	if (baseDir === null) return { kind: "outside", name };
	const segments = normalize([
		...splitNativePath(baseDir),
		...splitNativePath(path),
	]);
	// Nothing left is the work directory itself, which is not a file.
	return segments?.length
		? { kind: "workspace", path: segments.join("/"), name }
		: { kind: "outside", name };
}

/**
 * The base directory for Markdown read from the file at `filePath`: the file's
 * own directory, as a README's images and links are written relative to it.
 *
 * `filePath` is either a work-directory-relative path (Files) or a tool call's
 * native path (the transcript), which is absolute and may lie outside the work
 * directory — null then, see `resolveMarkdownTarget`.
 */
export function markdownFileBaseDir(
	filePath: string,
	workDir: string,
): string | null {
	const relative = isAbsolute(filePath)
		? relativeToWorkDir(filePath, workDir)
		: splitNativePath(filePath).join("/");
	return relative === null ? null : splitPath(relative).directory;
}

/**
 * What a Markdown link leads to, and so how it is followed
 * (docs/markdown-images-ui.md#links).
 */
export type MarkdownLinkTarget =
	/**
	 * A work-directory path, opened in Files — a folder there lists — at
	 * `line` when the fragment names one (`#L10`; a range `#L10-L20` opens at
	 * its first line).
	 */
	| { kind: "file"; path: string; line?: number }
	/**
	 * A page of this app, by its same-origin URL: `href` is the path, query and
	 * fragment, ready to navigate to.
	 */
	| { kind: "route"; href: string }
	/** An http(s) URL anywhere else, for a new tab. */
	| { kind: "external"; url: string }
	/**
	 * Another scheme (`mailto:`), or a bare fragment (`#section`, a GFM
	 * footnote) within the page, left to the browser — neither loads the app.
	 */
	| { kind: "other"; href: string }
	/**
	 * Nothing this app can open: a path outside the work directory, the work
	 * directory itself, nothing at all. Following it would only load the app
	 * again.
	 */
	| { kind: "unreachable" };

/** Where a link is read: what `resolveMarkdownTarget` takes, and the app's. */
export interface MarkdownLinkBase {
	baseDir: string | null;
	workDir: string;
	/** The app's origin (`location.origin`), which tells its own URLs apart. */
	origin: string;
}

const LINE_FRAGMENT = /^L(\d+)(?:-L\d+)?$/;

function fragmentLine(target: string): number | undefined {
	const hash = target.indexOf("#");
	if (hash === -1) return undefined;
	const line = LINE_FRAGMENT.exec(target.slice(hash + 1))?.[1];
	return line && Number(line) > 0 ? Number(line) : undefined;
}

/**
 * `href` as written in the Markdown — after react-markdown's own URL
 * sanitizing — read the way an image's `src` is (`resolveMarkdownTarget`),
 * except that an http(s) URL on the app's own origin is one of its pages when
 * its path is a route. A bare absolute path stays a filesystem path, as it is
 * for an image: `/works` written alone is a directory, not the page.
 */
export function resolveMarkdownLink(
	href: string,
	{ baseDir, workDir, origin }: MarkdownLinkBase,
): MarkdownLinkTarget {
	const target = resolveMarkdownTarget(href, baseDir, workDir);
	switch (target.kind) {
		case "workspace": {
			const line = fragmentLine(href);
			return line === undefined
				? { kind: "file", path: target.path }
				: { kind: "file", path: target.path, line };
		}
		case "outside":
			return { kind: "unreachable" };
		case "external": {
			const url = new URL(target.url);
			return url.origin === origin && isAppPath(url.pathname)
				? { kind: "route", href: url.pathname + url.search + url.hash }
				: { kind: "external", url: target.url };
		}
		case "unsupported": {
			const raw = href.trim();
			if (raw.startsWith("#") && raw.length > 1)
				return { kind: "other", href: raw };
			const scheme = SCHEME.exec(raw)?.[1].toLowerCase();
			// An http(s) URL lands here only when it does not parse.
			return scheme && scheme !== "http" && scheme !== "https"
				? { kind: "other", href: raw }
				: { kind: "unreachable" };
		}
	}
}
