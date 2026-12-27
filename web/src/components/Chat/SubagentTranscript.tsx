import {
	type Dispatch,
	type Ref,
	type SetStateAction,
	useCallback,
	useEffect,
	useRef,
} from "react";
import {
	isLiveRun,
	resumedRun,
	subagentLastWords,
	withoutEchoedReport,
} from "../../lib/subagentRun";
import {
	subagentPossessive,
	taskPrompt,
	toolSummary,
} from "../../lib/toolSummary";
import {
	findWorkflowAgent,
	levelPath,
	type PhaseAgent,
} from "../../lib/transcriptLevels";
import { findLoadedRun } from "../../lib/transcriptMemo";
import type { Message, ToolRun } from "../../types/message";
import { FactsLine, SubagentConclusion } from "./SubagentConclusion";
import {
	SubagentResumesContext,
	useSubagentResume,
	useSubagentResumesValue,
} from "./subagentResumesContext";
import { openerOrSuccessor } from "./subagentTranscriptContext";
import { subagentHeader } from "./TaskItem";
import {
	type LevelPartProps,
	type LevelPlace,
	type SubagentTranscriptHandle,
	TranscriptLevel,
} from "./TranscriptLevel";
import { WorkflowAgentLevel } from "./WorkflowAgentLevel";

interface Props {
	ref?: Ref<SubagentTranscriptHandle>;
	messages: Message[];
	/**
	 * The agents shown, by level id (`lib/transcriptLevels`), outermost first:
	 * one level each, the last one on screen. Never empty while the layer is drawn.
	 */
	path: string[];
	onPathChange: Dispatch<SetStateAction<string[]>>;
	/**
	 * Escape belongs to something drawn over the layer that does not register
	 * as a layer — the chat's answer panel, which claims it on the window,
	 * after this `document` listener.
	 */
	escapeHeld: boolean;
	partProps: LevelPartProps;
}

/** What a level shows: a subagent's call, or an agent of a workflow. */
type Level = { id: string; title: string } & (
	| { run: ToolRun }
	| { found: PhaseAgent }
);

/**
 * The levels of `path`, down to the first whose agent is gone: that level
 * closes, and every level above it.
 */
function shownLevels(messages: Message[], path: string[]): Level[] {
	const levels: Level[] = [];
	for (const id of path) {
		const run = findLoadedRun(messages, id);
		const found = run ? undefined : findWorkflowAgent(messages, id);
		if (run) {
			const { title } = toolSummary(run.name, run.input, "");
			levels.push({ id, title, run });
		} else if (found) {
			levels.push({ id, title: found.agent.label, found });
		} else break;
	}
	return levels;
}

/** Marks each level's scroller with its place in the stack. */
const LEVEL_SCROLLER_ATTR = "data-subagent-level";

/**
 * A subagent's work as a transcript of its own, over the chat's
 * (docs/subagent-transcript-ui.md). Drawn in the transcript's rectangle and
 * not over the app, so the header, the attention strip, the answer panel and
 * the composer stay live; not portalled, so the chat's `CoveredSurface` and
 * `PageSendContext` reach it as they reach the list.
 *
 * Read from the loaded transcript on every render, never a copy of it: each
 * level follows its run as it streams, and closes — with every level above
 * it — once the run is no longer there.
 */
