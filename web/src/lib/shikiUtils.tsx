import { getDiffViewHighlighter } from "@git-diff-view/shiki";
import { canWriteClipboard, useIsExpanded } from "@pockode/shared";
import type { Element, ElementContent } from "hast";
import * as React from "react";
import { useShikiHighlighter } from "react-shiki";
import {
	type BundledLanguage,
	bundledLanguagesInfo,
	createCssVariablesTheme,
	createHighlighter,
	type Highlighter,
	type ShikiTransformer,
	type ThemedToken,
} from "shiki";
import { CopyButton } from "../components/ui/CopyButton";
import { splitNativePath } from "../utils/path";
import {
	type LineMark,
	NUMBERED_CODE_CLASS,
	WRAPPED_NUMBERED_CLASS,
} from "./codeRows";
import {
	highlighter as hljsHighlighter,
	hljsLanguageForExtension,
	isHljsLanguage,
	loadHljsLanguage,
} from "./diffFallbackHighlighter";
import { fileLineCount } from "./textLines";

export const CODE_FONT_SIZE_MOBILE = 12;
export const CODE_FONT_SIZE_DESKTOP = 13;

/**
 * Extensions that name none of shiki's language ids or aliases. shiki keys its
 * languages by name, so `rs` and `yml` resolve on their own but `h` and `hpp`
 * do not. These are the extensions highlight.js knows that shiki's names miss,
 * mapped to the shiki grammar for the same language: diffs used to fall back
 * to highlight.js by extension, and a file it coloured must stay coloured.
 * `m` is the one exception, Objective-C where highlight.js read Mercury.
 */
const EXTRA_EXTENSIONS: Record<string, string> = {
	h: "c",
	cc: "cpp",
	cxx: "cpp",
	hh: "cpp",
	hpp: "cpp",
	hxx: "cpp",
	"h++": "cpp",
	ino: "cpp",
	m: "objective-c",
	mm: "objective-cpp",
	svg: "xml",
	xsd: "xml",
	plist: "xml",
	xhtml: "xml",
	rss: "xml",
	atom: "xml",
	xjb: "xml",
	wsf: "xml",
	ex: "elixir",
	exs: "elixir",
	pl: "perl",
	pm: "perl",
	gemspec: "ruby",
	podspec: "ruby",
	thor: "ruby",
	irb: "ruby",
	mk: "make",
	mak: "make",
	patch: "diff",
	gradle: "groovy",
	jsp: "java",
	ml: "ocaml",
	mli: "ocaml",
	cr: "crystal",
	feature: "gherkin",
	pas: "pascal",
	dpr: "pascal",
	dfm: "pascal",
	hx: "haxe",
	scm: "scheme",
	pp: "puppet",
	sv: "system-verilog",
	svh: "system-verilog",
	vbs: "vb",
	mkd: "markdown",
	mkdown: "markdown",
	cson: "coffee",
	iced: "coffee",
	as: "actionscript-3",
	edn: "clojure",
	tk: "tcl",
	st: "smalltalk",
	do: "stata",
	ado: "stata",
	gyp: "python",
	pgsql: "sql",
	postgres: "sql",
	postgresql: "sql",
	mma: "wolfram",
	mathematica: "wolfram",
	actionscript: "actionscript-3",
	apacheconf: "apache",
	osascript: "applescript",
	arduino: "cpp",
	autohotkey: "ahk",
	delphi: "pascal",
	django: "jinja",
	dos: "bat",
	fortran: "fortran-free-form",
	golang: "go",
	htmlbars: "handlebars",
	https: "http",
	hylang: "hy",
	pluto: "lua",
	nginxconf: "nginx",
	nixos: "nix",
	objectivec: "objective-c",
	"obj-c": "objective-c",
	"obj-c++": "objective-cpp",
	"objective-c++": "objective-cpp",
	pwsh: "powershell",
	ipython: "python",
	qt: "qml",
	craftcms: "twig",
	vbnet: "vb",
	vbscript: "vb",
};

