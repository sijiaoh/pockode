import {
	canWriteClipboard,
	Spinner,
	useCopyToClipboard,
	useHasFinePointer,
} from "@pockode/shared";
import { ArrowUp, EyeOff, KeyRound, Power, X } from "lucide-react";
import {
	type KeyboardEvent,
	memo,
	type Ref,
	useCallback,
	useEffect,
	useImperativeHandle,
	useRef,
	useState,
} from "react";
import TextareaAutosize from "react-textarea-autosize";
import { useHistoryKeys, useInputHistory } from "../../hooks/useInputHistory";
import {
	commandProblem,
	type InputNotice,
	inputProblem,
	isCommandMode,
	type ShellView,
	shellActions,
	shellCommandHistory,
	useShellStore,
} from "../../lib/shellStore";
import { useWSStore } from "../../lib/wsStore";
import { composing } from "../../utils/keyboard";
import { iconButtonClass } from "../ui/iconButtonClass";
import { inputFocusWithinClass } from "../ui/inputClass";

/** What the page does to the box: a block's Edit puts a command in it. */
export interface ShellInputHandle {
	focus: () => void;
}

interface Props {
	shellId: string;
	/** Submits a command; the page also takes the history to its end. */
	onRun: (command: string) => void;
	/** Input was sent to the program. */
	onInput: () => void;
	ref?: Ref<ShellInputHandle>;
}

type Mode = "command" | "input" | "masked";

/** Where: the Ctrl-C/Ctrl-D/Kill chips' spec, docs/shell-ui.md#ctrl-c-ctrl-d-and-kill. */
const chipClass =
	"min-h-9 rounded-lg border border-th-border bg-th-bg-tertiary px-3 font-mono text-xs text-th-text-primary pointer-coarse:min-h-11 hover:border-th-border-focus focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-th-accent disabled:cursor-not-allowed disabled:opacity-50 aria-disabled:opacity-50";

const fieldClass =
	"min-w-0 flex-1 resize-none bg-transparent py-1.5 font-mono text-sm leading-5 text-th-text-primary placeholder:truncate placeholder:text-th-text-muted focus:outline-none disabled:cursor-not-allowed pointer-coarse:py-2 pointer-coarse:text-base pointer-coarse:leading-6";

/** What every mode's field carries (docs/shell-ui.md#modes). */
const fieldAttributes = {
	autoCapitalize: "off",
	autoCorrect: "off",
	spellCheck: false,
	enterKeyHint: "send",
} as const;

const NO_NOTICES: InputNotice[] = [];

/** The Shell on screen, if it is `shellId`. */
const viewOf = (
	s: { view: ShellView | null },
	shellId: string,
): ShellView | null => (s.view?.shellId === shellId ? s.view : null);

/**
 * The input area (docs/shell-ui.md#the-input-area): the controls while
 * something runs, then one box whose meaning is the Shell's live state — a
 * command, input to the running program, or a masked field.
 *
 * Only the command draft is kept, in the store, and only commands go into
 * the history ArrowUp steps through; text typed into a program lives here and
 * dies with the press that sends it, the command's end, or the page (rule 4).
 */
