/**
 * The transcript as the server sends it: pages of items grouped into turns,
 * and the updates and stream deltas that keep a page current
 * (docs/agent-chat.md#history-paging, #live-updates).
 *
 * Hand-written: these mirror `server/projection/page.go` and `update.go`,
 * which the wire type generator does not cover. The nested record payloads it
 * does cover come from `wire.generated.ts`.
 */
import type { HistorySeq } from "./message";
import type * as Wire from "./wire.generated";

/** `projection.Turn`. */
export interface ChatTurn {
	turn_id: string;
	origin: Wire.TurnOrigin;
	message_id?: string;
	started_at?: string;
	start_seq?: HistorySeq;
	ended: boolean;
	outcome?:
		| "completed"
		| "failed"
		| "auth_failed"
		| "aborted"
		| "process_died"
		| (string & {});
	/** The signal that ended it: says whether an aborted turn was interrupted. */
	ended_by?: string;
	end_seq?: HistorySeq;
	ended_at?: string;
}

/** `projection.DiscardedMessage`. */
export interface DiscardedMessage {
	message_id?: string;
	excerpt?: string;
	seq?: HistorySeq;
}

export interface PageTurn {
	turn?: ChatTurn;
	continued?: boolean;
	items: PageItem[];
	discarded?: DiscardedMessage[];
}

export type ItemKind =
	| "message"
	| "text"
	| "thinking"
	| "tool"
	| "question"
	| "plan"
	| "workflow_phase"
	| "read"
	| "peer_message"
	| "system"
	| "warning"
	| "error"
	| "raw"
	| "command_output"
	/** Only in a workflow agent's record, never in a session's transcript. */
	| "record_note";

export interface MessageItem {
	message_id?: string;
	content?: string;
	observed_at?: string;
	origin?: Wire.MessageOrigin | "work";
	subtype?: Wire.MessageSubtype;
	meta?: Wire.MessageMeta;
	answering?: Wire.QuestionAnswer[];
	html_action?: Wire.Action;
	attachments?: Wire.FileBlock[];
	discarded?: boolean;
}

export interface TextItem {
	content?: string;
	parent_tool_use_id?: string;
}

export interface ThinkingItem {
	content?: string;
	full_reasoning?: string;
	redacted?: boolean;
	duration_ms?: number;
	parent_tool_use_id?: string;
}

export type ToolItemStatus =
	| "running"
	| "awaiting_permission"
	| "background"
	| "succeeded"
	| "failed"
	| "interrupted"
	| "denied"
	| "expired";

/** `projection.Permission`. */
export interface ToolPermission {
	request_id: string;
	suggestions?: Wire.PermissionUpdate[];
	decision_reason?: string;
	blocked_path?: string;
	seq?: HistorySeq;
	status: "pending" | "allowed" | "denied" | "expired";
	choice?: Wire.PermissionChoiceName;
	by?: Wire.PermissionResponder;
	review?: Wire.PermissionReview;
	always?: boolean;
	answered_at?: string;
	reason?: Wire.CancelReason;
}

/** `projection.Result`. */
export interface ToolResult {
	text?: string;
	contents?: unknown;
	is_error?: boolean;
	subtype?: string;
	duration_ms?: number;
	exit_code?: number;
	subagent?: Wire.SubagentReport;
	workflow?: Wire.WorkflowReport;
	html_page?: string;
	work_ref?: Wire.WorkRef;
	observed_at?: string;
	seq?: HistorySeq;
}

export interface PlanItem {
	steps?: Wire.PlanStep[];
	explanation?: string;
	plan_id?: string;
	tool_use_id?: string;
	parent_tool_use_id?: string;
}

/**
 * `projection.WorkflowPhaseItem`: one phase of a workflow run, named by the
 * launching call and the phase's index.
 *
 * While that call has a live stream, an agent in its `workflow_progress` wins
 * over the one of the same index here, and may be one this item does not hold.
 * With no `state`, only the agent's name is known.
 */
export interface WorkflowPhaseItem {
	tool_use_id: string;
	/** Absent for the agents outside any phase. */
	phase?: number;
	title?: string;
	workflow?: string;
	agents?: Wire.WorkflowAgent[];
}

export interface ToolItem {
	tool_use_id?: string;
	tool_name?: string;
	tool_input?: unknown;
	parent_tool_use_id?: string;
	origin_tool_use_id?: string;
	status: ToolItemStatus;
	started_at?: string;
	ended_at?: string;
	permission?: ToolPermission;
	result?: ToolResult;
	backgrounded?: boolean;
	placeholder?: string;
	lost_with_process?: boolean;
	finished_after_stop?: boolean;
	plan?: PlanItem;
	/** On pages only: an update never carries a run's children. */
	children?: PageItem[];
}

