import type { JSONRPCRequester } from "json-rpc-2.0";
import type { PageItem } from "../../types/chatItems";
import type { FileContent } from "../../types/contents";

/** `rpc.WorkflowAgentReadParams`. */
export interface WorkflowAgentReadParams {
	session_id: string;
	/** The call that launched the run. */
	tool_use_id: string;
	/** The agent in it (`WorkflowAgent.index`). */
	index: number;
	/** The record a cursor is from; goes with every cursor. */
	record_id?: string;
	/** Cursors the server handed out, at most one; neither asks for the newest part. */
	before?: number;
	after?: number;
}

/** `rpc.WorkflowAgentRecordStatus`: whether there was something to read, and why not. */
export type WorkflowAgentRecordStatus =
	| "ok"
	/** At work, with nothing written yet. */
	| "pending"
	/** Ended, with nothing written. */
	| "empty"
	/** No reference to a record was kept: no id, or no receipt of the launch. */
	| "none"
	/** Not on this machine, or not any more. */
	| "gone"
	/** Lines, but none this version can read. */
	| "unknown_format"
	/** The read failed or was refused; `reason` says which. */
	| "unreadable"
	/** The cursor is from another record than the agent's present one. */
	| "superseded";

/** `rpc.WorkflowAgentReadResult`: one part of a workflow agent's record. */
export interface WorkflowAgentReadResult {
	status: WorkflowAgentRecordStatus;
	reason?: string;
	record_id?: string;
	/**
	 * The agent was reported ended before the read. With no `has_newer` this was
	 * all of it, but for the last line, written a moment after the report.
	 */
	ended?: boolean;
	/** In no turn and without a seq; one that comes again replaces the one of its id. */
	items: PageItem[];
	/** What the agent was asked, with the part that has the record's beginning. */
	prompt?: string;
	/** Older parts; absent from the reply to `after`. */
	has_more?: boolean;
	before?: number;
	/** Newer parts; absent from the reply to `before`. */
	has_newer?: boolean;
	after?: number;
	server_time?: string;
}

/** `rpc.WorkflowAgentImageParams`. */
export interface WorkflowAgentImageParams {
	session_id: string;
	tool_use_id: string;
	index: number;
	/** The record the image was described in. */
	record_id: string;
	/** Its name there (`FileBlock.record_image`). */
	image: string;
}

/**
 * `rpc.WorkflowAgentImageResult`: with `ok` the image is an attachment of the
 * session, and `file` what `attachment.get` answers for it.
 */
export interface WorkflowAgentImageResult {
	/** `not_image`: the record calls it an image, and its bytes are not one. */
	status: WorkflowAgentRecordStatus | "not_image";
	reason?: string;
	attachment_id?: string;
	file?: FileContent;
}

export interface WorkflowAgentActions {
	/** Fetches one image a part of the record only described. */
	loadWorkflowAgentImage: (
		params: WorkflowAgentImageParams,
	) => Promise<WorkflowAgentImageResult>;
	/** Reads one part of the CLI's record of a workflow agent's work. */
	readWorkflowAgent: (
		params: WorkflowAgentReadParams,
	) => Promise<WorkflowAgentReadResult>;
}

export function createWorkflowAgentActions(
	getClient: () => JSONRPCRequester<void> | null,
): WorkflowAgentActions {
	return {
		loadWorkflowAgentImage: async (params) => {
			const client = getClient();
			if (!client) {
				throw new Error("Not connected");
			}
			return (await client.request(
				"workflow_agent.image",
				params,
			)) as WorkflowAgentImageResult;
		},
		readWorkflowAgent: async (params) => {
			const client = getClient();
			if (!client) {
				throw new Error("Not connected");
			}
			return (await client.request(
				"workflow_agent.read",
				params,
			)) as WorkflowAgentReadResult;
		},
	};
}