function ShellInput({ shellId, onRun, onInput, ref }: Props) {
	const draft = useShellStore((s) => s.drafts[shellId] ?? "");
	// Field by field, never the view: running output changes it every flush,
	// and each render of the box measures it again.
	const ready = useShellStore((s) => viewOf(s, shellId)?.status === "ready");
	const live = useShellStore((s) =>
		ready ? (viewOf(s, shellId)?.live ?? null) : null,
	);
	const submitting = useShellStore((s) => s.submitting.has(shellId));
	const notices = useShellStore((s) => s.notices[shellId] ?? NO_NOTICES);
	const connected = useWSStore((s) => s.status === "connected");
	const hasFinePointer = useHasFinePointer();

	const process = live?.process ?? "none";
	const running = process === "busy" ? live?.running : undefined;
	const runKey = running?.run_id ?? null;
	const runName = running?.command ?? "the running command";

	// Hidden by hand holds for the run it was pressed in, and no longer.
	const [hiddenFor, setHiddenFor] = useState<string | null>(null);
	const serverMasked = process === "busy" && live?.masked_input === true;
	const masked =
		process === "busy" &&
		(serverMasked || (runKey !== null && hiddenFor === runKey));
	const mode: Mode = isCommandMode(live)
		? "command"
		: masked
			? "masked"
			: "input";

	const [inputText, setInputText] = useState("");
	const [controlError, setControlError] = useState<string | null>(null);
	const [announcement, setAnnouncement] = useState("");

	// Text typed into a program goes when its command does, and never leaves
	// a masked field for a plain one: input to masked keeps it, masked to
	// anything clears it. Adjusted during render, so not one frame shows it.
	const controlsUp = process === "busy" || process === "starting";
	// From live state only (docs/shell-ui.md#shell-ended).
	const ended = process === "none" && live?.ended === true;
	const [prev, setPrev] = useState({
		runKey,
		masked,
		mode,
		serverMasked,
		controlsUp,
		ended,
		ready,
	});
	if (
		prev.runKey !== runKey ||
		prev.masked !== masked ||
		prev.mode !== mode ||
		prev.serverMasked !== serverMasked ||
		prev.controlsUp !== controlsUp ||
		prev.ended !== ended ||
		prev.ready !== ready
	) {
		setPrev({ runKey, masked, mode, serverMasked, controlsUp, ended, ready });
		if (prev.runKey !== runKey || (prev.masked && !masked)) {
			setInputText("");
		}
		// A starting shell has no run to tell one start from the next: the row
		// going away ends what was said under it too.
		if (prev.runKey !== runKey || !controlsUp) setControlError(null);
		// A live region speaks a change of text: emptied in between, the same
		// words for the next command are said again.
		// Said when it happens while the page is open, never on the first
		// snapshot, where it is simply how the page is.
		if (ended && !prev.ended && prev.ready) {
			setAnnouncement("The shell ended. The next command starts a new shell.");
		} else if (
			mode === "input" &&
			(prev.mode !== "input" || prev.runKey !== runKey)
		) {
			setAnnouncement(`${runName} is running; typing goes to it`);
		} else if (serverMasked && !prev.serverMasked) {
			setAnnouncement("The program is asking for hidden input");
		} else if (mode === "command" && !ended) {
			setAnnouncement("");
		}
	}

	// The textarea and the password field are swapped in one place; when the
	// one going had focus, the one coming takes it in the same commit. Read
	// as the old one detaches, while it is still in the document.
	const fieldElRef = useRef<HTMLTextAreaElement | HTMLInputElement | null>(
		null,
	);
	const focusNextRef = useRef(false);
	// Whether the masked field has focus, read here as well as from its own
	// events: a focused field taken out of the document may send no blur.
	const [maskedFocused, setMaskedFocused] = useState(false);
	const fieldRef = useCallback(
		(el: HTMLTextAreaElement | HTMLInputElement | null) => {
			if (el === null) {
				const old = fieldElRef.current;
				if (old && document.activeElement === old) focusNextRef.current = true;
				fieldElRef.current = null;
				setMaskedFocused(false);
				return;
			}
			fieldElRef.current = el;
			if (focusNextRef.current) {
				focusNextRef.current = false;
				el.focus();
			}
			setMaskedFocused(
				el instanceof HTMLInputElement && document.activeElement === el,
			);
		},
		[],
	);

	useImperativeHandle(
		ref,
		() => ({ focus: () => fieldElRef.current?.focus() }),
		[],
	);

	const history = useInputHistory(shellCommandHistory);
	const { resetNavigation } = history;
	// Stepping back sets the draft it started from aside; that draft is this
	// Shell's, so another Shell starts at its own.
	// biome-ignore lint/correctness/useExhaustiveDependencies: re-run on the Shell changing
	useEffect(() => resetNavigation, [shellId, resetNavigation]);
	const draftRef = useRef(draft);
	draftRef.current = draft;
	const historyKeys = useHistoryKeys({
		history,
		read: useCallback(() => draftRef.current, []),
		write: useCallback(
			(text: string) => shellActions.setDraft(shellId, text),
			[shellId],
		),
	});

	const value = mode === "command" ? draft : inputText;
	const setValue = (next: string) => {
		if (mode === "command") {
			shellActions.setDraft(shellId, next);
		} else {
			setInputText(next);
		}
	};

	// A command's ➤ waits for the reply, the command still in the box.
	const sendingCommand = mode === "command" && submitting;
	const canSend =
		ready &&
		connected &&
		(mode !== "command" || (draft.trim() !== "" && !submitting));

	const send = () => {
		if (!canSend) return;
		if (mode === "command") {
			const problem = commandProblem(draft);
			if (problem) {
				shellActions.refuse(shellId, problem);
				return;
			}
			history.saveToHistory(draft);
			resetNavigation();
			onRun(draft);
			return;
		}
		const problem = inputProblem(inputText);
		if (problem) {
			shellActions.refuse(shellId, problem, true);
			return;
		}
		setInputText("");
		void shellActions.input(shellId, inputText);
		onInput();
	};

	// A control's failure is said only while it is still news: not after a
	// later press, nor under the next command's controls.
	const pressRef = useRef(0);
	const runKeyRef = useRef(runKey);
	runKeyRef.current = runKey;
	const sayControl = (error: string | null) => {
		pressRef.current++;
		setControlError(error);
	};
	const press = async (key: "interrupt" | "eof" | "kill") => {
		sayControl(null);
		const pressed = pressRef.current;
		const run = runKey;
		const error = await shellActions.control(shellId, key);
		if (pressed === pressRef.current && run === runKeyRef.current) {
			setControlError(error);
		}
	};

	const startedAt = running?.started_at;

	const onKeyDown = (
		e: KeyboardEvent<HTMLTextAreaElement | HTMLInputElement>,
	) => {
		if (composing(e)) return;
		const plain = !e.altKey && !e.metaKey && !e.shiftKey;
		if (e.key === "Enter") {
			// One line in every mode: Shift+Enter has no second line to start,
			// and sends nothing either.
			e.preventDefault();
			if (plain && !e.ctrlKey) send();
			return;
		}
		if (mode === "command") {
			// Command mode's field is always the textarea. Not while a command is
			// sent: the box still holds it until the reply takes it out, and
			// stepping away would set it aside as the draft to come back to.
			if (!submitting && e.currentTarget instanceof HTMLTextAreaElement) {
				historyKeys.onKeyDown(e as KeyboardEvent<HTMLTextAreaElement>);
			}
			return;
		}
		// The terminal's keys, under a keyboard only, and never Command on a
		// Mac: Ctrl-C with a selection is the browser's copy.
		if (!hasFinePointer || !connected || !plain || !e.ctrlKey) return;
		const field = e.currentTarget;
		const key = e.key.toLowerCase();
		if (key === "c" && field.selectionStart === field.selectionEnd) {
			e.preventDefault();
			void press("interrupt");
		} else if (key === "d" && field.value === "") {
			e.preventDefault();
			void press("eof");
		}
	};

	const placeholder =
		mode === "command"
			? process === "starting"
				? "Run a command — the shell is starting"
				: "Run a command"
			: mode === "input"
				? `Input to ${runName}`
				: `Hidden input for ${runName}`;
	const label =
		mode === "command"
			? "Command"
			: mode === "input"
				? `Input to ${runName}`
				: `Hidden input for ${runName}`;
	const fieldId = `shell-input-${shellId}`;
	const endedId = `shell-ended-${shellId}`;
	const describedBy = ended ? endedId : undefined;

	return (
		<div className="shrink-0 border-t border-th-border">
			<div className="mx-auto w-full max-w-4xl space-y-2 px-4 pt-2 pb-[max(0.5rem,env(safe-area-inset-bottom))]">
				{controlsUp && (
					<div className="flex flex-wrap items-center gap-2">
						<button
							type="button"
							className={chipClass}
							disabled={!connected}
							onClick={() => void press("interrupt")}
						>
							Ctrl-C
						</button>
						{process === "busy" && (
							<>
								<button
									type="button"
									className={chipClass}
									disabled={!connected}
									onClick={() => void press("eof")}
								>
									Ctrl-D
								</button>
								{/* Focusable before S, so a press can say why: a disabled
								    button's title reaches neither a finger nor a keyboard. */}
								<button
									type="button"
									className={chipClass}
									disabled={!connected}
									aria-disabled={!startedAt}
									onClick={() => {
										if (startedAt) {
											void press("kill");
										} else {
											sayControl(
												"Kill is available once the command has started — use Ctrl-C.",
											);
										}
									}}
								>
									Kill
								</button>
							</>
						)}
					</div>
				)}
				{controlsUp && controlError && (
					<p role="alert" className="text-xs text-th-error">
						{controlError}
					</p>
				)}
				{mode === "masked" && (
					// A server-caused swap may leave iOS without its keyboard: the
					// line then asks for the tap that brings it back.
					<label htmlFor={fieldId} className="block text-xs text-th-text-muted">
						{!maskedFocused
							? "Tap to type"
							: serverMasked
								? "The program has hidden what you type."
								: "Hidden while you type."}
					</label>
				)}
				{ended && (
					// Two halves that each keep together, so a narrow box breaks
					// between them; never truncated.
					<p
						id={endedId}
						className="flex items-start gap-1.5 text-xs text-th-text-muted"
					>
						<Power className="mt-0.5 size-3 shrink-0" aria-hidden="true" />
						<span>
							<span className="whitespace-nowrap">Shell ended ·</span>{" "}
							<span className="whitespace-nowrap">
								the next command starts a new shell
							</span>
						</span>
					</p>
				)}
				<div className="flex items-end gap-2">
					<div
						className={`flex min-h-9 min-w-0 flex-1 items-center gap-2 rounded-lg border border-th-border bg-th-bg-primary px-3 pointer-coarse:min-h-11 ${inputFocusWithinClass} ${
							mode === "command" ? "" : "border-l-2 border-l-th-accent"
						}`}
					>
						{mode === "masked" ? (
							<KeyRound
								className="size-4 shrink-0 text-th-text-muted"
								aria-hidden="true"
							/>
						) : (
							<span
								// On the first line of a command long enough to wrap.
								className="shrink-0 self-start py-1.5 font-mono text-sm leading-5 text-th-text-muted pointer-coarse:py-2 pointer-coarse:text-base pointer-coarse:leading-6"
								aria-hidden="true"
							>
								{mode === "command" ? "$" : "›"}
							</span>
						)}
						{mode === "masked" ? (
							<input
								ref={fieldRef}
								id={fieldId}
								type="password"
								// A hint browsers may ignore on a password field
								// (docs/shell-ui.md#known-limits).
								autoComplete="off"
								{...fieldAttributes}
								value={inputText}
								onChange={(e) => setInputText(e.target.value)}
								onKeyDown={onKeyDown}
								onFocus={() => setMaskedFocused(true)}
								onBlur={() => setMaskedFocused(false)}
								disabled={!ready}
								aria-label={label}
								placeholder={placeholder}
								className={fieldClass}
							/>
						) : (
							<TextareaAutosize
								ref={fieldRef}
								id={fieldId}
								{...fieldAttributes}
								value={value}
								onChange={(e) => setValue(e.target.value)}
								onKeyDown={onKeyDown}
								onKeyUp={mode === "command" ? historyKeys.onKeyUp : undefined}
								// The autosizer measures the placeholder of an empty box,
								// and a long command's name would grow it by a line.
								maxRows={value === "" ? 1 : 6}
								minRows={1}
								disabled={!ready}
								aria-label={label}
								aria-describedby={describedBy}
								placeholder={placeholder}
								className={fieldClass}
							/>
						)}
						{mode === "input" && (
							<button
								type="button"
								aria-label="Hide what I type"
								title="Hide what I type"
								onClick={() => {
									focusNextRef.current = true;
									setHiddenFor(runKey);
								}}
								className={`${iconButtonClass({ grow: false })} -mr-2`}
							>
								<EyeOff className="size-4" aria-hidden="true" />
							</button>
						)}
					</div>
					<button
						type="button"
						onClick={send}
						onMouseDown={(e) => e.preventDefault()}
						disabled={!canSend}
						aria-busy={sendingCommand}
						aria-label={
							mode === "command" ? "Run" : value === "" ? "Send Enter" : "Send"
						}
						className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-th-accent text-th-accent-text pointer-coarse:size-11 hover:bg-th-accent-hover disabled:cursor-not-allowed disabled:opacity-50"
					>
						{sendingCommand ? (
							<Spinner variant="current" srText={null} />
						) : (
							<ArrowUp className="size-5" aria-hidden="true" />
						)}
					</button>
				</div>
				{notices.map((notice) => (
					<Notice
						key={notice.key}
						notice={notice}
						commandMode={mode === "command"}
						onEdit={(command) => {
							shellActions.dismissNotice(shellId, notice.key);
							shellActions.setDraft(shellId, command);
							fieldElRef.current?.focus();
						}}
						onDismiss={() => shellActions.dismissNotice(shellId, notice.key)}
					/>
				))}
				<p className="sr-only" aria-live="polite">
					{announcement}
				</p>
			</div>
		</div>
	);
}

