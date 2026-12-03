import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

// What `@pockode/shared/fonts.css` promises, in browsers that actually match
// `unicode-range` and fetch faces. Both failures are silent anywhere else: a
// stack naming a family nobody registered just renders the system font, and a
// face covering CJK would be a download on every Chinese, Japanese or Korean
// page. Why CJK text still fetches the Latin face is in that file.

const FAMILIES = ["Geist Variable", "Geist Mono Variable"];

function statuses(family: string): FontFaceLoadStatus[] {
	return Array.from(document.fonts)
		.filter((face) => face.family.replace(/["']/g, "") === family)
		.map((face) => face.status);
}

async function expectOnlyOneFaceFetched() {
	for (const family of FAMILIES) {
		await waitFor(() => {
			expect(statuses(family).filter((s) => s === "loaded")).toHaveLength(1);
		});
		await document.fonts.ready;
		expect(statuses(family).filter((s) => s !== "unloaded")).toHaveLength(1);
	}
}

describe("the self-hosted fonts", () => {
	// Each test file gets a fresh document, so nothing has been fetched before
	// this first test runs. A face loading at all is the stacks naming the
	// families Fontsource registers.
	it("fetch only the Latin face for CJK text", async () => {
		render(
			<>
				<p className="font-sans">漢字かなカナ한글。</p>
				<p className="font-mono">漢字かなカナ한글。</p>
			</>,
		);

		await expectOnlyOneFaceFetched();
	});

	// Runs in the same document, after the Latin faces have loaded: what it
	// holds is that Latin text asks for no face beyond them.
	it("need no other face for Latin text", async () => {
		render(
			<>
				<p className="font-sans">Sans</p>
				<p className="font-mono">Mono</p>
			</>,
		);

		await expectOnlyOneFaceFetched();
	});
});
