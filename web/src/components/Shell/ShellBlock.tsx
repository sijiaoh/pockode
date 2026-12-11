import { canWriteClipboard, useIsExpanded } from "@pockode/shared";
import {
	Ban,
	Check,
	CircleDot,
	CircleMinus,
	Clock,
	Ellipsis,
	type LucideIcon,
	Pencil,
	RotateCw,
	X,
} from "lucide-react";
import {
	memo,
	type ReactNode,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useElapsedMs } from "../../hooks/useElapsedMs";
import type { FullScreenSource } from "../../lib/fullScreen";
import { sliceOutputEnds } from "../../lib/hugeContent";
import { shellDir } from "../../lib/shellPath";
import { formatDuration, formatElapsed } from "../../lib/toolRun";
import type {
	BlockRecord,
	RunningBlockHead,
	RunningOutput,
	ShellLive,
} from "../../types/shell";
import { formatTime } from "../../utils/dateTime";
import { useFullScreen } from "../Chat/FullScreenHost";
import { hugeClamp, useHugeContent } from "../Chat/HugeContent";
import CopyMenuRow from "../common/CopyMenuRow";
import MenuRow from "../common/MenuRow";
import { ClampedContent, type ClampView, HugeOpenButton } from "../ui";
import { iconButtonClass } from "../ui/iconButtonClass";
import ResponsivePanel from "../ui/ResponsivePanel";
import ShellOutput from "./ShellOutput";
import ShellPathText from "./ShellPathText";
import {
	type KeptOutput,
	lineNumber,
	type OutcomeKind,
	outcomeMeta,
	outcomeNote,
	outputText,
	recordOutput,
	runningOutput,
} from "./shellBlocks";

/**
 * What a block's `⋯` offers beyond copying, which only the input area can do:
 * null while the box is not in command mode (docs/shell-ui.md#a-block).
 */
export interface CommandActions {
	/** Null while ➤ is: the connection is down, or a command is being sent. */
	runAgain: ((command: string) => void) | null;
	edit: (command: string) => void;
}

/** What every block of one history shares. */
export interface BlockContext {
	/** The worktree's root, which a block's directory is shown relative to. */
	root: string;
	view: ClampView | null;
	commandActions: CommandActions | null;
}

/** How long a block waits for its S before it says it is waiting. */
const WAITING_NOTE_MS = 1000;

const metaClass =
	"mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-th-text-muted";

/**
 * The block's output panel: the chat's body box (docs/tool-call-ui.md), so a
 * Shell command and an agent's Bash call read alike.
 */
export const outputPanelClass = "mt-2 rounded-md bg-th-bg-secondary px-3 py-2";

type StatusKind = "waiting" | "queued" | OutcomeKind;

/** Every badge but the running one, which is drawn on an accent tint. */
const STATUS: Record<StatusKind, { icon: LucideIcon; className: string }> = {
	waiting: {
		icon: Clock,
		className: "rounded px-1.5 bg-th-bg-tertiary text-th-text-muted",
	},
	queued: {
		icon: Clock,
		className: "rounded px-1.5 bg-th-bg-tertiary text-th-text-muted",
	},
	failed: {
		icon: X,
		className: "rounded px-1.5 bg-th-error/10 text-th-error",
	},
	// A signal is not a failure (docs/shell-ui.md#outcomes): neutral, not red.
	signal: {
		icon: Ban,
		className: "rounded px-1.5 bg-th-bg-tertiary text-th-text-secondary",
	},
	other: {
		icon: CircleMinus,
		className: "rounded px-1.5 bg-th-bg-tertiary text-th-text-secondary",
	},
	// Muted, not green: green is kept off what is merely fine, and a quiet
	// check is still more than the nothing that made success unreadable.
	succeeded: { icon: Check, className: "text-th-text-muted" },
};

function StatusBadge({
	icon: Icon,
	className,
	iconClassName = "",
	children,
}: {
	icon: LucideIcon;
	className: string;
	iconClassName?: string;
	children: ReactNode;
}) {
	return (
		<span
			className={`inline-flex shrink-0 items-center gap-1 text-xs leading-4 tabular-nums whitespace-nowrap ${className}`}
		>
			<Icon className={`size-3 shrink-0 ${iconClassName}`} aria-hidden="true" />
			{children}
		</span>
	);
}

/** A block's state at a glance, the last item of its meta line. */
function ShellStatus({
	kind,
	children,
}: {
	kind: StatusKind;
	children: ReactNode;
}) {
	return (
		<StatusBadge icon={STATUS[kind].icon} className={STATUS[kind].className}>
			{kind === "succeeded" ? (
				<span className="sr-only">{children}</span>
			) : (
				children
			)}
		</StatusBadge>
	);
}

