import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { AA_FLOOR, contrastRatio, parseColor, themeRules } from "./contrast";
import { declaration, declaredNames, styleRules } from "./css";
import { STYLESHEETS } from "./sourceScan";

// The sixteen ANSI foregrounds are one palette per mode, shared by every
// theme, and are the colour of the text itself — a red `FAIL` — so each owes
// the AA floor every text colour owes, on every theme's primary background in
// its mode (docs/shell-ui.md#colour). Themes are discovered, not listed, so one
// added later is checked without anyone remembering this file.

const STYLESHEET = "web/src/index.css" satisfies keyof typeof STYLESHEETS;
const css = readFileSync(
	resolve(process.cwd(), STYLESHEETS[STYLESHEET]),
	"utf8",
);

const NAMES = [
	"black",
	"red",
	"green",
	"yellow",
	"blue",
	"magenta",
	"cyan",
	"white",
].flatMap((name) => [name, `bright-${name}`]);
const TOKENS = NAMES.map((name) => `th-ansi-${name}`);
/** The backgrounds that keep black and white rather than the foreground. */
const BG_TOKENS = ["black", "white", "bright-white"].map(
	(name) => `th-ansi-bg-${name}`,
);
type Mode = "light" | "dark";

/** The palette rule of each mode: `:root` and `.dark`, exactly one each. */
function palettes(): Record<Mode, string[]> {
	const found: Record<Mode, string[]> = { light: [], dark: [] };
	for (const rule of styleRules(css)) {
		if (declaration(rule.body, TOKENS[0]) === undefined) continue;
		const selector = rule.selector.replace(/\s+/g, "");
		if (selector === ":root") found.light.push(rule.body);
		else if (selector === ".dark") found.dark.push(rule.body);
		else throw new Error(`--${TOKENS[0]} declared under ${rule.selector}`);
	}
	return found;
}

const PALETTES = palettes();
const THEMES = themeRules(css, "th-bg-primary", ["th-bg-primary"]).map(
	(rule) => ({
		...rule,
		mode: (rule.selector.includes(".dark") ? "dark" : "light") as Mode,
	}),
);

describe(`${STYLESHEET} ANSI colours`, () => {
	it("declares exactly the sixteen colours and the kept backgrounds", () => {
		expect(declaredNames(css, "th-ansi-").sort()).toEqual(
			[...TOKENS, ...BG_TOKENS].sort(),
		);
	});

	it.each(["light", "dark"] as const)("has one %s palette", (mode) => {
		expect(PALETTES[mode]).toHaveLength(1);
	});

	// Every class `ansi_up` and the Shell's output emit is styled.
	it.each(NAMES)("styles ansi-%s-fg and ansi-%s-bg", (name) => {
		expect(css).toContain(`.ansi-${name}-fg {`);
		expect(css).toContain(`.ansi-${name}-bg {`);
	});

	// An empty table registers no tests at all, which would read as green.
	it("finds themes of both modes to check against", () => {
		expect(THEMES.some((t) => t.mode === "light")).toBe(true);
		expect(THEMES.some((t) => t.mode === "dark")).toBe(true);
	});

	describe.each(THEMES)("$selector", ({ mode, values }) => {
		it.each(TOKENS)(`--%s clears ${AA_FLOOR}:1 on th-bg-primary`, (token) => {
			const value = declaration(PALETTES[mode][0] ?? "", token);
			const text = value === undefined ? undefined : parseColor(value);
			const fill = parseColor(values["th-bg-primary"] ?? "");
			expect(text, `--${token} (${mode}) is not a hex colour`).toBeDefined();
			expect(fill, "--th-bg-primary is not a hex colour").toBeDefined();
			if (!text || !fill) return;
			expect(
				contrastRatio(text, fill),
				`--${token} ${value} on ${values["th-bg-primary"]}`,
			).toBeGreaterThanOrEqual(AA_FLOOR);
		});
	});
});
