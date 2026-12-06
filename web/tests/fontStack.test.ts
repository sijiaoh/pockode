import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { STYLESHEETS } from "./sourceScan";

// A font stack that names a family nothing loads fails silently: the text just
// falls back to the system font, which is how web-cluster went without Geist
// for as long as it did. The faces and the stacks naming them come together
// from `@pockode/shared/fonts.css`, so every stylesheet imports it and keeps no
// stack of its own that could drift from what is actually loaded.
describe("font stacks", () => {
	it.each(Object.entries(STYLESHEETS))(
		"%s loads the shared fonts",
		(_, path) => {
			const css = readFileSync(resolve(process.cwd(), path), "utf8");
			expect(css).toMatch(/@import\s+"@pockode\/shared\/fonts\.css"/);
			expect(css).not.toMatch(/--font-(sans|mono)\s*:/);
		},
	);
});
