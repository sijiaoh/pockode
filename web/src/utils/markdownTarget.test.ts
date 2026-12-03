import { describe, expect, it } from "vitest";
import {
	markdownFileBaseDir,
	resolveMarkdownLink,
	resolveMarkdownTarget,
} from "./markdownTarget";

const WORK_DIR = "/home/me/repo";

function resolve(src: string, baseDir: string | null = "") {
	return resolveMarkdownTarget(src, baseDir, WORK_DIR);
}

describe("resolveMarkdownTarget", () => {
	it.each([
		["shots/a.png", "", "shots/a.png"],
		["./img/x.png", "docs", "docs/img/x.png"],
		["../logo.svg", "docs/guide", "docs/logo.svg"],
		["img\\x.png", "docs", "docs/img/x.png"],
	])("reads %s from base %j as the workspace file %s", (src, base, path) => {
		expect(resolve(src, base)).toMatchObject({ kind: "workspace", path });
	});

	it("names the same file however the space in it is written", () => {
		expect(resolve("my%20shot.png?raw=1#top")).toEqual({
			kind: "workspace",
			path: "my shot.png",
			name: "my shot.png",
		});
	});

	it("never reads a path that climbs out of the work directory", () => {
		expect(resolve("../../secret.png", "docs").kind).toBe("outside");
		expect(resolve("..").kind).toBe("outside");
	});

	it("reads an absolute path only when it is under the work directory", () => {
		expect(resolve(`${WORK_DIR}/shots/a.png`)).toMatchObject({
			kind: "workspace",
			path: "shots/a.png",
		});
		expect(resolve("/tmp/a.png")).toEqual({ kind: "outside", name: "a.png" });
		// GitHub's site-root form is indistinguishable from a real absolute path.
		expect(resolve("/docs/a.png").kind).toBe("outside");
		expect(
			resolveMarkdownTarget("C:\\repo\\a.png", "", "C:\\repo"),
		).toMatchObject({ kind: "workspace", path: "a.png" });
	});

	it("reads nothing relative to a text outside the work directory", () => {
		expect(resolve("a.png", null)).toEqual({ kind: "outside", name: "a.png" });
		expect(resolve(`${WORK_DIR}/a.png`, null)).toMatchObject({
			kind: "workspace",
			path: "a.png",
		});
	});

	it("takes http(s) and protocol-relative URLs as external images", () => {
		expect(resolve("https://example.com/b/build%20ok.svg")).toEqual({
			kind: "external",
			url: "https://example.com/b/build%20ok.svg",
			name: "build ok.svg",
		});
		expect(resolve("HTTP://example.com/")).toMatchObject({
			kind: "external",
			name: "example.com",
		});
		expect(resolve("//cdn.example.com/x.png")).toMatchObject({
			kind: "external",
			url: "https://cdn.example.com/x.png",
		});
	});

	it.each([
		"data:image/png;base64,AAAA",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"mailto:a@b.c",
		"",
		"#top",
	])("drops %j", (src) => {
		expect(resolve(src).kind).toBe("unsupported");
	});
});

describe("markdownFileBaseDir", () => {
	it.each([
		["README.md", ""],
		["docs/guide/intro.md", "docs/guide/"],
		[`${WORK_DIR}/README.md`, ""],
		[`${WORK_DIR}/docs/intro.md`, "docs/"],
	])("reads the images of %s from %j", (filePath, base) => {
		expect(markdownFileBaseDir(filePath, WORK_DIR)).toBe(base);
	});

	it("takes a Windows path in its native form", () => {
		expect(markdownFileBaseDir("C:\\repo\\docs\\a.md", "C:\\repo")).toBe(
			"docs/",
		);
	});

	it("has no base for a file outside the work directory", () => {
		expect(markdownFileBaseDir("/tmp/notes.md", WORK_DIR)).toBeNull();
	});
});

describe("resolveMarkdownLink", () => {
	const ORIGIN = "http://localhost:9870";

	function link(href: string, baseDir: string | null = "") {
		return resolveMarkdownLink(href, {
			baseDir,
			workDir: WORK_DIR,
			origin: ORIGIN,
		});
	}

	it("opens a path the way an image reads it", () => {
		expect(link("../b%20c.md", "docs/guide")).toEqual({
			kind: "file",
			path: "docs/b c.md",
		});
		expect(link(`${WORK_DIR}/src/a.ts`)).toEqual({
			kind: "file",
			path: "src/a.ts",
		});
	});

	it.each([
		["src/a.ts#L10", 10],
		["src/a.ts#L10-L20", 10],
		["src/a.ts?plain=1#L3", 3],
	])("opens %s at line %i", (href, line) => {
		expect(link(href)).toEqual({ kind: "file", path: "src/a.ts", line });
	});

	it.each([
		"src/a.ts#intro",
		"src/a.ts#L0",
		"src/a.ts#l10",
		"src/a.ts#L10x",
	])("opens %s at the top", (href) => {
		expect(link(href)).toEqual({ kind: "file", path: "src/a.ts" });
	});

	it("navigates to an app page on its own origin", () => {
		expect(link(`${ORIGIN}/w/feat/files/src/a.ts?line=4#x`)).toEqual({
			kind: "route",
			href: "/w/feat/files/src/a.ts?line=4#x",
		});
		expect(link(`${ORIGIN}/`)).toEqual({ kind: "route", href: "/" });
	});

	it("leaves the rest of its own origin, and other origins, to a new tab", () => {
		expect(link(`${ORIGIN}/api/files/download?path=a`)).toEqual({
			kind: "external",
			url: `${ORIGIN}/api/files/download?path=a`,
		});
		expect(link("http://localhost:3000/works")).toEqual({
			kind: "external",
			url: "http://localhost:3000/works",
		});
		expect(link("//example.com/a")).toEqual({
			kind: "external",
			url: "https://example.com/a",
		});
	});

	it("leaves another scheme, and a fragment within the page, to the browser", () => {
		expect(link("mailto:a@b.c")).toEqual({
			kind: "other",
			href: "mailto:a@b.c",
		});
		// A GFM footnote reference scrolls within the text, no page load.
		expect(link("#user-content-fn-1")).toEqual({
			kind: "other",
			href: "#user-content-fn-1",
		});
	});

	it.each([
		["a path out of the work directory", "../../x.md", "docs"],
		["an absolute path elsewhere", "/etc/hosts", ""],
		["a bare app path, which is a filesystem path", "/works", ""],
		["the work directory itself", WORK_DIR, ""],
		["a relative path in text outside the work directory", "a.md", null],
		["a lone #", "#", ""],
		["an empty link", "", ""],
	])("reaches nothing through %s", (_, href, baseDir) => {
		expect(link(href, baseDir)).toEqual({ kind: "unreachable" });
	});
});