const noticeButtonClass =
	"min-h-9 shrink-0 rounded-lg border border-th-border bg-th-bg-tertiary px-3 text-xs text-th-text-primary pointer-coarse:min-h-11 hover:border-th-border-focus disabled:cursor-not-allowed disabled:opacity-50";

/**
 * A line saying what was not done. A command not taken is kept in it, with
 * Edit once the box is in command mode — before that, Edit would put a
 * command where Enter sends it to a program.
 */
function Notice({
	notice,
	commandMode,
	onEdit,
	onDismiss,
}: {
	notice: InputNotice;
	commandMode: boolean;
	onEdit: (command: string) => void;
	onDismiss: () => void;
}) {
	const { state, copy } = useCopyToClipboard({ resetAfterMs: 1500 });
	const { command } = notice;
	return (
		<div className="flex items-start gap-2 text-xs text-th-error">
			{/* The alert is the words, not the buttons beside them. */}
			<div role="alert" className="min-w-0 flex-1 space-y-1 py-2.5">
				<p className="break-words">{notice.text}</p>
				{command !== undefined && (
					<p className="font-mono break-all text-th-text-secondary">
						$ {command}
					</p>
				)}
			</div>
			{command !== undefined && (
				<>
					<button
						type="button"
						disabled={!commandMode}
						onClick={() => onEdit(command)}
						className={noticeButtonClass}
					>
						Edit
					</button>
					{canWriteClipboard() && (
						<button
							type="button"
							onClick={() => void copy(command)}
							className={noticeButtonClass}
						>
							{state === "copied"
								? "Copied"
								: state === "failed"
									? "Copy failed"
									: "Copy"}
						</button>
					)}
				</>
			)}
			<button
				type="button"
				aria-label="Dismiss"
				onClick={onDismiss}
				className={iconButtonClass()}
			>
				<X className="size-4" aria-hidden="true" />
			</button>
		</div>
	);
}

export default memo(ShellInput);
