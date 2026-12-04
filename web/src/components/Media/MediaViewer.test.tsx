import { LayerHistoryContext } from "@pockode/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterProvider,
} from "@tanstack/react-router";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { contentsQueryKey } from "../../hooks/useContents";
import { apiUrl } from "../../lib/api";
import { saveBlob, saveUrl } from "../../lib/fileDownload";
import { layerHistoryFor } from "../../lib/layerHistory";
import { wsActions } from "../../lib/wsStore";
import { MediaViewer } from "./MediaViewer";
import { loadStage } from "./stages";
import type {
	HtmlMediaItem,
	ImageMediaItem,
	MediaItem,
	StageComponent,
	VideoMediaItem,
} from "./types";

vi.mock("./stages", () => ({
	loadedStage: () => undefined,
	loadStage: vi.fn(),
}));

vi.mock("../../lib/fileDownload", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../lib/fileDownload")>()),
	saveBlob: vi.fn(),
	saveUrl: vi.fn(),
}));

const Stage: StageComponent = () => <p>stage</p>;

function stubServedProbe() {
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => new Response("x", { status: 206 })),
	);
}

const item: ImageMediaItem = {
	kind: "image",
	name: "diagram.svg",
	saveAs: "diagram-1.svg",
	mime: "image/svg+xml",
	size: 2048,
	source: {
		kind: "inline",
		src: `data:image/svg+xml,${encodeURIComponent("<svg>#fff</svg>")}`,
	},
};

const video: VideoMediaItem = {
	kind: "video",
	name: "recording.mov",
	saveAs: "recording.mov",
	mime: "video/quicktime",
	size: 500 * 1024 * 1024,
	origin: { kind: "file", path: "rec/recording.mov" },
	dimensions: { width: 1080, height: 1920 },
	duration: 42,
};

const page: HtmlMediaItem = {
	kind: "html",
	name: "index.html",
	saveAs: "index.html",
	mime: "text/html",
	size: 120,
	origin: { kind: "file", path: "site/index.html" },
};

/** Registers the URL Save downloads, as the HTML stage does once loaded. */
const PageStage: StageComponent = ({ saveUrlRef }) => {
	saveUrlRef.current = "/api/raw/dircap/index.html";
	return <p>stage</p>;
};

function setup(
	openInFiles?: (history: ReturnType<typeof createMemoryHistory>) => void,
	shown: MediaItem = item,
	queryClient = new QueryClient(),
) {
	const history = createMemoryHistory({ initialEntries: ["/chat"] });
	function Root() {
		const [open, setOpen] = useState(true);
		return open ? (
			<MediaViewer
				item={shown}
				openInFiles={openInFiles && (() => openInFiles(history))}
				onClose={() => setOpen(false)}
			/>
		) : (
			<p>closed</p>
		);
	}
	const router = createRouter({
		routeTree: createRootRoute({ component: Root }),
		history,
	});
	render(
		<QueryClientProvider client={queryClient}>
			<LayerHistoryContext value={layerHistoryFor(history)}>
				<RouterProvider router={router} />
			</LayerHistoryContext>
		</QueryClientProvider>,
	);
	return { history };
}

