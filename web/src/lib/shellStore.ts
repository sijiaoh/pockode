import { create } from "zustand";
import type {
	RunningOutput,
	ShellControlKey,
	ShellListChangedNotification,
	ShellListItem,
	ShellListSubscribeResult,
	ShellLive,
	ShellNotification,
	ShellRecord,
	ShellSubscribeResult,
} from "../types/shell";
import { errorMessage } from "../utils/errorMessage";
import { onClientClock, readServerClock, serverTime } from "./chatItems";
import { memoryHistory } from "./inputHistory";
import { shellRefusedReason } from "./rpc/shell";
import {
	isConnectionLost,
	isInvalidParamsRejection,
	isRPCTimeout,
	useWSStore,
} from "./wsStore";

/**
 * The current worktree's Shells, from `shell.list.subscribe`
 * (docs/shell-ui.md#in-the-sidebar). Read by the sidebar and by the Shell
 * page, which decides from it whether a URL names a Shell at all.
 */
export interface ShellListState {
	/** The subscription has answered; nothing about Shells is drawn before. */
	answered: boolean;
	/**
	 * The worktree the answer is for. A URL of another worktree — reached by
	 * Back across a switch, before the connection has followed it — is not
	 * judged by it.
	 */
	worktree: string | null;
	/**
	 * A worktree switch is under way: what is held is the worktree being left,
	 * kept on screen until the new one's answer replaces it, and not to be
	 * judged against a URL of the new one.
	 */
	reloading: boolean;
	/** False on Windows, which has no Shells. */
	supported: boolean;
	/** Oldest first, as the server lists them. */
	shells: ShellListItem[];
	error: string | null;
}

/**
 * The Shell on screen: its snapshot, then everything its subscription was
 * sent (docs/shell.md#notifications). Records are the history as written;
 * `live` and `output` are live state, replaced as they arrive.
 */
export interface ShellView {
	shellId: string;
	/** `loading` until the first snapshot; a resubscribe keeps what is held. */
	status: "loading" | "ready" | "error";
	error: string | null;
	/** `shell.subscribe` was refused `unsupported_platform`. */
	unsupported: boolean;
	shell: ShellListItem | null;
	live: ShellLive | null;
	output: RunningOutput | null;
	/** In seq order. */
	records: ShellRecord[];
	hasMore: boolean;
	/**
	 * When the running block's S happened, on this client's clock: the moment
	 * a `shell.live` brought it, or its `started_at` carried over through the
	 * snapshot's `server_time` (docs/code/frontend-state.md#times-on-a-run).
	 * Null while nothing has started.
	 */
	runningSeenAt: number | null;
	/** `shell.deleted` arrived for it, and not as this client's own delete. */
	deleted: boolean;
	/** A `shell.records.page` is out for older records. */
	olderLoading: boolean;
	/** Why the last page of older records failed, until a retry. */
	olderError: string | null;
	/**
	 * Pages of older records landed since the snapshot, which resets it: what
	 * the history's scroll reads a replaced history from.
	 */
	pages: number;
	/**
	 * How many snapshots the view has taken: a change in it is a history
	 * replaced, not records arriving one by one.
	 */
	snapshots: number;
}

/**
 * A line at the input area (docs/shell-ui.md#when-a-command-is-not-taken).
 * Never holds input to a program — only a command, which the user may want
 * back.
 */
export interface InputNotice {
	key: string;
	text: string;
	/** A command not taken, offered with Edit and Copy. */
	command?: string;
}

