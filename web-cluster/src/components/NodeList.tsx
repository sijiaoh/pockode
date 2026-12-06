import {
	type ConnectPanelLan,
	restartRefusedReason,
	Spinner,
} from "@pockode/shared";
import { useCallback, useEffect, useRef, useState } from "react";
import {
	installedOf,
	useFreshRead,
	useInstalledVersion,
} from "../hooks/useInstalledVersion";
import { useLanAddressesSubscription } from "../hooks/useLanAddressesSubscription";
import { isOlderNode, nodeVersionKind, olderNodeKey } from "../lib/version";
import { useWSStore } from "../lib/wsStore";
import type { NodeStatus, NodeWithStatus } from "../types/node";
import { PRIMARY_BUTTON } from "./buttons";
import { CloudLink } from "./CloudLink";
import { ClusterVersion } from "./ClusterVersion";
import { Connect } from "./Connect";
import { NodeCard, type RestartResult } from "./NodeCard";
import { NodeForm } from "./NodeForm";
import { ReconnectBanner } from "./ReconnectBanner";
import { RestartOlderNodeSheet } from "./RestartOlderNodeSheet";
import {
	BATCH_THRESHOLD,
	RestartOutdatedSheet,
	RestartOutdatedStrip,
} from "./RestartOutdated";

/** Exported so the polling tests advance by the interval rather than by a
 * number that has to be kept in step with this one. */
export const POLL_INTERVAL_MS = 5000;

/**
 * The list is sections, not a filter.
 *
 * A filter hides nodes behind a control and leaves a dead end whenever it
 * matches nothing; a section is always complete and always scannable. The order
 * is what the user should deal with first, which is also why the counts live on
 * the headers — the summary chips they replace announced a stale node and then
 * left it to be hunted for in a flat list.
 */
// A restarting node stays in Running at its place: a restart is upkeep, does
// not move `last_used_at`, and a batch must not shuffle the list it runs on.
const SECTIONS: {
	status: NodeStatus;
	includes: NodeStatus[];
	title: string;
	dot: string;
}[] = [
	{
		status: "stale",
		includes: ["stale"],
		title: "Needs attention",
		dot: "bg-th-warning",
	},
	{
		status: "running",
		includes: ["running", "restarting"],
		title: "Running",
		dot: "bg-th-success",
	},
	{
		status: "stopped",
		includes: ["stopped"],
		title: "Stopped",
		dot: "bg-th-text-muted",
	},
];

/**
 * What a failed clean-up says, named once because two call sites raise it: a
 * card's own Clean up and the section header's Clean up all. Two spellings of
 * one failure is the kind of drift the user sees and nothing else does.
 */
const CLEANUP_FAILED = "Could not clean up this node";
/** Likewise a card's Restart and Restart all outdated. */
const RESTART_FAILED = "Could not restart this node";

/**
 * Where a failed `node.restart` goes, per docs/restart-ui.md's refusal table:
 * `done` is success (another device asked first), `older` turns the node into
 * an older one, `card` is an error on its card (it stopped since the list was
 * drawn), and `sheet` keeps the confirmation open with the message.
 */
function restartFailure(err: unknown): "done" | "older" | "card" | "sheet" {
	switch (restartRefusedReason(err)) {
		case "already_restarting":
			return "done";
		case "older_node":
			return "older";
		case "not_running":
			return "card";
		default:
			return "sheet";
	}
}

/** A restart's error is dismissed for that restart, not for the node. */
function restartErrorKey(node: NodeWithStatus) {
	return `${node.id} ${node.status.restart_requested_at ?? ""}`;
}

/**
 * Most recently used first, within a section.
 *
 * Alphabetical order gave the top of the list to whoever was named `api`,
 * however long ago it was last touched, and buried the one node the user
 * actually works in — expensive on a phone, where the list is read a card at a
 * time. Name breaks the tie, because the order the backend happens to list them
 * in is nothing the reader knows.
 */
function byRecentlyUsed(a: NodeWithStatus, b: NodeWithStatus) {
	const diff = Date.parse(b.last_used_at) - Date.parse(a.last_used_at);
	return diff !== 0 ? diff : a.name.localeCompare(b.name);
}

