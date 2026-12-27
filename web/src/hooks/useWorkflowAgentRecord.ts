import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import {
	type RecordView,
	WorkflowAgentRecord,
} from "../lib/workflowAgentRecord";
import { hasAgentEnded } from "../lib/workflowPhase";
import { useWSStore } from "../lib/wsStore";
import type { WorkflowAgent } from "../types/message";
import { usePageVisible } from "./usePageVisible";

interface Options {
	sessionId: string;
	/** The call that launched the run. */
	launchId: string;
	agent: WorkflowAgent;
	/** Whether what it is read for is on screen; nothing is read otherwise. */
	shown: boolean;
}

export interface OpenRecord {
	view: RecordView;
	connected: boolean;
	loadOlder: () => void;
	/** Reads again now what could not be read. */
	retry: () => void;
	/** Goes over to the record of the agent's present attempt. */
	showCurrent: () => void;
}

/**
 * A workflow agent's record while its transcript is open: read when it is
 * opened, and again for as long as the agent runs. Kept for one agent: the
 * caller is keyed by it.
 */
export function useWorkflowAgentRecord({
	sessionId,
	launchId,
	agent,
	shown,
}: Options): OpenRecord {
	const { index, agentId } = agent;
	const [record] = useState(
		() =>
			new WorkflowAgentRecord((cursor) =>
				useWSStore.getState().actions.readWorkflowAgent({
					session_id: sessionId,
					tool_use_id: launchId,
					index,
					...cursor,
				}),
			),
	);
	const view = useSyncExternalStore(record.subscribe, record.getView);
	const connected = useWSStore((state) => state.status === "connected");
	const visible = usePageVisible();
	const ended = hasAgentEnded(agent);
	const { attempt } = agent;
	const { generation } = view;
	const [retries, setRetries] = useState(0);

	// Everything that can make another read due restarts it, and it reads at
	// once: covered or hidden meanwhile, reconnected, the agent ended or tried
	// again, another record gone over to, Retry.
	// biome-ignore lint/correctness/useExhaustiveDependencies: attempt, generation and retries say when, not what
	useEffect(() => {
		if (!shown || !visible) return;
		if (!connected) {
			record.disconnected();
			return;
		}
		record.follow({ ended, agentId });
		return () => record.stop();
	}, [
		record,
		shown,
		visible,
		connected,
		ended,
		agentId,
		attempt,
		generation,
		retries,
	]);

	const retry = useCallback(() => {
		if (record.getView().status !== "ok") record.reload();
		setRetries((count) => count + 1);
	}, [record]);

	return {
		view,
		connected,
		loadOlder: record.loadOlder,
		retry,
		showCurrent: record.showCurrent,
	};
}
