import { describe, expect, it } from "vitest";
import { shellDir } from "./shellPath";

describe("shellDir", () => {
	const root = "/Users/me/pockode";

	it.each([
		["/Users/me/pockode", true, "pockode"],
		["/Users/me/pockode", false, "."],
		["/Users/me/pockode/web/src", true, "pockode/web/src"],
		["/Users/me/pockode/web/src", false, "web/src"],
		["/tmp/x", true, "/tmp/x"],
		// A sibling whose name starts with the root's is outside it.
		["/Users/me/pockode2", true, "/Users/me/pockode2"],
	])("shows %s (root named: %s) as %s", (cwd, withRoot, shown) => {
		expect(shellDir(cwd, root, { withRoot })).toBe(shown);
	});

	it("shows the path whole when the root is not known yet", () => {
		expect(shellDir("/Users/me/pockode", "", { withRoot: true })).toBe(
			"/Users/me/pockode",
		);
	});
});
