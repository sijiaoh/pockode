import { describe, expect, it } from "vitest";
import { isAppPath, startPathOf } from "./routes";

describe("startPathOf", () => {
	it.each([
		["/unstaged/a.txt", "/"],
		["/commit/abc/diff/a.txt", "/"],
		["/", "/"],
		["/w/feature-x/staged/a.txt", "/w/feature-x/"],
		["/w/feature-x", "/w/feature-x/"],
		["/w/", "/"],
	])("leaves %s for %s", (from, to) => {
		expect(startPathOf(from)).toBe(to);
	});
});

describe("isAppPath", () => {
	it.each([
		"/",
		"/works",
		"/works/",
		"/s/abc",
		"/files/src/a%20b.ts",
		"/commit/abc/diff/src/a.ts",
		"/w/feature-x",
		"/w/feature-x/",
		"/w/feature-x/files/a.ts",
	])("takes %s for a page of the app", (path) => {
		expect(isAppPath(path)).toBe(true);
	});

	it.each([
		"/api/ping",
		"/ws",
		"/health",
		"/works/a/b",
		"/w/x/api/ping",
	])("takes %s for something else the server answers", (path) => {
		expect(isAppPath(path)).toBe(false);
	});
});
