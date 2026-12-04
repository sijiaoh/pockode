import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { MarkdownContent } from "./MarkdownContent";

// Loaded by a real `<img>` from `/api/raw` (`vitest.rawPages.ts`), which
// serves `src/test/page-hosts/media/`: wide.png is 2000×500, tall.png 400×2000
// and icon.png 16×16.
vi.mock("../../lib/wsStore", async (importOriginal) => {
	const module = await importOriginal<typeof import("../../lib/wsStore")>();
	const { actions } = module.useWSStore.getState();
	module.useWSStore.setState({
		workDir: "/work",
		actions: {
			...actions,
			getFile: async (path = "") => ({
				type: "file",
				file: {
					name: path,
					type: "file",
					path,
					size: 1,
					mime: "image/png",
					content: "",
					encoding: "http",
					raw_path: `/api/raw/c1/media/${path}`,
				},
			}),
		},
	});
	return module;
});

async function renderImage(name: string, width = 360) {
	render(
		<QueryClientProvider client={new QueryClient()}>
			<div style={{ width }}>
				<MarkdownContent content={`Screenshot:\n![${name}](${name})`} />
			</div>
		</QueryClientProvider>,
	);
	const image = await screen.findByRole("img", { name });
	await waitFor(() =>
		expect(screen.queryByRole("status", { name }), "still loading").toBeNull(),
	);
	return image.getBoundingClientRect();
}

/** What a press `dx` pixels right of the image's right edge lands on. */
function pressBeside(box: DOMRect, dx: number): Element | null {
	return document.elementFromPoint(box.right + dx, box.top + box.height / 2);
}

const REM = 16;

describe("a block Markdown image", () => {
	it("shrinks a wide image to the column, keeping its aspect", async () => {
		const box = await renderImage("wide.png");

		expect(box.width).toBeLessThanOrEqual(360);
		expect(box.width).toBeGreaterThan(340);
		expect(box.width / box.height).toBeCloseTo(4, 1);
	});

	it("caps a tall image's height, keeping its aspect", async () => {
		const box = await renderImage("tall.png");

		expect(box.height).toBeCloseTo(20 * REM, 0);
		expect(box.height / box.width).toBeCloseTo(5, 1);
	});

	it("never enlarges a small image", async () => {
		const box = await renderImage("icon.png");

		expect(box.width).toBe(16);
		expect(box.height).toBe(16);
	});

	// The frame clips the image to its corners; clipping on the button would
	// cut its hit area back to the 16px icon.
	it("gives a small image a hit area larger than itself", async () => {
		const box = await renderImage("icon.png");

		expect(pressBeside(box, 6)?.closest("button")).toHaveAccessibleName(
			"View icon.png",
		);
	});
});
