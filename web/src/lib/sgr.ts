import type { CSSProperties } from "react";

/**
 * One run of text in one style, as a Shell's output line draws it: the sixteen
 * basic colours as the `ansi-*-fg` / `ansi-*-bg` classes `index.css` styles
 * (the names `ansi_up` emits, so one palette serves the transcript too), and
 * everything else as inline style.
 */
export interface SgrSpan {
	text: string;
	className?: string;
	style?: CSSProperties;
}

/** `ansi_up`'s class names, by colour number. */
const BASIC = [
	"black",
	"red",
	"green",
	"yellow",
	"blue",
	"magenta",
	"cyan",
	"white",
	"bright-black",
	"bright-red",
	"bright-green",
	"bright-yellow",
	"bright-blue",
	"bright-magenta",
	"bright-cyan",
	"bright-white",
];

/** A basic colour's number, or an `rgb()` the program asked for. */
type Color = number | string | null;

interface Style {
	fg: Color;
	bg: Color;
	bold: boolean;
	faint: boolean;
	italic: boolean;
	underline: boolean;
	strike: boolean;
	overline: boolean;
	hidden: boolean;
}

const DEFAULT: Style = {
	fg: null,
	bg: null,
	bold: false,
	faint: false,
	italic: false,
	underline: false,
	strike: false,
	overline: false,
	hidden: false,
};

const CUBE = [0, 95, 135, 175, 215, 255];

/** xterm's 256 colours: the basic sixteen, a 6×6×6 cube, then 24 greys. */
function indexed(n: number): Color {
	if (n < 16) return n;
	if (n < 232) {
		const c = n - 16;
		return `rgb(${CUBE[Math.floor(c / 36)]},${CUBE[Math.floor(c / 6) % 6]},${CUBE[c % 6]})`;
	}
	const grey = 8 + (n - 232) * 10;
	return `rgb(${grey},${grey},${grey})`;
}

function byte(field: string | undefined): number | null {
	if (field === undefined || !/^\d{1,3}$/.test(field)) return null;
	const n = Number(field);
	return n > 255 ? null : n;
}

/**
 * The colour after a 38 or 48, and how many fields it took. The server writes
 * the `;` form only (docs/shell.md#escape-filtering), so the colon form is not
 * read.
 */
function extended(fields: string[], at: number): [Color | undefined, number] {
	if (fields[at] === "5") {
		const n = byte(fields[at + 1]);
		return [n === null ? undefined : indexed(n), 2];
	}
	if (fields[at] === "2") {
		const [r, g, b] = [1, 2, 3].map((i) => byte(fields[at + i]));
		if (r === null || g === null || b === null) return [undefined, 4];
		return [`rgb(${r},${g},${b})`, 4];
	}
	return [undefined, 0];
}

function apply(style: Style, params: string): Style {
	if (params === "") return DEFAULT;
	const fields = params.split(";");
	let s = style;
	for (let i = 0; i < fields.length; i++) {
		const code = fields[i] === "" ? 0 : Number(fields[i]);
		if (code === 0) s = DEFAULT;
		else if (code === 1) s = { ...s, bold: true };
		else if (code === 2) s = { ...s, faint: true };
		else if (code === 3) s = { ...s, italic: true };
		else if (code === 4 || code === 21) s = { ...s, underline: true };
		else if (code === 8) s = { ...s, hidden: true };
		else if (code === 9) s = { ...s, strike: true };
		else if (code === 22) s = { ...s, bold: false, faint: false };
		else if (code === 23) s = { ...s, italic: false };
		else if (code === 24) s = { ...s, underline: false };
		else if (code === 28) s = { ...s, hidden: false };
		else if (code === 29) s = { ...s, strike: false };
		else if (code === 53) s = { ...s, overline: true };
		else if (code === 55) s = { ...s, overline: false };
		else if (code >= 30 && code <= 37) s = { ...s, fg: code - 30 };
		else if (code >= 90 && code <= 97) s = { ...s, fg: code - 90 + 8 };
		else if (code === 39) s = { ...s, fg: null };
		else if (code >= 40 && code <= 47) s = { ...s, bg: code - 40 };
		else if (code >= 100 && code <= 107) s = { ...s, bg: code - 100 + 8 };
		else if (code === 49) s = { ...s, bg: null };
		else if (code === 38 || code === 48) {
			const [color, used] = extended(fields, i + 1);
			i += used;
			if (color !== undefined) {
				s = code === 38 ? { ...s, fg: color } : { ...s, bg: color };
			}
		}
		// Blink and inverse (5, 7) are read and not drawn: see
		// docs/shell-ui.md#known-limits.
	}
	return s;
}

function spanOf(text: string, s: Style): SgrSpan {
	if (s === DEFAULT) return { text };
	const classes: string[] = [];
	const style: CSSProperties = {};
	if (typeof s.fg === "number") classes.push(`ansi-${BASIC[s.fg]}-fg`);
	else if (s.fg) style.color = s.fg;
	if (typeof s.bg === "number") classes.push(`ansi-${BASIC[s.bg]}-bg`);
	else if (s.bg) style.backgroundColor = s.bg;
	if (s.bold) style.fontWeight = "bold";
	if (s.faint) style.opacity = 0.7;
	if (s.italic) style.fontStyle = "italic";
	const lines = [
		s.underline && "underline",
		s.strike && "line-through",
		s.overline && "overline",
	].filter(Boolean);
	if (lines.length) style.textDecorationLine = lines.join(" ");
	// Still there to select and copy, as a terminal's concealed text is.
	if (s.hidden) style.color = "transparent";
	const span: SgrSpan = { text };
	if (classes.length) span.className = classes.join(" ");
	if (Object.keys(style).length) span.style = style;
	return span;
}

// biome-ignore lint/suspicious/noControlCharactersInRegex: ESC opens the sequence
const SGR = /\x1b\[([\d;]*)m/g;

/**
 * A Shell output line — text and SGR only, starting in the default style
 * (docs/shell.md#escape-filtering) — as runs of styled text. Each line is
 * parsed on its own, which is what lets a flush re-parse only the lines it
 * replaced.
 */
export function parseSgrLine(line: string): SgrSpan[] {
	const spans: SgrSpan[] = [];
	let style = DEFAULT;
	let last = 0;
	for (const match of line.matchAll(SGR)) {
		if (match.index > last) {
			spans.push(spanOf(line.slice(last, match.index), style));
		}
		style = apply(style, match[1]);
		last = match.index + match[0].length;
	}
	if (last < line.length) spans.push(spanOf(line.slice(last), style));
	return spans;
}

/** The line's text, its SGR removed: what Copy output copies. */
export function sgrPlainText(line: string): string {
	return line.replace(SGR, "");
}
