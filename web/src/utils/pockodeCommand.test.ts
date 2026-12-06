import { describe, expect, it } from "vitest";
import { invokesPockodeSkill } from "./pockodeCommand";

describe("invokesPockodeSkill", () => {
	// Unknown names are still Pockode's: the server refuses them.
	it.each([
		"/pockode-lead",
		"/pockode-lead do X",
		"/pockode-foo",
	])("claims %j", (content) => {
		expect(invokesPockodeSkill(content)).toBe(true);
	});

	it.each([
		"/compact",
		"hello /pockode-lead",
		" /pockode-lead",
		"/pockode",
	])("leaves %j alone", (content) => {
		expect(invokesPockodeSkill(content)).toBe(false);
	});
});
