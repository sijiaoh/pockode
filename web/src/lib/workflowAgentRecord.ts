import type { PageItem } from "../types/chatItems";
import type { ContentPart, WorkflowAgent } from "../types/message";
import {
	addOlderPage,
	applyUpdate,
	type ChatItems,
	createChatItems,
	installNewestPage,
	readServerClock,
} from "./chatItems";
import type {
	WorkflowAgentReadParams,
	WorkflowAgentReadResult,
	WorkflowAgentRecordStatus,
} from "./rpc/workflowAgent";
import { buildTranscript, createTranscriptCache } from "./transcript";

/** How often a running agent's record is read again. */
export const FOLLOW_INTERVAL_MS = 2000;
/**
 * How long after an agent ended its record can still grow: the CLI reports the
 * end first and writes the last line after it, 15 ms or so when measured on
 * 2.1.357.
 */
export const LAST_LINE_MS = 500;
/** One read that fails is nothing to tell: the next is two seconds away. */
const FAILURES_TOLD = 2;

/** What has been read of a workflow agent's record. */
export interface RecordView {
	/**
	 * How the first part stands: on its way, not to be had just now (`failed`,
	 * the request itself), or what the server said of the record.
	 */
	status:
		| "loading"
		| "failed"
		| Exclude<WorkflowAgentRecordStatus, "superseded">;
	reason?: string;
	/** The record the parts are from. */
	recordId?: string;
	parts: ContentPart[];
	/** What the agent was asked; known once the beginning is loaded. */
	prompt?: string;
	hasMore: boolean;
	isLoadingOlder: boolean;
	olderError?: { message: string; canRetry: boolean };
	/** Bumped once per older part loaded. */
	loadedPages: number;
	/** Why nothing newer is coming, or not now. */
	newer?: /** `last` once it is the reads after the agent's end that fail. */
		| { kind: "failing"; reason: string; last: boolean }
		| { kind: "gone"; message: string }
		/** The agent, tried again, goes on in another record. */
		| { kind: "superseded" };
	/** All the agent wrote before it ended has been read. */
	complete: boolean;
	/** Bumped when the level goes over to another record. */
	generation: number;
}

type Read = (
	cursor: Pick<WorkflowAgentReadParams, "record_id" | "before" | "after">,
) => Promise<WorkflowAgentReadResult>;

const reasonOf = (error: unknown) =>
	error instanceof Error && error.message ? error.message : "Unknown error";

const UNREAD: Omit<RecordView, "generation"> = {
	status: "loading",
	parts: [],
	hasMore: false,
	isLoadingOlder: false,
	loadedPages: 0,
	complete: false,
};

/**
 * One workflow agent's record as it is read, a part at a time, while its
 * transcript is open (docs/code/agent-integration.md#reading-a-workflow-agents-record).
 * The parts are the chat's own items, so they are kept and drawn as a chat's
 * are; what is this one's is when to read.
 *
 * Nothing is pushed: `follow` reads what is new until the agent has ended, and
 * is called again whenever something it depends on changed.
 */
export class WorkflowAgentRecord {
	private view: RecordView = { ...UNREAD, generation: 0 };
	private listeners = new Set<() => void>();
	private items: ChatItems = createChatItems();
	private cache = createTranscriptCache();
	/** The items of the last reply, by id, as they came; see `unlikeLast`. */
	private lastItems = new Map<number | undefined, string>();
	private before?: number;
	private after?: number;
	/** Identifies the `follow` whose replies still count. */
	private following = 0;
	private timer?: ReturnType<typeof setTimeout>;
	private failures = 0;
	/** The agent was seen at work, so its end is news and its last line may not be there yet. */
	private sawRunning = false;
	/** When the end of an agent seen at work was first heard of. */
	private endedAt?: number;

	private readonly read: Read;

	constructor(read: Read) {
		this.read = read;
	}

	subscribe = (listener: () => void) => {
		this.listeners.add(listener);
		return () => {
			this.listeners.delete(listener);
		};
	};

	getView = () => this.view;

	private set(change: Partial<RecordView>) {
		this.view = { ...this.view, ...change };
		for (const listener of this.listeners) listener();
	}

	/** Reads what is new now, and goes on until there can be no more. */
	follow({ ended, agentId }: { ended: boolean; agentId?: string }) {
		this.stop();
		this.failures = 0;
		this.heard(ended);
		// What failed for want of a connection is asked for again by the list.
		if (this.view.olderError?.canRetry) this.set({ olderError: undefined });
		if (this.view.newer?.kind === "superseded") return;
		const { recordId } = this.view;
		if (recordId && agentId && agentId !== recordId) {
			this.set({ newer: { kind: "superseded" } });
			return;
		}
		if (this.view.complete) {
			if (ended) return;
			// At work again, in the same record.
			this.set({ complete: false });
		}
		void this.step(this.following, ended);
	}

