/**
 * Centralized route path definitions.
 * Single source of truth for all route paths to avoid duplication.
 */

// Base paths (used for main routes and as child paths under worktree layout)
const BASE = {
	index: "/",
	session: "/s/$sessionId",
	staged: "/staged/$",
	unstaged: "/unstaged/$",
	files: "/files/$",
	git: "/git",
	branch: "/branch/$",
	commit: "/commit/$",
	commitDiff: "/commit/$hash/diff/$",
	commitFile: "/commit/$hash/file/$",
	settings: "/settings",
	works: "/works",
	workDetail: "/works/$workId",
	agentRoles: "/agent-roles",
	agentRoleDetail: "/agent-roles/$roleId",
	schedules: "/schedules",
	scheduleDetail: "/schedules/$scheduleId",
	shell: "/shell/$shellId",
} as const;

const WT_PREFIX = "/w/$worktree";

// Main worktree routes (full paths)
export const ROUTES = BASE;

// Worktree layout child routes (relative paths for TanStack Router)
export const WT_CHILD_ROUTES = BASE;

// Worktree-prefixed routes (full paths for navigation/matching)
export const WT_ROUTES = {
	layout: WT_PREFIX,
	index: `${WT_PREFIX}/`,
	session: `${WT_PREFIX}${BASE.session}`,
	staged: `${WT_PREFIX}${BASE.staged}`,
	unstaged: `${WT_PREFIX}${BASE.unstaged}`,
	files: `${WT_PREFIX}${BASE.files}`,
	git: `${WT_PREFIX}${BASE.git}`,
	branch: `${WT_PREFIX}${BASE.branch}`,
	commit: `${WT_PREFIX}${BASE.commit}`,
	commitDiff: `${WT_PREFIX}${BASE.commitDiff}`,
	commitFile: `${WT_PREFIX}${BASE.commitFile}`,
	settings: `${WT_PREFIX}${BASE.settings}`,
	works: `${WT_PREFIX}${BASE.works}`,
	workDetail: `${WT_PREFIX}${BASE.workDetail}`,
	agentRoles: `${WT_PREFIX}${BASE.agentRoles}`,
	agentRoleDetail: `${WT_PREFIX}${BASE.agentRoleDetail}`,
	schedules: `${WT_PREFIX}${BASE.schedules}`,
	scheduleDetail: `${WT_PREFIX}${BASE.scheduleDetail}`,
	shell: `${WT_PREFIX}${BASE.shell}`,
} as const;

/**
 * The start page of the worktree `pathname` is under, read off the path
 * alone: for where nothing else can be trusted, as after a crash.
 */
export function startPathOf(pathname: string): string {
	const [, prefix, worktree] = pathname.split("/");
	return prefix === WT_PREFIX.split("/")[1] && worktree
		? WT_ROUTES.index.replace("$worktree", worktree)
		: ROUTES.index;
}

/** A route of the app, whichever worktree it is under. */
export type RouteKey = keyof typeof BASE;

const routeKeyById = new Map<string, RouteKey>(
	(Object.keys(BASE) as RouteKey[]).flatMap((key) => [
		[ROUTES[key], key],
		[WT_ROUTES[key], key],
	]),
);

/** The route a matched route ID is, under the main worktree or another. */
export function routeKeyOf(routeId: string): RouteKey | undefined {
	return routeKeyById.get(routeId);
}

function routePattern(route: string): RegExp {
	const body = route
		.split("/")
		.map((segment) => {
			if (segment === "$") return ".*";
			if (segment.startsWith("$")) return "[^/]+";
			return segment.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
		})
		.join("/");
	// The router ignores a trailing slash, so `/works/` is `/works`.
	return new RegExp(`^${body.replace(/\/$/, "")}/?$`);
}

const routePatterns = [
	...Object.values(ROUTES),
	...Object.values(WT_ROUTES),
].map(routePattern);

/**
 * Whether `pathname` (as a URL carries it, still encoded) is a page of the
 * app rather than something else the server answers — `/api/…`, `/ws`, a raw
 * capability — that only a page load can reach.
 */
export function isAppPath(pathname: string): boolean {
	return routePatterns.some((pattern) => pattern.test(pathname));
}
