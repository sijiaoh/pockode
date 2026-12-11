import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { JSONRPCErrorException } from "json-rpc-2.0";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useInputStore } from "../../lib/inputStore";
import { resetShellStore, shellActions } from "../../lib/shellStore";
import type { ShellLive, ShellSubscribeResult } from "../../types/shell";
import ShellInput from "./ShellInput";

// Under jsdom the caret has no position: every key reads as one already on
// the box's first and last line, as it is in a one-line command.
vi.mock("textarea-caret", () => ({
	default: () => ({ top: 0, left: 0, height: 20 }),
}));

vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	useHasFinePointer: () => true,
}));

const shellRun = vi.fn();
const shellInput = vi.fn();
const shellControl = vi.fn();
const shellKill = vi.fn();
const wsState = {
	status: "connected",
	actions: { shellRun, shellInput, shellControl, shellKill },
};
vi.mock("../../lib/wsStore", () => ({
	useWSStore: Object.assign(
		(selector: (state: unknown) => unknown) => selector(wsState),
		{ getState: () => wsState },
	),
	isConnectionLost: (e: unknown) =>
		e instanceof JSONRPCErrorException && e.message === "Connection lost",
	isRPCTimeout: () => false,
	isInvalidParamsRejection: () => false,
}));

const refused = (reason: string) =>
	new JSONRPCErrorException("refused", -32017, { reason });

const live = (extra: Partial<ShellLive> = {}): ShellLive => ({
	process: "ready",
	ended: false,
	shell: "zsh",
	cwd: "/p",
	queued: [],
	masked_input: false,
	full_screen: false,
	...extra,
});

const busy = (extra: Partial<ShellLive> = {}, runId = "r1") =>
	live({
		process: "busy",
		running: {
			run_id: runId,
			command: "npm run dev",
			cwd: "/p",
			started_at: "2026-12-10T09:00:00Z",
		},
		...extra,
	});

function open(extra: Partial<ShellSubscribeResult> = {}, id = "s1") {
	shellActions.viewOpen(id);
	shellActions.viewSubscribed(
		id,
		{
			shell: {
				id,
				created_at: "2026-12-10T09:00:00Z",
				process: "ready",
				ended: false,
				cwd: "/p",
			},
			live: live(),
			records: [],
			has_more: false,
			server_time: "2026-12-10T10:00:00Z",
			...extra,
		},
		Date.now(),
	);
}

const setLive = (next: ShellLive) =>
	act(() => shellActions.viewNotified("s1", { type: "live", live: next }));

function Harness({ onRun = vi.fn() }: { onRun?: (c: string) => void }) {
	return <ShellInput shellId="s1" onRun={onRun} onInput={vi.fn()} />;
}

