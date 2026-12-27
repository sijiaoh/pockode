import { Maximize2 } from "lucide-react";
import {
	Fragment,
	memo,
	useContext,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import { workflowAgentKey } from "../../lib/transcriptLevels";
import {
	agentCounts,
	agentLine,
	hasAgentRecord,
	listedAgents,
	phaseKey,
	phaseProgress,
} from "../../lib/workflowPhase";
import type { WorkflowAgent, WorkflowPhase } from "../../types/message";
import { anchorCandidateProps } from "./scrollAnchor";
import { useIsCompact } from "./stepWindowContext";
import {
	SUBAGENT_OPENER_ATTR,
	useOpenSubagentTranscript,
	useOpenWorkflowAgent,
	WorkflowRecordsContext,
} from "./subagentTranscriptContext";
import {
	AgentStatusGlyph,
	ElapsedCounter,
	MeasuredTime,
	RowButton,
	StaticRow,
	ToolRowFirstLine,
	ToolRowSecondLine,
	toolStatusWord,
} from "./ToolRow";
import { useTranscriptView } from "./transcriptViewContext";
import { useUnfoldedPhase } from "./unfoldedPhasesContext";
import { useFoldLanding } from "./useFoldLanding";

/** How many agents a folded card lists: eight rows would fill a phone. */
const LISTED = { compact: 5, regular: 8 };
/** How many more agents one press lists. */
const PAGE = 50;

const GLYPHS = {
	queued: "queued",
	running: "running",
	done: "success",
	failed: "error",
	interrupted: "interrupted",
	not_started: "interrupted",
} as const;

export function AgentTime({ agent }: { agent: WorkflowAgent }) {
	if (agent.state === "running") {
		return agent.seenAt ? <ElapsedCounter seenAt={agent.seenAt} /> : null;
	}
	if (agent.state !== "done" && agent.state !== "failed") return null;
	return <MeasuredTime durationMs={agent.durationMs} />;
}

/** The call an agent is making now, on whichever line names it. */
export function AgentToolLabel({
	tool,
}: {
	tool: { name: string; summary?: string };
}) {
	return (
		<span className="min-w-0 truncate text-th-text-secondary">
			{tool.name}
			{tool.summary && (
				<>
					{" "}
					<span className="font-mono">{tool.summary}</span>
				</>
			)}
		</span>
	);
}

function AgentLineContent({ agent }: { agent: WorkflowAgent }) {
	const { lead, tail, tool } = agentLine(agent);
	return (
		<>
			{lead.length > 0 && <span className="shrink-0">{lead.join(" · ")}</span>}
			{lead.length > 0 && (tail || tool) && <span className="shrink-0">·</span>}
			{tool ? (
				<AgentToolLabel tool={tool} />
			) : (
				tail && <span className="min-w-0 truncate">{tail}</span>
			)}
		</>
	);
}

/**
 * One agent's row in the parts a row takes, as `subagentHeader` gives a
 * subagent's. `detail` is where the agent belongs, for a row drawn away from a
 * header that says so; `live` hides the second line from a screen reader while
 * it moves, for a row whose accessible name has to keep still.
 */
export function workflowAgentHeader(
	agent: WorkflowAgent,
	{ detail = "", live = false }: { detail?: string; live?: boolean } = {},
) {
	const failed = agent.state === "failed";
	return {
		failed,
		glyph: (
			<AgentStatusGlyph
				status={(agent.state && GLYPHS[agent.state]) ?? "queued"}
			/>
		),
		firstLine: {
			title: agent.label,
			agent: true,
			titleUncapped: !detail,
			detail,
			meta: (
				<span className="ml-auto flex shrink-0 items-baseline empty:hidden">
					<AgentTime agent={agent} />
				</span>
			),
			error: failed,
		},
		secondLine: {
			richSecondLine: {
				content: <AgentLineContent agent={agent} />,
				live: live && agent.state === "running",
			},
		},
	};
}

/**
 * The name of a list entry standing for an agent, which opens its transcript
 * or goes to its phase: starting with the visible words (WCAG 2.5.3), as a
 * subagent's entry is named.
 */
export function agentEntryLabel(
	agent: WorkflowAgent,
	detail: string,
	opens: boolean,
): string {
	const glyph = (agent.state && GLYPHS[agent.state]) ?? "queued";
	const status = glyph === "queued" ? glyph : toolStatusWord(glyph);
	const does = opens ? "open its transcript" : "go to its phase";
	return [agent.label, detail, status, does].filter(Boolean).join(", ");
}

/** The same for the running agents of a phase that have no entry. */
export function moreRunningLabel(count: number, phase: WorkflowPhase): string {
	return `${count} more running, ${phaseLabel(phase)}, go to its phase`;
}

/** Where a phase's agents belong: `Verify · review-changes`. */
export function phaseLabel(phase: WorkflowPhase): string {
	return [phase.title, phase.workflow].filter(Boolean).join(" · ");
}

const OPENS = (
	<Maximize2
		aria-hidden
		className="mt-0.5 size-3 shrink-0 text-th-text-muted"
	/>
);

/**
 * An agent of a workflow, two lines in every state so that it never changes
 * height. Memoized: a phase can hold hundreds, and an update names a few. One
 * whose work can be opened is a button in the same box, led by a ⤢ and not a
 * chevron: it opens in a layer, and nothing unfolds here.
 */
const WorkflowAgentRow = memo(function WorkflowAgentRow({
	agent,
	levelId,
	detail,
}: {
	agent: WorkflowAgent;
	/** What its transcript is opened by. */
	levelId: string;
	detail?: string;
}) {
	const open = useOpenWorkflowAgent(agent);
	const { failed, glyph, firstLine, secondLine } = workflowAgentHeader(agent, {
		detail,
		live: open !== null,
	});
	const lines = (
		<>
			<span className="flex items-baseline gap-1.5">
				<ToolRowFirstLine {...firstLine} />
			</span>
			<ToolRowSecondLine {...secondLine} />
		</>
	);
	if (!open) {
		return (
			<StaticRow glyph={glyph} error={failed}>
				{lines}
			</StaticRow>
		);
	}
	return (
		<RowButton
			expanded={false}
			toggleable={false}
			lead={OPENS}
			onToggle={(event) => open(levelId, event.currentTarget)}
			glyph={glyph}
			error={failed}
			data={{ [SUBAGENT_OPENER_ATTR]: levelId }}
		>
			{lines}
			<span className="sr-only">, open its transcript</span>
		</RowButton>
	);
});

/** The line under a folded card's rows, counting the agents it does not list. */
function RestLine({
	rest,
	onOpen,
}: {
	rest: WorkflowAgent[];
	onOpen: () => void;
}) {
	const counts = agentCounts(rest);
	const words = counts.map((count) => count.text).join(", ");
	return (
		<RowButton
			tall
			expanded={false}
			onToggle={onOpen}
			glyph={null}
			label={`Show ${rest.length} more agents${words && `: ${words}`}`}
		>
			<span className="block truncate text-th-text-secondary">
				{rest.length} more
				{counts.map((count) => (
					<Fragment key={count.text}>
						<span className="text-th-text-muted"> · </span>
						<span className={count.failed ? "text-th-error" : undefined}>
							{count.text}
						</span>
					</Fragment>
				))}
			</span>
		</RowButton>
	);
}

const LIST_BUTTON =
	"min-h-11 rounded px-2 text-th-accent hover:bg-th-overlay-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-th-accent focus-visible:ring-inset";

/**
 * One phase of a workflow run, with its agents drawn as subagents are
 * (docs/tool-call-ui.md#a-workflows-agents-the-phase-cards). A phase with one
 * agent is that agent's row alone; the header is added over it when a second
 * one appears, and the row stays the same element.
 */
export function WorkflowPhaseCard({ phase }: { phase: WorkflowPhase }) {
	const { agents, title, workflow } = phase;
	const limit = useIsCompact() ? LISTED.compact : LISTED.regular;
	const [unfolded, setUnfolded] = useUnfoldedPhase(phaseKey(phase));
	const folded = useMemo(() => listedAgents(agents, limit), [agents, limit]);
	const canFold = folded.length < agents.length;
	const open = canFold && unfolded > 0;
	const listed = open ? agents.slice(0, unfolded) : folded;
	const rest = useMemo(() => {
		const shown = new Set(folded);
		return agents.filter((agent) => !shown.has(agent));
	}, [agents, folded]);
	const { ended, known } = phaseProgress(phase);

	const cardRef = useRef<HTMLDivElement>(null);
	const headerRef = useRef<HTMLDivElement>(null);
	const titleRef = useRef<HTMLSpanElement>(null);
	const beforeFold = useFoldLanding(headerRef, titleRef, open);

	const view = useTranscriptView();
	// What is left to do once a press has been laid out: the card stays where it
	// was as it unfolds, for a reader at the transcript's end would otherwise be
	// carried past every row they asked for. And a press that takes its own
	// button away leaves a keyboard user nowhere, so the card takes the focus.
	const afterPress = useRef<(() => void) | null>(null);
	useLayoutEffect(() => {
		const land = afterPress.current;
		if (!land) return;
		afterPress.current = null;
		land();
		if (document.activeElement === document.body) {
			cardRef.current?.focus({ preventScroll: true });
		}
	});
	const show = (count: number) => {
		const card = cardRef.current;
		if (count === 0 || !view || !card) {
			beforeFold();
			afterPress.current = () => {};
		} else {
			const offset = card.getBoundingClientRect().top - view.top();
			afterPress.current = () => view.holdAt(card, offset);
		}
		setUnfolded(count);
	};

	const canOpen = useOpenSubagentTranscript() !== null;
	const opens = useContext(WorkflowRecordsContext) && canOpen;
	const alone = agents.length === 1;
	return (
		// biome-ignore lint/a11y/useSemanticElements: a card of agents, not form controls a fieldset would group
		<div
			ref={cardRef}
			role="group"
			aria-label={
				title ? `${title}, ${workflow} workflow` : `${workflow} workflow`
			}
			tabIndex={-1}
			data-workflow-phase={phaseKey(phase)}
			className="overflow-clip rounded-lg border border-th-border text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-th-accent"
		>
			{!alone && (
				<div
					ref={headerRef}
					className="flex min-h-8 items-center gap-1.5 border-b border-th-border bg-th-bg-secondary px-2 sm:px-2.5"
				>
					<span
						ref={titleRef}
						className={`truncate font-medium text-th-text-primary ${title ? "max-w-[60%] shrink-0" : "min-w-0"}`}
					>
						{title ?? workflow}
					</span>
					{title && (
						<span className="min-w-0 truncate text-th-text-muted">
							{workflow}
						</span>
					)}
					<span className="ml-auto shrink-0 text-th-text-secondary tabular-nums">
						<span aria-hidden>
							{ended}/{known}
						</span>
						<span className="sr-only">
							{ended} of {known} agents ended
						</span>
					</span>
				</div>
			)}
			<ul className="divide-y divide-th-border">
				{listed.map((agent) => (
					<li
						key={agent.index}
						// A jump focuses the row: its button when it is one, else this.
						tabIndex={opens && hasAgentRecord(agent) ? undefined : -1}
						data-workflow-agent={agent.index}
						{...anchorCandidateProps}
						className="focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-th-accent focus-visible:ring-inset"
					>
						<WorkflowAgentRow
							agent={agent}
							levelId={workflowAgentKey(phase, agent)}
							detail={alone ? phaseLabel(phase) : undefined}
						/>
					</li>
				))}
			</ul>
			{canFold && (
				<div className="border-t border-th-border">
					{open ? (
						<div className="flex gap-2 px-2">
							{unfolded < agents.length && (
								<button
									type="button"
									className={LIST_BUTTON}
									onClick={() => show(unfolded + PAGE)}
								>
									Show {Math.min(PAGE, agents.length - unfolded)} more
								</button>
							)}
							<button
								type="button"
								aria-expanded
								className={LIST_BUTTON}
								onClick={() => show(0)}
							>
								Show fewer
							</button>
						</div>
					) : (
						<RestLine rest={rest} onOpen={() => show(PAGE)} />
					)}
				</div>
			)}
		</div>
	);
}