/** Files known by their whole name, which has no extension to go by. */
const FILE_NAMES: Record<string, string> = {
	dockerfile: "docker",
	containerfile: "docker",
	gemfile: "ruby",
	rakefile: "ruby",
	podfile: "ruby",
	brewfile: "ruby",
	vagrantfile: "ruby",
	"cmakelists.txt": "cmake",
};

const EXT_MAP: Record<string, string> = { ...EXTRA_EXTENSIONS };
for (const lang of bundledLanguagesInfo) {
	EXT_MAP[lang.id] = lang.id;
	if (lang.aliases) {
		for (const alias of lang.aliases) {
			EXT_MAP[alias] = lang.id;
		}
	}
}

/**
 * The shiki language a file is written in, or undefined for one shiki has no
 * grammar for. The one place a path becomes a language: every view that
 * colours a file — viewer, editor, diff, conflict — asks here, so a file reads
 * the same in each. A diff asks through `getDiffLanguageFromPath`, which adds
 * only the languages shiki has no grammar for.
 */
export function getLanguageFromPath(path: string): string | undefined {
	const fileName = baseName(path);
	const byName = FILE_NAMES[fileName.toLowerCase()];
	if (byName) return byName;
	if (fileName.startsWith(".env")) return "shellscript";

	const ext = fileExtension(fileName);
	return ext ? EXT_MAP[ext] : undefined;
}

/** A file name's extension, or the whole name when it has none. */
function fileExtension(fileName: string): string | undefined {
	return fileName.split(".").pop()?.toLowerCase();
}

function baseName(path: string): string {
	// Callers pass both kinds of path: a tool result's native `file_path` (which
	// is backslash-separated on Windows) and a slash-separated path from
	// Pockode's own API. Splitting on either separator is correct for both.
	return splitNativePath(path).pop() ?? "";
}

export function isMarkdownFile(path: string): boolean {
	const ext = path.split(".").pop()?.toLowerCase();
	return ext === "md" || ext === "mdx";
}

type ShikiDiffHighlighter = Awaited<ReturnType<typeof getDiffViewHighlighter>>;

/** What a diff is drawn with: shiki's adapter, or the highlight.js fallback. */
export type DiffHighlighter = ShikiDiffHighlighter | typeof hljsHighlighter;

/**
 * What a diff is coloured as when there is no grammar for it: shiki's plain
 * text, which it draws without a grammar at all.
 */
const DIFF_PLAIN_LANGUAGE = "txt";

export type DiffLanguage = { highlighter: DiffHighlighter; language: string };

/**
 * The language a diff of `path` is coloured as: shiki's, as everywhere else,
 * or for a language shiki has no grammar for, highlight.js's — diffs were
 * coloured by highlight.js before shiki, and a file it coloured stays so.
 */
export function getDiffLanguageFromPath(path: string): string | undefined {
	const shiki = getLanguageFromPath(path);
	if (shiki) return shiki;
	const ext = fileExtension(baseName(path));
	return ext ? hljsLanguageForExtension(ext) : undefined;
}

let highlighterPromise: Promise<ShikiDiffHighlighter> | null = null;
let readyHighlighter: ShikiDiffHighlighter | null = null;
/** Grammars being fetched, so diffs opened together fetch each once. */
const diffLanguageLoads = new Map<string, Promise<unknown>>();

function getDiffHighlighter() {
	if (!highlighterPromise) {
		const loading = getDiffViewHighlighter().then((adapter) => {
			readyHighlighter = withPlainText(adapter);
			return readyHighlighter;
		});
		// Not remembered when it fails, like a grammar: the next diff tries again.
		loading.catch(() => {
			if (highlighterPromise === loading) highlighterPromise = null;
		});
		highlighterPromise = loading;
	}
	return highlighterPromise;
}