/** `projection.Question`. */
export interface QuestionItem {
	request_id: string;
	header?: string;
	question: string;
	options?: Wire.QuestionOption[];
	multi_select?: boolean;
	asked_at?: string;
	legacy?: boolean;
	tool_use_id?: string;
	status: "open" | "answered" | "declined" | "withdrawn";
	answer?: Wire.QuestionAnswer;
	answered_in?: string;
	/** The answer a Stop threw away unread, which reopened the question. */
	discarded_answer?: Wire.QuestionAnswer;
	discarded_in?: string;
	reason?: Wire.CancelReason;
	resolved_at?: string;
}

export interface ReadItem {
	message_id?: string;
	observed_at?: string;
}

/** `projection.PeerMessageItem`. Nothing in it is verified. */
export interface PeerMessageItem {
	name?: string;
	from?: string;
	body?: string;
	/** Set only when `body` is not. */
	content?: string;
	sender_task_id?: string;
	observed_at?: string;
}

/** `projection.RecordNoteItem`: a remark on a place in a record. */
export interface RecordNoteItem {
	kind: RecordNoteKind;
}

/** Something too large to send, or where the agent's context was compacted. */
export type RecordNoteKind = "omitted" | "compacted";

export interface NoteItem {
	content?: string;
}

export interface WarningItem {
	message?: string;
	code?: string;
	auth_failure?: Wire.AuthFailure;
	usage_limit?: Wire.UsageLimit;
}

export interface ErrorItem {
	error?: string;
	auth_failure?: Wire.AuthFailure;
	usage_limit?: Wire.UsageLimit;
	observed_at?: string;
}

/** `projection.PageItem`: one item, its payload under the field named after its kind. */
export interface PageItem {
	/** Absent only on the warning standing in for a record nobody could write. */
	id?: number;
	kind: ItemKind;
	seq?: HistorySeq;
	last_seq?: HistorySeq;
	message?: MessageItem;
	text?: TextItem;
	thinking?: ThinkingItem;
	tool?: ToolItem;
	question?: QuestionItem;
	plan?: PlanItem;
	workflow_phase?: WorkflowPhaseItem;
	read?: ReadItem;
	peer_message?: PeerMessageItem;
	system?: NoteItem;
	warning?: WarningItem;
	error?: ErrorItem;
	raw?: NoteItem;
	command_output?: NoteItem;
	record_note?: RecordNoteItem;
}

/** `projection.Page`. */
export interface ChatPage {
	turns: PageTurn[];
	has_more: boolean;
	next_before_seq?: HistorySeq;
	through_seq?: HistorySeq;
	plan?: PageItem;
	/** The server's clock as it built the reply (RFC 3339). */
	server_time?: string;
}

/** `rpc.ThinkingStream`. */
export interface ThinkingStream {
	content?: string;
	full_reasoning?: string;
}

/** `rpc.ToolStream`. */
export interface ToolStream {
	activity?: string;
	output?: string;
	output_truncated?: boolean;
	subagent_progress?: Wire.SubagentProgress;
	/**
	 * Every agent of a workflow run; in a delta without `replace`, only those
	 * that changed, each replacing the one of its `index`.
	 */
	workflow_progress?: Wire.WorkflowProgress;
}

/** `rpc.ChatStreams`. */
export interface ChatStreams {
	thinking?: ThinkingStream;
	tools?: Record<string, ToolStream>;
}

export interface TurnUpdate {
	turn: ChatTurn;
	discarded?: DiscardedMessage[];
}

export interface ItemUpdate {
	turn_id?: string;
	parent?: number;
	item: PageItem;
}

export interface StreamsEnded {
	thinking?: boolean;
	tools?: string[];
}

/** `chat.update`, its subscription id taken off. */
export interface ChatUpdate {
	type: "update";
	through_seq?: HistorySeq;
	turns?: TurnUpdate[];
	items?: ItemUpdate[];
	plan?: PageItem;
	streams_ended?: StreamsEnded;
}

/** `chat.delta`, its subscription id taken off. */
export interface ChatDelta {
	type: "delta";
	thinking?: ThinkingStream & { replace?: boolean };
	tool?: ToolStream & { tool_use_id: string; replace?: boolean };
}

/**
 * `chat.resync`: the server could not tell this subscription something, and
 * sends nothing more on it. The client subscribes afresh.
 */
export interface ChatResync {
	type: "resync";
}

export type ChatNotification = ChatUpdate | ChatDelta | ChatResync;
