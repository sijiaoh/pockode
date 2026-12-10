import { JSONRPCErrorException, type JSONRPCRequester } from "json-rpc-2.0";
import type {
	ShellControlKey,
	ShellListItem,
	ShellRecordsPageResult,
	ShellRunResult,
} from "../../types/shell";
import { requireClient } from "./client";

/** Where: server/rpc/types.go's CodeShellRefused. */
const SHELL_REFUSED_CODE = -32017;

export type ShellRefusedReason =
	| "unsupported_platform"
	| "no_supported_shell"
	| "busy"
	| "queue_full"
	| "not_running"
	| "worktree_deleting";

const SHELL_REFUSED_REASONS: readonly string[] = [
	"unsupported_platform",
	"no_supported_shell",
	"busy",
	"queue_full",
	"not_running",
	"worktree_deleting",
] satisfies ShellRefusedReason[];

/**
 * Why the server refused a `shell.*` request, or null for any other failure.
 * Recognised by the code and `data.reason`, never the message, which is prose
 * the server may reword (docs/shell.md#errors).
 */
export function shellRefusedReason(error: unknown): ShellRefusedReason | null {
	if (
		!(error instanceof JSONRPCErrorException) ||
		error.code !== SHELL_REFUSED_CODE
	) {
		return null;
	}
	const reason = (error.data as { reason?: unknown } | undefined)?.reason;
	return typeof reason === "string" && SHELL_REFUSED_REASONS.includes(reason)
		? (reason as ShellRefusedReason)
		: null;
}

/**
 * The request/response half of the `shell.*` namespace. The two subscriptions
 * (`shell.list.*`, `shell.subscribe`) live in wsStore with the other watchers.
 */
export interface ShellActions {
	shellCreate: () => Promise<ShellListItem>;
	shellDelete: (shellId: string) => Promise<void>;
	shellRecordsPage: (
		shellId: string,
		beforeSeq: number,
		limit?: number,
	) => Promise<ShellRecordsPageResult>;
	shellRun: (shellId: string, command: string) => Promise<ShellRunResult>;
	/** The server adds the `\r`; `text` may be empty, a bare Enter. */
	shellInput: (shellId: string, text: string) => Promise<void>;
	shellControl: (shellId: string, key: ShellControlKey) => Promise<void>;
	shellKill: (shellId: string) => Promise<void>;
	shellClear: (shellId: string) => Promise<void>;
}

export function createShellActions(
	getClient: () => JSONRPCRequester<void> | null,
): ShellActions {
	const request = async <T>(method: string, params: object): Promise<T> =>
		requireClient(getClient).request(method, params);

	return {
		shellCreate: () => request("shell.create", {}),
		shellDelete: async (shellId) => {
			await request("shell.delete", { shell_id: shellId });
		},
		shellRecordsPage: (shellId, beforeSeq, limit) =>
			request("shell.records.page", {
				shell_id: shellId,
				before_seq: beforeSeq,
				...(limit === undefined ? {} : { limit }),
			}),
		shellRun: (shellId, command) =>
			request("shell.run", { shell_id: shellId, command }),
		shellInput: async (shellId, text) => {
			await request("shell.input", { shell_id: shellId, text });
		},
		shellControl: async (shellId, key) => {
			await request("shell.control", { shell_id: shellId, key });
		},
		shellKill: async (shellId) => {
			await request("shell.kill", { shell_id: shellId });
		},
		shellClear: async (shellId) => {
			await request("shell.clear", { shell_id: shellId });
		},
	};
}