	private heard(ended: boolean) {
		if (!ended) {
			this.sawRunning = true;
			this.endedAt = undefined;
		} else if (this.sawRunning) {
			this.endedAt ??= Date.now();
		}
	}

	/** How long until a read has the agent's last line; 0 once one made at `asked` has. */
	private untilLastLine(asked: number): number {
		if (this.endedAt === undefined) return 0;
		return asked - this.endedAt >= LAST_LINE_MS ? 0 : LAST_LINE_MS;
	}

	/** Reads nothing more, and drops the reply still on its way. */
	stop() {
		this.following++;
		clearTimeout(this.timer);
	}

	/** There is no connection to read over; `follow` once there is. */
	disconnected() {
		if (this.view.status === "loading") {
			this.set({ status: "failed", reason: "Not connected" });
		}
	}

	/** Starts over with the record the agent has now. */
	showCurrent = () => {
		this.stop();
		this.items = createChatItems();
		this.cache = createTranscriptCache();
		this.lastItems = new Map();
		this.before = this.after = undefined;
		this.set({
			...UNREAD,
			reason: undefined,
			recordId: undefined,
			prompt: undefined,
			olderError: undefined,
			newer: undefined,
			generation: this.view.generation + 1,
		});
	};

	/** Asks for the first part again, showing that it is being asked for. */
	reload() {
		this.set({ status: "loading", reason: undefined });
	}

	private async step(following: number, ended: boolean) {
		let wait: number | null = 0;
		while (wait === 0) {
			wait = await this.readNewer(following, ended);
			if (following !== this.following) return;
		}
		if (wait === null) return;
		this.timer = setTimeout(() => void this.step(following, ended), wait);
	}

	/** One read, and how long to wait before the next; null for none. */
	private async readNewer(
		following: number,
		ended: boolean,
	): Promise<number | null> {
		const first = this.after === undefined;
		const asked = Date.now();
		let reply: WorkflowAgentReadResult;
		try {
			reply = await this.read(
				first ? {} : { record_id: this.view.recordId, after: this.after },
			);
		} catch (error) {
			if (following !== this.following) return null;
			if (!first) {
				this.failedAgain(reasonOf(error), ended);
				return FOLLOW_INTERVAL_MS;
			}
			this.set({ status: "failed", reason: reasonOf(error) });
			return ended ? null : FOLLOW_INTERVAL_MS;
		}
		if (following !== this.following) return null;

		// A server that has not heard of the end yet does not take it back.
		if (reply.ended) this.heard(true);
		else if (!ended) this.heard(false);
		const more = reply.ended ? this.untilLastLine(asked) : FOLLOW_INTERVAL_MS;

		if (reply.status === "ok") {
			this.failures = 0;
			this.take(reply, first, more === 0);
			return reply.has_newer ? 0 : more || null;
		}
		if (reply.status === "superseded") {
			this.set({ newer: { kind: "superseded" } });
			return null;
		}
		if (first) {
			const early =
				more > 0 && (reply.status === "empty" || reply.status === "gone");
			this.set({
				status: early ? "pending" : reply.status,
				reason: reply.reason,
			});
			return more || null;
		}
		if (reply.status === "unreadable" || reply.status === "unknown_format") {
			this.failedAgain(reply.reason ?? "Unknown format", ended);
			return FOLLOW_INTERVAL_MS;
		}
		this.set({ newer: { kind: "gone", message: restMissing(reply.status) } });
		return null;
	}

	private failedAgain(reason: string, last: boolean) {
		if (++this.failures >= FAILURES_TOLD) {
			this.set({ newer: { kind: "failing", reason, last } });
		}
	}

	/**
	 * The items that say something the last reply did not. A call still being
	 * made is sent again with every read; put in place again it would be a new
	 * part each time, which the view takes for news.
	 */
	private unlikeLast(items: PageItem[]): PageItem[] {
		const last = this.lastItems;
		this.lastItems = new Map(
			items.map((item) => [item.id, JSON.stringify(item)]),
		);
		return items.filter(
			(item) => last.get(item.id) !== this.lastItems.get(item.id),
		);
	}

	private take(reply: WorkflowAgentReadResult, first: boolean, last: boolean) {
		const clock = readServerClock(reply);
		const items = this.unlikeLast(reply.items);
		if (first) {
			installNewestPage(this.items, pageOf(reply), undefined, clock);
			this.before = reply.before;
		} else {
			this.items.clock = clock;
			applyUpdate(
				this.items,
				{ type: "update", items: items.map((item) => ({ item })) },
				new Date(),
			);
		}
		this.after = reply.after ?? this.after;
		this.set({
			status: "ok",
			reason: undefined,
			newer: undefined,
			complete: last && !reply.has_newer,
			...(first || items.length > 0 ? { parts: this.build() } : {}),
			...(first
				? { hasMore: !!reply.has_more, recordId: reply.record_id }
				: {}),
			...(reply.prompt ? { prompt: reply.prompt } : {}),
		});
	}