interface ShellState {
	list: ShellListState;
	view: ShellView | null;
	/**
	 * Shells this client is deleting: the request is out. Their
	 * `shell.deleted` is this client's own and shows nothing.
	 */
	deleting: ReadonlySet<string>;
	/**
	 * Shells this client deleted, or may have: the request succeeded, or its
	 * reply was lost with the connection. Their absence from the list is this
	 * client's own doing, so the page leaves rather than saying another device
	 * did it. Cleared only by a list snapshot that still holds the Shell —
	 * a lost reply's delete that never happened; a Shell id is never reused.
	 */
	deletedHere: ReadonlySet<string>;
	/**
	 * Each Shell's command draft, in memory only: a command line can hold a
	 * secret, so it is never written to localStorage
	 * (docs/shell-ui.md#commands). Input to a program is never here.
	 */
	drafts: Readonly<Record<string, string>>;
	/**
	 * Shells with a `shell.run` out: a request in flight, so it outlives the
	 * page that sent it (docs/shell-ui.md#commands).
	 */
	submitting: ReadonlySet<string>;
	/**
	 * Each Shell's lines at the input area saying what was not done, oldest
	 * first. Kept past the page, like the draft: a command not taken is held
	 * nowhere else, and one refused after the page was left is said on return.
	 */
	notices: Readonly<Record<string, readonly InputNotice[]>>;
	/**
	 * When this client saw each busy Shell's list item take its command
	 * (docs/shell-ui.md#a-shells-name): counted once per Shell, so every place
	 * that names it switches to the command at the same moment.
	 */
	busySince: Readonly<Record<string, BusySince>>;
	/**
	 * The sidebar section's remembered open-or-closed, as the user left it off
	 * a Shell page (docs/shell-ui.md#open-and-closed). Per browser, not per
	 * worktree: whether someone works with Shells is a habit.
	 */
	sectionExpanded: boolean;
	/**
	 * The Shell whose page the user collapsed the section on, in memory only:
	 * a press there is about that visit, honoured until the Shell on screen
	 * changes.
	 */
	sectionClosedOn: string | null;
}

export interface BusySince {
	command: string;
	/** On this client's clock; 0 for a Shell already busy when first listed. */
	at: number;
}

const SECTION_EXPANDED_KEY = "pockode:shellSectionExpanded";

function getStoredSectionExpanded(): boolean {
	return localStorage.getItem(SECTION_EXPANDED_KEY) === "true";
}

/**
 * The commands sent from any Shell's box, newest first, for ArrowUp to step
 * back through. One for every Shell — a shell's own history file is shared
 * by all its terminals the same way — and never the chat composer's. In
 * memory only, for the reason the draft is (docs/shell-ui.md#commands).
 */
export const shellCommandHistory = memoryHistory();

const INITIAL_LIST: ShellListState = {
	answered: false,
	worktree: null,
	reloading: false,
	supported: true,
	shells: [],
	error: null,
};

export const useShellStore = create<ShellState>(() => ({
	list: INITIAL_LIST,
	view: null,
	deleting: new Set(),
	deletedHere: new Set(),
	drafts: {},
	submitting: new Set(),
	notices: {},
	busySince: {},
	sectionExpanded: getStoredSectionExpanded(),
	sectionClosedOn: null,
}));

/**
 * Whether the sidebar's Shells section is open: on a Shell page unless the
 * user collapsed it there, elsewhere as they left it.
 */
export function isSectionOpen(
	state: Pick<ShellState, "sectionExpanded" | "sectionClosedOn">,
	currentShellId: string | null,
): boolean {
	return currentShellId === null
		? state.sectionExpanded
		: state.sectionClosedOn !== currentShellId;
}

/** Where `item` goes: in place when it is held, else at the end (oldest first). */
function upsert(shells: ShellListItem[], item: ShellListItem): ShellListItem[] {
	const index = shells.findIndex((s) => s.id === item.id);
	if (index === -1) return [...shells, item];
	const next = shells.slice();
	next[index] = item;
	return next;
}

export function applyListChange(
	shells: ShellListItem[],
	change: ShellListChangedNotification,
): ShellListItem[] {
	switch (change.operation) {
		case "create":
		case "update":
			return upsert(shells, change.shell);
		case "delete":
			return shells.filter((s) => s.id !== change.shell_id);
		case "sync":
			return change.shells ?? [];
	}
}

