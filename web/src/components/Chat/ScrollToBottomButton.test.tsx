import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import ScrollToBottomButton from "./ScrollToBottomButton";

function draw(props: { hasUnseen?: boolean; arriving?: boolean }) {
	render(
		<ScrollToBottomButton
			onClick={() => {}}
			hasUnseen={props.hasUnseen ?? false}
			unseen="new output"
			arriving={props.arriving}
		/>,
	);
	return screen.getByRole("button");
}

const arrow = (button: HTMLElement) => {
	const svg = button.querySelector("svg");
	if (!svg) throw new Error("no arrow");
	return svg;
};

describe("ScrollToBottomButton", () => {
	it("names what arrived since the reader left", () => {
		expect(draw({ hasUnseen: true })).toHaveAccessibleName(
			"Scroll to bottom, new output",
		);
		expect(screen.getByTestId("unseen-dot")).toBeInTheDocument();
	});

	it("without arriving, draws the arrow plain, as the chat has it", () => {
		const button = draw({});
		expect(button).toHaveAccessibleName("Scroll to bottom");
		expect(arrow(button)).not.toHaveClass("text-th-accent");
		expect(arrow(button).getAttribute("class")).not.toMatch(/animate/);
	});

	it("says output is arriving, with an accent arrow that moves only under motion-safe", () => {
		const button = draw({ arriving: true });
		expect(button).toHaveAccessibleName("Scroll to bottom, output arriving");
		expect(arrow(button)).toHaveClass(
			"text-th-accent",
			"motion-safe:animate-arriving-nudge",
		);
		expect(arrow(button).getAttribute("class")).not.toMatch(/(^|\s)animate-/);
	});

	it("puts arriving before new output in the name, and keeps the dot", () => {
		expect(draw({ arriving: true, hasUnseen: true })).toHaveAccessibleName(
			"Scroll to bottom, output arriving",
		);
		expect(screen.getByTestId("unseen-dot")).toBeInTheDocument();
	});
});