function getErrorMessage(err: unknown, fallback: string) {
	return err instanceof Error ? err.message : fallback;
}

function nodeActionError(failure: string, err: unknown) {
	return `${failure}: ${getErrorMessage(err, "Unknown error")}`;
}

export function NodeList() {
	const { status, actions, version, restartRequestedAt } = useWSStore();
	const [nodes, setNodes] = useState<NodeWithStatus[]>([]);
	const [loading, setLoading] = useState(true);
	const [loadError, setLoadError] = useState<string | null>(null);
	// Keyed by node: an error about one node belongs in that node's card, not at
	// the top of a list the user may have scrolled away from. Nothing here
	// expires on a timer — this is the one notice class reporting something the
	// user has to act on, so it stays until they dismiss it or until the next
	// action on the same node succeeds.
	const [nodeErrors, setNodeErrors] = useState<Record<string, string>>({});
	const [formOpen, setFormOpen] = useState(false);
	const [editingNode, setEditingNode] = useState<NodeWithStatus | null>(null);
	const [cleaningAll, setCleaningAll] = useState(false);
	const installedState = useInstalledVersion();
	// The page's one read of the machine's addresses, for every card here and
	// for the Connect sheet, which so opens with it already read. Not in a dev
	// build: Vite serves this page on localhost alone, and the cluster's port
	// serves the embedded build, not this one
	// (docs/connect-ui.md#development-mode).
	const isDev = import.meta.env.DEV;
	const lanSubscription = useLanAddressesSubscription(!isDev);
	const lan: ConnectPanelLan = isDev ? { kind: "dev" } : lanSubscription.read;
	// Starts whose `node.restart` was refused as `older_node`, by
	// `olderNodeKey`: the page's memory, ending with the process it was about.
	const [knownOlder, setKnownOlder] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const [dismissedRestartErrors, setDismissedRestartErrors] = useState<
		ReadonlySet<string>
	>(() => new Set());
	const [olderSheet, setOlderSheet] = useState<{
		id: string;
		name: string;
	} | null>(null);
	const [batchOpen, setBatchOpen] = useState(false);
	const [restartingAll, setRestartingAll] = useState(false);
	// The nodes the last batch put an error on, for the strip's "couldn't
	// restart" — counted while their cards still say why, not past that.
	const [batchFailed, setBatchFailed] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const batchFresh = useFreshRead(installedState);
	const [hidden, setHidden] = useState(() => document.hidden);
	const pollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
	const lastFetchRef = useRef(0);

	const fetchNodes = useCallback(async () => {
		if (status !== "connected") return;

		// Replies can arrive out of order — the cluster answers concurrently —
		// and a poll sent before an action must not draw the node as it was.
		const id = ++lastFetchRef.current;
		try {
			const result = await actions.listNodes();
			if (id !== lastFetchRef.current) return;
			setNodes(result);
			setLoadError(null);
		} catch (err) {
			if (id !== lastFetchRef.current) return;
			// A fetch the dropped socket took down with it is the reconnect's to
			// report, and the banner does; the list the user was reading stays up,
			// and the fetch reconnecting sets off replaces it.
			if (useWSStore.getState().status !== "connected") return;
			setLoadError(err instanceof Error ? err.message : "Failed to load nodes");
		} finally {
			setLoading(false);
		}
	}, [status, actions]);

	useEffect(() => {
		if (status === "connected") {
			fetchNodes();
		}
	}, [status, fetchNodes]);

	// Nobody is reading a background tab, and this poll asks the host to stat
	// every registered project directory. Left running, a phone with the panel
	// open in a tab it has forgotten about does that every five seconds for as
	// long as the tab lives. Coming back is where the catch-up fetch belongs:
	// the list on screen is as old as the time away.
	useEffect(() => {
		const onVisibilityChange = () => {
			setHidden(document.hidden);
			if (!document.hidden) fetchNodes();
		};
		document.addEventListener("visibilitychange", onVisibilityChange);
		return () =>
			document.removeEventListener("visibilitychange", onVisibilityChange);
	}, [fetchNodes]);

	useEffect(() => {
		if (status !== "connected" || loading || hidden) return;

		let isMounted = true;

		const poll = () => {
			pollTimerRef.current = setTimeout(async () => {
				if (!isMounted) return;
				await fetchNodes();
				if (isMounted) {
					poll();
				}
			}, POLL_INTERVAL_MS);
		};
		poll();

		return () => {
			isMounted = false;
			if (pollTimerRef.current) {
				clearTimeout(pollTimerRef.current);
				pollTimerRef.current = null;
			}
		};
	}, [status, loading, hidden, fetchNodes]);

	const setNodeError = useCallback((id: string, message: string) => {
		setNodeErrors((prev) => ({ ...prev, [id]: message }));
	}, []);

	const clearNodeError = useCallback((id: string) => {
		setNodeErrors((prev) => {
			if (!(id in prev)) return prev;
			const { [id]: _, ...rest } = prev;
			return rest;
		});
	}, []);

	const handleAdd = () => {
		setEditingNode(null);
		setFormOpen(true);
	};

	const handleEdit = (node: NodeWithStatus) => {
		setEditingNode(node);
		setFormOpen(true);
	};

	const handleDelete = async (
		id: string,
		options?: { stopFirst?: boolean },
	) => {
		try {
			// The backend's delete does not stop the server; the card offers to do
			// it first so a running node is not left as an unreachable orphan.
			if (options?.stopFirst) {
				await actions.stopNode({ id });
			}
			await actions.deleteNode(id);
			setNodes((prev) => prev.filter((n) => n.id !== id));
			clearNodeError(id);
		} catch (err) {
			// Refreshed for the same reason the other actions are: "Stop and delete"
			// can get past its stop and fail on the delete, leaving a card that
			// still says Running — and offers an Open leading to a server that was
			// just stopped — above an error about deleting.
			await fetchNodes();
			setNodeError(id, getErrorMessage(err, "Failed to delete node"));
		}
	};

	const handleSubmit = async (
		path: string,
		name?: string,
		createMissingDir?: boolean,
	) => {
		if (editingNode) {
			await actions.updateNode({
				id: editingNode.id,
				path,
				name,
				create_missing_dir: createMissingDir,
			});
		} else {
			await actions.createNode({
				path,
				name,
				create_missing_dir: createMissingDir,
			});
		}
		await fetchNodes();
	};

	// Start, Stop and Clean up are one shape: run it, refresh, and put whatever
	// went wrong on that node's card. The refresh happens on the failure path
	// too — a failed action may still have changed the node (a stop that cannot
	// find its process has already removed the leftover; a refused cleanup means
	// the card calling itself stale is wrong), and the card is where the user is
	// looking.
	const runNodeAction = useCallback(
		async (id: string, failure: string, action: () => Promise<unknown>) => {
			try {
				await action();
				await fetchNodes();
				clearNodeError(id);
				return true;
			} catch (err) {
				await fetchNodes();
				setNodeError(id, nodeActionError(failure, err));
				return false;
			}
		},
		[fetchNodes, clearNodeError, setNodeError],
	);

	const handleStart = async (id: string, password: string) =>
		runNodeAction(id, "Could not start this node", () =>
			actions.startNode({ id, password }),
		);

	// Resolves to whether it stopped, for the older node's stop-and-start;
	// the card's own Stop has nothing to do with the outcome.
	const handleStop = async (id: string) =>
		runNodeAction(id, "Could not stop this node", () =>
			actions.stopNode({ id }),
		);

	const handleLoginTicket = (id: string) => actions.loginTicket({ id });

	const handleCleanup = async (id: string) => {
		await runNodeAction(id, CLEANUP_FAILED, () => actions.cleanupNode({ id }));
	};

	// Leftovers arrive in batches — one reboot orphans every node on the machine
	// — which is what makes this the one batch action worth having. Run as a
	// single round with one refresh at the end rather than as N `runNodeAction`
	// calls, which would re-list the whole cluster once per node; a node that
	// refuses still gets its own error on its own card.
	const handleCleanupAll = async (ids: string[]) => {
		setCleaningAll(true);
		try {
			const results = await Promise.allSettled(
				ids.map((id) => actions.cleanupNode({ id })),
			);
			for (const [index, result] of results.entries()) {
				const id = ids[index];
				if (result.status === "fulfilled") {
					clearNodeError(id);
				} else {
					setNodeError(id, nodeActionError(CLEANUP_FAILED, result.reason));
				}
			}
			await fetchNodes();
		} finally {
			setCleaningAll(false);
		}
	};

	const rememberOlder = (node: NodeWithStatus) =>
		setKnownOlder((prev) => new Set(prev).add(olderNodeKey(node)));

	const handleRestartOlder = (node: NodeWithStatus) =>
		setOlderSheet({ id: node.id, name: node.name });

	const handleRestart = async (
		node: NodeWithStatus,
	): Promise<RestartResult> => {
		try {
			await actions.restartNode({ id: node.id });
			await fetchNodes();
			clearNodeError(node.id);
			return { kind: "closed" };
		} catch (err) {
			const failure = restartFailure(err);
			await fetchNodes();
			switch (failure) {
				case "done":
					clearNodeError(node.id);
					return { kind: "closed" };
				case "older":
					rememberOlder(node);
					return { kind: "older" };
				case "card":
					setNodeError(node.id, nodeActionError(RESTART_FAILED, err));
					return { kind: "closed" };
				case "sheet":
					return {
						kind: "refused",
						message: getErrorMessage(err, "Unknown error"),
					};
			}
		}
	};

	// The shape of Clean up all: in parallel, settled together, one fetch at
	// the end, and each refusal on its own card — the nodes are independent,
	// and a half-done batch that does not say which half is worse.
	const handleRestartAll = async (targets: NodeWithStatus[]) => {
		setRestartingAll(true);
		setBatchFailed(new Set());
		try {
			const results = await Promise.allSettled(
				targets.map((node) => actions.restartNode({ id: node.id })),
			);
			const failed = new Set<string>();
			for (const [index, result] of results.entries()) {
				const node = targets[index];
				const failure =
					result.status === "fulfilled"
						? "done"
						: restartFailure(result.reason);
				if (failure === "done") {
					clearNodeError(node.id);
				} else if (failure === "older") {
					rememberOlder(node);
				} else if (result.status === "rejected") {
					failed.add(node.id);
					setNodeError(node.id, nodeActionError(RESTART_FAILED, result.reason));
				}
			}
			setBatchFailed(failed);
			await fetchNodes();
		} finally {
			setRestartingAll(false);
			setBatchOpen(false);
		}
	};

	const installed = installedOf(installedState);
	const askableOutdated = nodes
		.filter(
			(node) => nodeVersionKind(node, installed, knownOlder) === "outdated",
		)
		.sort(byRecentlyUsed);
	const olderOutdated = nodes
		.filter((node) => nodeVersionKind(node, installed, knownOlder) === "older")
		.sort(byRecentlyUsed);
	// Over all nodes, not only the outdated: a `not_running` refusal is a node
	// that has since stopped, and its card says why all the same.
	const batchFailedCount = nodes.filter(
		(node) => batchFailed.has(node.id) && node.id in nodeErrors,
	).length;

	// Nothing left to restart — the others restarted from another device, or
	// the re-read found them current — leaves no question to ask. Not when the
	// re-read could not compare at all: the sheet says so instead of vanishing.
	const nothingToRestart =
		installed?.version !== undefined && askableOutdated.length === 0;
	useEffect(() => {
		if (batchOpen && !restartingAll && nothingToRestart) setBatchOpen(false);
	}, [batchOpen, restartingAll, nothingToRestart]);

	const openBatch = () => {
		batchFresh.begin();
		setBatchOpen(true);
	};

	// A restart error comes from the cluster and outlives this page's errors;
	// Dismiss hides it here for that restart, and the cluster clears it on the
	// next action that succeeds.
	const cardError = (node: NodeWithStatus) =>
		nodeErrors[node.id] ??
		(node.status.restart_error !== undefined &&
		!dismissedRestartErrors.has(restartErrorKey(node))
			? node.status.restart_error
			: undefined);

	const dismissCardError = (id: string) => {
		const node = nodes.find((n) => n.id === id);
		if (id in nodeErrors || node === undefined) {
			clearNodeError(id);
			return;
		}
		setDismissedRestartErrors((prev) =>
			new Set(prev).add(restartErrorKey(node)),
		);
	};

	if (loading && status === "connected") {
		return (
			<div className="flex flex-1 items-center justify-center">
				<Spinner size="h-8 w-8" />
			</div>
		);
	}

	return (
		<div className="flex flex-1 flex-col">
			<header className="flex min-h-14 shrink-0 items-center justify-between gap-2 border-b border-th-border px-4 py-2">
				{/* Never broken inside: the root's overflow-wrap: anywhere would
				    otherwise let a short header split "Cluster" or
				    "Reconnecting..." mid-word. */}
				<div className="shrink-0 whitespace-nowrap">
					<h1 className="text-lg font-semibold text-th-text-primary">
						Cluster
					</h1>
					{/* Always rendered, including the reconnect wording the banner
					    below also carries. Showing it only while connected would make
					    the header's own height depend on the connection, and it would
					    move at the very moment the banner is already moving the list
					    under it. */}
					{/* "Restarting..." from the accepted reply on, not only once the
					    socket drops: the cluster is going down, whatever this socket
					    has noticed yet. */}
					<p
						className={`text-xs ${
							restartRequestedAt !== null || status === "reconnecting"
								? "text-th-warning"
								: "text-th-success"
						}`}
					>
						{restartRequestedAt !== null
							? "Restarting..."
							: status === "reconnecting"
								? "Reconnecting..."
								: "Connected"}
					</p>
				</div>
				{/* Tighter below sm, where every control is a fixed 44px box (the
				    version button drops its text there): the boxes are their own
				    spacing, and at 320px that leaves room for "Reconnecting...". */}
				<div className="flex items-center gap-0.5 sm:gap-2">
					<Connect lan={lan} onRetryLan={lanSubscription.retry} />
					<CloudLink />
					{version && (
						<ClusterVersion running={version} installedState={installedState} />
					)}
					<button
						type="button"
						onClick={handleAdd}
						className={`${PRIMARY_BUTTON} min-w-[44px]`}
						aria-label="Add node"
					>
						<svg
							className="h-4 w-4"
							fill="none"
							stroke="currentColor"
							viewBox="0 0 24 24"
						>
							<path
								strokeLinecap="round"
								strokeLinejoin="round"
								strokeWidth={2}
								d="M12 4v16m8-8H4"
							/>
						</svg>
						<span className="hidden sm:inline">Add node</span>
					</button>
				</div>
			</header>

			<ReconnectBanner />

			{/* No vertical padding on the scroller: a sticky header pins to its
			    padding edge, so a top inset would leave a strip above a pinned
			    header that the cards scrolling under it show through. */}
			<div className="flex-1 overflow-y-auto px-4">
				{/* Cards are read one at a time, so they stop widening long before the
				    window does; past the expanded tier the spare width becomes a
				    second column instead. */}
				<div className="mx-auto max-w-3xl py-4">
					{/* In the body, not in place of the page: the header's sheets — a
					    cloud link waiting for approval, say — outlive one failed poll. */}
					{loadError ? (
						<div className="flex flex-col items-center justify-center gap-4 py-16 text-center">
							<div className="text-th-error">{loadError}</div>
							<button
								type="button"
								onClick={fetchNodes}
								className={PRIMARY_BUTTON}
							>
								Retry
							</button>
						</div>
					) : nodes.length === 0 ? (
						<div className="flex flex-col items-center justify-center py-16 text-center">
							<div className="flex h-16 w-16 items-center justify-center rounded-full bg-th-bg-tertiary text-th-text-muted">
								<svg
									className="h-8 w-8"
									fill="none"
									stroke="currentColor"
									viewBox="0 0 24 24"
								>
									<path
										strokeLinecap="round"
										strokeLinejoin="round"
										strokeWidth={1.5}
										d="M3 7v10a2 2 0 002 2h14a2 2 0 002-2V9a2 2 0 00-2-2h-6l-2-2H5a2 2 0 00-2 2z"
									/>
								</svg>
							</div>
							<h2 className="mt-4 text-lg font-medium text-th-text-primary">
								No nodes
							</h2>
							<p className="mt-1 text-sm text-th-text-secondary">
								Add a project directory to run Pockode from this cluster.
							</p>
							<button
								type="button"
								onClick={handleAdd}
								className={`${PRIMARY_BUTTON} mt-6`}
							>
								<svg
									className="h-4 w-4"
									fill="none"
									stroke="currentColor"
									viewBox="0 0 24 24"
								>
									<path
										strokeLinecap="round"
										strokeLinejoin="round"
										strokeWidth={2}
										d="M12 4v16m8-8H4"
									/>
								</svg>
								Add node
							</button>
						</div>
					) : (
						<>
							{/* Kept while a batch's refusals are on their cards, even
							    under the threshold: it is where the note saying so is. */}
							{installed?.version !== undefined &&
								(askableOutdated.length + olderOutdated.length >=
									BATCH_THRESHOLD ||
									batchFailedCount > 0) && (
									<RestartOutdatedStrip
										installed={installed.version}
										askable={askableOutdated}
										older={olderOutdated}
										failedCount={batchFailedCount}
										onOpen={openBatch}
									/>
								)}
							{SECTIONS.map(
								({ status: sectionStatus, includes, title, dot }) => {
									const sectionNodes = nodes
										.filter((node) => includes.includes(node.status.status))
										.sort(byRecentlyUsed);
									// An empty section is not a fact worth a row of its own.
									if (sectionNodes.length === 0) return null;

									return (
										<section key={sectionStatus} className="mb-2">
											<div className="sticky top-0 z-10 -mx-4 flex items-center gap-2 bg-th-bg-primary px-4 py-2">
												<span
													className={`size-2 shrink-0 rounded-full ${dot}`}
													aria-hidden="true"
												/>
												<h2 className="text-sm font-medium text-th-text-primary">
													{title}
												</h2>
												<span className="text-sm text-th-text-muted">
													{sectionNodes.length}
												</span>
												{sectionStatus === "stale" &&
													sectionNodes.length > 1 && (
														<button
															type="button"
															onClick={() =>
																handleCleanupAll(
																	sectionNodes.map((node) => node.id),
																)
															}
															disabled={cleaningAll}
															className="touch-target ml-auto text-sm text-th-accent underline underline-offset-2 disabled:opacity-50 hover:opacity-80"
														>
															{cleaningAll ? "Cleaning up..." : "Clean up all"}
														</button>
													)}
											</div>

											<div className="grid gap-3 lg:grid-cols-2">
												{sectionNodes.map((node) => (
													<NodeCard
														key={node.id}
														node={node}
														error={cardError(node)}
														onDismissError={dismissCardError}
														onEdit={handleEdit}
														onDelete={handleDelete}
														onStart={handleStart}
														onStop={handleStop}
														onCleanup={handleCleanup}
														installedState={installedState}
														versionKind={nodeVersionKind(
															node,
															installed,
															knownOlder,
														)}
														older={isOlderNode(node, knownOlder)}
														onRestart={handleRestart}
														onRestartOlder={handleRestartOlder}
														onLoginTicket={handleLoginTicket}
														lan={lan}
													/>
												))}
											</div>
										</section>
									);
								},
							)}
						</>
					)}
				</div>
			</div>

			{/* Held here rather than in a card: both outlive the cards they act
			    on moving between sections, or dropping out of the strip's count. */}
			{olderSheet && (
				<RestartOlderNodeSheet
					key={olderSheet.id}
					nodeId={olderSheet.id}
					nodeName={olderSheet.name}
					status={nodes.find((n) => n.id === olderSheet.id)?.status.status}
					error={nodeErrors[olderSheet.id]}
					onStop={handleStop}
					onStart={handleStart}
					onClose={() => setOlderSheet(null)}
				/>
			)}

			{batchOpen && (
				<RestartOutdatedSheet
					installed={installed?.version ?? null}
					askable={askableOutdated}
					older={olderOutdated}
					reading={batchFresh.reading}
					loading={restartingAll}
					onConfirm={() => void handleRestartAll(askableOutdated)}
					onClose={() => {
						if (!restartingAll) setBatchOpen(false);
					}}
				/>
			)}

			<NodeForm
				isOpen={formOpen}
				onClose={() => setFormOpen(false)}
				onSubmit={handleSubmit}
				editingNode={editingNode}
			/>
		</div>
	);
}
