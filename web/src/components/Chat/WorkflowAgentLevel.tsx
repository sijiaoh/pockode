import type { MouseEvent, ReactNode } from "react";
import { useMemo } from "react";
import { SKELETON_DELAY_MS, useDelayedFlag } from "../../hooks/useDelayedFlag";
import {
	RecordImagesContext,
	useRecordImages,
} from "../../hooks/useRecordImages";
import {
	type OpenRecord,
	useWorkflowAgentRecord,
} from "../../hooks/useWorkflowAgentRecord";
import type { PhaseAgent } from "../../lib/transcriptLevels";
import { agentOutcome } from "../../lib/workflowAgentRecord";
import { hasAgentEnded } from "../../lib/workflowPhase";
import type { WorkflowAgent } from "../../types/message";
import {
	type LevelPlace,
	SUBAGENT_LEVEL_SELECTOR,
	TranscriptLevel,
} from "./TranscriptLevel";
import { WorkflowAgentConclusion } from "./WorkflowAgentConclusion";
import { phaseLabel, workflowAgentHeader } from "./WorkflowPhaseCard";

/**
 * A workflow agent's level: its work is in a record the CLI keeps, read a part
 * at a time while the level is open
 * (docs/tool-call-ui.md#a-workflow-agents-transcript).
 */
export function WorkflowAgentLevel({
	phase,
	agent,
	...place
}: PhaseAgent & LevelPlace) {
	const record = useWorkflowAgentRecord({
		sessionId: place.partProps.sessionId,
		launchId: phase.launchId,
		agent,
		shown: place.onTop,
	});
	const { view } = record;
	const images = useRecordImages({
		sessionId: place.partProps.sessionId,
		launchId: phase.launchId,
		index: agent.index,
		recordId: view.recordId,
	});
	const detail = phaseLabel(phase);
	const row = workflowAgentHeader(agent, { detail, live: true });

	// How it ended is said once nothing can land above it any more: all of the
	// record is in, or there is no more to be had of it.
	const noMore =
		view.complete ||
		view.newer?.kind === "gone" ||
		(view.newer?.kind === "failing" && view.newer.last);
	const settled =
		hasAgentEnded(agent) &&
		view.newer?.kind !== "superseded" &&
		(view.status === "ok"
			? noMore
			: view.status !== "loading" && view.status !== "pending");
	const whole = view.status === "ok" && view.complete;
	const outcome = useMemo(
		() =>
			settled && whole
				? agentOutcome(agent, view.parts)
				: { parts: view.parts },
		[settled, whole, agent, view.parts],
	);

	return (
		<RecordImagesContext value={images}>
			<TranscriptLevel
				{...place}
				row={{ ...row, detail: { detail } }}
				prompt={view.prompt}
				parts={outcome.parts}
				tail={[view.parts.at(-1), view.status, view.newer, settled]}
				// Its end is moving until the ending is there, which is also how one
				// that had ended opens on its ending.
				live={!settled}
				startAt="end"
				older={{
					hasMore: view.hasMore,
					isLoading: view.isLoadingOlder,
					error: view.olderError,
					loadedPages: view.loadedPages,
					generation: view.generation,
					onLoad: record.loadOlder,
				}}
			>
				<div className="space-y-3">
					<RecordState agent={agent} record={record} />
					{settled && (
						<WorkflowAgentConclusion
							agent={agent}
							outcome={outcome}
							isWhole={whole}
							recordId={view.recordId}
						/>
					)}
				</div>
			</TranscriptLevel>
		</RecordImagesContext>
	);
}