/**
 * The running block's badge: the one accent in the history, so the running
 * command finds the eye by itself. Its words are the body colour and the hue
 * is the icon's, as on every accent tint (tests/tint.ts).
 */
function RunningStatus({ since }: { since: number }) {
	return (
		<StatusBadge
			icon={CircleDot}
			className="rounded px-1.5 bg-th-accent/15 text-th-text-primary"
			iconClassName="text-th-accent"
		>
			<Elapsed since={since} />
		</StatusBadge>
	);
}

function Dir({
	cwd,
	endCwd,
	root,
}: {
	cwd: string;
	endCwd?: string;
	root: string;
}) {
	const shown = shellDir(cwd, root, { withRoot: false });
	const end =
		endCwd !== undefined && endCwd !== cwd
			? shellDir(endCwd, root, { withRoot: false })
			: null;
	return (
		<span className="flex min-w-0 items-baseline">
			<ShellPathText shown={shown} full={cwd} />
			{end !== null && endCwd !== undefined && (
				<>
					<span className="shrink-0 px-1" aria-hidden="true">
						→
					</span>
					<span className="sr-only">then</span>
					<ShellPathText shown={end} full={endCwd} />
				</>
			)}
		</span>
	);
}

/** The parts after the directory, joined by ` · `. */
function MetaParts({ parts }: { parts: ReactNode[] }) {
	return (
		<span className="shrink-0 whitespace-nowrap">
			{parts.map((part, i) => (
				// biome-ignore lint/suspicious/noArrayIndexKey: fixed parts in a fixed order
				<span key={i}>&nbsp;· {part}</span>
			))}
		</span>
	);
}

function CommandLine({ command, muted }: { command?: string; muted: boolean }) {
	return (
		<p
			className={`min-w-0 flex-1 font-mono text-sm font-medium whitespace-pre-wrap break-all ${muted ? "text-th-text-muted" : "text-th-text-primary"}`}
		>
			<span className="text-th-text-muted" aria-hidden="true">
				${" "}
			</span>
			{command ?? (
				<span className="font-sans italic text-th-text-muted">
					a line typed into the previous command
				</span>
			)}
		</p>
	);
}

/** A block's frame: the command, its `⋯`, then the meta line and the body. */
function Frame({
	command,
	label,
	meta,
	menu,
	muted = false,
	children,
}: {
	command?: string;
	label: string;
	meta: ReactNode;
	menu?: ReactNode;
	muted?: boolean;
	children?: ReactNode;
}) {
	return (
		<article aria-label={label} className="group flex flex-col">
			<div className="flex items-start gap-2">
				<CommandLine command={command} muted={muted} />
				{menu}
			</div>
			{meta}
			{children}
		</article>
	);
}

function BlockMenu({
	command,
	output,
	context,
}: {
	command?: string;
	output: KeptOutput;
	context: BlockContext;
}) {
	const [open, setOpen] = useState(false);
	// At wide widths the dropdown hangs in the history, where one past the
	// content's end — the last row's, hung below — or its start can never be
	// scrolled to. Opened towards the larger side of the screen, it fits.
	const [above, setAbove] = useState(false);
	const triggerRef = useRef<HTMLButtonElement>(null);
	const isExpanded = useIsExpanded();
	const actions = command ? context.commandActions : null;
	const hasOutput = output.lines.length > 0;
	// Nothing to offer: no clipboard, and no command to run again.
	if (!canWriteClipboard() && !actions) return null;
	if (!command && !hasOutput) return null;
	const close = () => setOpen(false);
	const title = command ?? "Output";

	return (
		// `data-menu-open` lifts the history's row over the next while open.
		<div className="relative shrink-0" data-menu-open={open || undefined}>
			<button
				ref={triggerRef}
				type="button"
				onClick={(e) => {
					const { top } = e.currentTarget.getBoundingClientRect();
					setAbove(top > window.innerHeight / 2);
					setOpen((o) => !o);
				}}
				aria-label={`Actions for ${title}`}
				aria-expanded={open}
				className={`${iconButtonClass({ grow: false })} -my-1.5 pointer-fine:opacity-0 pointer-fine:group-hover:opacity-100 pointer-fine:group-focus-within:opacity-100`}
			>
				<Ellipsis className="size-4" aria-hidden="true" />
			</button>
			<ResponsivePanel
				isOpen={open}
				onClose={close}
				title={title}
				triggerRef={triggerRef}
				isExpanded={isExpanded}
				desktopPosition="right"
				desktopPlacement={above ? "above" : "below"}
				desktopWidth="w-56"
			>
				<div className="py-1">
					{command && (
						<CopyMenuRow text={command} label="Copy command" onCopied={close} />
					)}
					{hasOutput && (
						<CopyMenuRow
							text={outputText(output, true)}
							label="Copy output"
							onCopied={close}
						/>
					)}
					{command && actions && (
						<>
							{actions.runAgain && (
								<MenuRow
									icon={RotateCw}
									label="Run again"
									onClick={() => {
										close();
										actions.runAgain?.(command);
									}}
								/>
							)}
							<MenuRow
								icon={Pencil}
								label="Edit"
								onClick={() => {
									close();
									actions.edit(command);
								}}
							/>
						</>
					)}
				</div>
			</ResponsivePanel>
		</div>
	);
}

