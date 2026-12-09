import {
	useHasFinePointer,
	useIsDrawnOver,
	useIsExpanded,
} from "@pockode/shared";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { Eye } from "lucide-react";
import {
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import editorModule from "react-simple-code-editor";
import { contentsQueryKey, useContents } from "../../hooks/useContents";
import { useGoToParent } from "../../hooks/useGoToParent";
import { useCurrentWorktree, useRouteState } from "../../hooks/useRouteState";
import {
	ScrollRestorationContext,
	useFreshVisitLanding,
} from "../../hooks/useScrollRestoration";
import { overlayToNavigation } from "../../lib/navigation";
import {
	CODE_FONT_SIZE_DESKTOP,
	CODE_FONT_SIZE_MOBILE,
	getLanguageFromPath,
	useEditorHighlight,
} from "../../lib/shikiUtils";
import { useWSStore } from "../../lib/wsStore";
import { isFileContent } from "../../types/contents";
import { EDITOR_HIGHLIGHT_LIMIT } from "../../utils/fileView";
import { FilePageHeader } from "../Layout/PageHeader";
import {
	ContentView,
	DetailActionBottomBar,
	type DetailActions,
	detailActionsPlacement,
	getActionIconButtonClass,
	PrimaryActionButton,
	ViewToolbar,
} from "../ui";

// The package ships only CommonJS compiled from `export default`, so the
// component is `module.exports.default`. Vite 8 follows Node here: an ES
// module in a `"type": "module"` package gets the whole `module.exports` as
// the default import, in dev and build alike, `__esModule` notwithstanding
// (and so do the tests: see `deps.interopDefault` in `vitest.config.ts`).
// TypeScript's bundler resolution still types the import as that `.default`.
const Editor = (editorModule as unknown as { default: typeof editorModule })
	.default;

/**
 * The editor's column, which puts the caret in the file on a fresh visit to
 * the editor: entering it is asking to type. Inside the page body, around the
 * editor, so that it runs once the file is there to take it and can ask the
 * body's scroller whether this is a fresh visit (`useFreshVisitLanding`, which
 * lands at the top, where a fresh visit starts anyway). A return keeps the
 * offset it saved, and a caret at the top would be off screen there, with the
 * first key pressed jumping the page back up — so a return is left for the
 * reader to click into.
 *
 * Only under a fine pointer: a thumb is not handed a soft keyboard it did not
 * ask for, which here would also cover half the file before the user has
 * found the line to change. And never taken from anything — not from a layer
 * drawn over the editor, nor from a control that holds focus already (the
 * composer, say): it is taken only from `<body>`, where leaving the view by
 * its Edit button drops it with the button.
 */
function EditorArea({
	focusable,
	children,
}: {
	/** The file is in the buffer, to type in. */
	focusable: boolean;
	children: ReactNode;
}) {
	// Its own element: a ref on one of the caller's is attached only after this
	// component's layout effect has run.
	const areaRef = useRef<HTMLDivElement>(null);
	const land = useFreshVisitLanding();
	const entry = useContext(ScrollRestorationContext)?.entry ?? null;
	const finePointer = useHasFinePointer();
	// Read when landing, not a trigger: a layer going up or down later is no
	// fresh visit.
	const drawnOver = useIsDrawnOver();
	const drawnOverRef = useRef(drawnOver);
	drawnOverRef.current = drawnOver;

	// biome-ignore lint/correctness/useExhaustiveDependencies: a new entry is a new visit to land
	useLayoutEffect(() => {
		if (!land || !finePointer || !focusable) return;
		return land(
			() => 0,
			() => {
				if (drawnOverRef.current) return;
				const active = document.activeElement;
				if (active !== null && active !== document.body) return;
				const textarea = areaRef.current?.querySelector("textarea");
				if (!textarea) return;
				// Filling the buffer left the caret at the end of the file.
				textarea.setSelectionRange(0, 0);
				textarea.focus({ preventScroll: true });
			},
		);
	}, [land, entry, finePointer, focusable]);

	// Its classes are explained where the page draws it.
	return (
		<div ref={areaRef} className="flex min-h-full flex-col">
			{children}
		</div>
	);
}

interface Props {
	path: string;
	onBack: () => void;
	/** The composer holds a soft keyboard (`DetailActionsPlacement`). */
	keyboardUp?: boolean;
}

function FileEditor({ path, onBack, keyboardUp = false }: Props) {
	const queryClient = useQueryClient();
	const navigate = useNavigate();
	const worktree = useCurrentWorktree();
	const { sessionId } = useRouteState();
	const { data, isLoading, error } = useContents(path);
	const writeFile = useWSStore((s) => s.actions.writeFile);
	const isExpanded = useIsExpanded();
	const actionsAt = detailActionsPlacement(isExpanded, keyboardUp);

	const [content, setContent] = useState("");
	const [isSaving, setIsSaving] = useState(false);
	const [saveError, setSaveError] = useState<string | null>(null);
	// The file the buffer holds: until the one at `path` is in it, there is
	// nothing to save or to put the caret in.
	const [loadedPath, setLoadedPath] = useState<string | null>(null);
	const isInitialized = loadedPath === path;

	const file = data && isFileContent(data) ? data : null;
	// Nothing to edit as text: a binary file, or no file at all — a folder or
	// a link that cannot be followed, opened with `edit` by URL.
	const hasNoEditor =
		data !== undefined && (file === null || file.encoding !== "text");

	// Large files stay editable and only lose their colours, which
	// `useEditorHighlight` already falls back to when it has no language.
	//
	// Measured against the buffer as well as the file it came from: the server's
	// size settles what was loaded, but pasting into a small file grows what has
	// to be re-highlighted on every keystroke. `length` counts UTF-16 units and
	// so undercounts multi-byte text, but it is O(1) — and taking the larger of
	// the two keeps the byte-accurate figure as the floor.
	const isLargeText =
		Math.max(file?.size ?? 0, content.length) > EDITOR_HIGHLIGHT_LIMIT;
	const language = isLargeText ? undefined : getLanguageFromPath(path);
	const highlight = useEditorHighlight(language);

	// Up to the view it was entered from, not a push of it: a pushed view left
	// the editor right behind it, for Back to reopen.
	const goToParent = useGoToParent();
	const navigateToView = useCallback(() => {
		goToParent({ worktree, overlay: { type: "file", path, edit: true } });
	}, [goToParent, path, worktree]);

	// Initialize content when data loads
	useEffect(() => {
		if (data && isFileContent(data) && data.encoding === "text") {
			setContent(data.content);
			setLoadedPath(path);
			setSaveError(null);
		}
	}, [data, path]);

	// Its URL is corrected to the view, in place, which shows each of them.
	useEffect(() => {
		if (hasNoEditor) {
			navigate(
				overlayToNavigation({ type: "file", path }, worktree, sessionId, {
					replace: true,
				}),
			);
		}
	}, [hasNoEditor, navigate, path, worktree, sessionId]);

	const handleSave = useCallback(async () => {
		setIsSaving(true);
		setSaveError(null);
		try {
			await writeFile(path, content);
			queryClient.invalidateQueries({ queryKey: contentsQueryKey(path) });
			navigateToView();
		} catch (err) {
			setSaveError(err instanceof Error ? err.message : "Failed to save");
		} finally {
			setIsSaving(false);
		}
	}, [path, content, writeFile, queryClient, navigateToView]);

	const fontSize = isExpanded ? CODE_FONT_SIZE_DESKTOP : CODE_FONT_SIZE_MOBILE;
	const canSave = isInitialized && !isSaving;

	const displayError = error instanceof Error ? error : null;

	// View leaves without saving, so it takes the leading edge, farthest from
	// Save.
	const actions: DetailActions = {
		leading: (
			<button
				type="button"
				onClick={navigateToView}
				disabled={isSaving}
				className={getActionIconButtonClass(!isSaving)}
				aria-label="View"
				title="View"
			>
				<Eye className="h-4 w-4" aria-hidden="true" />
			</button>
		),
		primary: (
			<PrimaryActionButton
				label="Save"
				onClick={handleSave}
				disabled={!canSave}
				pendingLabel={isSaving ? "Saving…" : null}
			/>
		),
	};

	return (
		<div className="flex flex-1 flex-col overflow-hidden">
			<FilePageHeader
				path={path}
				status="Editing"
				back={{ to: "chat", onClick: onBack }}
			/>
			<ViewToolbar actions={actions} actionsAt={actionsAt} />
			<ContentView isLoading={isLoading} error={displayError}>
				{/* `min-h-full` fills the scroll area even for a short file and `grow`
				    hands the spare height to the editor, whose textarea covers its whole
				    root. That is what turns the blank space under a one-line file into
				    part of the textarea, so a tap there enters editing instead of hitting
				    nothing. `grow` and not `flex-1`: a `flex-basis: 0` would size this
				    column from the viewport rather than from the file, leaving a long
				    file clipped by the root's `overflow: hidden` with nothing to scroll
				    — see `.editor-root` in index.css. */}
				<EditorArea focusable={isInitialized}>
					{saveError && (
						<div className="border-b border-th-error/20 bg-th-error/10 px-4 py-2 text-sm text-th-error">
							{saveError}
						</div>
					)}
					<Editor
						value={content}
						onValueChange={setContent}
						highlight={highlight}
						padding={16}
						disabled={isSaving}
						className="editor-root grow"
						style={{
							fontSize,
							lineHeight: 1.5,
						}}
						textareaClassName="editor-textarea"
					/>
				</EditorArea>
			</ContentView>
			<DetailActionBottomBar actions={actions} actionsAt={actionsAt} />
		</div>
	);
}

export default FileEditor;
