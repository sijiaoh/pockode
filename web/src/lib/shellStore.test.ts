import { JSONRPCErrorException } from "json-rpc-2.0";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type {
	BlockRecord,
	ShellLive,
	ShellNotification,
	ShellSubscribeResult,
} from "../types/shell";
import {
	applyListChange,
	applyOutput,
	applyRecord,
	resetShellStore,
	shellActions,
	useShellStore,
} from "./shellStore";

const shellDelete = vi.fn();
const shellRecordsPage = vi.fn();
const shellRun = vi.fn();
vi.mock("./wsStore", async () => {
	const { JSONRPCErrorException } = await import("json-rpc-2.0");
	return {
		useWSStore: {
			getState: () => ({
				actions: { shellDelete, shellRecordsPage, shellRun },
			}),
		},
		isConnectionLost: (error: unknown) =>
			error instanceof JSONRPCErrorException &&
			error.code === 0 &&
			error.message === "Connection lost",
		isRPCTimeout: () => false,
		isInvalidParamsRejection: () => false,
	};
});

const block = (seq: number): BlockRecord => ({
	type: "block",
	seq,
	run_id: `r${seq}`,
	command: "ls",
	cwd: "/p",
	outcome: "exited",
	exit_code: 0,
});

const live = (extra: Partial<ShellLive> = {}): ShellLive => ({
	process: "ready",
	ended: false,
	cwd: "/p",
	queued: [],
	masked_input: false,
	full_screen: false,
	...extra,
});

const output = (
	extra: Partial<Extract<ShellNotification, { type: "output" }>>,
): Extract<ShellNotification, { type: "output" }> => ({
	type: "output",
	run_id: "r",
	head_end: 0,
	tail_start: 0,
	total: 0,
	from: 0,
	lines: [],
	...extra,
});

describe("applyRecord", () => {
	it("keeps seq order and replaces a seq it already holds", () => {
		const records = applyRecord([block(1), block(3)], block(2));
		expect(records.map((r) => r.seq)).toEqual([1, 2, 3]);
		expect(applyRecord(records, block(3))).toHaveLength(3);
	});

	it("drops everything before a cleared record", () => {
		const records = applyRecord([block(1), block(2)], {
			type: "cleared",
			seq: 3,
			at: "2026-12-10T09:00:00Z",
		});
		expect(records.map((r) => r.type)).toEqual(["cleared"]);
	});
});

describe("applyOutput", () => {
	it("replaces the lines from `from` on and keeps those before it", () => {
		const held = applyOutput(
			null,
			output({ head_end: 3, tail_start: 3, total: 3, lines: ["a", "b", "c"] }),
		);
		const next = applyOutput(
			held,
			output({
				head_end: 4,
				tail_start: 4,
				total: 4,
				from: 2,
				lines: ["C", "d"],
			}),
		);
		expect(next.lines).toEqual(["a", "b", "C", "d"]);
	});

	it("drops the lines that fall into the omitted range", () => {
		const held = applyOutput(
			null,
			output({
				head_end: 4,
				tail_start: 4,
				total: 4,
				lines: ["0", "1", "2", "3"],
			}),
		);
		// The head is cut at 2 and the tail now starts at 5.
		const next = applyOutput(
			held,
			output({
				head_end: 2,
				tail_start: 5,
				total: 7,
				from: 4,
				lines: ["5", "6"],
			}),
		);
		expect(next.lines).toEqual(["0", "1", "5", "6"]);
	});

	it("starts afresh for another run", () => {
		const held = applyOutput(
			null,
			output({
				run_id: "a",
				head_end: 1,
				tail_start: 1,
				total: 1,
				lines: ["x"],
			}),
		);
		const next = applyOutput(
			held,
			output({
				run_id: "b",
				head_end: 1,
				tail_start: 1,
				total: 1,
				lines: ["y"],
			}),
		);
		expect(next.lines).toEqual(["y"]);
	});
});

describe("applyListChange", () => {
	it("takes a sync with no Shells as an empty list", () => {
		const held = [
			{
				id: "a",
				created_at: "",
				process: "ready" as const,
				ended: false,
				cwd: "/p",
			},
		];
		expect(applyListChange(held, { id: "x", operation: "sync" })).toEqual([]);
	});
});