/** What there is to say of the record itself: why there is nothing, or no more. */
function RecordState({
	agent,
	record,
}: {
	agent: WorkflowAgent;
	record: OpenRecord;
}) {
	const { view, connected, retry, showCurrent } = record;
	const isLoading = view.status === "loading";
	const showSkeleton = useDelayedFlag(isLoading, SKELETON_DELAY_MS);
	const attempt = agent.attempt
		? `Attempt ${agent.attempt}`
		: "A later attempt";

	switch (view.status) {
		case "loading":
			return (
				<>
					<p role="status" className="sr-only">
						Loading transcript
					</p>
					{showSkeleton && (
						<div
							aria-hidden="true"
							// The view's height less the column's padding.
							className="history-reserve-skeleton h-[calc(var(--transcript-height)-1.5rem)] animate-pulse bg-th-text-muted/20 motion-reduce:animate-none"
						/>
					)}
				</>
			);
		case "failed":
			return (
				<Notice
					headline="Couldn't load this agent's transcript"
					onRetry={retry}
				>
					{view.reason}
				</Notice>
			);
		case "pending":
			return <Notice headline="No messages yet" />;
		case "empty":
			return <Notice headline="This agent's record is empty" />;
		case "none":
			return (
				<Notice headline="This agent's record can't be found">
					Pockode kept no reference to it.
				</Notice>
			);
		case "gone":
			return (
				<Notice headline="This agent's record is no longer here">
					Claude Code deletes old records, after 30 days by default. A run made
					on another machine keeps its records there.
				</Notice>
			);
		case "unknown_format":
			return (
				<Notice headline="This agent's record could not be read">
					It is in a format this version of Pockode doesn't know. Claude Code
					may have changed it.
				</Notice>
			);
		case "unreadable":
			return (
				<Notice
					headline="This agent's record could not be read"
					onRetry={retry}
				>
					{view.reason}
				</Notice>
			);
	}

	switch (view.newer?.kind) {
		case "superseded":
			return (
				<Line action={`Show ${attempt.toLowerCase()}`} onAction={showCurrent}>
					{attempt} has a record of its own.
				</Line>
			);
		case "gone":
			return <Line>{view.newer.message}</Line>;
		case "failing":
			// Disconnected, the page's own banner says so.
			return connected ? (
				<Line action="Retry" onAction={retry}>
					Not up to date: {view.newer.reason}. Trying again.
				</Line>
			) : null;
	}
	return view.parts.length === 0 && !view.prompt && !hasAgentEnded(agent) ? (
		<Notice headline="No messages yet" />
	) : null;
}

const ACTION =
	"touch-target rounded px-1 text-th-text-primary underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-th-accent";

/** Pressed, an action takes its own button away, so focus goes to the level. */
function ActionButton({
	children,
	onPress,
}: {
	children: ReactNode;
	onPress: () => void;
}) {
	return (
		<button
			type="button"
			className={ACTION}
			onClick={(event: MouseEvent<HTMLButtonElement>) => {
				event.currentTarget
					.closest<HTMLElement>(SUBAGENT_LEVEL_SELECTOR)
					?.focus({ preventScroll: true });
				onPress();
			}}
		>
			{children}
		</button>
	);
}

/** In place of the transcript. Not red: it is not the agent that failed. */
function Notice({
	headline,
	onRetry,
	children,
}: {
	headline: string;
	onRetry?: () => void;
	children?: ReactNode;
}) {
	return (
		<div
			role={onRetry ? "alert" : "status"}
			className="space-y-1 text-th-text-muted text-xs"
		>
			<p className="text-sm text-th-text-primary">{headline}</p>
			{children && <p className="[overflow-wrap:anywhere]">{children}</p>}
			{onRetry && <ActionButton onPress={onRetry}>Retry</ActionButton>}
		</div>
	);
}

/** After the newest part: why nothing newer is under it. */
function Line({
	children,
	action,
	onAction,
}: {
	children: ReactNode;
	action?: string;
	onAction?: () => void;
}) {
	return (
		<div role="status" className="text-th-text-muted text-xs">
			<span className="[overflow-wrap:anywhere]">{children}</span>
			{action && onAction && (
				<>
					{" "}
					<ActionButton onPress={onAction}>{action}</ActionButton>
				</>
			)}
		</div>
	);
}