export function SubagentTranscript({
	ref,
	messages,
	path,
	onPathChange,
	escapeHeld,
	partProps,
}: Props) {
	const shown = shownLevels(messages, path);
	const kept = shown.length;
	const truncated = kept < path.length;
	useEffect(() => {
		if (truncated) onPathChange((current) => current.slice(0, kept));
	}, [truncated, kept, onPathChange]);

	// Derived from the whole transcript, as the chat's list derives them: a
	// row in a level reads the same facts its copy in the chat does.
	const resumes = useSubagentResumesValue(messages);

	const messagesRef = useRef(messages);
	messagesRef.current = messages;
	const goUp = useCallback(
		(depth: number) => onPathChange((current) => current.slice(0, depth)),
		[onPathChange],
	);
	// The ⤢ each level was gone down from, by the depth going up restores:
	// focus goes back to it. A level opened as part of a path has none, and
	// going up to it focuses its scroller.
	const openersRef = useRef<
		({ el: HTMLElement; levelId: string } | undefined)[]
	>([]);
	const descend = useCallback(
		(from: number, levelId: string, opener: HTMLElement) => {
			openersRef.current[from + 1] = { el: opener, levelId };
			onPathChange((current) => {
				// The whole path down from this level, as from the chat: a ⤢ in
				// a nested row's inline Process can be more than one level down.
				const full = levelPath(messagesRef.current, levelId);
				const at = full.indexOf(current[from]);
				return [
					...current.slice(0, from + 1),
					...(at === -1 ? [levelId] : full.slice(at + 1)),
				];
			});
		},
		[onPathChange],
	);

	const sectionRef = useRef<HTMLElement>(null);
	const depthRef = useRef(kept);
	useEffect(() => {
		const before = depthRef.current;
		const depth = kept;
		depthRef.current = depth;
		if (depth >= before || depth === 0) return;
		const opener = openersRef.current[depth];
		openersRef.current.length = depth;
		const scroller = sectionRef.current?.querySelector<HTMLElement>(
			`[${LEVEL_SCROLLER_ATTR}="${depth - 1}"]`,
		);
		const target =
			opener && openerOrSuccessor(opener.el, opener.levelId, scroller);
		(target ?? scroller)?.focus({ preventScroll: true });
	}, [kept]);

	const top = shown.at(-1);
	if (!top) return null;
	const titles = shown.map((level) => level.title);
	return (
		<section
			ref={sectionRef}
			aria-label={`${subagentPossessive(titles[titles.length - 1])} transcript`}
			// Under the answer panel's z-10, which is raised over whatever the
			// transcript area shows.
			className="absolute inset-0 z-5 bg-th-bg-primary"
		>
			<SubagentResumesContext value={resumes}>
				{/* Levels are drawn as siblings, outermost first, never one
				    inside another: each registers a layer, and a child's
				    effect runs before its parent's, so nested levels opened in
				    one commit would push their history entries in the wrong
				    order (docs/subagent-transcript-ui.md#back-at-each-depth). */}
				{shown.map((level, index) => {
					const place = {
						index,
						onTop: index === kept - 1,
						handleRef: index === kept - 1 ? ref : undefined,
						titles: titles.slice(0, index + 1),
						onGoUp: goUp,
						escapeHeld,
						partProps,
					};
					return "run" in level ? (
						<SubagentLevel
							key={level.id}
							{...place}
							run={level.run}
							onDescend={descend}
						/>
					) : (
						<WorkflowAgentLevel key={level.id} {...place} {...level.found} />
					);
				})}
			</SubagentResumesContext>
		</section>
	);
}

interface SubagentLevelProps extends LevelPlace {
	run: ToolRun;
	onDescend: (from: number, levelId: string, opener: HTMLElement) => void;
}

/** A subagent's level: its work is in the loaded chat, whole. */
function SubagentLevel({ run, ...place }: SubagentLevelProps) {
	const { report, outcome } = subagentLastWords(run);
	const arrived = run.children ?? [];
	// Resumed, it is running again, as its row is.
	const rowRun = resumedRun(run, useSubagentResume(run.id));
	const live = isLiveRun(rowRun);
	// The row's own header, so the two cannot say different things about one
	// run: its glyph, chips and lines. No step window here (see Line 3).
	const { summary, ...row } = subagentHeader(rowRun);

	return (
		<TranscriptLevel
			{...place}
			row={{ ...row, detail: summary }}
			prompt={taskPrompt(run.input)}
			// The report is drawn once, at the end, and not again as the last child.
			parts={withoutEchoedReport(arrived, report || outcome)}
			// The last child by identity — the reducer replaces it as it streams,
			// and only the path down to whatever changed — and what the end block
			// says.
			tail={[arrived.length, arrived.at(-1), report, outcome, live]}
			live={live}
			// A live subagent opens at its end, following it; a settled one at its
			// prompt, since its report is what the row's body already showed.
			startAt={live ? "end" : "top"}
		>
			<SubagentConclusion run={run} inTranscript />
			<FactsLine run={run} />
		</TranscriptLevel>
	);
}
