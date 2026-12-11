/**
 * The Shell RPC contract as the server sends it (docs/shell.md, "RPC
 * contract"; `server/rpc/types.go` and `server/shell/store.go`). Written by
 * hand, as the session list's types are: the wire-types generator covers chat
 * records only.
 */

export type ShellProcess = "none" | "starting" | "ready" | "busy";

/**
 * A Shell has no name of its own: it is named by `command` while `busy`, and
 * otherwise by the last element of `cwd` (docs/shell.md, "What a Shell is").
 */
export interface ShellListItem {
	id: string;
	created_at: string;
	process: ShellProcess;
	/** As `ShellLive.ended`. */
	ended: boolean;
	/** The running block's command, while `busy`. */
	command?: string;
	/** The Shell's last known directory, as `ShellLive.cwd`. */
	cwd: string;
}

export interface QueuedCommand {
	run_id: string;
	command: string;
	submitted_at: string;
}

export interface RunningBlockHead {
	run_id: string;
	/** Absent for a line Pockode did not write. */
	command?: string;
	cwd: string;
	submitted_at?: string;
	/** Absent until the block's S. */
	started_at?: string;
}

/** What a Shell is doing now: live state, never in a record. */
export interface ShellLive {
	process: ShellProcess;
	/**
	 * `process` is `none` because the Shell's process ended — `exit`, Kill
	 * reaching the shell, a Pockode stop or restart, a failed start — rather
	 * than because it never had one. The next command starts a new shell.
	 */
	ended: boolean;
	/** What actually runs, while a process exists. */
	shell?: "zsh" | "bash";
	cwd: string;
	queued: QueuedCommand[];
	running?: RunningBlockHead;
	masked_input: boolean;
	full_screen: boolean;
}

/** The running block's kept lines: `[0, head_end)` then `[tail_start, total)`. */
export interface RunningOutput {
	run_id: string;
	head_end: number;
	tail_start: number;
	total: number;
	lines: string[];
}

export type BlockOutcome =
	| "exited"
	| "not_run"
	| "dropped"
	| "shell_exited"
	| "stopped";

export interface BlockRecord {
	type: "block";
	seq: number;
	run_id: string;
	command?: string;
	cwd: string;
	submitted_at?: string;
	started_at?: string;
	ended_at?: string;
	outcome: BlockOutcome;
	exit_code?: number;
	end_cwd?: string;
	output?: string[];
	/** `output[after]` is the first tail line; `lines` were left out before it. */
	omitted?: { after: number; lines: number };
	full_screen?: boolean;
}

export interface RestartRecord {
	type: "restart";
	seq: number;
	at: string;
	cwd: string;
	cwd_missing?: boolean;
}

export interface StartFailedRecord {
	type: "start_failed";
	seq: number;
	at: string;
	reason: "no_ready" | "exited";
	exit_code?: number;
	output?: string[];
}

export interface ClearedRecord {
	type: "cleared";
	seq: number;
	at: string;
}

export type ShellRecord =
	| BlockRecord
	| RestartRecord
	| StartFailedRecord
	| ClearedRecord;

export interface ShellListSubscribeResult {
	/** False on a platform without Shells (Windows), with an empty list. */
	supported: boolean;
	shells: ShellListItem[];
}

export type ShellListChangedNotification = { id: string } & (
	| { operation: "create" | "update"; shell: ShellListItem }
	| { operation: "delete"; shell_id: string }
	// `shells` is left out when the list is empty (`omitzero` on the server).
	| { operation: "sync"; shells?: ShellListItem[] }
);

export interface ShellSubscribeResult {
	shell: ShellListItem;
	live: ShellLive;
	output?: RunningOutput;
	records: ShellRecord[];
	has_more: boolean;
	server_time: string;
}

export interface ShellRecordsPageResult {
	records: ShellRecord[];
	has_more: boolean;
}

export interface ShellRunResult {
	run_id: string;
	queued: boolean;
}

export type ShellControlKey = "interrupt" | "eof";

/** What one Shell's subscription is sent, `id` taken off. */
export type ShellNotification =
	| { type: "record"; record: ShellRecord }
	| { type: "live"; live: ShellLive }
	| {
			type: "output";
			run_id: string;
			head_end: number;
			tail_start: number;
			total: number;
			from: number;
			lines: string[];
	  }
	| { type: "deleted"; shell_id: string };
