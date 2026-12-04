import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { apiUrl } from "../lib/api";
import { DEFAULT_RETRY_COUNT } from "../lib/queryClient";
import { isDeadCapability, probeRaw } from "../lib/rawProbe";
import {
	type ContentOrigin,
	type ContentsResponse,
	isFileContent,
} from "../types/contents";
import type { ImageSource } from "../utils/fileView";
import { attachmentQueryKey } from "./useAttachmentContent";
import { commitFileQueryKey } from "./useCommitFile";
import { contentsQueryKey } from "./useContents";

export type ImageStatus = "loading" | "loaded" | "failed";

/**
 * One image's load, for a component that draws it with
 * `<img key={attempt} src={src} onLoad={onLoad} onError={onError} />`.
 */
export interface ImageLoad {
	/** What the `<img>` loads; null until there is something to load. */
	src: string | null;
	/**
	 * The `<img>`'s key. It changes when the same `src` has to be loaded
	 * again: re-assigning a src that failed does not make the browser retry.
	 */
	attempt: number;
	/** Loading covers the retries and the renewal running after a failure. */
	status: ImageStatus;
	/**
	 * Why a failed image could not be read, worded for the user; null when it
	 * was read and the browser could not decode it.
	 */
	error: Error | null;
	onLoad: () => void;
	onError: () => void;
	/** Starts over after a failure, the renewal and the retries included. */
	retry: () => void;
}

interface State {
	/** The `src` the rest describes; anything else is a new image. */
	src: string | null;
	attempt: number;
	phase: "loading" | "loaded" | "probing" | "failed";
	error: Error | null;
	/** Automatic retries spent on this `src` since the last Retry. */
	retries: number;
	/**
	 * Whether the description has been asked again for a dead capability since
	 * an image last loaded.
	 */
	renewed: boolean;
}

function fresh(src: string | null, attempt = 0): State {
	return {
		src,
		attempt,
		phase: "loading",
		error: null,
		retries: 0,
		renewed: false,
	};
}

/** React Query's default backoff, so an image retries as a query does. */
function retryDelay(retries: number): number {
	return Math.min(1000 * 2 ** retries, 30_000);
}

/**
 * Loads an image the way a browser loads any image: an `<img>` on a URL, with
 * the browser's HTTP cache — not the app — keeping the bytes.
 *
 * A remote image is loaded straight from its capability URL (`rawPath`). The
 * URL carries the file's version, so an unchanged file keeps its URL across
 * reconnects and re-descriptions and is not read again while the browser holds
 * it, and an edited one is a new URL the browser has never seen.
 * The capability in it does change every couple of hours (the server hands
 * out a new one once the old is past half its life), which costs one more
 * read of an image described after that.
 *
 * An `<img>` cannot see why it failed, so a failed raw URL is probed for its
 * status, as a player's is (`useRawMediaSource`):
 * - served: the bytes are there and do not decode (`error` null);
 * - a capability the server no longer knows: the description is asked again,
 *   which carries a fresh `raw_path`, once;
 * - any other 4xx: refused the same way every time, so failed at once;
 * - 5xx, or no answer: tried again with backoff, then failed.
 *
 * `enabled` holds the load until the image is on screen (`useInView`): the
 * gate is what keeps a long page from opening a request per image at once.
 * It bounds the loads to what is on screen, not to a number — the browser's
 * own per-origin limits are all that stand between a screenful of uncached
 * images and the relay tunnel's stream cap
 * (docs/websocket-rpc-design.md#compression).
 */
