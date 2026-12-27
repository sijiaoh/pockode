import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetItems, text, tool } from "../test/chatItemsFixture";
import type { WorkflowAgent } from "../types/message";
import type { WorkflowAgentReadResult } from "./rpc/workflowAgent";
import {
	agentOutcome,
	FOLLOW_INTERVAL_MS,
	LAST_LINE_MS,
	WorkflowAgentRecord,
} from "./workflowAgentRecord";

type Reply = Partial<WorkflowAgentReadResult>;

function setup() {
	const read = vi.fn<(cursor: object) => Promise<WorkflowAgentReadResult>>(
		async () => part(),
	);
	const record = new WorkflowAgentRecord(read);
	return {
		record,
		read,
		next: (reply: Reply | Error) =>
			reply instanceof Error
				? read.mockRejectedValueOnce(reply)
				: read.mockResolvedValueOnce(part(reply)),
		texts: () =>
			record
				.getView()
				.parts.map((p) => (p.type === "text" ? p.content : p.type)),
	};
}

function part(reply: Reply = {}): WorkflowAgentReadResult {
	return { status: "ok", record_id: "a1", items: [], after: 10, ...reply };
}

const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);

beforeEach(() => {
	vi.useFakeTimers();
	resetItems();
});
afterEach(() => vi.useRealTimers());

const RUNNING = { ended: false, agentId: "a1" };
const ENDED = { ended: true, agentId: "a1" };