describe("MediaViewer", () => {
	beforeEach(() => {
		vi.mocked(loadStage).mockReset().mockResolvedValue(Stage);
		vi.mocked(saveBlob).mockReset();
		vi.mocked(saveUrl).mockReset();
	});

	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("closes on Escape", async () => {
		const user = userEvent.setup();
		setup();
		await screen.findByText("stage");

		await user.keyboard("{Escape}");
		expect(await screen.findByText("closed")).toBeInTheDocument();
	});

	it("offers Open in Files only when the host can open the file", async () => {
		setup();
		await screen.findByText("stage");
		expect(
			screen.queryByRole("button", { name: "Open in Files" }),
		).not.toBeInTheDocument();
	});

	it("closes on Back, leaving the page where it was", async () => {
		const { history } = setup();
		await screen.findByText("stage");
		await waitFor(() => expect(history.canGoBack()).toBe(true));

		act(() => history.back());
		expect(await screen.findByText("closed")).toBeInTheDocument();
		expect(history.location.pathname).toBe("/chat");
	});

	it("opens Files from the page's own entry, not over the viewer's", async () => {
		const user = userEvent.setup();
		const { history } = setup((h) => h.push("/files"));
		await screen.findByText("stage");
		await waitFor(() => expect(history.canGoBack()).toBe(true));

		await user.click(screen.getByRole("button", { name: "Open in Files" }));

		await waitFor(() => expect(history.location.pathname).toBe("/files"));
		expect(screen.getByText("closed")).toBeInTheDocument();
		act(() => history.back());
		expect(history.location.pathname).toBe("/chat");
		expect(history.canGoBack()).toBe(false);
	});

	it("saves the bytes under the item's file name", async () => {
		const user = userEvent.setup();
		setup();

		await user.click(await screen.findByRole("button", { name: "Save" }));

		expect(saveBlob).toHaveBeenCalledOnce();
		const [blob, name] = vi.mocked(saveBlob).mock.calls[0];
		expect(name).toBe("diagram-1.svg");
		expect(await blob.text()).toBe("<svg>#fff</svg>");
	});

	it("saves an image straight from the URL it was drawn from, never through a Blob", async () => {
		const user = userEvent.setup();
		stubServedProbe();
		setup(undefined, {
			...item,
			name: "shot.png",
			saveAs: "shot.png",
			mime: "image/png",
			source: {
				kind: "remote",
				origin: { kind: "file", path: "shot.png" },
				rawPath: "/api/raw/c1/shot.png?v=1",
			},
		});

		await user.click(await screen.findByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(saveUrl).toHaveBeenCalledWith(
				apiUrl("/api/raw/c1/shot.png?v=1"),
				"shot.png",
			),
		);
		expect(saveBlob).not.toHaveBeenCalled();
	});

	// The image on screen needs no request to stay there, so its capability can
	// die under it — a server restart — while the viewer's item still names it.
	it("renews a dead capability once before saving the image", async () => {
		const user = userEvent.setup();
		vi.stubGlobal(
			"fetch",
			vi.fn(async (url: string) =>
				url.includes("/dead/")
					? Response.json(
							{ error: "unknown capability", code: "capability_not_found" },
							{ status: 404 },
						)
					: new Response("x", { status: 206 }),
			),
		);
		// The description, read once when the image was shown and once more for
		// the renewal.
		let described = 0;
		const queryClient = new QueryClient();
		await queryClient.prefetchQuery({
			queryKey: contentsQueryKey("shot.png"),
			queryFn: async () => ({
				name: "shot.png",
				type: "file",
				path: "shot.png",
				size: 4,
				mime: "image/png",
				content: "",
				encoding: "http",
				raw_path: `/api/raw/${++described === 1 ? "dead" : "live"}/shot.png?v=1`,
			}),
		});
		setup(
			undefined,
			{
				...item,
				name: "shot.png",
				saveAs: "shot.png",
				mime: "image/png",
				source: {
					kind: "remote",
					origin: { kind: "file", path: "shot.png" },
					rawPath: "/api/raw/dead/shot.png?v=1",
				},
			},
			queryClient,
		);

		await user.click(await screen.findByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(saveUrl).toHaveBeenCalledWith(
				apiUrl("/api/raw/live/shot.png?v=1"),
				"shot.png",
			),
		);
		expect(saveUrl).toHaveBeenCalledOnce();
	});

	it("says why an image could not be saved", async () => {
		const user = userEvent.setup();
		vi.stubGlobal(
			"fetch",
			vi.fn(async () =>
				Response.json(
					{ error: "attachment not found", code: "not_found" },
					{ status: 404 },
				),
			),
		);
		setup(undefined, {
			...item,
			name: "shot.png",
			saveAs: "shot.png",
			mime: "image/png",
			source: {
				kind: "remote",
				origin: { kind: "file", path: "shot.png" },
				rawPath: "/api/raw/c1/shot.png?v=1",
			},
		});

		await user.click(await screen.findByRole("button", { name: "Save" }));

		expect(
			await screen.findByText(/Couldn't save shot.png: File not found/),
		).toBeInTheDocument();
		expect(saveUrl).not.toHaveBeenCalled();
	});

	it("loads the stage for a video, captioned with its length", async () => {
		setup(undefined, video);

		await screen.findByText("stage");
		expect(loadStage).toHaveBeenCalledWith("video");
		expect(
			screen.getByText("MOV · 1080×1920 · 0:42 · 500 MB"),
		).toBeInTheDocument();
	});

	it("saves a video straight from its capability, never through a Blob", async () => {
		const user = userEvent.setup();
		// The byte asked for before the browser is handed the URL.
		stubServedProbe();
		vi.spyOn(wsActions, "rawCapability").mockResolvedValue({
			path: "/api/raw/cap1/recording.mov",
			expiresAt: Date.now() + 60 * 60 * 1000,
			worktree: "",
		});
		setup(undefined, video);

		await user.click(await screen.findByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(saveUrl).toHaveBeenCalledWith(
				apiUrl("/api/raw/cap1/recording.mov"),
				"recording.mov",
			),
		);
		expect(saveBlob).not.toHaveBeenCalled();
	});

	it("saves on the capability the players hold while it still works, rather than renewing it under them", async () => {
		const user = userEvent.setup();
		// The byte asked for before the browser is handed the URL.
		stubServedProbe();
		// Inside the margin where a player would no longer start on it.
		const issue = vi.spyOn(wsActions, "rawCapability").mockResolvedValue({
			path: "/api/raw/cap1/recording.mov",
			expiresAt: Date.now() + 2 * 60 * 1000,
			worktree: "",
		});
		setup(undefined, video);
		const save = await screen.findByRole("button", { name: "Save" });

		await user.click(save);
		await waitFor(() => expect(saveUrl).toHaveBeenCalledOnce());
		await user.click(save);

		await waitFor(() => expect(saveUrl).toHaveBeenCalledTimes(2));
		expect(issue).toHaveBeenCalledOnce();
	});

	it("saves a page from the URL its stage loaded, once it is served", async () => {
		const user = userEvent.setup();
		stubServedProbe();
		vi.mocked(loadStage).mockResolvedValue(PageStage);
		setup(undefined, page);
		await screen.findByText("stage");

		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() =>
			expect(saveUrl).toHaveBeenCalledWith(
				"/api/raw/dircap/index.html",
				"index.html",
			),
		);
	});

	// Past the click the browser says nothing, and some save the error body
	// under the page's name.
	it("reports a page whose capability is refused instead of saving it", async () => {
		const user = userEvent.setup();
		vi.stubGlobal(
			"fetch",
			vi.fn(
				async () =>
					new Response(JSON.stringify({ error: "gone", code: "not_found" }), {
						status: 404,
					}),
			),
		);
		vi.mocked(loadStage).mockResolvedValue(PageStage);
		setup(undefined, page);
		await screen.findByText("stage");

		await user.click(screen.getByRole("button", { name: "Save" }));

		expect(
			await screen.findByText(
				"Couldn't save index.html: File not found — it may have been moved or deleted",
			),
		).toBeInTheDocument();
		expect(saveUrl).not.toHaveBeenCalled();
	});

	it("offers a retry when the stage fails to load", async () => {
		const user = userEvent.setup();
		vi.mocked(loadStage).mockRejectedValueOnce(
			new Error("Failed to fetch dynamically imported module"),
		);
		setup();

		expect(
			await screen.findByText("Couldn't load the image viewer"),
		).toBeInTheDocument();
		expect(
			screen.getByText("Failed to fetch dynamically imported module"),
		).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(await screen.findByText("stage")).toBeInTheDocument();
	});
});
