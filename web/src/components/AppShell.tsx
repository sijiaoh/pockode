import { useIsExpanded } from "@pockode/shared";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useShallow } from "zustand/react/shallow";
import { gitStatusQueryKey } from "../hooks/gitQueries";
import { invalidateSessionViewQueries } from "../hooks/sessionViewQueries";
import { useAgentOptions } from "../hooks/useAgentOptions";
import { useAgentRoleSubscription } from "../hooks/useAgentRoleSubscription";
import {
	BranchMergeHandoffContext,
	useBranchMergeHandoff,
} from "../hooks/useBranchMergeHandoff";
import { useDocumentTitle } from "../hooks/useDocumentTitle";
import { useFileDropGuard } from "../hooks/useFileDropGuard";
import { useGoToParent } from "../hooks/useGoToParent";
import { useRemoteUrlSubscription } from "../hooks/useRemoteUrlSubscription";
import { useRouteState } from "../hooks/useRouteState";
import { useScheduleSubscription } from "../hooks/useScheduleSubscription";
import { ScrollRestorationContext } from "../hooks/useScrollRestoration";
import { useScrollRestorationScope } from "../hooks/useScrollRestorationScope";
import { useSession } from "../hooks/useSession";
import { useSessionDetailSubscription } from "../hooks/useSessionDetailSubscription";
import { useSettingsSubscription } from "../hooks/useSettingsSubscription";
import { useWorkSubscription } from "../hooks/useWorkSubscription";
import { useWorktree } from "../hooks/useWorktree";
import { authActions, selectCredential, useAuthStore } from "../lib/authStore";
import { collectChanges, firstReviewTarget } from "../lib/gitChanges";
import { useGitChangesViewStore } from "../lib/gitChangesViewStore";
import { useInputStore } from "../lib/inputStore";
import { buildNavigation, overlayToNavigation } from "../lib/navigation";
import { FRESH_VISIT_STATE } from "../lib/scrollMemory";
import { filterShowing, isVisibleUnder } from "../lib/sessionFilter";
import { useSessionStore } from "../lib/sessionStore";
import { resolveSessionView } from "../lib/sessionView";
import { useWorktreeStore, worktreeActions } from "../lib/worktreeStore";
import { useWSStore, wsActions } from "../lib/wsStore";
import {
	type BranchRef,
	type CommitOrigin,
	commitOriginOf,
	type GitSegment,
	gitLayerOf,
	gitSegmentOf,
	historyQueryOf,
	isGitOverlay,
	mainAreaOverlay,
	type OverlayState,
	type WorkSegment,
} from "../types/overlay";
import PasswordInput from "./Auth/PasswordInput";
import { ChatPanel } from "./Chat";
import type { GitNavigation } from "./Git/GitTab";
import { SessionSidebar } from "./Session";
import { ReconnectBanner } from "./ui";

// "true" while the expanded tier's column is collapsed; anything else, or
// nothing, is the default of showing it. The drawer never reads or writes it.
const SIDEBAR_COLLAPSED_KEY = "pockode:sidebar-collapsed";

function readColumnCollapsed(): boolean {
	return localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === "true";
}

/**
 * The route with its session corrected to `sessionId`: one that no longer
 * exists, or none yet. Replaced, as no page was visited (docs/project-ui.md
 * §5.1), and the page open over the chat stays — only the session under it
 * changes, the way every overlay carries it.
 */
function replaceSession(
	sessionId: string,
	route: { overlay: OverlayState; urlWorktree: string },
) {
	return route.overlay
		? overlayToNavigation(route.overlay, route.urlWorktree, sessionId, {
				replace: true,
			})
		: buildNavigation(
				{ type: "session", worktree: route.urlWorktree, sessionId },
				{ replace: true },
			);
}

