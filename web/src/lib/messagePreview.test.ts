import { describe, expect, it } from "vitest";
import { messagePreview } from "./messagePreview";

describe("messagePreview", () => {
	// Its content is written for the agent (docs/tool-call-ui.md § The action
	// bubble).
	it("quotes a page's action by its name and page, not the agent's text", () => {
		expect(
			messagePreview({
				id: "u3",
				role: "user",
				content: 'Page action "approve" from p3:\n{"id":"42"}',
				status: "complete",
				createdAt: new Date(),
				htmlAction: { page: "p3", action: "approve", data: { id: "42" } },
			}),
		).toBe("approve · p3");
	});

	it("names a message that is only files by the files", () => {
		expect(
			messagePreview({
				id: "u2",
				role: "user",
				content: "",
				status: "complete",
				createdAt: new Date(),
				attachments: [
					{ name: "shot.png", mime: "image/png", attachment_id: "a.png" },
					{ name: "log.txt", mime: "text/plain", attachment_id: "b.txt" },
				],
			}),
		).toBe("shot.png, log.txt");
	});
});