describe("following a record", () => {
	it("reads what is new about every two seconds, from where it was", async () => {
		const { record, read, next, texts } = setup();
		next({ items: [text("one")], after: 10 });
		record.follow(RUNNING);
		await pass(0);
		expect(read).toHaveBeenLastCalledWith({});

		next({ items: [text("two")], after: 20 });
		await pass(FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenLastCalledWith({ record_id: "a1", after: 10 });
		await pass(FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenLastCalledWith({ record_id: "a1", after: 20 });
		expect(texts()).toEqual(["one\n\ntwo"]);
	});

	it("goes on at once while there is more already", async () => {
		const { record, read, next } = setup();
		next({ after: 10, has_newer: true });
		next({ after: 20, has_newer: true });
		record.follow(RUNNING);
		await pass(0);
		expect(read).toHaveBeenCalledTimes(3);
	});

	it("takes a call sent again unchanged for nothing new, and its result for news", async () => {
		const { record, next } = setup();
		const call = tool("Bash", { command: "sleep 60" }, { status: "running" });
		next({ items: [call] });
		record.follow(RUNNING);
		await pass(0);
		const { parts } = record.getView();
		for (let i = 0; i < 2; i++) {
			next({ items: [structuredClone(call)] });
			await pass(FOLLOW_INTERVAL_MS);
			expect(record.getView().parts).toBe(parts);
		}
		next({ items: [{ ...call, tool: { ...call.tool, status: "succeeded" } }] });
		await pass(FOLLOW_INTERVAL_MS);
		expect(record.getView().parts).toMatchObject([
			{ type: "tool_call", tool: { status: "success" } },
		]);
	});

	it("reads an agent that had ended once", async () => {
		const { record, read, next } = setup();
		next({ ended: true });
		record.follow(ENDED);
		await pass(10 * FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenCalledTimes(1);
		expect(record.getView().complete).toBe(true);
	});

	// The CLI says an agent is done before it writes the agent's last line.
	it("reads once more after an agent it saw at work ends", async () => {
		const { record, read, next, texts } = setup();
		record.follow(RUNNING);
		await pass(0);
		next({ ended: true });
		record.follow(ENDED);
		await pass(0);
		expect(record.getView().complete).toBe(false);

		next({ ended: true, items: [text("last words")], after: 20 });
		await pass(LAST_LINE_MS);
		expect(texts()).toEqual(["last words"]);
		expect(record.getView().complete).toBe(true);
		await pass(10 * FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenCalledTimes(3);
	});

	it("takes a record not there yet as one to come", async () => {
		const { record, next } = setup();
		next({ status: "pending" });
		record.follow(RUNNING);
		await pass(0);
		next({ status: "empty", ended: true });
		record.follow(ENDED);
		await pass(0);
		expect(record.getView().status).toBe("pending");
		next({ status: "empty", ended: true });
		await pass(LAST_LINE_MS);
		expect(record.getView().status).toBe("empty");
	});

	it("reads nothing while stopped, and at once when followed again", async () => {
		const { record, read } = setup();
		record.follow(RUNNING);
		await pass(0);
		record.stop();
		await pass(5 * FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenCalledTimes(1);
		record.follow(RUNNING);
		expect(read).toHaveBeenCalledTimes(2);
	});

	it("tells of a failure from the second in a row, until a read succeeds", async () => {
		const { record, next } = setup();
		record.follow(RUNNING);
		await pass(0);
		next(new Error("timed out"));
		next({ status: "unreadable", reason: "permission denied" });
		await pass(FOLLOW_INTERVAL_MS);
		expect(record.getView().newer).toBeUndefined();
		await pass(FOLLOW_INTERVAL_MS);
		expect(record.getView().newer).toEqual({
			kind: "failing",
			reason: "permission denied",
			last: false,
		});
		await pass(FOLLOW_INTERVAL_MS);
		expect(record.getView().newer).toBeUndefined();
	});

	it("tells a failure left from before the end from one of the last read", async () => {
		const { record, read } = setup();
		record.follow(RUNNING);
		await pass(0);
		read.mockRejectedValue(new Error("timed out"));
		await pass(2 * FOLLOW_INTERVAL_MS);
		record.follow(ENDED);
		await pass(0);
		expect(record.getView().newer).toMatchObject({ last: false });
		await pass(FOLLOW_INTERVAL_MS);
		expect(record.getView().newer).toMatchObject({ last: true });
	});

	it("tries a first part that failed again only while the agent runs", async () => {
		const running = setup();
		running.next(new Error("timed out"));
		running.record.follow(RUNNING);
		await pass(0);
		expect(running.record.getView()).toMatchObject({
			status: "failed",
			reason: "timed out",
		});
		await pass(FOLLOW_INTERVAL_MS);
		expect(running.record.getView().status).toBe("ok");

		const ended = setup();
		ended.next(new Error("timed out"));
		ended.record.follow(ENDED);
		await pass(5 * FOLLOW_INTERVAL_MS);
		expect(ended.read).toHaveBeenCalledTimes(1);
	});

	it("keeps what is loaded when the record goes away", async () => {
		const { record, read, next, texts } = setup();
		next({ items: [text("one")] });
		record.follow(RUNNING);
		await pass(0);
		next({ status: "gone" });
		await pass(5 * FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenCalledTimes(2);
		expect(texts()).toEqual(["one"]);
		expect(record.getView().newer).toEqual({
			kind: "gone",
			message: "The rest of this agent's record is no longer here",
		});
	});

	it("stays on an earlier try's record until asked to go over", async () => {
		const { record, read, next, texts } = setup();
		next({ items: [text("first try")] });
		record.follow(RUNNING);
		await pass(0);
		record.follow({ ended: false, agentId: "a2" });
		await pass(5 * FOLLOW_INTERVAL_MS);
		expect(read).toHaveBeenCalledTimes(1);
		expect(record.getView().newer).toEqual({ kind: "superseded" });

		record.showCurrent();
		next({ record_id: "a2", items: [text("second try")] });
		record.follow({ ended: false, agentId: "a2" });
		await pass(0);
		expect(read).toHaveBeenLastCalledWith({});
		expect(texts()).toEqual(["second try"]);
		expect(record.getView().newer).toBeUndefined();
	});
});

describe("older parts", () => {
	async function opened() {
		const kit = setup();
		kit.next({
			ended: true,
			items: [text("three")],
			has_more: true,
			before: 5,
		});
		kit.record.follow(ENDED);
		await pass(0);
		return kit;
	}

	it("go above, the prompt with the beginning", async () => {
		const { record, read, next, texts } = await opened();
		const older = { ...text("one"), id: -1 };
		next({ items: [older], before: 0, prompt: "do it", after: undefined });
		await record.loadOlder();
		expect(read).toHaveBeenLastCalledWith({ record_id: "a1", before: 5 });
		expect(texts()).toEqual(["one\n\nthree"]);
		expect(record.getView()).toMatchObject({
			hasMore: false,
			prompt: "do it",
			loadedPages: 1,
		});
	});

	it("that fail leave what is loaded, with a retry only where one can help", async () => {
		const { record, next, texts } = await opened();
		next(new Error("timed out"));
		await record.loadOlder();
		expect(texts()).toEqual(["three"]);
		expect(record.getView().olderError).toEqual({
			message: "Failed to load earlier work: timed out",
			canRetry: true,
		});
		next({ status: "gone" });
		await record.loadOlder();
		expect(record.getView().olderError).toEqual({
			message: "The rest of this agent's record is no longer here",
			canRetry: false,
		});
		next({ status: "none" });
		await record.loadOlder();
		expect(record.getView().olderError).toEqual({
			message: "The rest of this agent's record can't be found",
			canRetry: false,
		});
	});
});

describe("agentOutcome", () => {
	const done: WorkflowAgent = { index: 1, label: "a", state: "done" };
	const words = { id: "p2", type: "text" as const, content: "All good." };
	const returned = {
		id: "p1",
		type: "tool_call" as const,
		tool: {
			id: "t",
			name: "StructuredOutput",
			input: { ok: true },
			status: "success" as const,
		},
	};

	it("is the data returned, whatever was said after it", () => {
		expect(agentOutcome(done, [returned, words])).toEqual({
			parts: [words],
			result: '{\n  "ok": true\n}',
		});
	});

	it("is else the last words, and nothing of an agent that is not done", () => {
		expect(agentOutcome(done, [words])).toEqual({
			parts: [],
			report: "All good.",
		});
		expect(agentOutcome({ ...done, state: "failed" }, [words])).toEqual({
			parts: [words],
		});
	});
});
