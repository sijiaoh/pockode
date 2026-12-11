import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { settle } from "../../test/transcriptFixture";
import type { BlockRecord } from "../../types/shell";
import { FullScreenHost } from "../Chat/FullScreenHost";
import { type BlockContext, RunBlock } from "./ShellBlock";

const context: BlockContext = { root: "/w", view: null, commandActions: null };

const record: BlockRecord = {
	type: "block",
	seq: 1,
	run_id: "r1",
	command: "git log",
	cwd: "/w",
	started_at: "2026-12-10T09:01:00Z",
	ended_at: "2026-12-10T09:01:07Z",
	outcome: "exited",
	exit_code: 0,
	output: Array.from({ length: 10_000 }, (_, i) => `line ${i + 1}`),
};

function Block() {
	return (
		<FullScreenHost>
			<RunBlock record={record} newest context={context} />
		</FullScreenHost>
	);
}

describe("a huge Shell block's full-screen viewer in a real layout", () => {
	// Drawn whole, the block is read from its start, and so is its viewer.
	it("opens at the start of a block drawn whole", async () => {
		const user = userEvent.setup();
		render(<Block />);
		await user.click(
			screen.getByRole("button", { name: "Open full output, 10,000 lines" }),
		);
		const dialog = await screen.findByRole("dialog");
		const first = await within(dialog).findByText("line 1");
		await settle();
		const top =
			first.getBoundingClientRect().top - dialog.getBoundingClientRect().top;
		expect(top).toBeGreaterThanOrEqual(0);
		expect(top).toBeLessThan(dialog.getBoundingClientRect().height);
	});
});