describe("ShellInput", () => {
	beforeEach(() => {
		vi.clearAllMocks();
		resetShellStore();
		wsState.status = "connected";
		shellRun.mockResolvedValue({ run_id: "r9", queued: false });
		shellInput.mockResolvedValue(undefined);
		shellControl.mockResolvedValue(undefined);
		shellKill.mockResolvedValue(undefined);
	});

	it("runs a command on Enter, keeping it in the box until the reply", async () => {
		const user = userEvent.setup();
		let answer: (r: { run_id: string; queued: boolean }) => void = () => {};
		shellRun.mockReturnValue(
			new Promise((resolve) => {
				answer = resolve;
			}),
		);
		open();
		render(<Harness onRun={(c) => void shellActions.run("s1", c, true)} />);

		const box = screen.getByRole("textbox", { name: "Command" });
		const run = screen.getByRole("button", { name: "Run" });
		expect(run).toBeDisabled();
		await user.type(box, "git status{Enter}");

		expect(shellRun).toHaveBeenCalledWith("s1", "git status");
		expect(box).toHaveValue("git status");
		expect(run).toBeDisabled();
		expect(run).toHaveAttribute("aria-busy", "true");

		await act(async () => answer({ run_id: "r9", queued: false }));
		expect(box).toHaveValue("");
		expect(run).toHaveAttribute("aria-busy", "false");
	});

	it("is disabled until the snapshot lands", () => {
		shellActions.viewOpen("s1");
		render(<Harness />);
		expect(screen.getByRole("textbox", { name: "Command" })).toBeDisabled();
	});

	it("keeps a command's text but refuses its line breaks", async () => {
		const user = userEvent.setup();
		const onRun = vi.fn();
		open();
		render(<Harness onRun={onRun} />);

		const box = screen.getByRole("textbox", { name: "Command" });
		await user.click(box);
		await user.paste("ls\npwd");
		await user.keyboard("{Enter}");

		expect(onRun).not.toHaveBeenCalled();
		expect(box).toHaveValue("ls\npwd");
		expect(screen.getByRole("alert")).toHaveTextContent(
			"A command is one line",
		);
	});

	it("keeps the draft per Shell across leaving the page", async () => {
		const user = userEvent.setup();
		open();
		const { unmount } = render(<Harness />);
		await user.type(screen.getByRole("textbox"), "make");
		unmount();

		render(<Harness />);
		expect(screen.getByRole("textbox")).toHaveValue("make");
	});

	it("sets the draft aside while a command runs and gives it back after", async () => {
		const user = userEvent.setup();
		open();
		render(<Harness />);
		await user.type(screen.getByRole("textbox"), "make");

		setLive(busy());
		const input = screen.getByRole("textbox", { name: "Input to npm run dev" });
		expect(input).toHaveValue("");
		expect(input).toHaveAttribute("placeholder", "Input to npm run dev");
		expect(
			screen.getByText("npm run dev is running; typing goes to it"),
		).toBeInTheDocument();

		await user.type(input, "y");
		setLive(live());
		expect(screen.getByRole("textbox", { name: "Command" })).toHaveValue(
			"make",
		);
	});

	it("sends input to the program, an empty box as a bare Enter", async () => {
		const user = userEvent.setup();
		open({ live: busy() });
		render(<Harness />);

		await user.click(screen.getByRole("button", { name: "Send Enter" }));
		expect(shellInput).toHaveBeenCalledWith("s1", "");

		const input = screen.getByRole("textbox", { name: "Input to npm run dev" });
		await user.type(input, "y{Enter}");
		expect(shellInput).toHaveBeenLastCalledWith("s1", "y");
		expect(input).toHaveValue("");
	});

	it("says when input arrived after its command ended, without the text", async () => {
		const user = userEvent.setup();
		shellInput.mockRejectedValue(refused("not_running"));
		open({ live: busy() });
		render(<Harness />);

		await user.type(screen.getByRole("textbox"), "secret{Enter}");

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"The command ended before your input was sent; it was discarded.",
		);
		expect(screen.getByRole("textbox")).toHaveValue("");
		expect(screen.queryByText(/secret/)).not.toBeInTheDocument();
	});

	it("masks what was typed when the program hides input, and clears it after", async () => {
		const user = userEvent.setup();
		open({ live: busy() });
		render(<Harness />);
		const input = screen.getByRole("textbox", { name: "Input to npm run dev" });
		await user.type(input, "hunt");

		setLive(busy({ masked_input: true }));
		const masked = screen.getByLabelText("Hidden input for npm run dev");
		expect(masked).toHaveAttribute("type", "password");
		expect(masked).toHaveValue("hunt");
		expect(masked).toHaveFocus();
		expect(
			screen.getByText("The program is asking for hidden input"),
		).toBeInTheDocument();

		setLive(busy());
		expect(
			screen.getByRole("textbox", { name: "Input to npm run dev" }),
		).toHaveValue("");
	});

	it("asks for a tap while the masked field has no focus", () => {
		open({ live: busy({ masked_input: true }) });
		render(<Harness />);
		expect(screen.getByText("Tap to type")).toBeInTheDocument();
	});

	it("hides input by hand until the command ends", async () => {
		const user = userEvent.setup();
		open({ live: busy() });
		render(<Harness />);

		await user.click(screen.getByRole("button", { name: "Hide what I type" }));
		const masked = screen.getByLabelText("Hidden input for npm run dev");
		expect(masked).toHaveAttribute("type", "password");
		expect(masked).toHaveFocus();
		expect(screen.getByText("Hidden while you type.")).toBeInTheDocument();

		setLive(busy({}, "r2"));
		expect(
			screen.getByRole("textbox", { name: "Input to npm run dev" }),
		).toBeInTheDocument();
	});

	it("sends Ctrl-C, Ctrl-D and Kill", async () => {
		const user = userEvent.setup();
		open({ live: busy() });
		render(<Harness />);

		await user.click(screen.getByRole("button", { name: "Ctrl-C" }));
		expect(shellControl).toHaveBeenCalledWith("s1", "interrupt");
		await user.click(screen.getByRole("button", { name: "Ctrl-D" }));
		expect(shellControl).toHaveBeenCalledWith("s1", "eof");
		await user.click(screen.getByRole("button", { name: "Kill" }));
		expect(shellKill).toHaveBeenCalledWith("s1");
	});

	it("offers only Ctrl-C while the shell starts", () => {
		open({ live: live({ process: "starting" }) });
		render(<Harness />);
		expect(screen.getByRole("button", { name: "Ctrl-C" })).toBeEnabled();
		expect(screen.queryByRole("button", { name: "Kill" })).toBeNull();
		expect(screen.getByRole("textbox")).toHaveAttribute(
			"placeholder",
			"Run a command — the shell is starting",
		);
	});

	it("says why Kill waits for the command to start", async () => {
		const user = userEvent.setup();
		const waiting = busy();
		delete waiting.running?.started_at;
		open({ live: waiting });
		render(<Harness />);

		const kill = screen.getByRole("button", { name: "Kill" });
		expect(kill).toHaveAttribute("aria-disabled", "true");
		await user.click(kill);

		expect(shellKill).not.toHaveBeenCalled();
		expect(screen.getByRole("alert")).toHaveTextContent(
			"Kill is available once the command has started — use Ctrl-C.",
		);
	});

	it("says nothing of a control pressed after its command ended", async () => {
		const user = userEvent.setup();
		shellControl.mockRejectedValue(refused("not_running"));
		open({ live: busy() });
		render(<Harness />);

		await user.click(screen.getByRole("button", { name: "Ctrl-C" }));
		expect(shellControl).toHaveBeenCalled();
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("takes Ctrl-C and Ctrl-D from the keyboard in input mode", async () => {
		const user = userEvent.setup();
		open({ live: busy() });
		render(<Harness />);

		await user.click(screen.getByRole("textbox"));
		await user.keyboard("{Control>}d{/Control}");
		expect(shellControl).toHaveBeenCalledWith("s1", "eof");
		await user.keyboard("x{Control>}c{/Control}");
		expect(shellControl).toHaveBeenLastCalledWith("s1", "interrupt");
		// Ctrl-D on a box with text in it is the browser's.
		await user.keyboard("{Control>}d{/Control}");
		expect(shellControl).toHaveBeenCalledTimes(2);
	});

	it("disables sending, not typing, while the connection is down", async () => {
		const user = userEvent.setup();
		wsState.status = "reconnecting";
		open({ live: busy() });
		render(<Harness />);

		const input = screen.getByRole("textbox");
		await user.type(input, "y");
		expect(input).toHaveValue("y");
		expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
		expect(screen.getByRole("button", { name: "Ctrl-C" })).toBeDisabled();
	});

	describe("a command not taken", () => {
		it("leaves the box for its line, with Edit", async () => {
			const user = userEvent.setup();
			shellRun.mockRejectedValue(refused("queue_full"));
			open();
			render(<Harness onRun={(c) => void shellActions.run("s1", c, true)} />);

			await user.type(screen.getByRole("textbox"), "make{Enter}");

			const alert = await screen.findByRole("alert");
			expect(alert).toHaveTextContent(
				"16 commands are already waiting. Wait for one to finish.",
			);
			expect(alert).toHaveTextContent("$ make");
			expect(screen.getByRole("textbox")).toHaveValue("");
			expect(screen.getByRole("button", { name: "Run" })).toHaveAttribute(
				"aria-busy",
				"false",
			);
			expect(screen.getByRole("button", { name: "Edit" })).toBeEnabled();
		});

		it("stays in its line, with Edit once the box takes commands, when busy", async () => {
			const user = userEvent.setup();
			let reject: (e: unknown) => void = () => {};
			shellRun.mockReturnValue(
				new Promise((_, r) => {
					reject = r;
				}),
			);
			open();
			render(<Harness onRun={(c) => void shellActions.run("s1", c, true)} />);
			await user.type(screen.getByRole("textbox"), "make{Enter}");
			setLive(busy());
			// Input mode lifts the hold while the run is still out.
			const send = screen.getByRole("button", { name: "Send Enter" });
			expect(send).toBeEnabled();
			expect(send).toHaveAttribute("aria-busy", "false");
			await act(async () => reject(refused("busy")));

			const alert = await screen.findByRole("alert");
			expect(alert).toHaveTextContent("A command started before yours");
			expect(alert).toHaveTextContent("$ make");
			const edit = screen.getByRole("button", { name: "Edit" });
			expect(edit).toBeDisabled();

			setLive(live());
			expect(screen.getByRole("textbox", { name: "Command" })).toHaveValue("");
			await user.click(edit);
			expect(screen.getByRole("textbox", { name: "Command" })).toHaveValue(
				"make",
			);
			expect(screen.queryByRole("alert")).toBeNull();
		});

		it("outlives input sent to the program that took its place", async () => {
			const user = userEvent.setup();
			shellRun.mockRejectedValue(refused("busy"));
			open({ live: busy() });
			render(<Harness />);
			await act(() => shellActions.run("s1", "make", false));
			expect(await screen.findByRole("alert")).toHaveTextContent("$ make");

			// Too long, refused here; then a line the program takes.
			await user.click(screen.getByRole("textbox"));
			await user.paste("x".repeat(1001));
			await user.keyboard("{Enter}");
			await user.clear(screen.getByRole("textbox"));
			await user.keyboard("{Enter}");

			expect(shellInput).toHaveBeenCalledWith("s1", "");
			expect(screen.getByText("$ make")).toBeInTheDocument();
		});
	});

	it("leaves the Enter that ends an IME composition, and Shift+Enter, alone", async () => {
		const user = userEvent.setup();
		const onRun = vi.fn();
		open();
		render(<Harness onRun={onRun} />);
		const box = screen.getByRole("textbox");
		await user.type(box, "git commit");

		// What Safari sends for the Enter that commits a composition.
		fireEvent.keyDown(box, { key: "Enter", keyCode: 229 });
		await user.keyboard("{Shift>}{Enter}{/Shift}");

		expect(onRun).not.toHaveBeenCalled();
		expect(box).toHaveValue("git commit");
	});

	it("clears a masked field when its command ends", async () => {
		const user = userEvent.setup();
		open({ live: busy({ masked_input: true }) });
		render(<Harness />);
		await user.type(
			screen.getByLabelText("Hidden input for npm run dev"),
			"hunter2",
		);

		setLive(busy({ masked_input: true }, "r2"));
		expect(screen.getByLabelText("Hidden input for npm run dev")).toHaveValue(
			"",
		);
	});

	it("says the mode again for the next command", () => {
		const words = "npm run dev is running; typing goes to it";
		open();
		render(<Harness />);
		setLive(busy());
		expect(screen.getByText(words)).toBeInTheDocument();

		setLive(live());
		expect(screen.queryByText(words)).toBeNull();
		setLive(busy({}, "r2"));
		expect(screen.getByText(words)).toBeInTheDocument();
	});

	it("says which command now takes the input when one follows another", () => {
		open({ live: busy() });
		render(<Harness />);
		setLive({
			...busy({}, "r2"),
			running: { run_id: "r2", command: "npm test", cwd: "/p" },
		});
		expect(
			screen.getByText("npm test is running; typing goes to it"),
		).toBeInTheDocument();
	});

	it("drops a control's failure once the controls go away", async () => {
		const user = userEvent.setup();
		shellControl.mockRejectedValue(new Error("boom"));
		open({ live: live({ process: "starting" }) });
		render(<Harness />);
		await user.click(screen.getByRole("button", { name: "Ctrl-C" }));
		expect(await screen.findByRole("alert")).toHaveTextContent("boom");

		setLive(live());
		setLive(live({ process: "starting" }));
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("drops 'Tap to type' once the masked field has focus", async () => {
		const user = userEvent.setup();
		open({ live: busy({ masked_input: true }) });
		render(<Harness />);
		await user.click(screen.getByText("Tap to type"));
		expect(
			screen.getByText("The program has hidden what you type."),
		).toBeInTheDocument();
	});

	it("says nothing of a control's failure once its command is over", async () => {
		const user = userEvent.setup();
		let reject: (e: unknown) => void = () => {};
		shellControl.mockReturnValue(
			new Promise((_, r) => {
				reject = r;
			}),
		);
		open({ live: busy() });
		render(<Harness />);

		await user.click(screen.getByRole("button", { name: "Ctrl-C" }));
		setLive(busy({}, "r2"));
		await act(async () => reject(new Error("boom")));

		expect(screen.queryByRole("alert")).toBeNull();
	});

	describe("Shell ended", () => {
		const ENDED = /Shell ended/;
		const SAID = "The shell ended. The next command starts a new shell.";

		it("says nothing for a Shell that never started", () => {
			open({ live: live({ process: "none" }) });
			render(<Harness />);
			expect(screen.queryByText(ENDED)).toBeNull();
		});

		it("says a Shell whose process ended starts a new one, read with the field but not announced on opening", () => {
			open({ live: live({ process: "none", ended: true }) });
			render(<Harness />);

			const box = screen.getByRole("textbox", { name: "Command" });
			expect(box).toHaveAccessibleDescription(
				"Shell ended · the next command starts a new shell",
			);
			expect(box).toBeEnabled();
			expect(screen.queryByText(SAID)).toBeNull();
		});

		it("is announced once when the process ends while the page is open, and goes when the next starts", () => {
			open({ live: busy() });
			render(<Harness />);
			expect(screen.queryByText(ENDED)).toBeNull();

			setLive(live({ process: "none", ended: true }));
			expect(screen.getByText(ENDED)).toBeInTheDocument();
			expect(screen.getByText(SAID)).toBeInTheDocument();

			setLive(live({ process: "starting" }));
			expect(screen.queryByText(ENDED)).toBeNull();
		});
	});

	describe("command history", () => {
		const CHAT_HISTORY_KEY = "input_history";
		const arrow = (box: HTMLElement, key: "ArrowUp" | "ArrowDown") => {
			fireEvent.keyDown(box, { key });
			fireEvent.keyUp(box, { key });
		};

		beforeEach(() => {
			localStorage.clear();
			useInputStore.setState({ inputs: {} });
		});

		it("steps back through sent commands and forward to the draft", async () => {
			const user = userEvent.setup();
			const onRun = vi.fn();
			open();
			render(<Harness onRun={onRun} />);
			const box = screen.getByRole("textbox", { name: "Command" });

			await user.type(box, "ls{Enter}");
			act(() => shellActions.setDraft("s1", ""));
			await user.type(box, "pwd{Enter}");
			act(() => shellActions.setDraft("s1", ""));
			await user.type(box, "git");

			arrow(box, "ArrowUp");
			expect(box).toHaveValue("pwd");
			arrow(box, "ArrowUp");
			expect(box).toHaveValue("ls");
			arrow(box, "ArrowDown");
			arrow(box, "ArrowDown");
			expect(box).toHaveValue("git");
		});

		it("stays put while a command is being sent", async () => {
			const user = userEvent.setup();
			let answer: (r: { run_id: string; queued: boolean }) => void = () => {};
			shellRun.mockReturnValue(
				new Promise((resolve) => {
					answer = resolve;
				}),
			);
			open();
			render(<Harness onRun={(c) => void shellActions.run("s1", c, true)} />);
			const box = screen.getByRole("textbox", { name: "Command" });

			await user.type(box, "make{Enter}");
			arrow(box, "ArrowUp");
			await act(async () => answer({ run_id: "r9", queued: false }));
			expect(box).toHaveValue("");
			arrow(box, "ArrowDown");
			expect(box).toHaveValue("");
			arrow(box, "ArrowUp");
			expect(box).toHaveValue("make");
		});

		it("is shared by every Shell and kept across leaving the page", async () => {
			const user = userEvent.setup();
			open();
			const { unmount } = render(<Harness />);
			await user.type(screen.getByRole("textbox"), "make test{Enter}");
			unmount();

			open({}, "s2");
			render(<ShellInput shellId="s2" onRun={vi.fn()} onInput={vi.fn()} />);
			const box = screen.getByRole("textbox", { name: "Command" });
			expect(box).toBeEnabled();
			arrow(box, "ArrowUp");
			expect(box).toHaveValue("make test");
		});

		it("never takes in chat's history, nor gives commands to it", async () => {
			const user = userEvent.setup();
			localStorage.setItem(CHAT_HISTORY_KEY, JSON.stringify(["chat message"]));
			open();
			render(<Harness />);
			const box = screen.getByRole("textbox", { name: "Command" });

			arrow(box, "ArrowUp");
			expect(box).toHaveValue("");

			await user.type(box, "export TOKEN=secret{Enter}");
			expect(
				JSON.parse(localStorage.getItem(CHAT_HISTORY_KEY) ?? "[]"),
			).toEqual(["chat message"]);
			// Nothing of the command reaches storage at all (docs/shell-ui.md#commands).
			const stored = Array.from({ length: localStorage.length }, (_, i) => {
				const key = localStorage.key(i) ?? "";
				return `${key}=${localStorage.getItem(key)}`;
			});
			expect(stored.length).toBeGreaterThan(0);
			expect(stored.join("\n")).not.toContain("TOKEN");
		});

		it("keeps the draft out of chat's drafts", async () => {
			const user = userEvent.setup();
			open();
			render(<Harness />);
			await user.type(screen.getByRole("textbox"), "make");
			expect(useInputStore.getState().inputs).toEqual({});
		});

		it("does not walk history in input to a program", async () => {
			const user = userEvent.setup();
			open();
			render(<Harness />);
			await user.type(screen.getByRole("textbox"), "ls{Enter}");
			setLive(busy());

			const box = screen.getByRole("textbox", { name: "Input to npm run dev" });
			arrow(box, "ArrowUp");
			expect(box).toHaveValue("");
		});

		it("does not record a command the box refused", async () => {
			const user = userEvent.setup();
			open();
			render(<Harness />);
			const box = screen.getByRole("textbox", { name: "Command" });
			await user.click(box);
			await user.paste("ls\npwd");
			await user.keyboard("{Enter}");
			act(() => shellActions.setDraft("s1", ""));

			arrow(box, "ArrowUp");
			expect(box).toHaveValue("");
		});
	});
});