/**
 * `busySince` following `shells`. An item busy with a command keeps its entry
 * while the command is the same, else starts one at `at`; any other drops it.
 */
function followBusy(
	held: Readonly<Record<string, BusySince>>,
	shells: ShellListItem[],
	at: number,
): Readonly<Record<string, BusySince>> {
	const next: Record<string, BusySince> = {};
	for (const shell of shells) {
		if (shell.process !== "busy" || shell.command === undefined) continue;
		const before = held[shell.id];
		next[shell.id] =
			before?.command === shell.command
				? before
				: { command: shell.command, at };
	}
	return next;
}

/**
 * `record` added in seq order. A `cleared` record means everything before it
 * is gone: every record with a smaller seq is dropped.
 */
export function applyRecord(
	records: ShellRecord[],
	record: ShellRecord,
): ShellRecord[] {
	const kept =
		record.type === "cleared"
			? records.filter((r) => r.seq > record.seq)
			: records.filter((r) => r.seq !== record.seq);
	const last = kept.at(-1);
	if (!last || last.seq < record.seq) return [...kept, record];
	const index = kept.findIndex((r) => r.seq > record.seq);
	return [...kept.slice(0, index), record, ...kept.slice(index)];
}

/**
 * A page of older records put in front of `records`, or null when the front
 * has moved since the page was asked for before `before`: a snapshot replaced
 * the history, or a `cleared` record dropped it, and the page would leave a
 * gap or bring back what was cleared.
 */
function prependPage(
	records: ShellRecord[],
	page: ShellRecord[],
	before: number,
): ShellRecord[] | null {
	if (records[0]?.seq !== before) return null;
	return [...page.filter((r) => r.seq < before), ...records];
}

/** The line number of `lines[index]` in an output holding `[0, h)` then `[t, n)`. */
function lineNumber(output: RunningOutput, index: number): number {
	return index < output.head_end
		? index
		: output.tail_start + (index - output.head_end);
}

/**
 * A `shell.output` applied as docs/shell.md#notifications says: every held line
 * numbered `from` or more, and every one in `[head_end, tail_start)`, is
 * dropped, then `lines` go in. Output of another run starts afresh.
 */
export function applyOutput(
	held: RunningOutput | null,
	update: Extract<ShellNotification, { type: "output" }>,
): RunningOutput {
	const next = {
		run_id: update.run_id,
		head_end: update.head_end,
		tail_start: update.tail_start,
		total: update.total,
	};
	if (!held || held.run_id !== update.run_id) {
		return { ...next, lines: update.lines };
	}
	const kept = held.lines.filter((_, index) => {
		const n = lineNumber(held, index);
		return n < update.from && (n < update.head_end || n >= update.tail_start);
	});
	return { ...next, lines: [...kept, ...update.lines] };
}

/**
 * When the running block of `live` started on this client's clock. A start
 * this client saw arrive is counted from its arrival; one already known keeps
 * its reading.
 */
function seenAtAfterLive(
	view: ShellView,
	live: ShellLive,
	now: number,
): number | null {
	const running = live.running;
	if (!running?.started_at) return null;
	const before = view.live?.running;
	if (before?.run_id === running.run_id && before.started_at) {
		return view.runningSeenAt;
	}
	return now;
}

function viewOf(shellId: string): ShellView {
	return {
		shellId,
		status: "loading",
		error: null,
		unsupported: false,
		shell: null,
		live: null,
		output: null,
		records: [],
		hasMore: false,
		runningSeenAt: null,
		deleted: false,
		olderLoading: false,
		olderError: null,
		pages: 0,
		snapshots: 0,
	};
}

let nextKey = 0;
const clientKey = () => `c${++nextKey}`;

/** Where: server/shell/shell.go's MaxCommandBytes and MaxInputBytes. */
const MAX_COMMAND_BYTES = 16 * 1024;
const MAX_INPUT_BYTES = 1000;