/**
 * The adapter, answering for plain text and never throwing. The library hands
 * any language the adapter says it lacks to highlight.js — and the adapter's
 * check throws for one shiki has not loaded, plain text included, since shiki
 * keeps no grammar for it.
 *
 * Derived rather than wrapped in a Proxy: the adapter's members are
 * non-configurable, which a Proxy may not report differently.
 */
function withPlainText(adapter: ShikiDiffHighlighter): ShikiDiffHighlighter {
	return Object.create(adapter, {
		hasRegisteredCurrentLang: {
			value: (language: string) => {
				if (language === DIFF_PLAIN_LANGUAGE) return true;
				try {
					return adapter.hasRegisteredCurrentLang(language);
				} catch {
					return false;
				}
			},
		},
	});
}

/**
 * What `getDiffHighlighterFor` would answer, when it can be had without
 * waiting: the highlighter is up and the grammar is in. Lets a diff in a
 * language already seen draw at once, with no loading frame.
 */
export function getLoadedDiffHighlighter(
	language: string | undefined,
): DiffLanguage | null {
	if (language && isHljsLanguage(language)) {
		return hljsHighlighter.hasRegisteredCurrentLang(language)
			? { highlighter: hljsHighlighter, language }
			: null;
	}
	const highlighter = readyHighlighter;
	if (!highlighter) return null;
	if (!language) return { highlighter, language: DIFF_PLAIN_LANGUAGE };
	return highlighter.hasRegisteredCurrentLang(language)
		? { highlighter, language }
		: null;
}

/**
 * The highlighter for a diff in `language`, with its grammar loaded, and the
 * language to colour the diff as: `language` itself, or plain text when there
 * is none or its grammar fails to load. Never rejects: a diff that cannot be
 * coloured is still shown. The adapter preloads only a few dozen grammars, so
 * every other one is loaded here, once, on first use.
 */
export async function getDiffHighlighterFor(
	language: string | undefined,
): Promise<DiffLanguage> {
	const loaded = getLoadedDiffHighlighter(language);
	if (loaded) return loaded;
	if (language && isHljsLanguage(language)) {
		try {
			await loadHljsLanguage(language);
			return { highlighter: hljsHighlighter, language };
		} catch (error) {
			return plainText(`the ${language} grammar`, error);
		}
	}
	let highlighter: ShikiDiffHighlighter;
	try {
		highlighter = await getDiffHighlighter();
	} catch (error) {
		return plainText("the highlighter", error);
	}
	if (!language) return { highlighter, language: DIFF_PLAIN_LANGUAGE };
	try {
		await loadShikiGrammar(highlighter, language);
	} catch (error) {
		return plainText(`the ${language} grammar`, error);
	}
	return (
		getLoadedDiffHighlighter(language) ?? plainText(`the ${language} grammar`)
	);
}

function plainText(what: string, error?: unknown): DiffLanguage {
	console.error(`Diff: could not load ${what}; showing plain text`, error);
	return {
		// The fallback draws a language it has no grammar for as plain text, so
		// it stands in when shiki itself could not be had.
		highlighter: readyHighlighter ?? hljsHighlighter,
		language: DIFF_PLAIN_LANGUAGE,
	};
}

function loadShikiGrammar(highlighter: ShikiDiffHighlighter, language: string) {
	let loading = diffLanguageLoads.get(language);
	if (!loading) {
		// Async so that a load which throws rather than rejects is caught too:
		// an escaped error would leave the diff on its loading line forever.
		// Not remembered once settled: a grammar is a chunk fetched over the
		// network, and the next diff in this language may well get it.
		loading = (async () =>
			highlighter
				.getHighlighterEngine()
				?.loadLanguage(language as BundledLanguage))().finally(() =>
			diffLanguageLoads.delete(language),
		);
		diffLanguageLoads.set(language, loading);
	}
	return loading;
}

export function subscribeToDarkMode(callback: () => void) {
	const observer = new MutationObserver((mutations) => {
		for (const mutation of mutations) {
			if (mutation.attributeName === "class") {
				callback();
			}
		}
	});
	observer.observe(document.documentElement, { attributes: true });
	return () => observer.disconnect();
}

