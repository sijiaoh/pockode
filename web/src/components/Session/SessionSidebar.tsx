import { useQueryClient } from "@tanstack/react-query";
import {
	FolderOpen,
	GitCompare,
	ListChecks,
	MessageSquare,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { invalidateGitQueries } from "../../hooks/gitQueries";
import {
	describeActiveStoryCount,
	useActiveStoryCount,
} from "../../hooks/useActiveStoryCount";
import {
	describeChangeCount,
	useGitChangeCount,
} from "../../hooks/useGitChangeCount";
import { useGitWatch } from "../../hooks/useGitWatch";
import { useSidebarAttention } from "../../hooks/useSidebarAttention";
import { useSidebarUIConfig } from "../../lib/registries/sidebarUIRegistry";
import { SidebarContainerContext } from "../../lib/sidebarContainerContext";
import { useHasUnfinishedUploads } from "../../lib/uploadStore";
import { useIsGitRepo } from "../../lib/worktreeStore";
import type { GitLayer } from "../../types/overlay";
import { FilesTab } from "../Files";
import { GitTab } from "../Git";
import type { GitNavigation } from "../Git/GitTab";
import { Sidebar, TabbedSidebar, type TabConfig } from "../Layout";
import { ProjectTab } from "../Project";
import { WorktreeSwitcher } from "../Worktree";
import SessionsTab from "./SessionsTab";

interface Props {
	isOpen: boolean;
	onClose: () => void;
	currentSessionId: string | null;
	/**
	 * Both take the worktree the row's session is read from, and null for this
	 * worktree's own — which is every row until the sidebar filter spans
	 * worktrees (see `SessionItem`).
	 */
	onSelectSession: (id: string, worktree: string | null) => void;
	onCreateSession: () => void;
	onDeleteSession: (id: string, worktree: string | null) => void;
	/** The Shell whose page the route names, null when it names none. */
	currentShellId: string | null;
	onSelectShell: (id: string) => void;
	/** Makes a Shell and resolves with its id; the sidebar then opens it. */
	onCreateShell: () => Promise<string>;
	onDeleteShell: (id: string) => Promise<void>;
	onRetryShells: () => void;
	/** The Git layer the route names, and null when it names none. */
	gitLayer: GitLayer | null;
	gitNavigation: GitNavigation;
	/** See `GitTab`'s `onListShownChange`. Must be stable. */
	onGitListShownChange?: (shown: boolean) => void;
	/**
	 * Called once each time the route arrives at a Git list URL — the chat
	 * with this sidebar turned to its Git tab — for the drawer to open on it.
	 */
	onGitListArrival?: () => void;
	/** See `FilesTab`'s. */
	onSelectFile: (path: string, line?: number) => void;
	activeFilePath: string | null;
	/** Whether that file is open in the editor rather than the viewer. */
	activeFileEdit: boolean;
	/**
	 * Re-points the content area when the file it shows is renamed from the
	 * tree. Deliberately not routed through `handleSelectFile` below: a rename
	 * is not a tap on a row, and must not close the drawer.
	 */
	onRepointFile: (path: string) => void;
	/** Closes the content area when the file it shows is deleted from the tree. */
	onCloseFile: () => void;
	onOpenWorkList: () => void;
	onOpenScheduleList: () => void;
	onOpenAgentRoleList: () => void;
	isExpanded: boolean;
	/**
	 * The URL already points at another worktree while the store, and therefore
	 * the session list, still holds the previous one's.
	 */
	isSwitchingWorktree: boolean;
}

function SessionSidebar({
	isOpen,
	onClose,
	currentSessionId,
	onSelectSession,
	onCreateSession,
	onDeleteSession,
	currentShellId,
	onSelectShell,
	onCreateShell,
	onDeleteShell,
	onRetryShells,
	gitLayer,
	gitNavigation,
	onGitListShownChange,
	onGitListArrival,
	onSelectFile,
	activeFilePath,
	activeFileEdit,
	onRepointFile,
	onCloseFile,
	onOpenWorkList,
	onOpenScheduleList,
	onOpenAgentRoleList,
	isExpanded,
	isSwitchingWorktree,
}: Props) {
	const { SidebarContent } = useSidebarUIConfig();
	// The same bits light the dot on the header button that brings the sidebar
	// back, so a badge out of sight behind a closed drawer or a collapsed column
	// is still seen from outside. `projectNeedsAttention` is the OR of the two
	// dots inside the Project tab, which is what makes them agree (see
	// `ProjectTab`).
	const { sessionsUnread, uploadActivity, projectNeedsAttention } =
		useSidebarAttention();
	// Narrower than the badge, and deliberately so — see `handleSelectFile`.
	const hasUnfinishedUploads = useHasUnfinishedUploads();
	// Only a confirmed repository gets the Git tab: while the answer is pending
	// a project without one would see the tab appear and vanish again.
	const isGitRepo = useIsGitRepo() === true;

	// The watcher belongs to the sidebar, not to the Git tab: it feeds the tab's
	// count badge, which has to keep up while another tab is on top. Each term
	// below closes a case where nobody is left to read the number. `isOpen` is
	// whether the sidebar is on screen in either tier, so a collapsed column
	// stops watching exactly as a closed drawer does — and an extension's
	// sidebar has no badge to feed. The Git workspace is read whatever sidebar
	// is beside it, open or not, so it is watched on its own term: without it
	// its lists would freeze under the reader.
	// See docs/git-ui.md, *Who subscribes to `git.changed`*.
	const queryClient = useQueryClient();
	const refreshGit = useCallback(
		() => invalidateGitQueries(queryClient),
		[queryClient],
	);
	useGitWatch({
		onChanged: refreshGit,
		enabled: isGitRepo && ((!SidebarContent && isOpen) || gitLayer !== null),
	});

	const gitChangeCount = useGitChangeCount();
	// Left out below 1 change: the badge does not show a "0", and neither should
	// the label a screen reader speaks in its place.
	const gitCountBadge = useMemo(
		() =>
			gitChangeCount
				? {
						value: gitChangeCount,
						label: describeChangeCount(gitChangeCount),
					}
				: undefined,
		[gitChangeCount],
	);

	// Not on the header button's dot, as Git's is not: it is state, not
	// something that happened.
	const activeStoryCount = useActiveStoryCount();
	const activeStoryBadge = useMemo(
		() =>
			activeStoryCount
				? {
						value: activeStoryCount,
						label: describeActiveStoryCount(activeStoryCount),
					}
				: undefined,
		[activeStoryCount],
	);

	const tabs: TabConfig[] = useMemo(
		() => [
			{
				id: "sessions",
				label: "Sessions",
				icon: MessageSquare,
				showBadge: sessionsUnread,
			},
			{
				id: "files",
				label: "Files",
				icon: FolderOpen,
				showBadge: uploadActivity,
			},
			...(isGitRepo
				? [
						{
							id: "git",
							label: "Git",
							icon: GitCompare,
							countBadge: gitCountBadge,
						},
					]
				: []),
			{
				id: "project",
				label: "Project",
				icon: ListChecks,
				showBadge: projectNeedsAttention,
				// Not the other tabs' "there is news here": this one means a person
				// is being waited on, and it wears the same hue as the dot it stands
				// for inside the tab (docs/lifecycle-ui.md §4).
				badgeTone: "attention",
				// Spoken because it is the one badge a user is owed an answer
				// for; the words are the list's own group heading.
				badgeLabel: "needs you",
				// Top-left whether or not the count is up, so neither badge
				// moves when the other comes or goes.
				badgeCorner: "top-left",
				countBadge: activeStoryBadge,
			},
		],
		[
			sessionsUnread,
			uploadActivity,
			isGitRepo,
			gitCountBadge,
			projectNeedsAttention,
			activeStoryBadge,
		],
	);

	// A Git route goes with this tab — a detail's row is lit in it, and a
	// list URL is the chat with the tab beside or over it — so arriving at one
	// turns to the tab, whatever made the arrival (a link, Back): without it
	// the lit row is off screen. Arriving is coming to Git at all, or opening
	// a detail from a list URL. Moving between details,
	// or leaving one for its list's URL, is not: the user may have turned
	// elsewhere since, and is not pulled back. A list URL arrived at from
	// outside Git is also told to the shell, which opens the drawer for it:
	// without that, below `expanded` the URL would show nothing of Git. Waits
	// for the repository to be confirmed, since a link opened on load arrives
	// before the tab does.
	const gitPlace =
		isGitRepo && gitLayer
			? gitLayer.type === "git"
				? "list"
				: "detail"
			: null;
	const [gitArrival, setGitArrival] = useState({
		place: gitPlace,
		count: gitPlace ? 1 : 0,
		lists: gitPlace === "list" ? 1 : 0,
	});
	if (gitPlace !== gitArrival.place) {
		const fromOutside = gitPlace !== null && gitArrival.place === null;
		const arrives = fromOutside || gitPlace === "detail";
		setGitArrival({
			place: gitPlace,
			count: gitArrival.count + (arrives ? 1 : 0),
			lists: gitArrival.lists + (fromOutside && gitPlace === "list" ? 1 : 0),
		});
	}
	const gitReveal =
		gitArrival.count > 0 ? { tab: "git", request: gitArrival.count } : null;
	// An extension's sidebar has no Git tab to open the drawer on.
	const announcesLists = !SidebarContent;
	const toldLists = useRef(0);
	useEffect(() => {
		if (gitArrival.lists === toldLists.current) return;
		toldLists.current = gitArrival.lists;
		if (announcesLists) onGitListArrival?.();
	}, [announcesLists, gitArrival.lists, onGitListArrival]);

	const handleSelectSession = useCallback(
		(id: string, worktree: string | null) => {
			onSelectSession(id, worktree);
			if (!isExpanded) onClose();
		},
		[onSelectSession, isExpanded, onClose],
	);

	const handleSelectShell = useCallback(
		(id: string) => {
			onSelectShell(id);
			if (!isExpanded) onClose();
		},
		[onSelectShell, isExpanded, onClose],
	);

	// The drawer closes when the Shell is created, not at the press: a failure
	// has to be said where the press was made (docs/shell-ui.md#creating).
	const handleCreateShell = useCallback(async () => {
		handleSelectShell(await onCreateShell());
	}, [onCreateShell, handleSelectShell]);

	const handleSelectFile = useCallback(
		(path: string, line?: number) => {
			onSelectFile(path, line);
			// Closing the drawer on a phone takes the upload queue — and the tab bar
			// that badges it — off screen with it, leaving a running upload with
			// nothing to report to. The file still opens behind the drawer.
			//
			// Only while something is still running: a failure has already reported
			// and stays on the queue until it is dismissed, so waiting on that would
			// hold the drawer open on every file tapped from then on, with no moment
			// at which it starts closing again. The badge stays lit for it, which is
			// how the row is found once the file has been read.
			if (!isExpanded && !hasUnfinishedUploads) onClose();
		},
		[onSelectFile, isExpanded, onClose, hasUnfinishedUploads],
	);

	const containerContext = useMemo(
		() => ({ isOpen, onClose, isExpanded }),
		[isOpen, onClose, isExpanded],
	);

	if (SidebarContent) {
		return (
			<SidebarContainerContext.Provider value={containerContext}>
				<Sidebar isOpen={isOpen} onClose={onClose} isExpanded={isExpanded}>
					<SidebarContent />
				</Sidebar>
			</SidebarContainerContext.Provider>
		);
	}

	return (
		<TabbedSidebar
			isOpen={isOpen}
			onClose={onClose}
			tabs={tabs}
			defaultTab="sessions"
			reveal={gitReveal}
			isExpanded={isExpanded}
			renderHeader={({ onClose, isExpanded }) => (
				<WorktreeSwitcher onClose={onClose} isExpanded={isExpanded} />
			)}
		>
			<SessionsTab
				currentSessionId={currentSessionId}
				onSelectSession={handleSelectSession}
				onCreateSession={onCreateSession}
				onDeleteSession={onDeleteSession}
				isSwitchingWorktree={isSwitchingWorktree}
				currentShellId={currentShellId}
				onSelectShell={handleSelectShell}
				onCreateShell={handleCreateShell}
				onDeleteShell={onDeleteShell}
				onRetryShells={onRetryShells}
			/>
			<FilesTab
				onSelectFile={handleSelectFile}
				activeFilePath={activeFilePath}
				activeFileEdit={activeFileEdit}
				onRepointFile={onRepointFile}
				onCloseFile={onCloseFile}
			/>
			{isGitRepo && (
				<GitTab
					isOpen={isOpen}
					layer={gitLayer}
					navigation={gitNavigation}
					// Below `expanded` what a row opens is under the drawer, which
					// comes down for it; at `expanded` the list stays beside it.
					onOpenInMainArea={isExpanded ? undefined : onClose}
					onListShownChange={onGitListShownChange}
				/>
			)}
			<ProjectTab
				onOpenWorkList={onOpenWorkList}
				onOpenScheduleList={onOpenScheduleList}
				onOpenAgentRoleList={onOpenAgentRoleList}
			/>
		</TabbedSidebar>
	);
}

export default SessionSidebar;