describe("the Shell on screen", () => {
	const snapshot = (extra: Partial<ShellSubscribeResult> = {}) => ({
		shell: {
			id: "s1",
			created_at: "2026-12-10T09:00:00Z",
			process: "ready" as const,
			ended: false,
			cwd: "/p",
		},
		live: live(),
		records: [block(1)],
		has_more: true,
		server_time: "2026-12-10T10:00:00Z",
		...extra,
	});

	beforeEach(() => {
		resetShellStore();
		shellDelete.mockReset();
		shellActions.viewOpen("s1");
	});

	it("counts a start known from the snapshot through its server_time", () => {
		shellActions.viewSubscribed(
			"s1",
			snapshot({
				live: live({
					process: "busy",
					running: {
						run_id: "r",
						cwd: "/p",
						started_at: "2026-12-10T09:59:00Z",
					},
				}),
			}),
			1_000_000,
		);
		expect(useShellStore.getState().view?.runningSeenAt).toBe(
			1_000_000 - 60_000,
		);
	});

	it("counts a start it saw arrive from its arrival", () => {
		vi.spyOn(Date, "now").mockReturnValue(5_000);
		shellActions.viewSubscribed("s1", snapshot(), 0);
		shellActions.viewNotified("s1", {
			type: "live",
			live: live({
				process: "busy",
				running: { run_id: "r", cwd: "/p", started_at: "2020-01-01T00:00:00Z" },
			}),
		});
		expect(useShellStore.getState().view?.runningSeenAt).toBe(5_000);
		vi.restoreAllMocks();
	});

	it("drops a finished run's output when another run starts", () => {
		shellActions.viewSubscribed(
			"s1",
			snapshot({
				live: live({ process: "busy", running: { run_id: "a", cwd: "/p" } }),
				output: {
					run_id: "a",
					head_end: 1,
					tail_start: 1,
					total: 1,
					lines: ["x"],
				},
			}),
			0,
		);
		shellActions.viewNotified("s1", {
			type: "live",
			live: live({ process: "busy", running: { run_id: "b", cwd: "/p" } }),
		});
		expect(useShellStore.getState().view?.output).toBeNull();
	});

	it("stops paging once the history is cleared", () => {
		shellActions.viewSubscribed("s1", snapshot(), 0);
		shellActions.viewNotified("s1", {
			type: "record",
			record: { type: "cleared", seq: 2, at: "2026-12-10T10:00:00Z" },
		});
		const view = useShellStore.getState().view;
		expect(view?.hasMore).toBe(false);
		expect(view?.records.map((r) => r.seq)).toEqual([2]);
	});

	it("puts a page of older records in front", async () => {
		shellActions.viewSubscribed(
			"s1",
			snapshot({ records: [block(5), block(6)] }),
			0,
		);
		shellRecordsPage.mockResolvedValueOnce({
			records: [block(3), block(4)],
			has_more: false,
		});
		await shellActions.loadOlder("s1");
		expect(shellRecordsPage).toHaveBeenCalledWith("s1", 5);
		const view = useShellStore.getState().view;
		expect(view?.records.map((r) => r.seq)).toEqual([3, 4, 5, 6]);
		expect(view?.hasMore).toBe(false);
		expect(view?.pages).toBe(1);
	});

	it("drops a page that lands after the history was cleared", async () => {
		shellActions.viewSubscribed("s1", snapshot({ records: [block(5)] }), 0);
		let land: (page: unknown) => void = () => {};
		shellRecordsPage.mockReturnValueOnce(
			new Promise((resolve) => {
				land = resolve;
			}),
		);
		const loading = shellActions.loadOlder("s1");
		shellActions.viewNotified("s1", {
			type: "record",
			record: { type: "cleared", seq: 6, at: "2026-12-10T10:00:00Z" },
		});
		land({ records: [block(4)], has_more: true });
		await loading;
		const view = useShellStore.getState().view;
		expect(view?.records.map((r) => r.seq)).toEqual([6]);
		expect(view?.hasMore).toBe(false);
		expect(view?.olderLoading).toBe(false);
	});

	it("does not stop paging a history for a page of the one it replaced", async () => {
		shellActions.viewSubscribed("s1", snapshot({ records: [block(5)] }), 0);
		let fail: (error: unknown) => void = () => {};
		shellRecordsPage.mockReturnValueOnce(
			new Promise((_, reject) => {
				fail = reject;
			}),
		);
		const loading = shellActions.loadOlder("s1");
		// The usual reconnect: nothing changed, so the oldest record is the same.
		shellActions.viewSubscribed("s1", snapshot({ records: [block(5)] }), 0);
		expect(useShellStore.getState().view?.olderLoading).toBe(false);
		fail(new Error("timed out"));
		await loading;
		expect(useShellStore.getState().view?.olderError).toBeNull();
	});

	it("keeps a failed page's error for the sentinel to show", async () => {
		shellActions.viewSubscribed("s1", snapshot(), 0);
		shellRecordsPage.mockRejectedValueOnce(new Error("boom"));
		await shellActions.loadOlder("s1");
		expect(useShellStore.getState().view?.olderError).toBe("boom");
	});

	it("takes a deletion from elsewhere as such, and its own as nothing", async () => {
		shellActions.viewSubscribed("s1", snapshot(), 0);
		let answer = () => {};
		shellDelete.mockReturnValue(
			new Promise<void>((resolve) => {
				answer = resolve;
			}),
		);
		const deleting = shellActions.delete("s1");
		// Its own notification can overtake the reply.
		shellActions.viewNotified("s1", { type: "deleted", shell_id: "s1" });
		expect(useShellStore.getState().view?.deleted).toBe(false);
		answer();
		await deleting;

		resetShellStore();
		shellActions.viewOpen("s1");
		shellActions.viewNotified("s1", { type: "deleted", shell_id: "s1" });
		expect(useShellStore.getState().view?.deleted).toBe(true);
	});

	it("forgets a delete the server refused", async () => {
		shellDelete.mockRejectedValue(new JSONRPCErrorException("nope", -32603));
		await expect(shellActions.delete("s1")).rejects.toThrow("nope");
		expect(useShellStore.getState().deleting.has("s1")).toBe(false);
		expect(useShellStore.getState().deletedHere.has("s1")).toBe(false);
	});

	it("forgets a delete that timed out on a live connection", async () => {
		shellDelete.mockRejectedValue(
			new JSONRPCErrorException("Request timed out", 0),
		);
		await expect(shellActions.delete("s1")).rejects.toThrow();
		expect(useShellStore.getState().deletedHere.has("s1")).toBe(false);
	});

	it("keeps the mark when the reply was lost with the connection", async () => {
		shellDelete.mockRejectedValue(
			new JSONRPCErrorException("Connection lost", 0),
		);
		await expect(shellActions.delete("s1")).rejects.toThrow();
		expect(useShellStore.getState().deletedHere.has("s1")).toBe(true);

		// The reconnect's list still holds it: the delete never happened.
		shellActions.listSubscribed(
			{
				supported: true,
				shells: [
					{
						id: "s1",
						created_at: "2026-12-10T09:00:00Z",
						process: "ready",
						ended: false,
						cwd: "/p",
					},
				],
			},
			"",
		);
		expect(useShellStore.getState().deletedHere.has("s1")).toBe(false);
	});

	it("ignores what arrives for a Shell no longer on screen", () => {
		shellActions.viewOpen("s2");
		shellActions.viewSubscribed("s1", snapshot(), 0);
		expect(useShellStore.getState().view?.status).toBe("loading");
	});

	describe("a command submitted here", () => {
		const state = () => useShellStore.getState();
		const submit = (command: string) => {
			shellActions.setDraft("s1", command);
			return shellActions.run("s1", command, true);
		};

		beforeEach(() => {
			shellActions.viewSubscribed("s1", snapshot(), 0);
		});

		it("leaves a box the user changed meanwhile", async () => {
			shellRun.mockImplementation(async () => {
				shellActions.setDraft("s1", "make test");
				return { run_id: "r9", queued: false };
			});
			await submit("make");
			expect(state().drafts.s1).toBe("make test");
		});

		it("is said on return when the page was left before it was refused", async () => {
			shellRun.mockImplementation(async () => {
				shellActions.viewClose("s1");
				throw new JSONRPCErrorException("Connection lost", 0);
			});
			await submit("git push");
			expect(state().drafts.s1).toBe("");
			expect(state().notices.s1?.map((n) => n.command)).toEqual(["git push"]);
		});
	});
});