export function getIsDarkMode() {
	return document.documentElement.classList.contains("dark");
}

const cssVarTheme = createCssVariablesTheme({
	name: "css-variables",
	variablePrefix: "--shiki-",
});

const WORD = "code-word";
const SPACE_SPLIT = /(\s+)/;
/** The tab stop a `<pre>` uses unless told otherwise. */
const TAB_WIDTH = 8;

/**
 * How far a wrapped line's continuation is indented: 2ch past the line's own
 * indent, or nothing to set for an unindented line (index.css defaults
 * `--hang` to 2ch). An indented JSON key wrapped back to 2ch would read as a
 * shallower key.
 */
export function lineHang(line: string): string | undefined {
	const indent = /^[ \t]*/.exec(line)?.[0] ?? "";
	if (!indent) return undefined;
	let width = 0;
	for (const char of indent) width += char === "\t" ? TAB_WIDTH : 1;
	return `${width + 2}ch`;
}

/** The single text a shiki token holds, or null for any other shape. */
function tokenText(token: ElementContent): string | null {
	if (token.type === "text") return token.value;
	if (
		token.type === "element" &&
		token.children.length === 1 &&
		token.children[0].type === "text"
	) {
		return token.children[0].value;
	}
	return null;
}

/**
 * A wrapped block's lines with every run of non-space characters held together
 * as one `.code-word`, so the browser breaks the line only between words.
 *
 * Left to itself it also breaks after a hyphen, and in a command that splits
 * `--reporter=verbose` into `--` and `reporter=verbose` — which read as two
 * arguments, on the one screen where the command is being audited before it is
 * approved. No CSS turns the hyphen's break off on its own; holding the word
 * together does, and a word too long for a whole line still breaks inside
 * itself (index.css, `.code-word`).
 *
 * Done on shiki's tree because its tokens do not follow words: `--reporter`
 * and `=verbose` may be two colours of one word. A token of any shape but one
 * text is kept whole as it came — shiki emits none today, and splitting one
 * would drop whatever is past its first child.
 */
export const wordWrapTransformer: ShikiTransformer = {
	name: "pockode:word-wrap",
	line(node) {
		const children: ElementContent[] = [];
		let word: Element | null = null;
		let lineText = "";
		for (const token of node.children) {
			const text = tokenText(token);
			if (text === null) {
				word = null;
				children.push(token);
				continue;
			}
			lineText += text;
			for (const piece of text.split(SPACE_SPLIT)) {
				if (!piece) continue;
				if (/^\s/.test(piece)) {
					word = null;
					children.push({ type: "text", value: piece });
					continue;
				}
				if (!word) {
					word = {
						type: "element",
						tagName: "span",
						properties: { class: WORD },
						children: [],
					};
					children.push(word);
				}
				word.children.push(
					token.type === "element"
						? { ...token, children: [{ type: "text", value: piece }] }
						: { type: "text", value: piece },
				);
			}
		}
		node.children = children;
		const hang = lineHang(lineText);
		if (hang) node.properties.style = `--hang:${hang}`;
	},
	// The lines are blocks in a wrapped block (index.css), so the newline shiki
	// puts between them would be a blank line of its own — and so would the
	// empty line after a final newline, which a `<pre>` used to swallow.
	code(node) {
		const children = node.children.filter(
			(child) => !(child.type === "text" && child.value === "\n"),
		);
		const last = children[children.length - 1];
		if (last?.type === "element" && last.children.length === 0) children.pop();
		node.children = children;
	},
};

const WRAP_OPTIONS = { transformers: [wordWrapTransformer] };

/**
 * The tree `wordWrapTransformer` builds, for text shiki has not seen — before
 * it answers, or past the size it is allowed. The same shape, so a block does
 * not change height the moment its colours arrive.
 *
 * Without `words` the lines are left unsplit: text past the size shiki is
 * allowed is withheld from it to spare the main thread, and a span per word of
 * it would spend that saving on the DOM instead.
 */