const utf8Length = (text: string) => new TextEncoder().encode(text).length;

/** A C0 byte or DEL, other than those `allowed`. */
function hasControl(text: string, allowed = ""): boolean {
	for (const ch of text) {
		const code = ch.charCodeAt(0);
		if ((code < 0x20 || code === 0x7f) && !allowed.includes(ch)) return true;
	}
	return false;
}

/**
 * Why `command` cannot be sent, or null: the server's own checks
 * (docs/shell.md#commands), made before it has to.
 */
export function commandProblem(command: string): string | null {
	if (/[\r\n\t]/.test(command)) {
		return "A command is one line — remove the line breaks (multi-line commands aren't supported).";
	}
	if (hasControl(command)) {
		return "A command can't contain control characters — remove them.";
	}
	if (utf8Length(command) > MAX_COMMAND_BYTES) {
		return "This command is too long (16 KiB at most).";
	}
	return null;
}

/** Why `text` cannot be sent to a program, or null (docs/shell.md#input-while-a-command-runs). */
export function inputProblem(text: string): string | null {
	if (hasControl(text, "\t") || utf8Length(text) > MAX_INPUT_BYTES) {
		return "Input is one line of at most 1000 bytes.";
	}
	return null;
}

/** What a `shell.run` refusal says (docs/shell-ui.md#when-a-command-is-not-taken). */
function runFailureText(error: unknown): string {
	if (isConnectionLost(error)) {
		return "The connection dropped before the server answered; check the history to see whether it ran.";
	}
	if (isRPCTimeout(error)) {
		return "The server didn't answer in time; check the history to see whether it ran.";
	}
	switch (shellRefusedReason(error)) {
		case "busy":
			return "A command started before yours was sent, so it wasn't run. The box now types into the running command.";
		case "queue_full":
			return "16 commands are already waiting. Wait for one to finish.";
		case "no_supported_shell":
			return "No shell to run it in: neither $SHELL, zsh nor bash was found on the server.";
		case "worktree_deleting":
			return "This worktree is being deleted.";
	}
	if (isInvalidParamsRejection(error)) return errorMessage(error);
	return `Couldn't run the command: ${errorMessage(error)}`;
}

/** What a `shell.input` failure says, never with the text sent. */
function inputFailureText(error: unknown): string {
	if (shellRefusedReason(error) === "not_running") {
		return "The command ended before your input was sent; it was discarded.";
	}
	if (isConnectionLost(error)) {
		return "The connection dropped before the server answered; check the history to see whether the program got your input.";
	}
	if (isRPCTimeout(error)) {
		return "The server didn't answer in time; check the history to see whether the program got your input.";
	}
	if (shellRefusedReason(error) === "worktree_deleting") {
		return "This worktree is being deleted.";
	}
	if (isInvalidParamsRejection(error)) return errorMessage(error);
	return `Couldn't send the input: ${errorMessage(error)}`;
}

/** The box is in command mode: no command is running (docs/shell-ui.md#modes). */
export function isCommandMode(live: ShellLive | null): boolean {
	return live?.process !== "busy";
}

/** Updates the view only while it is still the Shell named. */
function updateView(shellId: string, update: (view: ShellView) => ShellView) {
	useShellStore.setState((s) =>
		s.view?.shellId === shellId ? { view: update(s.view) } : s,
	);
}

const ws = () => useWSStore.getState().actions;

function updateNotices(
	shellId: string,
	update: (notices: readonly InputNotice[]) => readonly InputNotice[],
) {
	useShellStore.setState((s) => ({
		notices: { ...s.notices, [shellId]: update(s.notices[shellId] ?? []) },
	}));
}

/** A command not taken stays through input, the one place it is kept. */
const commandsOnly = (notices: readonly InputNotice[]) =>
	notices.filter((n) => n.command !== undefined);