	/** Loads the part before the oldest one loaded. */
	loadOlder = async () => {
		const { hasMore, isLoadingOlder, newer, generation } = this.view;
		if (!hasMore || isLoadingOlder || this.before === undefined) return;
		if (newer?.kind === "superseded") {
			this.set({ olderError: SUPERSEDED });
			return;
		}
		this.set({ isLoadingOlder: true, olderError: undefined });
		const failed = (olderError: RecordView["olderError"]) =>
			this.set({ isLoadingOlder: false, olderError });
		try {
			const reply = await this.read({
				record_id: this.view.recordId,
				before: this.before,
			});
			if (generation !== this.view.generation) return;
			switch (reply.status) {
				case "ok":
					addOlderPage(this.items, pageOf(reply), readServerClock(reply));
					this.before = reply.before;
					this.set({
						isLoadingOlder: false,
						hasMore: !!reply.has_more,
						loadedPages: this.view.loadedPages + 1,
						parts: this.build(),
						...(reply.prompt ? { prompt: reply.prompt } : {}),
					});
					return;
				case "superseded":
					failed(SUPERSEDED);
					return;
				case "unreadable":
				case "unknown_format":
					failed(loadFailure(reply.reason ?? "Unknown format"));
					return;
				default:
					failed({ message: restMissing(reply.status), canRetry: false });
			}
		} catch (error) {
			if (generation !== this.view.generation) return;
			failed(loadFailure(reasonOf(error)));
		}
	};

	private build(): ContentPart[] {
		return buildTranscript(this.items, this.cache, { live: false }).flatMap(
			(message) => (message.role === "assistant" ? message.parts : []),
		);
	}
}

/** Why no more is coming of a record that has been read in part. */
const restMissing = (status: WorkflowAgentRecordStatus) =>
	status === "none"
		? "The rest of this agent's record can't be found"
		: "The rest of this agent's record is no longer here";
export const SUPERSEDED_TEXT = "The earlier attempt can no longer be read";
const SUPERSEDED = {
	message: SUPERSEDED_TEXT,
	canRetry: false,
};
const loadFailure = (reason: string) => ({
	message: `Failed to load earlier work: ${reason}`,
	canRetry: true,
});

function pageOf(reply: WorkflowAgentReadResult) {
	return {
		turns: [{ items: reply.items }],
		has_more: !!reply.has_more,
	};
}

// Where: the tool the CLI gives an agent whose caller asked for data in a
// shape; what the agent calls it with is what the workflow receives.
const STRUCTURED_OUTPUT = "StructuredOutput";

/** What an agent that ended left, taken out of the parts it is drawn apart from. */
export interface AgentOutcome {
	/** The parts without it. */
	parts: ContentPart[];
	/** The data the agent returned, as JSON. */
	result?: string;
	/** Its last words. */
	report?: string;
	/** Why it failed, in the longer of the words Pockode kept and the record's. */
	error?: string;
}

/**
 * Data comes before words: it is what the workflow received, whatever the
 * agent said after it. Only an agent that is done has either, and only a failed
 * one an error.
 *
 * For a record read to its end: `parts` has to have the agent's last one.
 */
export function agentOutcome(
	agent: WorkflowAgent,
	parts: ContentPart[],
): AgentOutcome {
	if (agent.state === "failed") return failedOutcome(agent.error, parts);
	if (agent.state !== "done") return { parts };
	const returned = parts.findLast(
		(part) =>
			part.type === "tool_call" &&
			part.tool.name === STRUCTURED_OUTPUT &&
			part.tool.status === "success",
	);
	if (returned?.type === "tool_call") {
		return {
			parts: parts.filter((part) => part !== returned),
			result: JSON.stringify(returned.tool.input, null, 2),
		};
	}
	const last = parts.at(-1);
	return last?.type === "text"
		? { parts: parts.slice(0, -1), report: last.content }
		: { parts };
}

/**
 * The CLI's last words are often the error it reported. They are taken for it
 * only where one text contains the other: an error said twice is better than
 * one said nowhere (docs/tool-call-ui.md#how-it-ended).
 */
function failedOutcome(
	kept: string | undefined,
	parts: ContentPart[],
): AgentOutcome {
	const last = parts.at(-1);
	if (!kept || last?.type !== "warning") return { parts, error: kept };
	const said = last.message.trim();
	// Where: the server ends an error it cut with this (`clipLines`).
	const known = kept.trim().replace(/…$/, "").trimEnd();
	if (known.includes(said)) return { parts: parts.slice(0, -1), error: kept };
	if (said.includes(known)) return { parts: parts.slice(0, -1), error: said };
	return { parts, error: kept };
}
