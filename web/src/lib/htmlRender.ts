import type { ContentPart } from "../types/message";
import { splitNativePath } from "../utils/path";
import { pockodeTool } from "./pockodeTool";
import { toolRunLook } from "./toolRun";

/** Pockode's own page tools, by both names each arrives under (`pockodeTool`). */
type PageTool = "html_render" | "html_edit" | "html_get";

function pageTool(toolName: string): PageTool | null {
	const tool = pockodeTool(toolName);
	return tool === "html_render" || tool === "html_edit" || tool === "html_get"
		? tool
		: null;
}

export function isHtmlRenderTool(toolName: string): boolean {
	return pageTool(toolName) === "html_render";
}

/** Draws a new page from an earlier one; its input holds edits, not the page. */
export function isHtmlEditTool(toolName: string): boolean {
	return pageTool(toolName) === "html_edit";
}

/** Reads a page back for the agent; it draws nothing. */
export function isHtmlGetTool(toolName: string): boolean {
	return pageTool(toolName) === "html_get";
}

/**
 * Whether the part is drawn as an HTML card rather than a row. Only once it
 * has succeeded, which includes finishing after the Stop: running, failed or
 * cut short it is a call like any other, and a page that never arrived is no
 * part of the reply. A call whose page is read from the server
 * (`readsStoredPage`) needs the id of the page it stored as well, since that
 * id is the only way to its page; an inline `html_render` carries its page in
 * its input, so one from before pages had ids is still a card.
 */
export function isHtmlRenderCard(part: ContentPart): boolean {
	if (part.type !== "tool_call" || toolRunLook(part.tool) !== "success") {
		return false;
	}
	const tool = pageTool(part.tool.name);
	if (tool === null || tool === "html_get") return false;
	return !readsStoredPage(tool, part.tool.input) || !!part.tool.htmlPage;
}

/**
 * Whether a call's page is the one the server stored rather than its input:
 * an edit's input holds only the edits, and a render by `path` names a file
 * the server read once, at the call — the file may have changed since.
 */
export function readsStoredPage(
	tool: "html_render" | "html_edit",
	input: unknown,
): boolean {
	return tool === "html_edit" || htmlRenderInput(input).path !== "";
}

function asRecord(input: unknown): Record<string, unknown> {
	return (input && typeof input === "object" ? input : {}) as Record<
		string,
		unknown
	>;
}

function str(value: unknown): string {
	return typeof value === "string" ? value : "";
}

export interface HtmlRenderInput {
	title: string;
	html: string;
	/** The project file the page was drawn from, in place of `html`. */
	path: string;
}

export function htmlRenderInput(input: unknown): HtmlRenderInput {
	const obj = asRecord(input);
	return { title: str(obj.title), html: str(obj.html), path: str(obj.path) };
}

export interface HtmlEditInput {
	/** The page the edits apply to. */
	base: string;
	/** The new page's title; empty keeps the base's. */
	title: string;
}

export function htmlEditInput(input: unknown): HtmlEditInput {
	const obj = asRecord(input);
	return { base: str(obj.base), title: str(obj.title) };
}

export function htmlGetInput(input: unknown): { id: string } {
	return { id: str(asRecord(input).id) };
}

/** A Windows drive, the first segment of an absolute path there. */
const DRIVE = /^[a-z]:$/i;

function escapeRegExp(text: string): string {
	return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/**
 * Where a URL starts that the browser loads by itself: an attribute that
 * names one, or a CSS `url()`, quoted or not.
 */
const URL_START = String.raw`(\s(?:src|href|poster|data|srcset|xlink:href)\s*=\s*["']?|url\(\s*["']?)`;

/**
 * `html` with each absolute path into `workDir` made relative, so that against
 * the page's base (`HtmlFrame`) — the root of the worktree, or `dir` beneath
 * it for a page drawn from a project file — it names the file it means: agents
 * write the full path they saved a file to, and a file opened on its own
 * finds the files its absolute paths name. Only right after a URL attribute's
 * `=` or a CSS `url(` — bare or as a `file:` URL, with either separator —
 * wherever that text stands; a path anywhere else, in prose or as a script's
 * own string, is left as written, since a script cannot be told from text.
 * Windows paths compare without case, as the file system does.
 */
export function projectRelativeHtml(
	html: string,
	workDir: string,
	dir = "",
): string {
	const parts = splitNativePath(workDir);
	if (parts.length === 0) return html;
	const windows = DRIVE.test(parts[0]);
	const lead = windows ? "(?:file:///?|/)?" : "(?:file://)?/";
	const workDirPattern = parts.map(escapeRegExp).join("[/\\\\]");
	// Attribute names are matched without case; a Unix path is then held to
	// its own.
	const prefix = new RegExp(
		`${URL_START}${lead}(${workDirPattern})[/\\\\]`,
		"gi",
	);
	const exact = parts.join("/");
	const toRoot = "../".repeat(dir === "" ? 0 : dir.split("/").length);
	return html.replace(prefix, (match, start: string, path: string) =>
		windows || splitNativePath(path).join("/") === exact
			? start + toRoot
			: match,
	);
}
