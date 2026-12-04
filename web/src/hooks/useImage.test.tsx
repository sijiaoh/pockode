import {
	QueryClient,
	QueryClientProvider,
	useQuery,
} from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_RETRY_COUNT } from "../lib/queryClient";
import type { FileContent } from "../types/contents";
import type { ImageSource } from "../utils/fileView";
import { contentsQueryKey } from "./useContents";
import { useImage } from "./useImage";

function raw(rawPath: string): ImageSource {
	return {
		kind: "remote",
		origin: { kind: "file", path: "shot.png" },
		rawPath,
	};
}

function renderImage(source: ImageSource, enabled = true) {
	const queryClient = new QueryClient();
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
	);
	return renderHook(({ source, enabled }) => useImage(source, enabled), {
		wrapper,
		initialProps: { source, enabled },
	});
}

/** `fetch` answering every probe with `status`. */
function answerProbes(status: number) {
	const fetchMock = vi.fn(
		async () =>
			new Response(JSON.stringify({ error: "boom" }), {
				status,
				headers: { "Content-Type": "application/json" },
			}),
	);
	vi.stubGlobal("fetch", fetchMock);
	return fetchMock;
}

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe("useImage", () => {
	it("loads nothing until enabled", () => {
		const { result, rerender } = renderImage(raw("/api/raw/c/shot.png"), false);
		expect(result.current.src).toBeNull();

		rerender({ source: raw("/api/raw/c/shot.png"), enabled: true });
		expect(result.current.src).toMatch(/\/api\/raw\/c\/shot\.png$/);
	});

	it("keeps a loaded image as it is when the description is read again unchanged", () => {
		const { result, rerender } = renderImage(raw("/api/raw/c/shot.png?v=1"));
		act(() => result.current.onLoad());
		const { src, attempt } = result.current;

		rerender({ source: raw("/api/raw/c/shot.png?v=1"), enabled: true });

		expect(result.current).toMatchObject({ src, attempt, status: "loaded" });
	});

	it("loads an edited file afresh from its new URL", () => {
		const { result, rerender } = renderImage(raw("/api/raw/c/shot.png?v=1"));
		act(() => result.current.onLoad());

		rerender({ source: raw("/api/raw/c/shot.png?v=2"), enabled: true });

		expect(result.current.src).toMatch(/\?v=2$/);
		expect(result.current.status).toBe("loading");
	});

	it("tries a server fault again on its own, then says why it failed", async () => {
		vi.useFakeTimers();
		const fetchMock = answerProbes(503);
		const { result } = renderImage(raw("/api/raw/c/shot.png"));

		for (let retry = 0; retry < DEFAULT_RETRY_COUNT; retry++) {
			const { attempt } = result.current;
			act(() => result.current.onError());
			await act(() => vi.runAllTimersAsync());
			expect(result.current.status).toBe("loading");
			expect(result.current.attempt).toBe(attempt + 1);
		}
		act(() => result.current.onError());
		await act(() => vi.runAllTimersAsync());

		expect(result.current.status).toBe("failed");
		expect(result.current.error).toBeInstanceOf(Error);
		expect(fetchMock).toHaveBeenCalledTimes(DEFAULT_RETRY_COUNT + 1);

		act(() => result.current.retry());
		expect(result.current.status).toBe("loading");
	});

	it("fails a refused read at once, without trying it again", async () => {
		const fetchMock = answerProbes(403);
		const { result } = renderImage(raw("/api/raw/c/shot.png"));

		act(() => result.current.onError());

		await waitFor(() => expect(result.current.status).toBe("failed"));
		expect(result.current.error).toBeInstanceOf(Error);
		expect(fetchMock).toHaveBeenCalledOnce();
	});

	it("takes bytes that were served and did not draw as undecodable", async () => {
		answerProbes(200);
		const { result } = renderImage(raw("/api/raw/c/shot.png"));

		act(() => result.current.onError());

		await waitFor(() => expect(result.current.status).toBe("failed"));
		expect(result.current.error).toBeNull();
	});

	it("renews a forgotten capability once, not again for the URL that renewal gave", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(
				async () =>
					new Response(JSON.stringify({ code: "capability_not_found" }), {
						status: 404,
					}),
			),
		);
		let described = 0;
		const queryClient = new QueryClient();
		const wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(
			() => {
				const { data } = useQuery({
					queryKey: contentsQueryKey("shot.png"),
					queryFn: async () => `/api/raw/dead${++described}/shot.png`,
				});
				return useImage(data ? raw(data) : null);
			},
			{ wrapper },
		);
		await waitFor(() => expect(result.current.src).toMatch(/dead1/));

		act(() => result.current.onError());
		await waitFor(() => expect(result.current.src).toMatch(/dead2/));
		act(() => result.current.onError());

		await waitFor(() => expect(result.current.status).toBe("failed"));
		expect(described).toBe(2);
	});

	// The media viewer holds the item it was opened with, so the renewed
	// description never reaches it through its props.
	it("loads the renewed URL for a caller holding a snapshot of the description", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(
				async () =>
					new Response(JSON.stringify({ code: "capability_not_found" }), {
						status: 404,
					}),
			),
		);
		let described = 0;
		const queryClient = new QueryClient();
		const wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const snapshot = raw("/api/raw/dead/shot.png");
		const { result } = renderHook(
			() => {
				useQuery({
					queryKey: contentsQueryKey("shot.png"),
					queryFn: async (): Promise<FileContent> => ({
						name: "shot.png",
						type: "file",
						path: "shot.png",
						size: 4,
						mime: "image/png",
						content: "",
						encoding: "http",
						raw_path: `/api/raw/cap${++described}/shot.png`,
					}),
				});
				return useImage(snapshot);
			},
			{ wrapper },
		);
		await waitFor(() => expect(described).toBe(1));

		act(() => result.current.onError());

		await waitFor(() => expect(result.current.src).toMatch(/\/cap2\//));
		expect(result.current.status).toBe("loading");
		act(() => result.current.onLoad());
		expect(result.current.status).toBe("loaded");
	});

	// A viewer opened from a Markdown image or the chat strip holds the item
	// it was opened with; the file rewritten under it is read again only
	// through the description.
	it("follows a rewritten file for a caller holding a snapshot of the description", () => {
		const queryClient = new QueryClient();
		const wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const fileAt = (version: string): FileContent => ({
			name: "shot.png",
			type: "file",
			path: "shot.png",
			size: 4,
			mime: "image/png",
			content: "",
			encoding: "http",
			version,
			raw_path: `/api/raw/cap/shot.png?v=${version}`,
		});
		queryClient.setQueryData(contentsQueryKey("shot.png"), fileAt("1"));
		const snapshot = raw("/api/raw/cap/shot.png?v=1");
		const { result } = renderHook(() => useImage(snapshot), { wrapper });
		act(() => result.current.onLoad());
		expect(result.current.status).toBe("loaded");

		act(() =>
			queryClient.setQueryData(contentsQueryKey("shot.png"), fileAt("2")),
		);

		expect(result.current.src).toMatch(/\?v=2$/);
		expect(result.current.status).toBe("loading");
	});

	it("fails when renewal gives back the same forgotten capability", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(
				async () =>
					new Response(JSON.stringify({ code: "capability_not_found" }), {
						status: 404,
					}),
			),
		);
		const { result } = renderImage(raw("/api/raw/dead/shot.png"));
		const { attempt } = result.current;

		act(() => result.current.onError());
		await waitFor(() => expect(result.current.attempt).toBe(attempt + 1));
		expect(result.current.status).toBe("loading");
		act(() => result.current.onError());

		await waitFor(() => expect(result.current.status).toBe("failed"));
	});

	it("takes a failed image from anywhere else as undecodable, asking nothing", () => {
		const fetchMock = answerProbes(200);
		const { result } = renderImage({
			kind: "external",
			url: "https://example.com/a.png",
		});

		act(() => result.current.onError());

		expect(result.current).toMatchObject({ status: "failed", error: null });
		expect(fetchMock).not.toHaveBeenCalled();
	});
});
