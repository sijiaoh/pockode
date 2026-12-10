import { describe, expect, it } from "vitest";
import { parseSgrLine, sgrPlainText } from "./sgr";

const ESC = "\x1b";

describe("parseSgrLine", () => {
	it("leaves plain text as one unstyled run", () => {
		expect(parseSgrLine("hello")).toEqual([{ text: "hello" }]);
	});

	it("draws the basic colours as ansi_up's classes", () => {
		expect(
			parseSgrLine(`a${ESC}[31mred${ESC}[0m${ESC}[1;94;43mb${ESC}[0m`),
		).toEqual([
			{ text: "a" },
			{ text: "red", className: "ansi-red-fg" },
			{
				text: "b",
				className: "ansi-bright-blue-fg ansi-yellow-bg",
				style: { fontWeight: "bold" },
			},
		]);
	});

	it("keeps 256 and true colours as the program asked", () => {
		expect(parseSgrLine(`${ESC}[38;5;196;48;2;1;2;3mx`)).toEqual([
			{
				text: "x",
				style: { color: "rgb(255,0,0)", backgroundColor: "rgb(1,2,3)" },
			},
		]);
		// The first sixteen of the 256 are the basic colours.
		expect(parseSgrLine(`${ESC}[38;5;9mx`)).toEqual([
			{ text: "x", className: "ansi-bright-red-fg" },
		]);
	});

	it("combines the text attributes", () => {
		expect(parseSgrLine(`${ESC}[2;3;4;9mx`)).toEqual([
			{
				text: "x",
				style: {
					opacity: 0.7,
					fontStyle: "italic",
					textDecorationLine: "underline line-through",
				},
			},
		]);
	});

	it("ignores codes it does not draw without losing what follows", () => {
		expect(parseSgrLine(`${ESC}[7;32mx`)).toEqual([
			{ text: "x", className: "ansi-green-fg" },
		]);
	});

	it("draws no tags from text that looks like them", () => {
		expect(parseSgrLine("<b>&amp;</b>")).toEqual([{ text: "<b>&amp;</b>" }]);
	});
});

describe("sgrPlainText", () => {
	it("removes every SGR sequence", () => {
		expect(sgrPlainText(`${ESC}[1;31mFAIL${ESC}[0m x`)).toBe("FAIL x");
	});
});
