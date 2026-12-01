import { showModalBelowOverlays } from "@pockode/shared";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { isOnTop } from "../../test/topLayer";
import UploadConflictDialog from "./UploadConflictDialog";

// Asked over a modal dialog, the question has to be drawn above it and
// answerable there — and Escape has to answer it without also closing the
// dialog under it. The root itself is held by overlayRoot.browser.test.tsx.

afterEach(() => {
	for (const dialog of document.querySelectorAll("dialog")) {
		if (!dialog.hasAttribute("data-overlay-root") && dialog.open) {
			dialog.close();
		}
	}
});

function setup() {
	const onReplace = vi.fn();
	const onSkip = vi.fn();
	render(
		<>
			<dialog data-testid="page-dialog">Under the question</dialog>
			<UploadConflictDialog
				items={[{ name: "a.txt", isFolder: false }]}
				total={1}
				destPath=""
				onKeepBoth={() => {}}
				onReplace={onReplace}
				onSkip={onSkip}
			/>
		</>,
	);
	const dialog = screen.getByTestId(
		"page-dialog",
	) as unknown as HTMLDialogElement;
	showModalBelowOverlays(dialog);
	return { dialog, onReplace, onSkip };
}

describe("UploadConflictDialog over a modal dialog", () => {
	it("is drawn above the dialog and answered there", async () => {
		const { onReplace } = setup();
		const replace = screen.getByRole("button", { name: "Replace" });
		expect(isOnTop(replace)).toBe(true);
		await userEvent.click(replace);
		expect(onReplace).toHaveBeenCalledOnce();
	});

	it("takes Escape as Skip and leaves the dialog under it open", async () => {
		const { dialog, onSkip } = setup();
		screen.getByRole("button", { name: "Keep both" }).focus();
		await userEvent.keyboard("{Escape}");
		expect(onSkip).toHaveBeenCalledOnce();
		expect(dialog.open).toBe(true);
	});
});