export function WrappedPlain({
	text,
	words = true,
}: {
	text: string;
	words?: boolean;
}) {
	return (
		<code>
			{text
				.replace(/\n$/, "")
				.split("\n")
				.map((line, lineIndex) => {
					const hang = lineHang(line);
					return (
						<span
							// biome-ignore lint/suspicious/noArrayIndexKey: the lines of one fixed string
							key={lineIndex}
							className="line"
							style={
								hang ? ({ "--hang": hang } as React.CSSProperties) : undefined
							}
						>
							{words
								? line.split(SPACE_SPLIT).map((piece, index) =>
										index % 2 === 1 ? (
											piece
										) : piece ? (
											// biome-ignore lint/suspicious/noArrayIndexKey: as above
											<span key={index} className={WORD}>
												{piece}
											</span>
										) : null,
									)
								: line}
						</span>
					);
				})}
		</code>
	);
}

/**
 * A wrapped numbered block's text before shiki answers, or where the reader
 * chose it plain: shiki's own shape — an inline `.line` per line, split where
 * shiki splits and with its `\r` dropped as shiki drops it, `\n` between — so
 * the rows break where the coloured ones will and the landing need not wait
 * for colours. Each `.line` draws its own number (index.css).
 */
function NumberedLines({ text }: { text: string }) {
	return (
		<code>
			{text.split(/\r?\n/).map((line, index) => (
				// biome-ignore lint/suspicious/noArrayIndexKey: the lines of one fixed string
				<React.Fragment key={index}>
					{index > 0 && "\n"}
					<span className="line">{line}</span>
				</React.Fragment>
			))}
		</code>
	);
}

/**
 * Rows per gutter block. One block holding every number made 52ms frames at
 * 200k lines in Chromium; split this way they stay at a plain block's 19ms.
 */
const GUTTER_BLOCK_ROWS = 1000;

/**
 * The numbers beside a numbered block. They are generated content
 * (`attr(data-numbers)`, index.css), which no engine selects, copies or finds,
 * so a copied selection holds the code alone. Drawn from the line count, not
 * from shiki's lines, so it is there and final before the colours arrive.
 *
 * Under `wrap` the lines number themselves and the gutter is an empty column,
 * kept for its width, its hairline and the redrawn number of a mark.
 */
function LineGutter({
	count,
	wrap,
	mark,
	onMarkEnd,
}: {
	count: number;
	wrap: boolean;
	mark?: LineMark | null;
	onMarkEnd?: () => void;
}) {
	const blocks = React.useMemo(() => {
		const result: { start: number; numbers: string }[] = [];
		if (wrap) return result;
		for (let start = 1; start <= count; start += GUTTER_BLOCK_ROWS) {
			const end = Math.min(start + GUTTER_BLOCK_ROWS - 1, count);
			const numbers: number[] = [];
			for (let n = start; n <= end; n++) numbers.push(n);
			result.push({ start, numbers: numbers.join("\n") });
		}
		return result;
	}, [count, wrap]);
	return (
		<div className="code-gutter" aria-hidden="true">
			{blocks.map(({ start, numbers }) => (
				<span key={start} data-numbers={numbers} />
			))}
			{/* The number redrawn over the muted one, which no one number of the
			    generated blocks above can be styled as; generated content too, so
			    no find or copy picks it up. A <div>: `> span` draws numbers. */}
			{mark && (
				<div
					key={mark.key}
					className="line-arrival line-arrival--number"
					data-line={mark.line}
					style={lineArrivalBox(mark)}
					onAnimationEnd={onMarkEnd}
				/>
			)}
		</div>
	);
}

function lineArrivalBox({ top, height }: LineMark): React.CSSProperties {
	return { top, height };
}

