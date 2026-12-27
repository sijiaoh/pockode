import { expect, it, vi } from "vitest";
import { RecordImages } from "./recordImages";
import type { WorkflowAgentImageResult } from "./rpc/workflowAgent";

const settle = () => new Promise((done) => setTimeout(done));

it("asks once for an image, and only for the one opened", async () => {
	const loaded = {
		status: "loaded",
		attachmentId: "a",
		file: {
			name: "a",
			type: "file",
			path: "a",
			size: 1,
			mime: "image/png",
			content: "",
			encoding: "http",
		},
		origin: { kind: "attachment", sessionId: "s", id: "a", worktree: "" },
	} as const;
	const request = vi.fn(async () => ({
		reply: { status: "ok" } as const,
		loaded,
	}));
	const images = new RecordImages(request);
	images.load("1-0");
	images.load("1-0");
	expect(images.get("1-0")).toEqual({ status: "loading" });
	await settle();
	images.load("1-0");
	expect(request.mock.calls).toEqual([["1-0"]]);
	expect(images.get("1-0")).toBe(loaded);
	expect(images.get("1-1")).toBeUndefined();
});

it.each<[WorkflowAgentImageResult, string, boolean]>([
	[
		{ status: "unreadable", reason: "permission denied" },
		"Couldn't load image",
		true,
	],
	[{ status: "gone" }, "Record no longer here", false],
	[{ status: "none" }, "Record can't be found", false],
	[
		{ status: "superseded" },
		"The earlier attempt can no longer be read",
		false,
	],
	[{ status: "not_image" }, "Image can't be displayed", false],
])(
	"says why for %o, and asks again only where that can help",
	async (reply, headline, canRetry) => {
		const request = vi.fn(async () => ({ reply }));
		const images = new RecordImages(request);
		images.load("1-0");
		await settle();
		expect(images.get("1-0")).toMatchObject({
			status: "failed",
			headline,
			canRetry,
		});
		images.load("1-0");
		expect(request).toHaveBeenCalledTimes(canRetry ? 2 : 1);
	},
);

it("can be asked again after a request that failed", async () => {
	const images = new RecordImages(async () => {
		throw new Error("Not connected");
	});
	images.load("1-0");
	await settle();
	expect(images.get("1-0")).toMatchObject({
		reason: "Not connected",
		canRetry: true,
	});
});