/**
 * A block's output under the transcript's clamps (docs/shell-ui.md#long-output):
 * `whole` draws it all up to huge and past huge its head and its tail, which
 * the viewer opens at the start of; otherwise it is clamped at the main budget
 * and read from its end. Cut or huge, it offers the full-screen viewer, under
 * `shell:<run_id>` so a viewer open on a running command carries on into its
 * record.
 */
function BlockOutput({
	runId,
	command,
	output,
	failed,
	whole,
	context,
}: {
	runId: string;
	command?: string;
	output: KeptOutput;
	failed: boolean;
	whole: boolean;
	context: BlockContext;
}) {
	const rootRef = useRef<HTMLDivElement>(null);
	const [opened, setOpened] = useState(false);
	const key = `shell:${runId}`;
	const source = useMemo<FullScreenSource | undefined>(
		() =>
			output.lines.length === 0
				? undefined
				: {
						// The block's own command: the Shell's name may be another
						// command by now (docs/shell-ui.md#a-shells-name).
						title: command ? `Shell · ${command}` : "Shell",
						subject: command ? { kind: "text", text: command } : undefined,
						label: "Output",
						noun: "output",
						from: whole ? "start" : "end",
						copyText: () => outputText(output, true),
						content: {
							kind: "output",
							text: outputText(output, false),
							failedTail: failed,
						},
					},
		[output, failed, command, whole],
	);
	const open = useFullScreen(key, source);
	const { pending, huge } = useHugeContent({
		content: source?.content,
		from: "end",
		noun: "output",
		rootRef,
		openedInPlace: opened,
		enabled: open !== null,
	});

	const ends = useMemo(
		() =>
			whole && huge && source?.content.kind === "output"
				? sliceOutputEnds(source.content.text)
				: null,
		[whole, huge, source],
	);

	if (!source) return null;
	// Counted as the viewer counts what it opens: the kept lines, and the
	// marker that says how many more were not kept.
	const total = output.lines.length + (output.omitted ? 1 : 0);
	// Numbered from the output's last line, so a streaming tail keeps its
	// lines' nodes as it moves.
	const lastNumber = lineNumber(output, output.lines.length - 1);
	const opener = hugeClamp(huge, key, open);

	if (ends && opener) {
		const tail = ends.tail === "" ? null : ends.tail.split("\n");
		return (
			<div ref={rootRef} className={outputPanelClass}>
				{/* A failure's last lines are the tail's, unless the head holds all. */}
				<ShellOutput
					output={{ lines: ends.head.split("\n") }}
					failed={failed && !tail}
				/>
				<div className="flex justify-center py-1">
					<HugeOpenButton huge={opener} />
				</div>
				{tail && (
					<ShellOutput output={{ lines: tail, lastNumber }} failed={failed} />
				)}
			</div>
		);
	}

	// The end of the output, as `ends`' tail is.
	const sliced: KeptOutput | null =
		huge?.slice.kind === "output"
			? { lines: huge.slice.text.split("\n"), lastNumber }
			: null;

	return (
		<div ref={rootRef} className={outputPanelClass}>
			{pending ? null : whole && !huge ? (
				<ShellOutput output={output} failed={failed} />
			) : (
				<ClampedContent
					budget="main"
					from="end"
					name="output"
					count={{ noun: "line", total }}
					view={context.view}
					onOpenChange={setOpened}
					fullScreen={open ? { key, open } : undefined}
					huge={opener}
				>
					<ShellOutput output={sliced ?? output} failed={failed} />
				</ClampedContent>
			)}
		</div>
	);
}

function Note({ children }: { children: ReactNode }) {
	return <p className="mt-1.5 text-xs text-th-text-muted">{children}</p>;
}

/** The running block's clock: counted on this client's clock only. */
function Elapsed({ since }: { since: number }) {
	const ms = Math.max(0, useElapsedMs(since));
	return <>Running {formatElapsed(ms)}</>;
}