/**
 * Two ways to wrap, one per kind of block. A snippet wraps as blocks of whole
 * words with a hanging indent, since nothing else marks where its lines start.
 * A numbered file wraps as inline lines that each draw their own number: the
 * number on a line's first row is what marks it, so the code neither hangs nor
 * holds its words together (docs/file.md).
 */
type CodeLayout =
	| {
			/**
			 * Break long lines instead of scrolling them. For text read end to end —
			 * a command being approved — not for code whose lines have to stay aligned.
			 */
			wrap?: boolean;
			lineNumbers?: false;
			mark?: undefined;
			onMarkEnd?: undefined;
	  }
	| {
			/**
			 * Break long lines instead of scrolling them sideways, each line
			 * numbered on its first row. Every line becomes an element, which the
			 * plain text past the highlight limit cannot afford: not for that.
			 */
			wrap?: boolean;
			/**
			 * Number the lines — unwrapped, in a gutter pinned to the left while the
			 * code scrolls sideways under it. For a whole file being
			 * read; a snippet, a diff or a conflict has numbers of its own or none
			 * worth reading. The block is drawn full-bleed, with no card corners.
			 */
			lineNumbers: true;
			/**
			 * Flash a line — band over every row of it, and its number — as the
			 * line a file was opened at.
			 * See `useLineLanding`, which supplies both.
			 */
			mark?: LineMark | null;
			/** The flash has ended; drop `mark`. */
			onMarkEnd?: () => void;
	  };

export function CodeHighlighter({
	children,
	language,
	plain = false,
	wrap = false,
	lineNumbers = false,
	mark,
	onMarkEnd,
	copyable: copyableProp = true,
}: {
	children: string;
	language?: string;
	/** Render the code as-is. Use for input too large to tokenize on the main thread. */
	plain?: boolean;
	/**
	 * Lay a copy button over the corner. Off where the block sits under a
	 * `BlockHeader` that carries one, which is the place that covers nothing.
	 */
	copyable?: boolean;
} & CodeLayout) {
	const isExpanded = useIsExpanded();
	// Decided here rather than left to the button, which draws nothing without
	// a clipboard: a wrapped block would still keep the corner's room clear.
	const copyable = copyableProp && canWriteClipboard();
	const lineCount = React.useMemo(
		() => (lineNumbers ? fileLineCount(children) : 0),
		[lineNumbers, children],
	);
	const fontSize = isExpanded ? CODE_FONT_SIZE_DESKTOP : CODE_FONT_SIZE_MOBILE;

	// Highlighting is synchronous CPU work proportional to the input, and awaiting
	// it does not spare the main thread — so the oversized input is withheld from
	// shiki rather than merely having its result discarded.
	const highlighted = useShikiHighlighter(
		plain ? "" : children,
		plain ? undefined : language,
		cssVarTheme,
		// A numbered block wraps shiki's lines as they come (`CodeLayout`).
		wrap && !lineNumbers ? WRAP_OPTIONS : undefined,
	);

	// On the wrapper, not the <pre>: a gutter beside it reads the same size.
	const style = { "--code-font-size": `${fontSize}px` } as React.CSSProperties;
	const preClass = lineNumbers
		? `code-block ${NUMBERED_CODE_CLASS}`
		: wrap
			? copyable
				? "code-block code-block--wrap code-block--corner"
				: "code-block code-block--wrap"
			: "code-block";

	const pre = (
		<pre className={preClass}>
			{(!plain && highlighted) ||
				(lineNumbers && wrap ? (
					<NumberedLines text={children} />
				) : wrap ? (
					<WrappedPlain text={children} words={!plain} />
				) : (
					<code>{children}</code>
				))}
		</pre>
	);

	return (
		<div
			className={
				lineNumbers && wrap
					? `code-block-wrapper ${WRAPPED_NUMBERED_CLASS}`
					: "code-block-wrapper"
			}
			style={style}
		>
			{copyable && (
				<CopyButton
					text={children}
					label="Copy code"
					className="code-copy-button"
				/>
			)}
			{lineNumbers ? (
				<div
					className="code-lines"
					// Both columns' width: the gutter's, and the numbers a wrapped
					// block's lines draw themselves.
					style={
						{
							"--line-digits": String(lineCount).length,
						} as React.CSSProperties
					}
				>
					<LineGutter
						count={lineCount}
						wrap={wrap}
						mark={mark}
						onMarkEnd={onMarkEnd}
					/>
					{mark && (
						<div
							key={mark.key}
							className="line-arrival line-arrival--band"
							style={lineArrivalBox(mark)}
							aria-hidden="true"
							onAnimationEnd={onMarkEnd}
						/>
					)}
					{pre}
				</div>
			) : (
				pre
			)}
		</div>
	);
}

