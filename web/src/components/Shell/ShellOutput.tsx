import { memo, type ReactNode, useMemo } from "react";
import { parseSgrLine } from "../../lib/sgr";
import { ERROR_TAIL_LINES, FAILURE_TEXT } from "../Chat/ToolResultDisplay";
import { type KeptOutput, lineNumber, omittedText } from "./shellBlocks";

/**
 * One output line, keyed by its line number and memoised on its text, so a
 * flush that replaces the last few lines of a long block — or slides the cut
 * along — parses and draws only the lines that are new
 * (docs/shell-ui.md#colour). `min-h-4` keeps an empty line's height.
 */
const OutputLine = memo(function OutputLine({ line }: { line: string }) {
	const spans = useMemo(() => parseSgrLine(line), [line]);
	return (
		<div className="min-h-4">
			{spans.map((span, i) =>
				span.className || span.style ? (
					<span
						// biome-ignore lint/suspicious/noArrayIndexKey: a line's runs have no identity but their place
						key={i}
						className={span.className}
						style={span.style}
					>
						{span.text}
					</span>
				) : (
					span.text
				),
			)}
		</div>
	);
});

function Omitted({ lines }: { lines: number }) {
	return (
		<div className="py-0.5 text-center text-th-text-muted">
			{omittedText(lines)}
		</div>
	);
}

interface Props {
	output: KeptOutput;
	/** A failed command: its last lines say why, in the error colour. */
	failed?: boolean;
}

/**
 * A block's output: fixed-width lines that wrap, never scroll sideways, and
 * carry the program's colours as React nodes — never as an HTML string.
 */
export default function ShellOutput({ output, failed = false }: Props) {
	const { lines, omitted } = output;
	const failedFrom = failed
		? Math.max(0, lines.length - ERROR_TAIL_LINES)
		: lines.length;

	const rows = (from: number, to: number): ReactNode[] => {
		const out: ReactNode[] = [];
		for (let i = from; i < to; i++) {
			if (omitted && i === omitted.after) {
				out.push(<Omitted key="omitted" lines={omitted.lines} />);
			}
			out.push(<OutputLine key={lineNumber(output, i)} line={lines[i]} />);
		}
		if (omitted && omitted.after >= lines.length && to === lines.length) {
			out.push(<Omitted key="omitted" lines={omitted.lines} />);
		}
		return out;
	};

	return (
		<div className="font-mono text-xs leading-4 whitespace-pre-wrap text-th-text-primary [overflow-wrap:anywhere]">
			{rows(0, failedFrom)}
			{failedFrom < lines.length && (
				<div className={FAILURE_TEXT}>{rows(failedFrom, lines.length)}</div>
			)}
		</div>
	);
}
