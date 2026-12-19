import { describe, expect, it } from "vitest";
import type { ContentPart, ToolRunStatus } from "../types/message";
import { isHtmlRenderCard, projectRelativeHtml } from "./htmlRender";

describe("isHtmlRenderCard", () => {
	const part = (
		name: string,
		status: ToolRunStatus,
		htmlPage?: string,
		input: object = {},
	): ContentPart =>
		({
			type: "tool_call",
			tool: { id: "t", name, input, status, htmlPage },
		}) as ContentPart;

	it.each([
		// A render carries its page, so one from before ids is still a card.
		["mcp__pockode__html_render", "success", undefined, true],
		["pockode:html_render", "success", "p1", true],
		["pockode:html_render", "error", undefined, false],
		// An edit's page is reached only by its id.
		["pockode:html_edit", "success", "p2", true],
		["mcp__pockode__html_edit", "success", undefined, false],
		["pockode:html_edit", "running", undefined, false],
		// A read draws nothing.
		["pockode:html_get", "success", undefined, false],
		["mcp__other__html_render", "success", undefined, false],
	] as const)(
		"%s %s with page %s is a card: %s",
		(name, status, page, card) => {
			expect(isHtmlRenderCard(part(name, status, page))).toBe(card);
		},
	);

	// A render by path draws the page the server read, reached only by its id.
	it("needs the page id of a render by path", () => {
		const input = { title: "Report", path: "out/report.html" };
		expect(
			isHtmlRenderCard(part("pockode:html_render", "success", "p1", input)),
		).toBe(true);
		expect(
			isHtmlRenderCard(
				part("pockode:html_render", "success", undefined, input),
			),
		).toBe(false);
	});
});

describe("projectRelativeHtml", () => {
	it("makes a work-directory path relative where an attribute or url() starts one", () => {
		const html = `<img src="/home/me/project/a.png"><video SRC='file:///home/me/project/v/b.webm'></video><div style="background: url( '/home/me/project/c.png')"></div><img src=/home/me/project/d.png>`;

		expect(projectRelativeHtml(html, "/home/me/project")).toBe(
			`<img src="a.png"><video SRC='v/b.webm'></video><div style="background: url( 'c.png')"></div><img src=d.png>`,
		);
	});

	it("leaves what the page shows the reader, and paths outside the work directory, as written", () => {
		const html = `<p>Saved to /home/me/project/a.png</p><pre>git add "/home/me/project/x.go"</pre><code>PATH=/home/me/project/bin</code><script>const files = ["/home/me/project/a.go"];</script><img src="/home/me/project2/a.png"><img src="/home/me/a.png"><img src="/HOME/me/project/a.png">`;

		expect(projectRelativeHtml(html, "/home/me/project/")).toBe(html);
	});

	it("climbs from a page's own directory to the root, for a page drawn from a file", () => {
		const html = `<img src="/home/me/project/media/a.png"><img src="b.png">`;

		expect(projectRelativeHtml(html, "/home/me/project", "out/run 1")).toBe(
			`<img src="../../media/a.png"><img src="b.png">`,
		);
	});

	it("takes a Windows path with either separator, in any case", () => {
		const html = `<img src="C:\\Users\\Me\\project\\shots\\a.png"><img src="file:///c:/users/me/project/b.png">`;

		expect(projectRelativeHtml(html, "C:\\Users\\Me\\project")).toBe(
			`<img src="shots\\a.png"><img src="b.png">`,
		);
	});
});