// Editor highlighter with useSyncExternalStore pattern
let editorHighlighter: Highlighter | null = null;
let editorHighlighterPromise: Promise<Highlighter> | null = null;
let version = 0;
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
	listeners.add(listener);
	return () => listeners.delete(listener);
}

function notify() {
	version++;
	for (const listener of listeners) listener();
}

function getSnapshot() {
	return version;
}

async function ensureHighlighter(): Promise<Highlighter> {
	if (editorHighlighter) return editorHighlighter;
	if (!editorHighlighterPromise) {
		editorHighlighterPromise = createHighlighter({
			themes: [cssVarTheme],
			langs: [],
		}).then((hl) => {
			editorHighlighter = hl;
			notify();
			return hl;
		});
	}
	return editorHighlighterPromise;
}

async function ensureLanguage(language: string): Promise<void> {
	const hl = await ensureHighlighter();
	if (!hl.getLoadedLanguages().includes(language)) {
		try {
			await hl.loadLanguage(language as BundledLanguage);
			notify();
		} catch {
			// Language not supported
		}
	}
}

/** shiki's `FontStyle` flags. */
const ITALIC = 1;
const BOLD = 2;
const UNDERLINE = 4;

export function tokenStyle(token: ThemedToken): React.CSSProperties {
	const flags = token.fontStyle ?? 0;
	return {
		color: token.color,
		fontStyle: flags & ITALIC ? "italic" : undefined,
		fontWeight: flags & BOLD ? "bold" : undefined,
		textDecoration: flags & UNDERLINE ? "underline" : undefined,
	};
}

/**
 * Code's colours as tokens per line, for a view that draws its lines itself —
 * the full screen viewer's, which draws only the lines in view. Over the whole
 * text at once, because a line's colours depend on the lines before it (an
 * open comment). Null for a language shiki does not know.
 */
export async function highlightLines(
	code: string,
	language: string,
): Promise<ThemedToken[][] | null> {
	await ensureLanguage(language);
	const hl = await ensureHighlighter();
	if (!hl.getLoadedLanguages().includes(language)) return null;
	return hl.codeToTokens(code, {
		lang: language as BundledLanguage,
		theme: cssVarTheme.name ?? "css-variables",
	}).tokens;
}

/**
 * Hook for syntax highlighting in an editor.
 * Returns a synchronous highlight function for use with react-simple-code-editor.
 */
export function useEditorHighlight(
	language?: string,
): (code: string) => string {
	React.useSyncExternalStore(subscribe, getSnapshot);

	React.useEffect(() => {
		if (language) ensureLanguage(language);
	}, [language]);

	return React.useCallback(
		(code: string) => {
			if (!editorHighlighter || !language) return escapeHtml(code);
			try {
				const html = editorHighlighter.codeToHtml(code, {
					lang: language,
					theme: "css-variables",
				});
				const match = html.match(/<code[^>]*>([\s\S]*)<\/code>/);
				return match?.[1] ?? escapeHtml(code);
			} catch {
				return escapeHtml(code);
			}
		},
		[language],
	);
}

function escapeHtml(text: string): string {
	return text
		.replace(/&/g, "&amp;")
		.replace(/</g, "&lt;")
		.replace(/>/g, "&gt;");
}
