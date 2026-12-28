import { type ReactNode, useMemo } from "react";
import type { FullScreenSource } from "../../lib/fullScreen";
import { CodeHighlighter } from "../../lib/shikiUtils";
import type { AgentOutcome } from "../../lib/workflowAgentRecord";
import { agentLine } from "../../lib/workflowPhase";
import type { WorkflowAgent } from "../../types/message";
import { HIGHLIGHT_LIMIT } from "../../utils/fileView";
import { formatTokens } from "../../utils/tokens";
import { MarkdownContent } from "../ui";
import { HeaderlessMainBlock } from "./HeaderlessMainBlock";
import { AgentIdFact, Facts } from "./SubagentConclusion";
import { useTranscriptView } from "./transcriptViewContext";

interface Props {
	agent: WorkflowAgent;
	outcome: AgentOutcome;
	/** Whether all of the agent's record was read: what is missing of it otherwise is not the agent's silence. */
	isWhole: boolean;
	/** The record shown, where one is. */
	recordId?: string;
}

/** How a workflow agent ended (docs/tool-call-ui.md#how-it-ended). */
export function WorkflowAgentConclusion({
	agent,
	outcome,
	isWhole,
	recordId,
}: Props) {
	const agentId = recordId ?? agent.agentId;
	return (
		<div>
			{agent.cached && (
				<p className="px-2 pt-2 text-th-text-muted">
					Reused from an earlier run. This is the work it did then.
				</p>
			)}
			<Ending agent={agent} outcome={outcome} isWhole={isWhole} />
			<Facts
				facts={[
					agentId && <AgentIdFact id={agentId} />,
					agent.attempt !== undefined && `attempt ${agent.attempt}`,
					!!agent.totalTokens && `${formatTokens(agent.totalTokens)} tokens`,
				]}
			/>
		</div>
	);
}

function Ending({ agent, outcome, isWhole }: Omit<Props, "recordId">) {
	switch (agent.state) {
		case "failed": {
			// The outcome has it only of a record read to its end.
			const error = outcome.error ?? agent.error;
			return error ? (
				<Labelled label="Error">
					<p className="whitespace-pre-wrap text-th-error [overflow-wrap:anywhere]">
						{error}
					</p>
				</Labelled>
			) : (
				<Sentence>The agent failed without saying why.</Sentence>
			);
		}
		case "interrupted":
			return <Sentence>{agentLine(agent).tail}.</Sentence>;
	}
	if (outcome.result !== undefined) {
		return <MainBlock agent={agent} label="Result" json={outcome.result} />;
	}
	if (outcome.report !== undefined) {
		return <MainBlock agent={agent} label="Report" markdown={outcome.report} />;
	}
	if (agent.resultPreview) {
		return (
			<Labelled label="Result preview">
				<p className="whitespace-pre-wrap text-th-text-primary [overflow-wrap:anywhere]">
					{agent.resultPreview}
				</p>
			</Labelled>
		);
	}
	return (
		<Sentence>
			{isWhole
				? "The agent finished without reporting anything."
				: "No result was kept."}
		</Sentence>
	);
}

function Labelled({ label, children }: { label: string; children: ReactNode }) {
	return (
		<div className="p-2">
			<p className="pb-1 text-th-text-muted">{label}</p>
			{children}
		</div>
	);
}

function Sentence({ children }: { children: ReactNode }) {
	return <p className="p-2 text-th-text-muted">{children}</p>;
}

/** What the agent handed back, clamped and offered in full screen as a subagent's report is. */
function MainBlock({
	agent,
	label,
	json,
	markdown = "",
}: {
	agent: WorkflowAgent;
	label: "Result" | "Report";
	json?: string;
	markdown?: string;
}) {
	const view = useTranscriptView();
	const noun = label.toLowerCase();
	const source = useMemo<FullScreenSource>(
		() => ({
			title: agent.label,
			label,
			noun: label.toLowerCase(),
			from: "start",
			copyText: json ?? markdown,
			content:
				json !== undefined
					? { kind: "code", text: json, language: "json" }
					: { kind: "markdown", markdown },
		}),
		[agent.label, label, json, markdown],
	);
	return (
		<Labelled label={label}>
			<HeaderlessMainBlock
				name={noun}
				fullScreenKey={`${noun}:${agent.index}`}
				source={source}
				view={view}
			>
				{json !== undefined ? (
					<CodeHighlighter
						language="json"
						wrap
						copyable={false}
						plain={json.length > HIGHLIGHT_LIMIT}
					>
						{json}
					</CodeHighlighter>
				) : (
					<MarkdownContent content={markdown} />
				)}
			</HeaderlessMainBlock>
		</Labelled>
	);
}
