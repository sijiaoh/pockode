import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ShellView } from "../../lib/shellStore";
import type { BlockRecord, ShellLive, ShellRecord } from "../../types/shell";
import ShellHistory from "./ShellHistory";

const ROOT = "/Users/me/pockode";

const live = (extra: Partial<ShellLive> = {}): ShellLive => ({
	process: "ready",
	ended: false,
	shell: "zsh",
	cwd: ROOT,
	queued: [],
	masked_input: false,
	full_screen: false,
	...extra,
});

const block = (extra: Partial<BlockRecord> = {}): BlockRecord => ({
	type: "block",
	seq: 1,
	run_id: "r1",
	command: "npm test",
	cwd: `${ROOT}/web`,
	submitted_at: "2026-12-10T09:00:59Z",
	started_at: "2026-12-10T09:01:00Z",
	ended_at: "2026-12-10T09:01:07Z",
	outcome: "exited",
	exit_code: 0,
	output: ["ok"],
	...extra,
});

const view = (extra: Partial<ShellView> = {}): ShellView => ({
	shellId: "s1",
	status: "ready",
	error: null,
	unsupported: false,
	shell: null,
	live: live(),
	output: null,
	records: [],
	hasMore: false,
	runningSeenAt: null,
	deleted: false,
	olderLoading: false,
	olderError: null,
	pages: 0,
	snapshots: 1,
	...extra,
});

function draw(v: ShellView) {
	return render(<ShellHistory view={v} root={ROOT} />);
}

