import {
	type CloudLinkFlow,
	type CloudLinkStatus,
	isCloudLinkUnavailable,
	newerFlow,
} from "@pockode/shared";
import { useCallback, useState } from "react";
import { useWSStore } from "../lib/wsStore";
import { errorMessage } from "../utils/errorMessage";
import { useConnectionSubscription } from "./useConnectionSubscription";

/** What reading the link status came to. */
export type CloudLinkRead =
	| { kind: "reading" }
	| { kind: "status"; status: CloudLinkStatus }
	/** The process cannot keep a cloud link at all (`-32013`). */
	| { kind: "unavailable" }
	| { kind: "failed"; error: string };

export interface CloudLinkSubscription {
	read: CloudLinkRead;
	/**
	 * The last status read, kept through a read that failed since and while
	 * the connection is down: what is already open goes on naming the machine
	 * and the cloud.
	 */
	status: CloudLinkStatus | undefined;
	/**
	 * The latest flow this page knows of: the running one, or the last to
	 * end. Null when the process has had none — after a restart, too.
	 */
	flow: CloudLinkFlow | null;
	/** Whether a `start` call from this page returned the flow with this id. */
	startedHere: (flowId: string) => boolean;
	/** A `start` or `cancel` reply, kept if it is newer than the copy held. */
	applyFlow: (flow: CloudLinkFlow, startedHere?: boolean) => void;
	/** A `start` answered `-32013`. */
	markUnavailable: () => void;
	retry: () => void;
}

/**
 * The flows this page started. Outlives the component, as the page does, so
 * the header going away and coming back — App's unreachable screen replaces
 * it — does not turn the user's own flow into one "started earlier"; a
 * reload is a new page and starts empty. Ids only, never a code or a link.
 */
const startedByThisPage = new Set<string>();

/**
 * Follows `cloud_link.subscribe` for as long as the caller is mounted, and
 * keeps one copy of the latest flow fed by it and by the replies of `start`
 * and `cancel` (docs/cloud-link-ui.md, "Which flow it shows" — the same rules
 * as the web client's hook of the same name).
 *
 * The snapshot that answers every connect replaces the copy outright:
 * revisions restart with the process. Coming back to the tab subscribes
 * again as well (useConnectionSubscription).
 */
export function useCloudLinkSubscription(): CloudLinkSubscription {
	const subscribe = useWSStore((s) => s.actions.cloudLinkSubscribe);
	const unsubscribe = useWSStore((s) => s.actions.cloudLinkUnsubscribe);

	const [read, setRead] = useState<CloudLinkRead>({ kind: "reading" });
	const [status, setStatus] = useState<CloudLinkStatus>();
	const [flow, setFlow] = useState<CloudLinkFlow | null>(null);
	// Bumped when startedByThisPage grows, which React cannot see.
	const [, setStartedCount] = useState(startedByThisPage.size);

	const resubscribe = useConnectionSubscription(subscribe, unsubscribe, {
		onSnapshot: ({ status }) => {
			setRead({ kind: "status", status });
			setStatus(status);
			setFlow(status.flow ?? null);
		},
		onChange: ({ status }) => {
			setRead({ kind: "status", status });
			setStatus(status);
			setFlow((held) => newerFlow(held, status.flow));
		},
		onError: (err) =>
			setRead(
				isCloudLinkUnavailable(err)
					? { kind: "unavailable" }
					: { kind: "failed", error: errorMessage(err) },
			),
		// For what the relay does not watch.
		resubscribeOnVisible: true,
	});

	const applyFlow = useCallback(
		(incoming: CloudLinkFlow, startedHere = false) => {
			if (startedHere) {
				startedByThisPage.add(incoming.id);
				setStartedCount(startedByThisPage.size);
			}
			setFlow((held) => newerFlow(held, incoming));
		},
		[],
	);

	return {
		read,
		status,
		flow,
		startedHere: useCallback((id: string) => startedByThisPage.has(id), []),
		applyFlow,
		markUnavailable: useCallback(() => setRead({ kind: "unavailable" }), []),
		retry: useCallback(() => {
			setRead({ kind: "reading" });
			resubscribe();
		}, [resubscribe]),
	};
}