/** Whether this client deleted `shellId`, is deleting it, or may have. */
function isOwnDeletion(
	state: Pick<ShellState, "deleting" | "deletedHere">,
	shellId: string,
): boolean {
	return state.deleting.has(shellId) || state.deletedHere.has(shellId);
}

export const shellActions = {
	listSubscribed(result: ShellListSubscribeResult, worktree: string | null) {
		useShellStore.setState((s) => {
			const list: ShellListState = {
				answered: true,
				worktree,
				reloading: false,
				supported: result.supported,
				shells: result.shells,
				error: null,
			};
			// Already busy when the list answered, a resubscribe's too: running
			// for at least as long.
			const busySince = followBusy({}, result.shells, 0);
			const survived = result.shells.filter((shell) =>
				s.deletedHere.has(shell.id),
			);
			if (survived.length === 0) return { list, busySince };
			const deletedHere = new Set(s.deletedHere);
			for (const shell of survived) deletedHere.delete(shell.id);
			return { list, busySince, deletedHere };
		});
	},

	listChanged(change: ShellListChangedNotification) {
		useShellStore.setState((s) => {
			const shells = applyListChange(s.list.shells, change);
			return {
				list: { ...s.list, shells },
				busySince: followBusy(s.busySince, shells, Date.now()),
			};
		});
	},

	listFailed(error: unknown, worktree: string | null) {
		useShellStore.setState((s) => ({
			list: {
				...s.list,
				answered: true,
				worktree,
				reloading: false,
				error: errorMessage(error),
			},
		}));
	},

	listReloading() {
		useShellStore.setState((s) => ({ list: { ...s.list, reloading: true } }));
	},

	listReset() {
		useShellStore.setState({ list: INITIAL_LIST, busySince: {} });
	},

	/**
	 * Makes a Shell and puts it in the list at once, so the page pushed for it
	 * is never taken for missing while `shell.list.changed` is on its way.
	 */
	async create(): Promise<ShellListItem> {
		const item = await ws().shellCreate();
		useShellStore.setState((s) => ({
			list: { ...s.list, shells: upsert(s.list.shells, item) },
		}));
		return item;
	},

	/**
	 * Marked before the request, so its own `shell.deleted` is recognised. A
	 * success, or a reply lost with the connection — after which the Shell may
	 * well be gone by this client's own hand, and the reconnect's list says
	 * which — moves it to `deletedHere`. Any other failure takes the mark off:
	 * a refusal, a request never sent, or a timeout, which no list snapshot
	 * would follow to clear it.
	 */
	async delete(shellId: string): Promise<void> {
		useShellStore.setState((s) => ({
			deleting: new Set(s.deleting).add(shellId),
		}));
		const settle = (maybeDeleted: boolean) =>
			useShellStore.setState((s) => {
				const deleting = new Set(s.deleting);
				deleting.delete(shellId);
				return maybeDeleted
					? { deleting, deletedHere: new Set(s.deletedHere).add(shellId) }
					: { deleting };
			});
		try {
			await ws().shellDelete(shellId);
		} catch (error) {
			settle(isConnectionLost(error));
			throw error;
		}
		settle(true);
	},

	/** The history is cleared when the `cleared` record arrives, not here. */
	clear(shellId: string): Promise<void> {
		return ws().shellClear(shellId);
	},

	/**
	 * The page opened on `shellId`. Reopening the one held keeps it, so a
	 * resubscribe replaces the history rather than blanking it first.
	 */
	viewOpen(shellId: string) {
		useShellStore.setState((s) =>
			s.view?.shellId === shellId ? s : { view: viewOf(shellId) },
		);
	},

	viewClose(shellId: string) {
		useShellStore.setState((s) =>
			s.view?.shellId === shellId ? { view: null } : s,
		);
	},

	/** The snapshot replaces whatever was held: there is no resume. */
	viewSubscribed(
		shellId: string,
		result: ShellSubscribeResult,
		receivedAt: number,
	) {
		updateView(shellId, (view) => {
			const startedAt = onClientClock(
				serverTime(result.live.running?.started_at),
				readServerClock(result, receivedAt),
			);
			return {
				...view,
				status: "ready",
				error: null,
				unsupported: false,
				shell: result.shell,
				live: result.live,
				output: result.output ?? null,
				records: result.records,
				hasMore: result.has_more,
				runningSeenAt: startedAt?.getTime() ?? null,
				olderLoading: false,
				olderError: null,
				pages: 0,
				snapshots: view.snapshots + 1,
			};
		});
	},

	viewNotified(shellId: string, notification: ShellNotification) {
		const now = Date.now();
		updateView(shellId, (view) => {
			switch (notification.type) {
				case "record": {
					const cleared = notification.record.type === "cleared";
					return {
						...view,
						records: applyRecord(view.records, notification.record),
						hasMore: cleared ? false : view.hasMore,
					};
				}
				case "live":
					return {
						...view,
						live: notification.live,
						// Output belongs to one run; a new run's arrives on its own.
						output:
							view.output?.run_id === notification.live.running?.run_id
								? view.output
								: null,
						runningSeenAt: seenAtAfterLive(view, notification.live, now),
					};
				case "output":
					return { ...view, output: applyOutput(view.output, notification) };
				case "deleted":
					return isOwnDeletion(useShellStore.getState(), shellId)
						? view
						: { ...view, deleted: true };
			}
		});
	},

	setDraft(shellId: string, draft: string) {
		useShellStore.setState((s) => ({
			drafts: { ...s.drafts, [shellId]: draft },
		}));
	},

	/**
	 * A send the client itself refused: the press is a send, so it dismisses
	 * the lines before it — but input, as `input` does, keeps a command's.
	 */
	refuse(shellId: string, text: string, input = false) {
		updateNotices(shellId, (notices) => [
			...(input ? commandsOnly(notices) : []),
			{ key: clientKey(), text },
		]);
	},

	dismissNotice(shellId: string, key: string) {
		updateNotices(shellId, (notices) => notices.filter((n) => n.key !== key));
	},

	/**
	 * Submits a command (docs/shell-ui.md#commands). One sent from the box
	 * stays there until the reply, which takes it out unless the user has
	 * changed it since; `Run again` leaves the box alone. One not taken
	 * becomes a line at the input area, kept there with Edit — but for
	 * `unsupported_platform`, where the page turns to the Windows state.
	 */
	async run(shellId: string, command: string, fromBox: boolean): Promise<void> {
		useShellStore.setState((s) => ({
			submitting: new Set(s.submitting).add(shellId),
			notices: { ...s.notices, [shellId]: [] },
		}));
		// The box lets the command go once it ran or a line holds it.
		const settle = (letGo: boolean) =>
			useShellStore.setState((s) => {
				const submitting = new Set(s.submitting);
				submitting.delete(shellId);
				const leaves = letGo && fromBox && s.drafts[shellId] === command;
				return {
					submitting,
					...(leaves && { drafts: { ...s.drafts, [shellId]: "" } }),
				};
			});
		try {
			await ws().shellRun(shellId, command);
		} catch (error) {
			if (shellRefusedReason(error) === "unsupported_platform") {
				// The page turns to the Windows state, which says it all.
				settle(false);
				updateView(shellId, (v) => ({ ...v, unsupported: true }));
				return;
			}
			settle(true);
			updateNotices(shellId, (notices) => [
				...notices,
				{ key: clientKey(), text: runFailureText(error), command },
			]);
			return;
		}
		settle(true);
	},

	/**
	 * Ctrl-C, Ctrl-D or Kill (docs/shell-ui.md#ctrl-c-ctrl-d-and-kill).
	 * Resolves to what to say under the controls row, or null — for a press
	 * that landed after its command ended too, since what it asked for has
	 * happened.
	 */
	async control(
		shellId: string,
		key: ShellControlKey | "kill",
	): Promise<string | null> {
		try {
			await (key === "kill"
				? ws().shellKill(shellId)
				: ws().shellControl(shellId, key));
			return null;
		} catch (error) {
			if (shellRefusedReason(error) === "not_running") return null;
			const name = { interrupt: "Ctrl-C", eof: "Ctrl-D", kill: "Kill" }[key];
			if (isConnectionLost(error)) {
				return `The connection dropped before the server answered ${name}.`;
			}
			return `Couldn't send ${name}: ${errorMessage(error)}`;
		}
	},

	/**
	 * One line to the running program. The text is the caller's to drop at
	 * the press; nothing here keeps it, failure included.
	 */
	async input(shellId: string, text: string): Promise<void> {
		updateNotices(shellId, commandsOnly);
		try {
			await ws().shellInput(shellId, text);
		} catch (error) {
			updateNotices(shellId, (notices) => [
				...notices,
				{ key: clientKey(), text: inputFailureText(error) },
			]);
		}
	},

	/**
	 * The page of records before the oldest held (docs/shell-ui.md#loading-paging-and-the-empty-shell).
	 * One at a time. A page that lands after the history was replaced or
	 * cleared is dropped; the sentinel asks again if there is still more.
	 */
	async loadOlder(shellId: string) {
		const view = useShellStore.getState().view;
		if (view?.shellId !== shellId || view.olderLoading || !view.hasMore) return;
		const oldest = view.records[0];
		if (!oldest) return;
		const { snapshots } = view;
		updateView(shellId, (v) => ({
			...v,
			olderLoading: true,
			olderError: null,
		}));
		// A page asked for a history a snapshot has since replaced says nothing
		// about the one held, which pages on its own.
		const current = (v: ShellView) => v.snapshots === snapshots;
		try {
			const page = await ws().shellRecordsPage(shellId, oldest.seq);
			updateView(shellId, (v) => {
				if (!current(v)) return v;
				const records = prependPage(v.records, page.records, oldest.seq);
				if (!records) return { ...v, olderLoading: false };
				return {
					...v,
					olderLoading: false,
					records,
					hasMore: page.has_more,
					pages: v.pages + 1,
				};
			});
		} catch (error) {
			updateView(shellId, (v) =>
				current(v)
					? { ...v, olderLoading: false, olderError: errorMessage(error) }
					: v,
			);
		}
	},

	/**
	 * The section's toggle, pressed with `currentShellId`'s page open (null
	 * off a Shell page). Only a press off a Shell page is remembered.
	 */
	toggleSection(currentShellId: string | null) {
		useShellStore.setState((s) => {
			if (currentShellId === null) {
				const sectionExpanded = !s.sectionExpanded;
				localStorage.setItem(SECTION_EXPANDED_KEY, String(sectionExpanded));
				return { sectionExpanded };
			}
			return {
				sectionClosedOn:
					s.sectionClosedOn === currentShellId ? null : currentShellId,
			};
		});
	},

	/**
	 * The Shell on screen is now `shellId` (null for none). A collapse made on
	 * another Shell's page is over: arriving on a Shell page opens the section.
	 */
	sectionShellShown(shellId: string | null) {
		useShellStore.setState((s) =>
			s.sectionClosedOn === null || s.sectionClosedOn === shellId
				? s
				: { sectionClosedOn: null },
		);
	},

	viewFailed(shellId: string, error: unknown, unsupported: boolean) {
		updateView(shellId, (view) => ({
			...view,
			status: "error",
			error: errorMessage(error),
			unsupported,
		}));
	},
};

/** Test helper: back to the state the app starts in. */
export function resetShellStore() {
	shellCommandHistory.clear();
	useShellStore.setState({
		list: INITIAL_LIST,
		view: null,
		deleting: new Set(),
		deletedHere: new Set(),
		drafts: {},
		submitting: new Set(),
		notices: {},
		busySince: {},
		sectionExpanded: getStoredSectionExpanded(),
		sectionClosedOn: null,
	});
}