describe("ShellHistory", () => {
	it("draws a finished block: its command, where and how it ran, its output", () => {
		draw(view({ records: [block({ exit_code: 1, output: ["FAIL x"] })] }));

		const article = screen.getByRole("article", { name: "npm test" });
		expect(article).toHaveTextContent("npm test");
		expect(within(article).getByTitle(`${ROOT}/web`)).toHaveTextContent("web");
		expect(article).toHaveTextContent("7.0s");
		expect(within(article).getByText("Exit 1").closest("span")).toHaveClass(
			"text-th-error",
		);
		expect(article).toHaveTextContent("FAIL x");
	});

	it("marks a success, and only a success, as succeeded", () => {
		draw(
			view({
				records: [
					block({ run_id: "r1", seq: 1, command: "true", exit_code: 0 }),
					block({ run_id: "r2", seq: 2, command: "false", exit_code: 1 }),
				],
			}),
		);
		expect(screen.getByRole("article", { name: "true" })).toHaveTextContent(
			"Succeeded",
		);
		expect(
			screen.getByRole("article", { name: "false" }),
		).not.toHaveTextContent("Succeeded");
	});

	it("does not call a death by signal a failure", () => {
		draw(view({ records: [block({ exit_code: 130 })] }));
		expect(
			screen.getByText("Exit 130 · interrupted").closest("span"),
		).not.toHaveClass("text-th-error");
	});

	it("draws the program's colours as styled text, never as markup", () => {
		draw(
			view({ records: [block({ output: ["\x1b[31mred\x1b[0m <b>no</b>"] })] }),
		);
		expect(screen.getByText("red")).toHaveClass("ansi-red-fg");
		expect(screen.getByText(/<b>no<\/b>/)).toBeInTheDocument();
	});

	it("stands in for the lines the server did not keep", () => {
		draw(
			view({
				records: [
					block({
						output: ["head", "tail"],
						omitted: { after: 1, lines: 5120 },
					}),
				],
			}),
		);
		expect(screen.getByText("·· 5,120 lines not kept ··")).toBeInTheDocument();
	});

	it("says why a block that never ran has no output", () => {
		draw(
			view({
				records: [
					block({
						outcome: "not_run",
						exit_code: undefined,
						started_at: undefined,
						ended_at: undefined,
						output: undefined,
					}),
				],
			}),
		);
		expect(screen.getByText("Not run", { exact: false })).toBeInTheDocument();
		expect(
			screen.getByText(/The shell didn't run this line/),
		).toBeInTheDocument();
	});

	it("draws the running block's output and how long it has run", () => {
		draw(
			view({
				live: live({
					process: "busy",
					running: {
						run_id: "r2",
						command: "npm run dev",
						cwd: `${ROOT}/web`,
						started_at: "2026-12-10T09:00:00Z",
					},
					full_screen: true,
				}),
				output: {
					run_id: "r2",
					head_end: 1,
					tail_start: 4,
					total: 5,
					lines: ["VITE ready", "Local: http://localhost:5173/"],
				},
				runningSeenAt: Date.now() - 5000,
			}),
		);
		const article = screen.getByRole("article", { name: "npm run dev" });
		expect(article).toHaveTextContent(/Running \ds/);
		expect(article).toHaveTextContent("VITE ready");
		expect(article).toHaveTextContent("·· 3 lines not kept ··");
		expect(article).toHaveTextContent(
			"A full-screen program is running, which a Shell can't show.",
		);
	});

	it("draws a run once when its record lands before the live state drops it", () => {
		draw(
			view({
				records: [block({ run_id: "r2", command: "ls" })],
				live: live({
					process: "busy",
					running: { run_id: "r2", command: "ls", cwd: ROOT },
					queued: [
						{
							run_id: "r3",
							command: "pwd",
							submitted_at: "2026-12-10T09:02:00Z",
						},
					],
				}),
			}),
		);
		expect(screen.getAllByRole("article", { name: "ls" })).toHaveLength(1);
		expect(screen.getByRole("article", { name: "pwd" })).toHaveTextContent(
			"Queued",
		);
	});

	it("draws the other records", () => {
		const records: ShellRecord[] = [
			{ type: "cleared", seq: 1, at: "2026-12-10T09:00:00Z" },
			{
				type: "restart",
				seq: 2,
				at: "2026-12-10T09:01:00Z",
				cwd: ROOT,
				cwd_missing: true,
			},
			{
				type: "start_failed",
				seq: 3,
				at: "2026-12-10T09:02:00Z",
				reason: "exited",
				exit_code: 1,
				output: ["zshrc: oops"],
			},
		];
		draw(view({ records }));
		expect(screen.getByText(/History cleared/)).toBeInTheDocument();
		expect(screen.getByText(/^New shell · /)).toBeInTheDocument();
		expect(screen.queryByText(/environment variables/)).toBeNull();
		expect(
			screen.getByText(/the previous directory no longer exists/),
		).toBeInTheDocument();
		expect(
			screen.getByText("It exited during startup (exit 1).", { exact: false }),
		).toBeInTheDocument();
		expect(screen.getByText("zshrc: oops")).toBeInTheDocument();
	});

	it("says where commands run in an empty Shell", () => {
		draw(view());
		expect(screen.getByText(/Commands run in/)).toHaveTextContent(
			"Commands run in pockode.",
		);
		expect(
			screen.getByText(
				"Anything running here stops when Pockode stops or restarts.",
			),
		).toBeInTheDocument();
	});

	it("hands the running block's row and controls on to its record", () => {
		const running = view({
			live: live({
				process: "busy",
				running: {
					run_id: "r1",
					command: "npm test",
					cwd: ROOT,
					started_at: "2026-12-10T09:01:00Z",
				},
			}),
			output: {
				run_id: "r1",
				head_end: 1,
				tail_start: 1,
				total: 1,
				lines: ["ok"],
			},
			runningSeenAt: Date.now(),
		});
		const { rerender } = draw(running);
		const before = screen.getByRole("article", { name: "npm test" });
		const line = screen.getByText("ok");
		// The record arrives before the live state that drops the run.
		rerender(
			<ShellHistory view={{ ...running, records: [block()] }} root={ROOT} />,
		);
		rerender(
			<ShellHistory
				view={{ ...running, records: [block()], live: live(), output: null }}
				root={ROOT}
			/>,
		);
		expect(screen.getByRole("article", { name: "npm test" })).toBe(before);
		expect(screen.getByText("ok")).toBe(line);
		expect(before).toHaveTextContent("7.0s");
	});

	it("announces each block that finishes while it is on screen", async () => {
		const { rerender } = draw(view({ records: [block({ seq: 1 })] }));
		const redraw = (v: ShellView) =>
			rerender(<ShellHistory view={v} root={ROOT} />);

		// A quick command this client never saw running.
		redraw(
			view({
				records: [
					block({ seq: 1 }),
					block({ seq: 2, run_id: "r2", exit_code: 1 }),
				],
			}),
		);
		expect(
			await screen.findByText("npm test finished, exit 1"),
		).toBeInTheDocument();

		// The same words again are said again.
		redraw(
			view({
				records: [
					block({ seq: 1 }),
					block({ seq: 2, run_id: "r2", exit_code: 1 }),
				],
			}),
		);
		redraw(
			view({
				records: [
					block({ seq: 1 }),
					block({ seq: 2, run_id: "r2", exit_code: 1 }),
					block({ seq: 3, run_id: "r3", exit_code: 1 }),
				],
			}),
		);
		// Cleared first, so setting the same words again is a change.
		expect(screen.queryByText("npm test finished, exit 1")).toBeNull();
		expect(
			await screen.findByText("npm test finished, exit 1"),
		).toBeInTheDocument();

		// A snapshot is history, not news.
		redraw(
			view({
				snapshots: 2,
				records: [block({ seq: 4, run_id: "r4", command: "ls" })],
			}),
		);
		await new Promise((r) => requestAnimationFrame(r));
		expect(screen.queryByText("ls finished")).toBeNull();
	});

	it("is a log named by the Shell, which is not read aloud as it arrives", () => {
		draw(view({ records: [block()] }));
		const log = screen.getByRole("log", { name: "Shell history" });
		expect(log).toHaveAttribute("aria-live", "off");
	});
});