/** Whether `WAITING_NOTE_MS` has passed since `runId` was first drawn. */
function useWaitedLong(runId: string, waiting: boolean): boolean {
	const [waited, setWaited] = useState<string | null>(null);
	useEffect(() => {
		if (!waiting) return;
		const timer = window.setTimeout(() => setWaited(runId), WAITING_NOTE_MS);
		return () => clearTimeout(timer);
	}, [runId, waiting]);
	return waiting && waited === runId;
}

/** The block running now, from the live state. */
export interface RunningRun {
	head: RunningBlockHead;
	live: ShellLive;
	output: RunningOutput | null;
	/** Its S on this client's clock; null before S. */
	seenAt: number | null;
}

type RunBlockProps = { context: BlockContext } & (
	| {
			/** A finished block, as its record says (docs/shell-ui.md#a-block). */
			record: BlockRecord;
			/** The newest finished block, drawn whole. */
			newest: boolean;
			running?: undefined;
	  }
	| {
			/** The block running now (docs/shell-ui.md#the-running-block). */
			running: RunningRun;
			record?: undefined;
			newest?: undefined;
	  }
);

/**
 * A run, running or finished. One component for both, with every part in the
 * same place, so the record that ends a run takes over its running block's
 * elements rather than replacing them: focus on its controls, its clamp
 * opened in place and the reader's anchor all survive the command ending.
 * Memoised: the running block's output re-renders the history every flush,
 * and a finished record has nothing new to draw.
 */
export const RunBlock = memo(function RunBlock({
	record,
	newest,
	running,
	context,
}: RunBlockProps) {
	const runId = record ? record.run_id : running.head.run_id;
	const command = record ? record.command : running.head.command;
	const runningOut = running?.output;
	const output = useMemo(
		() =>
			record
				? recordOutput(record)
				: runningOutput(runningOut?.run_id === runId ? runningOut : null),
		[record, runningOut, runId],
	);
	const started =
		running !== undefined &&
		running.head.started_at !== undefined &&
		running.seenAt !== null;
	const waitedLong = useWaitedLong(runId, running !== undefined && !started);

	const outcome = record ? outcomeMeta(record) : null;
	const parts: ReactNode[] = [];
	if (record) {
		// `submitted_at` when it never started; a line nobody submitted that
		// never started has no time at all.
		const time = record.started_at ?? record.submitted_at;
		if (time) parts.push(formatTime(time));
		if (record.started_at && record.ended_at) {
			parts.push(
				formatDuration(
					Date.parse(record.ended_at) - Date.parse(record.started_at),
				),
			);
		}
	}
	const status = outcome ? (
		<ShellStatus kind={outcome.kind}>{outcome.text}</ShellStatus>
	) : record ? null : started && running.seenAt !== null ? (
		<RunningStatus since={running.seenAt} />
	) : (
		<ShellStatus kind="waiting">Waiting</ShellStatus>
	);
	const note = record ? outcomeNote(record) : null;

	return (
		<Frame
			command={command}
			label={command ?? "A line typed into the previous command"}
			meta={
				<div className={metaClass}>
					{/* One item, so a narrow line wraps the badge rather than
					    squeezing the directory. */}
					<span className="flex min-w-0 items-baseline">
						<Dir
							cwd={record ? record.cwd : running.head.cwd}
							endCwd={record?.end_cwd}
							root={context.root}
						/>
						<MetaParts parts={parts} />
					</span>
					{status}
				</div>
			}
			menu={
				// The running block has the controls instead.
				record && (
					<BlockMenu command={command} output={output} context={context} />
				)
			}
		>
			{waitedLong && (
				<Note>
					Waiting for the shell to run this line.
					{running?.live.process === "busy" &&
						" If the line has an unclosed quote, type the rest below, or press Ctrl-C."}
				</Note>
			)}
			<BlockOutput
				runId={runId}
				command={command}
				output={output}
				failed={outcome?.kind === "failed"}
				whole={running !== undefined || newest === true}
				context={context}
			/>
			{note && <Note>{note}</Note>}
			{record?.full_screen && (
				<Note>A full-screen program ran here; its screen wasn't kept.</Note>
			)}
			{running?.live.full_screen && (
				<div className="mt-1 border-l-2 border-th-warning pl-3 text-sm text-th-text-secondary">
					<p className="font-semibold text-th-text-primary">
						A full-screen program is running, which a Shell can't show.
					</p>
					<p>Quit it if you know how, or press Ctrl-C or Kill.</p>
				</div>
			)}
		</Frame>
	);
});

/** A command waiting its turn (docs/shell-ui.md#queued-commands). */
export function QueuedBlock({ command }: { command: string }) {
	return (
		<Frame
			command={command}
			label={command}
			muted
			meta={
				<div className={metaClass}>
					<ShellStatus kind="queued">Queued</ShellStatus>
				</div>
			}
		/>
	);
}
