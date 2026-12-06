import { describe, expect, it } from "vitest";
import type { AssistantMessage, Message, UserMessage } from "../types/message";
import { sendAgainMessage, sendAgainTarget } from "./sendAgain";

function user(overrides: Partial<UserMessage> = {}): UserMessage {
	return {
		id: "u1",
		role: "user",
		content: "fix the build",
		status: "complete",
		createdAt: new Date(),
		...overrides,
	};
}

function failed(
	id = "a1",
	overrides: Partial<AssistantMessage> = {},
): AssistantMessage {
	return {
		id,
		role: "assistant",
		parts: [],
		status: "error",
		error: "Not logged in",
		authFailure: { agent: "claude" },
		createdAt: new Date(),
		...overrides,
	};
}

describe("sendAgainMessage", () => {
	it("gives back the message the latest turn failed on", () => {
		expect(
			sendAgainMessage([user(), failed()], { messageId: "a1" })?.content,
		).toBe("fix the build");
	});

	it("offers nothing on a turn the conversation has moved past", () => {
		const messages: Message[] = [
			user(),
			failed("a1"),
			user({ id: "u2" }),
			failed("a2"),
		];
		expect(
			sendAgainMessage(messages, { messageId: "a1" })?.content,
		).toBeUndefined();
		expect(sendAgainMessage(messages, { messageId: "a2" })?.content).toBe(
			"fix the build",
		);
	});

	it("offers nothing for words the user never typed", () => {
		for (const source of ["system", "agent"] as const) {
			expect(
				sendAgainMessage([user({ source }), failed()], { messageId: "a1" })
					?.content,
			).toBeUndefined();
		}
		expect(
			sendAgainMessage([user({ source: "user" }), failed()], {
				messageId: "a1",
			})?.content,
		).toBe("fix the build");
		const answer = user({
			answering: [
				{
					request_id: "q1",
					question: "Which?",
					answers: ["A"],
					answered_at: "2026-09-28T10:00:00Z",
				},
			],
		});
		expect(
			sendAgainMessage([answer, failed()], { messageId: "a1" })?.content,
		).toBeUndefined();
		const action = user({
			content: 'Page action "go" from p2:\n{}',
			htmlAction: { page: "p2", action: "go", data: {} },
		});
		expect(
			sendAgainMessage([action, failed()], { messageId: "a1" })?.content,
		).toBeUndefined();
	});

	// A reconnect replays history into bubbles with new ids, typically while the
	// user is away in a browser signing in — and the turn may have been still
	// retrying when they pressed, its bubble's own place in history moving on
	// to the error since.
	it("still finds the turn after a replay gave it a new id", () => {
		const asked = user({ anchorSeq: 5 });
		const retrying = failed("a1", {
			status: "streaming",
			error: undefined,
			authFailure: undefined,
			anchorSeq: 6,
		});
		const target = sendAgainTarget([asked, retrying], "a1");

		const replayed = [asked, failed("replayed", { anchorSeq: 9 })];
		expect(sendAgainMessage(replayed, target)?.content).toBe("fix the build");

		const later = [
			asked,
			failed("replayed"),
			user({ id: "u2", anchorSeq: 10, content: "next" }),
			failed("again"),
		];
		expect(sendAgainMessage(later, target)?.content).toBeUndefined();
	});

	// Signed in from a retry's notice: the turn may yet succeed, and sending its
	// message again would run it twice.
	it("offers nothing until the turn has failed on its credentials", () => {
		const running = failed("a1", {
			status: "streaming",
			error: undefined,
			authFailure: undefined,
		});
		expect(
			sendAgainMessage([user(), running], { messageId: "a1" })?.content,
		).toBeUndefined();
		const otherFailure = failed("a1", { authFailure: undefined });
		expect(
			sendAgainMessage([user(), otherFailure], { messageId: "a1" })?.content,
		).toBeUndefined();
	});

	// Claude marks the warning that gave up on a rate limit, not the failed
	// ending after it; Codex marks the ending.
	it("offers the message of a turn that failed on a usage limit", () => {
		const claude = failed("a1", {
			authFailure: undefined,
			parts: [
				{
					id: "w",
					type: "warning",
					message: "You've hit your limit",
					code: "rate_limit",
					usageLimit: { agent: "claude", profileId: "" },
				},
			],
		});
		expect(
			sendAgainMessage([user(), claude], { messageId: "a1" })?.content,
		).toBe("fix the build");
		const codex = failed("a1", {
			authFailure: undefined,
			usageLimit: { agent: "codex", profileId: "" },
		});
		expect(
			sendAgainMessage([user(), codex], { messageId: "a1" })?.content,
		).toBe("fix the build");
	});
});