function AppShell() {
	const wsStatus = useWSStore((state) => state.status);
	const authRetryAt = useWSStore((state) => state.authRetryAt);
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const isExpanded = useIsExpanded();
	const [drawerOpen, setDrawerOpen] = useState(false);
	const [columnCollapsed, setColumnCollapsed] = useState(readColumnCollapsed);

	// Here rather than in `MainContainer`, which only exists once a session has
	// resolved: the password screen, the loading screen and the "can't reach the
	// server" screen are all screens someone can drop a file on, and every one of
	// them would be replaced by it.
	useFileDropGuard();
	useDocumentTitle();

	const {
		overlay,
		sessionId: routeSessionId,
		worktree: urlWorktree,
		viewWorktree,
	} = useRouteState();
	const storeWorktree = useWorktreeStore((state) => state.current);

	// A fresh object per call, hence useShallow; see selectCredential.
	const credential = useAuthStore(useShallow(selectCredential));
	const isAuthenticated = credential !== null;
	// Why the last attempt was refused. Local because it is about one visit to
	// the password screen, not about the credential the store keeps.
	const [authError, setAuthError] = useState<string | null>(null);

	// Sync URL worktree to store (URL is source of truth). This drives the
	// WebSocket rebind and session-list resubscribe via worktree switch listeners.
	//
	// We intentionally do NOT redirect to home on worktree change: a work's chat
	// links to that work's own worktree, so cross-worktree session URLs are valid
	// and must open. A genuinely stale session id (not in the new worktree) is
	// still recovered by useSession (redirectSessionId / needsNewSession), guarded
	// by worktreeSwitchInFlight so recovery only runs against the new worktree's
	// session list (see below).
	useEffect(() => {
		if (urlWorktree !== storeWorktree) {
			worktreeActions.setCurrent(urlWorktree);
		}
	}, [urlWorktree, storeWorktree]);

	// A worktree switch is in flight when the URL already points at the new
	// worktree but the store hasn't caught up (the effect above runs after this
	// render, and the session list only resubscribes when the switch completes).
	// During this transition the session store still holds the previous worktree's
	// list, so redirectSessionId / needsNewSession are computed against stale data.
	// Running the recovery effects here would hijack the URL away from the target
	// session (e.g. a cross-worktree chat link). Skip recovery until the switch
	// lands; once the new worktree's list is ready and the target session resolves,
	// no redirect is needed.
	const worktreeSwitchInFlight = urlWorktree !== storeWorktree;

	// biome-ignore lint/correctness/useExhaustiveDependencies: intentionally exclude wsStatus to avoid bypassing retry delay
	useEffect(() => {
		if (credential && wsStatus === "disconnected") {
			wsActions.connect(credential);
		}
	}, [credential]);

	// The other half of the pair above, and the reason authStore can stay a leaf
	// module: logging out — from here, from a 401 anywhere in the app, from the
	// Settings button — is the credential going away, and the socket has to go
	// with it.
	useEffect(() => {
		if (!credential) {
			wsActions.disconnect();
		}
	}, [credential]);

	useEffect(() => {
		if (wsStatus === "auth_failed") {
			// A rate-limited refusal says nothing about the password; the password
			// screen counts down to the retry time instead.
			setAuthError(
				authRetryAt === null
					? "Authentication failed — check your password."
					: null,
			);
			authActions.logout();
		}
	}, [wsStatus, authRetryAt]);

	const {
		worktrees,
		isSuccess: isWorktreesLoaded,
		isGitRepo,
	} = useWorktree({ enabled: isAuthenticated });

	// Which worktree the open session's data is read from, when that is not the
	// worktree the user is standing in. Recomputed every render rather than
	// captured: the source worktree can be deleted — or recreated under the same
	// name — while its session is on screen, and both strips say so.
	const sessionView = useMemo(
		() => resolveSessionView(viewWorktree ?? undefined, urlWorktree, worktrees),
		[viewWorktree, urlWorktree, worktrees],
	);
	// Until the worktree list has landed, "deleted" cannot be told from "not
	// asked yet", and the strips would claim the wrong one for a frame.
	const isSessionViewReady = isWorktreesLoaded;

	useSettingsSubscription(isAuthenticated);
	useRemoteUrlSubscription(isAuthenticated);
	useWorkSubscription(isAuthenticated);
	useAgentRoleSubscription(isAuthenticated);
	// App-wide rather than the schedules screen's: the Project tab's attention
	// dot reads it (docs/schedule-ui.md §1).
	useScheduleSubscription(isAuthenticated);
	useAgentOptions(isAuthenticated);

	const isUrlWorktreeMissing =
		isWorktreesLoaded &&
		urlWorktree !== "" &&
		worktrees.length > 0 &&
		!worktrees.some((w) => w.name === urlWorktree);

	// Redirect to main when URL worktree doesn't exist in worktree list
	useEffect(() => {
		if (!isUrlWorktreeMissing) return;
		console.warn(`Worktree "${urlWorktree}" not found, redirecting to main`);
		navigate(
			buildNavigation({ type: "home", worktree: "" }, { replace: true }),
		);
	}, [isUrlWorktreeMissing, urlWorktree, navigate]);

	// A git view reached by URL or history — or left open when `.git` went away
	// — in a project that is not a repository. Replaced rather than shown as an
	// error: there is nothing to see there and nothing the user did wrong.
	const isGitOverlayOpen = isGitOverlay(overlay);
	useEffect(() => {
		if (isGitRepo !== false || !isGitOverlayOpen) return;
		// The redirect above leaves the git view as well, and a second navigation
		// here would replace it with one into the worktree that is gone.
		if (isUrlWorktreeMissing) return;
		navigate(
			buildNavigation(
				routeSessionId
					? {
							type: "session",
							worktree: urlWorktree,
							sessionId: routeSessionId,
						}
					: { type: "home", worktree: urlWorktree },
				{ replace: true },
			),
		);
	}, [
		isGitRepo,
		isGitOverlayOpen,
		isUrlWorktreeMissing,
		routeSessionId,
		urlWorktree,
		navigate,
	]);

	const activeFilePath = overlay?.type === "file" ? overlay.path : null;
	// Coarse on purpose: whether the editor is on screen, not whether it has
	// unsaved text. The dirty flag belongs to the editor, and lifting it here to
	// gate one menu row would run a state line across the whole shell.
	const activeFileEdit = overlay?.type === "file" && overlay.edit === true;

	const {
		sessions,
		currentSessionId,
		currentSession,
		isRouteSessionResolved,
		isSuccess: isSessionListLoaded,
		isReloading,
		redirectSessionId,
		needsNewSession,
		createSession,
		createError,
		clearCreateError,
		deleteSession,
		updateTitle,
	} = useSession({
		enabled: isAuthenticated,
		// A viewed session belongs to another worktree, so this worktree's list
		// has no row for it and no subscription can resolve it. Withholding the id
		// is what keeps the recovery below from reading its absence as "deleted"
		// and redirecting off the screen the user just opened; the transcript is
		// fed from `sessionView` instead.
		routeSessionId: sessionView ? null : routeSessionId,
	});

	// Whether the server is in a position to answer about this session at all:
	// the connection is bound to the worktree the URL names, and its session
	// list has landed. worktreeSwitchInFlight alone is not enough, because the
	// store syncs before the list does — and until then the server would be
	// answering for the worktree being left, where a refusal would say nothing
	// about the session.
	const canLoadSession =
		!worktreeSwitchInFlight &&
		!isReloading &&
		isSessionListLoaded &&
		currentSessionId !== null;

	// The destination is known from the URL the moment a switch starts; only its
	// title and history are not. It counts as resolved once the session is known
	// to exist — from its row in the list, or, for a session the task-session
	// filter hides, from its own detail subscription. The list alone can no
	// longer say: a work's Chat link points at a session that filter removes, so
	// "not in the list" and "not there" are the same absence to it.
	const isSessionResolved = canLoadSession && isRouteSessionResolved;

	// Held here rather than in ChatPanel, which is where it used to live: it is
	// what tells the shell whether the open session exists, and the shell does
	// not mount the panel until it knows. Leaving it down there deadlocked every
	// session the list has no row for — the panel that would resolve it was
	// behind the resolution.
	useSessionDetailSubscription(currentSessionId ?? "", canLoadSession);

	// Once the shell has been on screen, keep it there through a switch: falling
	// back to the full-screen "Loading..." would blank the whole app between two
	// sessions. Only the shell is kept — the previous session's content is not,
	// which is what the panel below renders the destination's placeholder for.
	//
	// A viewed session resolves through its own read instead: this worktree's
	// session list will never have a row for it, so `isSessionResolved` cannot
	// speak for it. What it waits for is the worktree list, which is what says
	// whether the source worktree is still there — and therefore what the two
	// read-only strips say.
	const isScreenResolved = sessionView ? isSessionViewReady : isSessionResolved;
	const hasRenderedShell = useRef(false);
	if (isScreenResolved) {
		hasRenderedShell.current = true;
	}

	// sessions gets a fresh identity on every session-store update (new message,
	// state change over WebSocket). Read it from a ref inside handleDeleteSession
	// so its identity stays stable and doesn't defeat the memo on every
	// SessionItem row.
	const deleteSessionCtxRef = useRef({
		sessions,
		viewedSessionId: null as string | null,
	});
	deleteSessionCtxRef.current = {
		sessions,
		// The session the read-only screen is showing, which has no row in this
		// worktree's list and so is not `currentSessionId`.
		viewedSessionId: sessionView ? routeSessionId : null,
	};

	// A switch resolves through several transient renders (worktree store sync →
	// session list reload → redirect/create). Treat all of them as "in transition"
	// so the shell stays mounted until the new session lands.
	const inTransition =
		isReloading ||
		worktreeSwitchInFlight ||
		redirectSessionId !== null ||
		needsNewSession;

	// The route as it is now, for an answer that arrives after the press or the
	// render that asked for it: the reader may have moved on meanwhile.
	// `routeSessionId` beside `currentSessionId`: a viewed session is in the
	// former only.
	const routeRef = useRef({
		overlay,
		urlWorktree,
		routeSessionId,
		currentSessionId,
	});
	routeRef.current = { overlay, urlWorktree, routeSessionId, currentSessionId };

	useEffect(() => {
		if (worktreeSwitchInFlight) return;
		if (sessionView) return;
		if (redirectSessionId) {
			navigate(replaceSession(redirectSessionId, { overlay, urlWorktree }));
		}
	}, [
		worktreeSwitchInFlight,
		sessionView,
		redirectSessionId,
		navigate,
		urlWorktree,
		overlay,
	]);

	// Opening a session the sidebar filter has no row for moves the filter to
	// where that session is — once, at the moment of navigation.
	//
	// Without it, arriving at a deleted worktree's session from a work leaves a
	// sidebar whose every row belongs to somewhere else and none of which is
	// selected. It is deliberately not kept in step afterwards: the filter is the
	// user's from then on, even if they point it somewhere the open session has
	// no row in.
	const navigatedRef = useRef<string | null>(null);
	useEffect(() => {
		if (!routeSessionId) return;
		// The view, not the raw parameter: `?from=` naming the worktree in the
		// path is an ordinary session (SESSION_VIEW_PARAM), and its rows are this
		// worktree's.
		const origin = sessionView ? sessionView.worktree : null;
		const arrival = `${urlWorktree}\u0000${routeSessionId}\u0000${origin ?? ""}\u0000${origin === null ? "" : "v"}`;
		if (navigatedRef.current === arrival) return;
		navigatedRef.current = arrival;

		const { worktreeFilter, setWorktreeFilter } = useSessionStore.getState();
		if (!isVisibleUnder(worktreeFilter, origin)) {
			setWorktreeFilter(filterShowing(origin));
		}
	}, [routeSessionId, urlWorktree, sessionView]);

	// A create that failed in the worktree we left must not be reported against
	// the one we entered, nor keep the effect below from creating a session there.
	// biome-ignore lint/correctness/useExhaustiveDependencies: urlWorktree is what this effect reacts to, not something it reads
	useEffect(() => {
		clearCreateError();
	}, [urlWorktree, clearCreateError]);

	// createError gates this effect because needsNewSession stays true for as long
	// as the worktree has no session: without the gate a failing create re-runs
	// here on every render it causes, hammering the server thousands of times a
	// minute. One attempt, then the error screen hands the retry back to the user.
	useEffect(() => {
		if (worktreeSwitchInFlight) return;
		// Nothing is missing: the screen is showing another worktree's session, and
		// creating one here would navigate away from it.
		if (sessionView) return;
		if (createError) return;
		if (needsNewSession) {
			const asked = routeRef.current;
			createSession()
				.then((newSession) => {
					// Only onto the route that had no session: a reader who opened
					// another session or worktree meanwhile keeps the page they chose.
					const now = routeRef.current;
					if (
						now.urlWorktree !== asked.urlWorktree ||
						now.routeSessionId !== asked.routeSessionId
					) {
						return;
					}
					navigate(replaceSession(newSession.id, now));
				})
				.catch((error) => {
					// Reported through createError below; logged for the console trail.
					console.error("Failed to create session:", error);
				});
		}
	}, [
		worktreeSwitchInFlight,
		sessionView,
		needsNewSession,
		createError,
		createSession,
		navigate,
	]);

	const handlePasswordSubmit = (password: string) => {
		setAuthError(null);
		authActions.login(password);
	};

	// Below the expanded tier the sidebar is a modal drawer, and everything else
	// in the shell is behind it.
	const isDrawerUp = drawerOpen && !isExpanded;
	// Whether the sidebar is on screen, in either tier. The drawer and the
	// column keep separate state: closing the drawer is not a preference, and
	// a column collapsed on a wide screen must not leave a narrow one with a
	// drawer it cannot open.
	const sidebarVisible = isExpanded ? !columnCollapsed : drawerOpen;

	const setColumnCollapsedPersisted = useCallback((collapsed: boolean) => {
		setColumnCollapsed(collapsed);
		localStorage.setItem(SIDEBAR_COLLAPSED_KEY, String(collapsed));
	}, []);

	// The opener is taken here, in the press, because by the time any effect
	// runs it may already have lost focus: the page behind the drawer goes
	// `inert` in the very commit that opens it.
	const drawerOpenerRef = useRef<Element | null>(null);
	const handleOpenSidebar = useCallback(() => {
		if (isExpanded) {
			setColumnCollapsedPersisted(false);
			return;
		}
		drawerOpenerRef.current = document.activeElement;
		setDrawerOpen(true);
	}, [isExpanded, setColumnCollapsedPersisted]);

	// One way to take the sidebar off the screen, whichever tier it is in.
	const handleCloseSidebar = useCallback(() => {
		if (isExpanded) setColumnCollapsedPersisted(true);
		else setDrawerOpen(false);
	}, [isExpanded, setColumnCollapsedPersisted]);

	// Runs on close — however the drawer was closed — after the commit that took
	// `inert` off the page again, which is what lets the opener take focus. An
	// opener gone by then is a detached node, and the DOM refuses it focus
	// without being asked.
	useEffect(() => {
		if (!isDrawerUp) return;
		return () => {
			const opener = drawerOpenerRef.current;
			if (opener instanceof HTMLElement) opener.focus({ preventScroll: true });
		};
	}, [isDrawerUp]);

	// Collapsing hides the button that was pressed, which drops focus to the
	// body; the button that brings the column back is where it lands instead.
	// Only a press collapses the column — restoring the stored state is the
	// initial value, not a change — so a change seen here is always one.
	const sidebarToggleRef = useRef<HTMLButtonElement>(null);
	const prevColumnCollapsedRef = useRef(columnCollapsed);
	useEffect(() => {
		const wasCollapsed = prevColumnCollapsedRef.current;
		prevColumnCollapsedRef.current = columnCollapsed;
		if (columnCollapsed && !wasCollapsed) {
			sidebarToggleRef.current?.focus({ preventScroll: true });
		}
	}, [columnCollapsed]);

	// A prefill handed to the agent from the drawer (the Git list's `Resolve
	// with agent`, `Ask AI to…`) has landed in a composer the drawer covers, so
	// the drawer comes down to show it — on the landing, not the press: a create
	// still pending or failed is reported where it was pressed. Nothing behind
	// the drawer can be pressed while it is up, since the page is `inert`; a
	// handoff pressed there before the drawer opened, landing now, takes the
	// drawer down too, since its draft is under it (docs/agent-handoff-ui.md
	// §1.3).
	useEffect(() => {
		if (!isDrawerUp) return;
		return useInputStore.subscribe((state, prev) => {
			if (state.reveals === prev.reveals) return;
			const requested = Object.entries(state.reveals).some(
				([sessionId, reveal]) => prev.reveals[sessionId] !== reveal,
			);
			if (requested) setDrawerOpen(false);
		});
	}, [isDrawerUp]);

	// Growing into the expanded tier turns the drawer into the column, whose
	// collapsed state is its own and is left alone here. Without this the
	// drawer flag survives the transition, so rotating a mini pad to landscape
	// and back would reopen a drawer the user never asked for.
	useEffect(() => {
		if (isExpanded) setDrawerOpen(false);
	}, [isExpanded]);

	/**
	 * Where a session that lives in `worktree` opens.
	 *
	 * In its own worktree while that worktree is still there — an ordinary,
	 * writable session, and the app switches to it. Once it is not, the session
	 * data is all that is left, so it opens where the user already stands and is
	 * read from there (`viewWorktree`). Both entrances to another worktree's
	 * session — a row of the sidebar, a work's chat link — decide it here, so
	 * they cannot decide it differently.
	 */
	const sessionTarget = useCallback(
		(sessionId: string, worktree: string) => {
			const isGone =
				isWorktreesLoaded &&
				worktree !== "" &&
				!worktrees.some((w) => w.name === worktree);
			return isGone
				? ({
						type: "session" as const,
						worktree: urlWorktree,
						sessionId,
						viewWorktree: worktree,
					} as const)
				: ({ type: "session" as const, worktree, sessionId } as const);
		},
		[isWorktreesLoaded, worktrees, urlWorktree],
	);

	const handleSelectSession = useCallback(
		(id: string, worktree: string | null) => {
			navigate(
				buildNavigation(
					worktree === null
						? { type: "session", worktree: urlWorktree, sessionId: id }
						: sessionTarget(id, worktree),
				),
			);
			setDrawerOpen(false);
		},
		[navigate, urlWorktree, sessionTarget],
	);

	const handleCreateSession = useCallback(async () => {
		try {
			const newSession = await createSession();
			setDrawerOpen(false);
			navigate(
				buildNavigation({
					type: "session",
					worktree: urlWorktree,
					sessionId: newSession.id,
				}),
			);
		} catch (error) {
			// Reported through createError below; logged for the console trail.
			console.error("Failed to create session:", error);
		}
	}, [createSession, navigate, urlWorktree]);

	// Serves both create paths: clearing the error lets the auto-create effect run
	// again, and createSession deduplicates, so the effect joins the request
	// started here rather than adding a second one.
	const handleRetryCreateSession = useCallback(() => {
		clearCreateError();
		void handleCreateSession();
	}, [clearCreateError, handleCreateSession]);

	const handleDeleteSession = useCallback(
		async (id: string, worktree: string | null) => {
			const { sessions } = deleteSessionCtxRef.current;

			// A row of another worktree — or of one that is gone — is deleted by
			// name rather than through the connection's own worktree, and nothing
			// is pushed afterwards, so the lists it was in are re-read here.
			if (worktree !== null) {
				await wsActions.sessionViewDelete(worktree, id);
				invalidateSessionViewQueries(queryClient);
				// Only while the screen is still reading the conversation that just
				// went. There is no neighbour to fall back to — this worktree's list
				// is not the list the row came from.
				if (deleteSessionCtxRef.current.viewedSessionId === id) {
					navigate(
						buildNavigation(
							{ type: "home", worktree: routeRef.current.urlWorktree },
							{ replace: true },
						),
					);
				}
				return;
			}

			const remaining = sessions.filter((s) => s.id !== id);

			await deleteSession(id);

			// Replaced, not pushed: the session is gone and Back to it would be a
			// dead end. A page open over it stays (`replaceSession`), and a reader
			// who moved on before the delete answered is not moved.
			const now = routeRef.current;
			if (now.currentSessionId === id && remaining.length > 0) {
				navigate(replaceSession(remaining[0].id, now));
			}
		},
		[deleteSession, navigate, queryClient],
	);

	/**
	 * Opens the review at a file of the Changes list, or at a conflicted file
	 * of the operation banner. Pushed, also from a row tapped beside a review
	 * already open (at `expanded`): each file is a page Back retraces, as the
	 * review's own ‹ › are (docs/git-conflict-ui.md).
	 *
	 * The file already under review is no new page: its own row adds nothing,
	 * and a press on its other side replaces, as the review's side switch does.
	 */
	const reviewing = overlay?.type === "diff" ? overlay : null;
	const handleSelectDiffFile = useCallback(
		(path: string, staged: boolean) => {
			const samePage = reviewing?.path === path;
			if (samePage && reviewing.staged === staged) return;
			navigate(
				overlayToNavigation(
					{ type: "diff", path, staged },
					urlWorktree,
					currentSessionId,
					{ replace: samePage },
				),
			);
		},
		[navigate, urlWorktree, currentSessionId, reviewing],
	);

	// Reported by the chat, which owns the gate, for the sidebar's Git watch and
	// for a press on the row whose read outlived the row (`handleOpenReview`).
	const [reviewRowCanShow, setReviewRowCanShow] = useState(false);
	const reviewRowCanShowRef = useRef(reviewRowCanShow);
	reviewRowCanShowRef.current = reviewRowCanShow;

	// Pushed even for another line of the file already open, so that Back
	// returns to the line the reader was at.
	const handleSelectFile = useCallback(
		(path: string, line?: number) => {
			navigate(
				overlayToNavigation(
					{ type: "file", path, line },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, urlWorktree, currentSessionId],
	);

	/**
	 * Follows the open file to a new path after it is renamed under the overlay.
	 *
	 * Apart from `replace`, this is `handleSelectFile` — but it must not be that
	 * function, because the sidebar wraps its own copy in "and close the drawer",
	 * which is the right answer to a tap on a row and the wrong one to a rename.
	 * `replace` because the overlay is being corrected rather than opened: a
	 * pushed entry would send Back to a path that no longer resolves.
	 */
	const handleRepointFile = useCallback(
		(path: string) => {
			navigate(
				overlayToNavigation(
					{ type: "file", path },
					urlWorktree,
					currentSessionId,
					{ replace: true },
				),
			);
		},
		[navigate, urlWorktree, currentSessionId],
	);

	// A commit is opened from the History list, or in place of another commit,
	// and carries the list's query along; or from a branch's detail, and stacks
	// on that branch (docs/git-branches-ui.md#opening-a-commit). The sidebar's
	// list at `expanded` names its own origin: it can stand at a list the route
	// no longer names.
	const handleSelectCommit = useCallback(
		(hash: string, origin: CommitOrigin = commitOriginOf(overlay)) => {
			navigate(
				overlayToNavigation(
					{ type: "commit", hash, ...origin },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, overlay, urlWorktree, currentSessionId],
	);

	/**
	 * A segment of the Git workspace, at its list: a press on a segment
	 * control — an entrance that always lands on the list, never on a detail
	 * it remembers. A detail's way back to its list is not this but
	 * `useGoToParent`. Pushed, so Back walks the segments the way it walks the
	 * project list's (docs/project-ui.md §5). A press that names the layer
	 * already on screen — the list itself, with nothing open under it — is not
	 * a step, and adds none. The sidebar's segment control asks for it only
	 * while the route is a bare list at `expanded`: beside anything else, or
	 * from the drawer, the segment is the sidebar's own, and the main area
	 * keeps what it has open (`GitTab`).
	 */
	const handleSelectGitSegment = useCallback(
		(segment: GitSegment) => {
			if (overlay?.type === "git" && overlay.segment === segment) return;
			// History pressed over a commit is the list it was picked from;
			// arriving from another segment is History's default
			// (docs/git-history-ui.md#url).
			const history =
				segment === "history" && gitSegmentOf(overlay) === "history"
					? historyQueryOf(overlay)
					: undefined;
			navigate(
				overlayToNavigation(
					{ type: "git", segment, history },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, overlay, urlWorktree, currentSessionId],
	);

	// Pushed from a row, as a commit is from History: each branch read is a
	// step Back retraces.
	const handleSelectBranch = useCallback(
		(branch: BranchRef) => {
			navigate(
				overlayToNavigation(
					{ type: "branch", ...branch },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, urlWorktree, currentSessionId],
	);

	const goToParent = useGoToParent();

	/**
	 * The ← of the page over the chat: up to its parent, or to `to` where the
	 * page knows better than its URL (`useGoToParent`). From the page on screen
	 * when this was rendered, not when it is called: a delete answering after
	 * the reader moved on moves nobody.
	 */
	const handleGoUp = useCallback(
		(to?: OverlayState) => {
			if (overlay) goToParent({ worktree: urlWorktree, overlay }, to);
		},
		[goToParent, overlay, urlWorktree],
	);

	// The open file deleted from the tree, or a folder holding it: its view
	// and its editor alike are gone, and both go up to the chat.
	const handleCloseFile = useCallback(() => handleGoUp(null), [handleGoUp]);

	/**
	 * Moves the review of `path` in `worktree`, just discarded from the list,
	 * on to `next`, or to the Changes list when nothing follows. Either side:
	 * a file discarded is done with, as the review's own Discard treats it,
	 * even one whose staged side is still there (docs/git-changes-ui.md).
	 * Replaced, as the review's own Discard moves on: the page under review is
	 * gone, and Back to it would be a dead end. With nothing to move on to it
	 * goes up to the list, as the review's own last Discard does.
	 *
	 * Only while that review is still the page: the discard answers after the
	 * press, and a reader who has moved on meanwhile — to another file, or to
	 * the same path in another worktree — must not have the page they moved to
	 * replaced under them. Read from a ref for the same reason: the route the
	 * caller saw is the one it pressed in, not the one now.
	 */
	const handleCloseGitFile = useCallback(
		(
			path: string,
			worktree: string,
			next: { path: string; staged: boolean } | null,
		) => {
			const { overlay: open, urlWorktree, currentSessionId } = routeRef.current;
			if (urlWorktree !== worktree) return;
			if (open?.type !== "diff" || open.path !== path) return;
			if (!next) {
				goToParent({ worktree, overlay: open });
				return;
			}
			navigate({
				...overlayToNavigation(
					{ type: "diff", ...next },
					urlWorktree,
					currentSessionId,
					{ replace: true },
				),
				state: FRESH_VISIT_STATE,
			});
		},
		[navigate, goToParent],
	);

	/**
	 * Replaces the detail of `from` in `worktree` with `to`'s: the branch is now
	 * listed under another name, and it is the same page under it. Or, with `to`
	 * null, leaves it for the Branches list: this workspace deleted it
	 * (docs/git-branches-ui.md#when-the-branch-goes-away), and going up takes
	 * the deleted page off the way back.
	 *
	 * Only while that detail is still the page, for `handleCloseGitFile`'s
	 * reason: the answer behind it can arrive after the reader moved on.
	 */
	const handleRepointBranch = useCallback(
		(from: BranchRef, to: BranchRef | null, worktree: string) => {
			const { overlay: open, urlWorktree, currentSessionId } = routeRef.current;
			if (urlWorktree !== worktree) return;
			if (
				open?.type !== "branch" ||
				open.ref !== from.ref ||
				open.remote !== from.remote
			) {
				return;
			}
			if (!to) {
				goToParent({ worktree, overlay: open });
				return;
			}
			navigate(
				overlayToNavigation(
					{ type: "branch", ...to },
					urlWorktree,
					currentSessionId,
					{ replace: true },
				),
			);
		},
		[navigate, goToParent],
	);

	const gitNavigation: GitNavigation = useMemo(
		() => ({
			onSelectSegment: handleSelectGitSegment,
			onSelectFile: handleSelectDiffFile,
			onCloseFile: handleCloseGitFile,
			onSelectCommit: handleSelectCommit,
			onSelectBranch: handleSelectBranch,
			onRepointBranch: handleRepointBranch,
		}),
		[
			handleSelectGitSegment,
			handleSelectDiffFile,
			handleCloseGitFile,
			handleSelectCommit,
			handleSelectBranch,
			handleRepointBranch,
		],
	);
	// One for the app rather than one per Git surface: at `expanded` the
	// Branches list is in the sidebar and a branch's detail in the main area,
	// and a merge handed off from either is the same one.
	const mergeHandoff = useBranchMergeHandoff();
	const scrollRestoration = useScrollRestorationScope();
	// Reported by the sidebar's Git tab, for the detail beside it.
	const [gitListShown, setGitListShown] = useState(false);

	/**
	 * Opens the review from the chat's review row, at the file the Changes
	 * list's `Review` would open (docs/agent-handoff-ui.md §2.5).
	 *
	 * The status is the one as it is at the press, not the one the row drew
	 * from: a cached answer that has not been invalidated is used as it is,
	 * and one that has — a `git.changed`, the refresh as a turn ends, a worktree
	 * switch landing — is waited for, so a file committed meanwhile, or another
	 * worktree's, is never opened. A tree clean by then, a read that fails, or a
	 * switch still in flight open the list instead, which is true in every case.
	 * A reader who has moved on while the read was out keeps the page they moved
	 * to, and one who has sent meanwhile keeps the chat: the row's gate closing
	 * is the press expiring.
	 *
	 * Pushed with no list behind it: leaving goes up to the list, in the
	 * review's place, and from there back to the chat.
	 */
	const getGitStatus = useWSStore((s) => s.actions.getStatus);
	const handleOpenReview = useCallback(async () => {
		const pressed = routeRef.current;
		let first: { path: string; staged: boolean } | null = null;
		if (!worktreeSwitchInFlight) {
			try {
				// A refresh already under way carries the readers' retries, and
				// fetchQuery would join it rather than start its own.
				await queryClient.cancelQueries({ queryKey: gitStatusQueryKey });
				const status = await queryClient.fetchQuery({
					queryKey: gitStatusQueryKey,
					queryFn: getGitStatus,
					staleTime: Number.POSITIVE_INFINITY,
					// A press waits on this read; a retry's backoff would leave it
					// doing nothing for seconds, where the list can say what failed.
					retry: false,
				});
				first = firstReviewTarget(
					collectChanges(status),
					useGitChangesViewStore.getState().view,
				);
			} catch {
				// The list says what the status read could not, in its own banner.
			}
		}
		const now = routeRef.current;
		if (
			!reviewRowCanShowRef.current ||
			now.overlay ||
			now.urlWorktree !== pressed.urlWorktree ||
			now.currentSessionId !== pressed.currentSessionId
		) {
			return;
		}
		navigate(
			overlayToNavigation(
				first
					? { type: "diff", path: first.path, staged: first.staged }
					: { type: "git", segment: "changes" },
				pressed.urlWorktree,
				pressed.currentSessionId,
			),
		);
	}, [navigate, queryClient, getGitStatus, worktreeSwitchInFlight]);

	const handleOpenSettings = useCallback(() => {
		navigate(
			overlayToNavigation({ type: "settings" }, urlWorktree, currentSessionId),
		);
	}, [navigate, urlWorktree, currentSessionId]);

	// The segment the screen is currently standing in, for the navigations that
	// continue a visit rather than start one. Read off the URL because that is
	// now the only place it lives (docs/project-ui.md §5).
	const workSegment =
		overlay?.type === "work-list" || overlay?.type === "work-detail"
			? overlay.segment
			: "current";

	// The Stories entry button. Always `Current`: the button is an entrance, and
	// an entrance that lands somewhere different depending on what the user last
	// tapped is an entrance nobody can predict.
	const handleOpenWorkList = useCallback(() => {
		setDrawerOpen(false);
		navigate(
			overlayToNavigation(
				{ type: "work-list", segment: "current" },
				urlWorktree,
				currentSessionId,
			),
		);
	}, [navigate, urlWorktree, currentSessionId]);

	// Pushed, so Back walks the segments (docs/project-ui.md §5); the segment
	// already on screen is no step.
	const handleSelectWorkSegment = useCallback(
		(segment: WorkSegment) => {
			if (overlay?.type === "work-list" && overlay.segment === segment) return;
			navigate(
				overlayToNavigation(
					{ type: "work-list", segment },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, overlay, urlWorktree, currentSessionId],
	);

	const handleOpenWorkDetail = useCallback(
		(workId: string) => {
			navigate(
				overlayToNavigation(
					{ type: "work-detail", workId, segment: workSegment },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, urlWorktree, currentSessionId, workSegment],
	);

	const handleOpenAgentRoleList = useCallback(() => {
		setDrawerOpen(false);
		navigate(
			overlayToNavigation(
				{ type: "agent-role-list" },
				urlWorktree,
				currentSessionId,
			),
		);
	}, [navigate, urlWorktree, currentSessionId]);

	const handleOpenAgentRoleDetail = useCallback(
		(roleId: string) => {
			navigate(
				overlayToNavigation(
					{ type: "agent-role-detail", roleId },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, urlWorktree, currentSessionId],
	);

	const handleOpenScheduleList = useCallback(() => {
		setDrawerOpen(false);
		navigate(
			overlayToNavigation(
				{ type: "schedule-list" },
				urlWorktree,
				currentSessionId,
			),
		);
	}, [navigate, urlWorktree, currentSessionId]);

	const handleOpenScheduleDetail = useCallback(
		(scheduleId: string) => {
			navigate(
				overlayToNavigation(
					{ type: "schedule-detail", scheduleId },
					urlWorktree,
					currentSessionId,
				),
			);
		},
		[navigate, urlWorktree, currentSessionId],
	);

	const handleNavigateToSession = useCallback(
		// Use the work's own worktree, not the current URL worktree: sessions are
		// worktree-scoped, so opening a work in another worktree must switch to it.
		//
		// Unless that worktree is gone. Its sessions are not — deleting a worktree
		// deliberately leaves them — so the conversation is opened where the user
		// already is and read from there, rather than the URL bouncing back to
		// main as a worktree that does not exist used to make it do.
		(sessionId: string, worktree: string) => {
			navigate(buildNavigation(sessionTarget(sessionId, worktree)));
		},
		[navigate, sessionTarget],
	);

	/**
	 * Opens another session of the transcript on screen — the parent a fork came
	 * from, or a fork just made. It stays in whatever view the screen is in: the
	 * other session lives in the same worktree as this one, viewed or not.
	 *
	 * Not `handleSelectSession`, which is the sidebar's: those rows are this
	 * worktree's own sessions and must open as ordinary, writable ones.
	 */
	const handleSelectChatSession = useCallback(
		(id: string) => {
			setDrawerOpen(false);
			navigate(
				buildNavigation({
					type: "session",
					worktree: urlWorktree,
					sessionId: id,
					...(sessionView ? { viewWorktree: sessionView.worktree } : {}),
				}),
			);
		},
		[navigate, urlWorktree, sessionView],
	);

	/** Leaves the viewed session for the real one, in the worktree that owns it. */
	const handleOpenSessionThere = useCallback(() => {
		if (!sessionView || !routeSessionId) return;
		navigate(
			buildNavigation({
				type: "session",
				worktree: sessionView.worktree,
				sessionId: routeSessionId,
			}),
		);
	}, [navigate, sessionView, routeSessionId]);

	// The server's own wording is the whole point here: "claude: executable file
	// not found in $PATH" and a dropped connection must not read the same.
	const createErrorMessage = createError?.message || "Unknown error";

	if (!isAuthenticated) {
		return (
			<PasswordInput
				onSubmit={handlePasswordSubmit}
				error={authError}
				retryAt={authRetryAt}
			/>
		);
	}

	const showShell =
		isScreenResolved ||
		(hasRenderedShell.current && inTransition && wsStatus === "connected");

	if (!showShell) {
		// "reconnecting" belongs here only because there is nothing to show yet
		// (the app was opened while the server was unreachable): retries now run for
		// as long as the tab is open, so without this the user would sit on
		// "Loading..." forever with no idea why. Once a session has rendered, the
		// shell stays mounted and a reconnect shows the banner below instead.
		if (wsStatus === "error" || wsStatus === "reconnecting") {
			return (
				<div
					className="flex min-h-dvh flex-col items-center justify-center gap-4 bg-th-bg-primary"
					role="alert"
				>
					<div className="text-th-text-muted">
						Can&apos;t reach the server &mdash; retrying&hellip;
					</div>
					<button
						type="button"
						onClick={() => window.location.reload()}
						className="rounded bg-th-accent px-4 py-2 text-sm text-th-accent-text hover:opacity-90"
					>
						Retry
					</button>
				</div>
			);
		}

		// Checked after the transport screen on purpose: a create that failed
		// because the socket dropped is a symptom, and "retrying..." is both the
		// truer explanation and the one that resolves itself.
		if (createError) {
			return (
				<div
					className="flex min-h-dvh flex-col items-center justify-center gap-4 bg-th-bg-primary px-6 text-center"
					role="alert"
				>
					<div className="text-th-text-muted">
						Couldn&apos;t start a new session
					</div>
					<div className="max-w-md break-words text-sm text-th-error">
						{createErrorMessage}
					</div>
					<button
						type="button"
						onClick={handleRetryCreateSession}
						className="rounded bg-th-accent px-4 py-2 text-sm text-th-accent-text hover:opacity-90"
					>
						Retry
					</button>
				</div>
			);
		}

		return (
			// biome-ignore lint/a11y/useSemanticElements: loading indicator is not a form output
			<div
				className="flex min-h-dvh items-center justify-center bg-th-bg-primary"
				role="status"
				aria-label="Loading"
			>
				<div className="text-th-text-muted">Loading...</div>
			</div>
		);
	}

	return (
		// Clips because it is exactly the viewport: a descendant that grew the
		// document would make the page itself the scroll container an inner
		// list's overscroll chains into
		// (docs/responsive-ui.md § Who owns the scroll boundary).
		<div className="flex h-dvh flex-col overflow-hidden">
			{/* `contents`, so the wrapper only carries `inert` and takes no part in
			    the layout; the same goes for the one around ChatPanel below. */}
			<div className="contents" inert={isDrawerUp}>
				{createError && (
					// Wraps rather than truncates: the reason is server text of any
					// length, and the narrow screens this app targets are exactly where
					// truncation would cut it off.
					<div
						className="flex flex-wrap items-center justify-center gap-3 bg-th-error/20 px-4 py-1 text-sm text-th-error"
						role="alert"
					>
						<span className="break-words">
							Couldn&apos;t start a new session: {createErrorMessage}
						</span>
						<button
							type="button"
							onClick={handleRetryCreateSession}
							className="inline-flex min-h-9 shrink-0 items-center rounded px-2 underline pointer-coarse:min-h-11 pointer-coarse:min-w-11 hover:opacity-80"
						>
							Retry
						</button>
						<button
							type="button"
							onClick={clearCreateError}
							className="inline-flex min-h-9 shrink-0 items-center rounded px-2 underline pointer-coarse:min-h-11 pointer-coarse:min-w-11 hover:opacity-80"
						>
							Dismiss
						</button>
					</div>
				)}
				<ReconnectBanner />
			</div>
			<ScrollRestorationContext value={scrollRestoration}>
				<BranchMergeHandoffContext value={mergeHandoff}>
					<div className="flex min-h-0 flex-1">
						<SessionSidebar
							isOpen={sidebarVisible}
							onClose={handleCloseSidebar}
							// The session on screen, whichever list it came from. A viewed
							// one has no row in this worktree's list and so is not
							// `currentSessionId` — but the filter has moved to the list it
							// does have a row in, and that row is the one to highlight.
							currentSessionId={sessionView ? routeSessionId : currentSessionId}
							onSelectSession={handleSelectSession}
							onCreateSession={handleCreateSession}
							onDeleteSession={handleDeleteSession}
							gitLayer={gitLayerOf(overlay)}
							gitNavigation={gitNavigation}
							onGitListShownChange={setGitListShown}
							reviewRowCanShow={reviewRowCanShow}
							onSelectFile={handleSelectFile}
							activeFilePath={activeFilePath}
							activeFileEdit={activeFileEdit}
							onRepointFile={handleRepointFile}
							onCloseFile={handleCloseFile}
							onOpenWorkList={handleOpenWorkList}
							onOpenScheduleList={handleOpenScheduleList}
							onOpenAgentRoleList={handleOpenAgentRoleList}
							isExpanded={isExpanded}
							isSwitchingWorktree={worktreeSwitchInFlight}
						/>
						<div className="contents" inert={isDrawerUp}>
							<ChatPanel
								view={sessionView}
								onOpenSessionThere={handleOpenSessionThere}
								sessionId={
									sessionView
										? (routeSessionId ?? "")
										: (currentSessionId ?? "")
								}
								sessionTitle={currentSession?.title ?? ""}
								isSessionResolved={isSessionResolved}
								onUpdateTitle={(title) => {
									if (currentSessionId) updateTitle(currentSessionId, title);
								}}
								// Only while the sidebar is off the screen, with one exception:
								// the drawer's opener has to stay mounted under it, since that is
								// where focus goes back when it closes.
								onOpenSidebar={
									isExpanded && !columnCollapsed ? undefined : handleOpenSidebar
								}
								sidebarKind={isExpanded ? "column" : "drawer"}
								sidebarToggleRef={sidebarToggleRef}
								onOpenSettings={handleOpenSettings}
								overlay={mainAreaOverlay(overlay, isExpanded)}
								onGoUp={handleGoUp}
								onNavigateToSession={handleNavigateToSession}
								onSelectSession={handleSelectChatSession}
								onOpenWorkDetail={handleOpenWorkDetail}
								onOpenFile={handleSelectFile}
								workSegment={workSegment}
								onSelectWorkSegment={handleSelectWorkSegment}
								onOpenAgentRoleDetail={handleOpenAgentRoleDetail}
								onOpenScheduleDetail={handleOpenScheduleDetail}
								onSelectGitSegment={handleSelectGitSegment}
								onSelectDiffFile={handleSelectDiffFile}
								onSelectCommit={handleSelectCommit}
								onSelectBranch={handleSelectBranch}
								onRepointBranch={handleRepointBranch}
								onCloseGitFile={handleCloseGitFile}
								gitListBeside={isExpanded && gitListShown}
								onOpenReview={handleOpenReview}
								onReviewRowCanShowChange={setReviewRowCanShow}
							/>
						</div>
					</div>
				</BranchMergeHandoffContext>
			</ScrollRestorationContext>
		</div>
	);
}

export default AppShell;