export function useImage(
	source: ImageSource | null,
	enabled = true,
): ImageLoad {
	const queryClient = useQueryClient();
	const raw = source?.kind === "remote" ? source : null;
	// The description as it stands now, not as the caller took it: a caller
	// holding a snapshot — the media viewer's item — would otherwise keep an
	// edited file's old version, or a capability a renewal has replaced.
	const rawPath =
		useDescribedRawPath(queryClient, raw?.origin ?? null) ?? raw?.rawPath;

	const src =
		!enabled || !source
			? null
			: source.kind === "remote"
				? apiUrl(rawPath ?? source.rawPath)
				: source.kind === "inline"
					? source.src
					: source.url;

	const [state, setState] = useState<State>(() => fresh(src));
	// A new image is judged afresh. Adjusted during render rather than in an
	// effect: an effect runs after the browser already has the new src, so a
	// fast decode could fire onLoad first and have the reset overwrite it.
	// A src that changes while a renewal is under way — probing, or renewed and
	// not yet loaded — is, as a rule, the renewal's answer: it counts as
	// renewed, so a server that keeps handing out capabilities it does not know
	// ends in a failure rather than a loop.
	let current = state;
	if (state.src !== src) {
		current = {
			...fresh(src, state.attempt + 1),
			renewed: state.renewed || state.phase === "probing",
		};
		setState(current);
	}

	const origin = raw?.origin;
	const originKey = JSON.stringify(origin ?? null);
	const { phase, renewed, retries } = current;
	// biome-ignore lint/correctness/useExhaustiveDependencies: `originKey` is the identity of `origin`, which is rebuilt every render
	useEffect(() => {
		if (phase !== "probing" || !src || !origin) return;
		const controller = new AbortController();
		const { signal } = controller;
		const settle = (update: (state: State) => State) =>
			setState((state) => (state.src === src ? update(state) : state));
		const failed = (error: Error | null) =>
			settle((state) => ({ ...state, phase: "failed", error }));
		const again = (change: Partial<State>) =>
			settle((state) => ({
				...state,
				...change,
				phase: "loading",
				attempt: state.attempt + 1,
			}));

		void (async () => {
			const probe = await probeRaw(src, signal);
			if (signal.aborted) return;
			if (probe.ok) return failed(null);
			if (isDeadCapability(probe)) {
				if (renewed) return failed(probe.error);
				// A fresh `raw_path` reaches `src` through the description cache and
				// starts over on its own; the same one back is loaded once more.
				await renewRawPath(queryClient, origin);
				if (signal.aborted) return;
				again({ renewed: true });
				return;
			}
			if (probe.status !== undefined && probe.status < 500) {
				return failed(probe.error);
			}
			if (retries >= DEFAULT_RETRY_COUNT) return failed(probe.error);
			await new Promise((resolve) => {
				const timer = setTimeout(resolve, retryDelay(retries));
				signal.addEventListener("abort", () => clearTimeout(timer));
			});
			if (!signal.aborted) again({ retries: retries + 1 });
		})();
		return () => controller.abort();
	}, [phase, src, originKey, renewed, retries, queryClient]);

	return {
		src,
		attempt: current.attempt,
		status: current.phase === "probing" ? "loading" : current.phase,
		error: current.error,
		// A load proves the capability good: one that dies later is renewed again.
		onLoad: () =>
			setState((state) =>
				state.src === src
					? { ...state, phase: "loaded", renewed: false }
					: state,
			),
		onError: () =>
			setState((state) =>
				state.src === src
					? { ...state, phase: raw ? "probing" : "failed", error: null }
					: state,
			),
		retry: () => setState((state) => fresh(state.src, state.attempt + 1)),
	};
}

/**
 * Asks again for the description `origin`'s image came from, whose answer
 * carries a capability the server knows, and returns its `raw_path` — null
 * when the description could not be read again or is no longer cached. Every
 * reader of that description sees the new path at once.
 */
export async function renewRawPath(
	queryClient: QueryClient,
	origin: ContentOrigin,
): Promise<string | null> {
	const keys = descriptionKeys(origin);
	try {
		await Promise.all(
			keys.map((queryKey) =>
				queryClient.invalidateQueries(
					{ queryKey, exact: true, refetchType: "all" },
					// Several images of one file renewing together share one read,
					// rather than each cancelling the one before — whose image would
					// then take the dead URL back as its renewal's answer.
					{ throwOnError: true, cancelRefetch: false },
				),
			),
		);
	} catch {
		return null;
	}
	return cachedRawPath(queryClient, origin);
}

/**
 * The `raw_path` of `origin`'s description as cached now, kept current as the
 * description is read again; null when none is cached or it carries none.
 */
function useDescribedRawPath(
	queryClient: QueryClient,
	origin: ContentOrigin | null,
): string | null {
	const subscribe = useCallback(
		(onChange: () => void) => queryClient.getQueryCache().subscribe(onChange),
		[queryClient],
	);
	return useSyncExternalStore(subscribe, () =>
		origin ? cachedRawPath(queryClient, origin) : null,
	);
}

function cachedRawPath(
	queryClient: QueryClient,
	origin: ContentOrigin,
): string | null {
	for (const queryKey of descriptionKeys(origin)) {
		const data = queryClient.getQueryData<ContentsResponse>(queryKey);
		if (data && isFileContent(data) && data.raw_path) return data.raw_path;
	}
	return null;
}

/** The query keys `origin`'s description may be cached under. */
function descriptionKeys(origin: ContentOrigin): (readonly unknown[])[] {
	return origin.kind === "file"
		? [contentsQueryKey(origin.path)]
		: origin.kind === "commit"
			? [commitFileQueryKey(origin.hash, origin.path)]
			: // Described either through the bound worktree or, for a transcript
				// read from outside, through its own: whichever is cached.
				[
					attachmentQueryKey(origin),
					attachmentQueryKey(origin, origin.worktree),
				];
}
