import { ChevronRight, Sparkles } from "lucide-react";
import { useMemo, useState } from "react";
import type { FullScreenSource } from "../../lib/fullScreen";
import { helperFeature } from "../../lib/helperSession";
import { outputLineCount } from "../../lib/textLines";
import { CollapsibleBody } from "../ui";
import { HeaderlessMainBlock } from "./HeaderlessMainBlock";
import { useTranscriptView } from "./transcriptViewContext";

interface Props {
	/** The message's, naming its body in full screen. */
	id: string;
	content: string;
	helperFor: string;
}

/**
 * The prompt a helper session's call sent, drawn as an event line rather than
 * as markdown (docs/helper-sessions-ui.md §3.4). Collapsed: it is long — the
 * instructions and the whole diff — and the reply under it is what a reader
 * looks for. Open, it is the text exactly as sent; markdown would eat a diff's
 * `#`, `*` and indentation, and highlighting it as one language would colour
 * the instructions around it too.
 */
function HelperPromptItem({ id, content, helperFor }: Props) {
	const [expanded, setExpanded] = useState(false);
	const view = useTranscriptView();
	const summary = helperFeature(helperFor)?.label;
	const source = useMemo<FullScreenSource>(
		() => ({
			title: "Pockode · Prompt",
			label: "Prompt",
			noun: "prompt",
			from: "start",
			copyText: content,
			content: { kind: "code", text: content },
		}),
		[content],
	);

	return (
		<div className="rounded bg-th-bg-secondary text-xs">
			<button
				type="button"
				onClick={() => setExpanded(!expanded)}
				aria-expanded={expanded}
				className="flex w-full items-center gap-1.5 rounded p-2 text-left hover:bg-th-overlay-hover"
			>
				<ChevronRight
					className={`size-3 shrink-0 text-th-text-muted transition-transform ${expanded ? "rotate-90" : ""}`}
					aria-hidden="true"
				/>
				<Sparkles
					className="size-3 shrink-0 text-th-text-muted"
					aria-hidden="true"
				/>
				<span className="shrink-0 text-th-text-muted">Pockode · Prompt</span>
				{summary && (
					<span className="min-w-0 truncate text-th-text-muted">{summary}</span>
				)}
			</button>
			<CollapsibleBody expanded={expanded}>
				<div className="border-t border-th-border p-2">
					<HeaderlessMainBlock
						name="prompt"
						fullScreenKey={`event:${id}`}
						source={source}
						view={view}
						count={{ noun: "line", total: outputLineCount(content) }}
					>
						<pre className="whitespace-pre-wrap break-words font-mono text-th-text-muted">
							{content}
						</pre>
					</HeaderlessMainBlock>
				</div>
			</CollapsibleBody>
		</div>
	);
}

export default HelperPromptItem;
