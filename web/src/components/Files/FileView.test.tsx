import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { contentsQueryKey } from "../../hooks/useContents";
import { apiUrl } from "../../lib/api";
import {
	diffSettingsActions,
	useDiffSettingsStore,
} from "../../lib/diffSettingsStore";
import { overlayToNavigation } from "../../lib/navigation";
import { useWorktreeStore } from "../../lib/worktreeStore";
import {
	reportEverythingInView,
	stubImageFetch,
} from "../../test/imageFixtures";
import { pageLoaded } from "../../test/pageFrame";
import type { Entry, FileContent } from "../../types/contents";
import { HIGHLIGHT_LIMIT } from "../../utils/fileView";
import FileView from "./FileView";

const layout = vi.hoisted(() => ({ expanded: false }));

vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	useIsExpanded: () => layout.expanded,
}));

const getFile = vi.fn();
const saveRawFile = vi.fn();
const renameFile = vi.fn();
const deleteFile = vi.fn();
const navigate = vi.fn();
// What the router's location says; a case moves it to stand for the reader
// having navigated away.
const routerState = { location: { href: "/files/src/app.ts" } };

// Only the hand-over to the browser is replaced; the players' capabilities
// are the real ones.
vi.mock("../../hooks/useRawMediaSource", async (importOriginal) => ({
	...(await importOriginal<typeof import("../../hooks/useRawMediaSource")>()),
	saveRawFile: (...args: unknown[]) => saveRawFile(...args),
}));

const rawCapability = vi.fn();

vi.mock("../../lib/wsStore", () => {
	// Built on each read: the factory is hoisted above the mocks it closes over.
	const state = () => ({
		status: "connected",
		actions: { getFile, deleteFile, renameFile },
	});
	return {
		useWSStore: Object.assign(
			(selector: (state: unknown) => unknown) => selector(state()),
			{ getState: state },
		),
		wsActions: {
			rawCapability: (...args: unknown[]) => rawCapability(...args),
		},
		isRPCTimeout: () => false,
	};
});

vi.mock("@tanstack/react-router", () => ({
	useNavigate: () => navigate,
	useRouter: () => ({ state: routerState }),
}));

const watch = vi.hoisted(() => ({
	error: null as Error | null,
	enabled: [] as (boolean | undefined)[],
}));
vi.mock("../../hooks/useFSWatch", () => ({
	useFSWatch: ({ enabled }: { enabled?: boolean }) => {
		watch.enabled.push(enabled);
		return { error: watch.error, retry: () => {} };
	},
}));

vi.mock("../../hooks/useRouteState", () => ({
	useCurrentWorktree: () => "",
	useRouteState: () => ({ sessionId: null }),
}));

// Shiki loads real grammars and tokenizes on the main thread; the viewer's own
// branching is what these cases are about.
vi.mock("../../lib/shikiUtils", () => ({
	CodeHighlighter: ({
		children,
		lineNumbers,
		wrap,
	}: {
		children: string;
		lineNumbers?: boolean;
		wrap?: boolean;
	}) => (
		<pre data-numbered={lineNumbers || undefined} data-wrap={wrap || undefined}>
			{children}
		</pre>
	),
	getLanguageFromPath: () => undefined,
	isMarkdownFile: (path: string) => path.endsWith(".md"),
}));

// Stands in for an image's viewer, whose Open in Files hands back this path.
vi.mock("../ui/MarkdownContent", () => ({
	MarkdownContent: ({ onOpenFile }: { onOpenFile?: (path: string) => void }) =>
		onOpenFile && (
			<button type="button" onClick={() => onOpenFile("docs/a.png")}>
				Image · Open in Files
			</button>
		),
}));

function fileContent(overrides: Partial<FileContent>): FileContent {
	return {
		name: "app.ts",
		type: "file",
		path: "src/app.ts",
		size: 5,
		mime: "text/plain; charset=utf-8",
		content: "hello",
		encoding: "text",
		...overrides,
	};
}

/**
 * `siblings` is what the file's own folder holds, which is what the rename
 * sheet checks a new name against. A file reached from search or a chat link
 * has no listing cached for that folder, so the sheet fetches one.
 */
async function renderFileView(
	file: FileContent,
	siblings: Entry[] = [],
	view: { source?: boolean; line?: number; keyboardUp?: boolean } = {},
) {
	getFile.mockImplementation(async (path: string) =>
		path === file.path
			? { type: "file", file }
			: { type: "directory", entries: siblings },
	);

	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
	);

	const result = render(
		<FileView path={file.path} {...view} onBack={vi.fn()} />,
		{ wrapper },
	);
	// Every case needs the fetch to have landed before it can assert anything,
	// and the default 1s outruns a query round trip on a loaded machine.
	await screen.findByRole("button", { name: /^Edit/ }, { timeout: 10_000 });
	return { ...result, queryClient };
}

function editButton() {
	return screen.getByRole("button", { name: /^Edit/ });
}

function downloadButton() {
	return screen.getByRole("button", { name: "Download" });
}

describe("FileView", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	beforeEach(() => {
		layout.expanded = false;
		localStorage.clear();
		useDiffSettingsStore.setState({ codeWrap: false });
		getFile.mockReset();
		saveRawFile.mockReset();
		saveRawFile.mockResolvedValue(undefined);
		renameFile.mockReset();
		renameFile.mockResolvedValue(undefined);
		navigate.mockReset();
		routerState.location.href = "/files/src/app.ts";
	});

	it("shows text content and allows editing", async () => {
		await renderFileView(fileContent({ content: "const a = 1;" }));

		expect(screen.getByText("const a = 1;")).toBeInTheDocument();
		expect(editButton()).toBeEnabled();
	});

	it("numbers the lines of text", async () => {
		await renderFileView(fileContent({ content: "const a = 1;" }));
		expect(screen.getByText("const a = 1;")).toHaveAttribute("data-numbered");
	});

	it("reads a raster image over HTTP from the server's MIME type, and blocks editing", async () => {
		reportEverythingInView();
		const fetchMock = stubImageFetch();
		await renderFileView(
			fileContent({
				path: "logo.avif",
				mime: "image/avif",
				encoding: "http",
				content: "",
				size: 4,
				raw_path: "/api/raw/c1/logo.avif?v=1",
			}),
		);

		// The browser loads it from the URL the description came with.
		expect(
			await screen.findByRole("img", { name: "logo.avif" }),
		).toHaveAttribute("src", apiUrl("/api/raw/c1/logo.avif?v=1"));
		expect(fetchMock).not.toHaveBeenCalled();
		expect(editButton()).toBeDisabled();
	});

	it("says why an image could not be read, and loads it again on Retry", async () => {
		const user = userEvent.setup();
		reportEverythingInView();
		const fetchMock = stubImageFetch();
		// What the probe of the failed URL hears.
		fetchMock.mockResolvedValueOnce(
			new Response(JSON.stringify({ error: "gone", code: "not_found" }), {
				status: 404,
			}),
		);
		await renderFileView(
			fileContent({
				path: "logo.png",
				mime: "image/png",
				encoding: "http",
				content: "",
				size: 4,
				raw_path: "/api/raw/c1/logo.png?v=1",
			}),
		);
		fireEvent.error(await screen.findByRole("img", { name: "logo.png" }));

		expect(await screen.findByText("Couldn't load image")).toBeInTheDocument();
		expect(screen.getByText(/File not found/)).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(
			await screen.findByRole("img", { name: "logo.png" }),
		).toHaveAttribute("src", apiUrl("/api/raw/c1/logo.png?v=1"));
	});

	it("renders SVG as an image while keeping its source editable", async () => {
		await renderFileView(
			fileContent({
				path: "icon.svg",
				mime: "image/svg+xml",
				encoding: "text",
				content: "<svg/>",
				size: 6,
			}),
		);

		// Shown from its source: SVG is never read into a same-origin object URL.
		expect(screen.getByRole("img", { name: "icon.svg" })).toHaveAttribute(
			"src",
			"data:image/svg+xml,%3Csvg%2F%3E",
		);
		expect(editButton()).toBeEnabled();
	});

	it("describes a binary file instead of previewing it", async () => {
		await renderFileView(
			fileContent({
				path: "app.zip",
				mime: "application/zip",
				encoding: "none",
				omitted: "binary",
				content: "",
				size: 4096,
			}),
		);

		expect(screen.getByText("Binary file")).toBeInTheDocument();
		expect(screen.getByText("application/zip")).toBeInTheDocument();
		expect(screen.getByText("4 KB")).toBeInTheDocument();
		expect(editButton()).toBeDisabled();
		// The other half of `FileBody`'s `readOnly`: the sentence belongs here,
		// where there is a disabled button for it to explain.
		expect(
			screen.getByText("Editing is disabled for binary files."),
		).toBeInTheDocument();
		// The regression this replaces: no way to delete what you cannot preview.
		expect(screen.getByRole("button", { name: "Delete" })).toBeEnabled();
	});

	it("names the server's limit on an oversized file, and keeps Delete", async () => {
		await renderFileView(
			fileContent({
				path: "dump.log",
				mime: "text/plain; charset=utf-8",
				encoding: "none",
				omitted: "too_large",
				content: "",
				size: 5_000_000,
				limit: 2 << 20,
			}),
		);

		expect(
			screen.getByText("File is too large to preview"),
		).toBeInTheDocument();
		expect(
			screen.getByText(/Files over 2 MB aren't loaded/),
		).toBeInTheDocument();
		expect(editButton()).toBeDisabled();
		expect(
			screen.getByText("Editing is disabled for files this large."),
		).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Delete" })).toBeEnabled();
	});

	it("marks an empty file as empty but still editable", async () => {
		await renderFileView(fileContent({ content: "", size: 0 }));

		expect(screen.getByText("Empty file")).toBeInTheDocument();
		expect(editButton()).toBeEnabled();
	});

	describe("HTML page", () => {
		const page = (overrides: Partial<FileContent> = {}) =>
			fileContent({
				name: "index.html",
				path: "site/index.html",
				mime: "text/html; charset=utf-8",
				content: "<h1>Hi</h1>",
				size: 11,
				...overrides,
			});

		beforeEach(() => {
			reportEverythingInView();
			let issued = 0;
			rawCapability.mockReset();
			rawCapability.mockImplementation(async () => ({
				path: `/api/raw/cap${++issued}/`,
				expiresAt: Date.now() + 60 * 60 * 1000,
				worktree: "",
			}));
			vi.stubGlobal(
				"fetch",
				vi.fn(async () => new Response("x", { status: 206 })),
			);
		});

		function frame() {
			return screen.findByTitle<HTMLIFrameElement>("index.html");
		}

		it("opens rendered, with its source a toggle away and still editable", async () => {
			await renderFileView(page());

			const element = await frame();
			expect(element.tagName).toBe("IFRAME");
			expect(element).toHaveAttribute("sandbox");
			expect(screen.queryByText("<h1>Hi</h1>")).not.toBeInTheDocument();
			expect(editButton()).toBeEnabled();

			await userEvent.click(
				screen.getByRole("button", { name: "Show source" }),
			);
			// Replaced: how the file is drawn is not a place for Back to return to.
			expect(navigate).toHaveBeenCalledWith(
				overlayToNavigation(
					{ type: "file", path: "site/index.html", source: true },
					"",
					null,
					{ replace: true },
				),
			);
		});

		it("shows its source where the URL asks, still editable", async () => {
			await renderFileView(page(), [], { source: true });

			expect(screen.getByText("<h1>Hi</h1>")).toHaveAttribute("data-numbered");
			expect(screen.queryByTitle("index.html")).not.toBeInTheDocument();
			expect(editButton()).toBeEnabled();
			expect(screen.getByRole("button", { name: "Show page" })).toHaveAttribute(
				"aria-pressed",
				"true",
			);
		});

		it("leaves the line behind on the way back to the page", async () => {
			await renderFileView(page(), [], { line: 3 });
			expect(screen.getByText("<h1>Hi</h1>")).toBeInTheDocument();

			await userEvent.click(screen.getByRole("button", { name: "Show page" }));
			expect(navigate).toHaveBeenCalledWith(
				overlayToNavigation(
					{ type: "file", path: "site/index.html" },
					"",
					null,
					{ replace: true },
				),
			);
		});

		it("offers wrapping on its source only, beside the source toggle", async () => {
			const { unmount } = await renderFileView(page());
			await frame();
			expect(screen.queryByRole("button", { name: "Wrap lines" })).toBeNull();
			unmount();

			await renderFileView(page(), [], { source: true });
			const labels = screen
				.getAllByRole("button")
				.map((button) => button.getAttribute("aria-label"))
				.filter((label): label is string =>
					["Show page", "Wrap lines"].includes(label ?? ""),
				);
			expect(labels).toEqual(["Show page", "Wrap lines"]);
		});

		it("renders a page too large to send, with editing disabled", async () => {
			await renderFileView(
				page({
					encoding: "none",
					omitted: "too_large",
					content: "",
					size: 5 * 1024 * 1024,
					limit: 2 * 1024 * 1024,
				}),
			);

			await frame();
			expect(editButton()).toBeDisabled();
		});

		it("says a page too large to send has no source to show", async () => {
			await renderFileView(
				page({
					encoding: "none",
					omitted: "too_large",
					content: "",
					size: 5 * 1024 * 1024,
					limit: 2 * 1024 * 1024,
				}),
				[],
				{ source: true },
			);

			expect(
				screen.getByText("File is too large to preview"),
			).toBeInTheDocument();
		});

		it("reloads the page when it is rewritten, not when it is only fetched again", async () => {
			const { queryClient } = await renderFileView(page());
			const element = await frame();
			// Each load the app starts is checked once it lands, and a load from
			// anything else is not: the probe count says which this was.
			const probes = vi.mocked(fetch);
			pageLoaded(element);
			await waitFor(() => expect(probes).toHaveBeenCalledTimes(1));

			await act(() =>
				queryClient.invalidateQueries({
					queryKey: contentsQueryKey(page().path),
				}),
			);
			expect(getFile).toHaveBeenCalledTimes(2);
			pageLoaded(element);
			await act(async () => {});
			expect(probes).toHaveBeenCalledTimes(1);

			getFile.mockImplementation(async () => ({
				type: "file",
				file: page({ content: "<h1>Bye</h1>", size: 12 }),
			}));
			await act(() =>
				queryClient.invalidateQueries({
					queryKey: contentsQueryKey(page().path),
				}),
			);
			// Until the reload has its capability, a load is the old one's.
			await waitFor(() => {
				pageLoaded(element);
				expect(probes).toHaveBeenCalledTimes(2);
			});
			expect(await frame()).toBe(element);
		});
	});

	it("warns that a large text file is shown unhighlighted", async () => {
		await renderFileView(
			fileContent({ content: "big", size: HIGHLIGHT_LIMIT + 1 }),
		);

		expect(
			screen.getByText("Large file — showing plain text only."),
		).toBeInTheDocument();
		expect(screen.getByText("big")).toBeInTheDocument();
		expect(editButton()).toBeEnabled();
	});

	describe("line wrapping", () => {
		function wrapToggle() {
			return screen.queryByRole("button", { name: /wrap lines$/i });
		}

		it("wraps numbered code by the reader's setting, from the bar", async () => {
			await renderFileView(fileContent({ content: "const a = 1;" }));
			expect(screen.getByText("const a = 1;")).not.toHaveAttribute("data-wrap");

			await userEvent.click(screen.getByRole("button", { name: "Wrap lines" }));

			expect(screen.getByText("const a = 1;")).toHaveAttribute("data-wrap");
			expect(
				screen.getByRole("button", { name: "Don't wrap lines" }),
			).toHaveAttribute("aria-pressed", "true");
		});

		it("is offered on Markdown's source, not on its rendering", async () => {
			const markdown = fileContent({
				name: "guide.md",
				path: "docs/guide.md",
				content: "# Guide",
			});
			const { unmount } = await renderFileView(markdown);
			expect(wrapToggle()).toBeNull();
			unmount();

			await renderFileView(markdown, [], { source: true });
			expect(wrapToggle()).not.toBeNull();
		});

		it("is absent past the highlight limit, where the banner says so if wrap is on", async () => {
			diffSettingsActions.setCodeWrap(true);
			await renderFileView(
				fileContent({ content: "big", size: HIGHLIGHT_LIMIT + 1 }),
			);

			expect(wrapToggle()).toBeNull();
			expect(screen.getByText("big")).not.toHaveAttribute("data-wrap");
			expect(
				screen.getByText(
					"Large file — showing plain text without line wrapping.",
				),
			).toBeInTheDocument();
		});
	});

	describe("Markdown", () => {
		const guide = (overrides: Partial<FileContent> = {}) =>
			fileContent({
				name: "guide.md",
				path: "docs/guide.md",
				content: "# Guide",
				...overrides,
			});

		it("opens rendered, with its source a toggle away", async () => {
			await renderFileView(guide());
			expect(
				screen.getByRole("button", { name: "Image · Open in Files" }),
			).toBeInTheDocument();
			expect(screen.queryByText("# Guide")).not.toBeInTheDocument();

			await userEvent.click(
				screen.getByRole("button", { name: "Show source" }),
			);
			expect(navigate).toHaveBeenCalledWith(
				overlayToNavigation(
					{ type: "file", path: "docs/guide.md", source: true },
					"",
					null,
					{ replace: true },
				),
			);
		});

		it("shows its numbered source where the URL asks, or names a line", async () => {
			for (const view of [{ source: true }, { line: 1 }]) {
				const { unmount } = await renderFileView(guide(), [], view);
				expect(screen.getByText("# Guide")).toHaveAttribute("data-numbered");
				expect(
					screen.getByRole("button", { name: "Show rendered" }),
				).toHaveAttribute("aria-pressed", "true");
				unmount();
			}
		});

		it("offers no toggle where the file is too large to render anyway", async () => {
			await renderFileView(guide({ size: HIGHLIGHT_LIMIT + 1 }));
			expect(screen.getByText("# Guide")).toBeInTheDocument();
			expect(
				screen.queryByRole("button", { name: /Show (source|rendered)/ }),
			).not.toBeInTheDocument();
		});
	});

	// The line is where the reader was sent; anything that moves them off it
	// must not write it into the next URL (docs/file.md#where-the-viewer-opens).
	describe("leaving the line", () => {
		it("does not carry it into the editor", async () => {
			const user = userEvent.setup();
			await renderFileView(fileContent({}), [], { line: 1 });

			await user.click(editButton());
			expect(navigate).toHaveBeenCalledWith(
				overlayToNavigation(
					{ type: "file", path: "src/app.ts", edit: true },
					"",
					null,
				),
			);
		});

		it("does not carry it to a renamed file, but keeps the source", async () => {
			const user = userEvent.setup();
			await renderFileView(
				fileContent({ name: "guide.md", path: "docs/guide.md" }),
				[],
				{ line: 1 },
			);

			await user.click(screen.getByRole("button", { name: "Rename" }));
			const sheet = screen.getByRole("dialog", { name: "Rename file" });
			await user.clear(screen.getByLabelText("Name"));
			await user.type(screen.getByLabelText("Name"), "intro.md");
			await user.click(within(sheet).getByRole("button", { name: "Rename" }));

			await waitFor(() =>
				expect(navigate).toHaveBeenCalledWith(
					overlayToNavigation(
						{ type: "file", path: "docs/intro.md", source: true },
						"",
						null,
						{ replace: true },
					),
				),
			);
		});
	});

	describe("download", () => {
		it("saves the file the view is showing", async () => {
			const user = userEvent.setup();
			await renderFileView(fileContent({}));

			await user.click(downloadButton());

			expect(saveRawFile).toHaveBeenCalledWith(
				expect.anything(),
				{ kind: "file", path: "src/app.ts" },
				"app.ts",
				expect.any(AbortSignal),
			);
		});

		it("offers the download from the card that stands in for a binary file", async () => {
			const user = userEvent.setup();
			await renderFileView(
				fileContent({
					path: "app.zip",
					mime: "application/zip",
					encoding: "none",
					omitted: "binary",
					content: "",
					size: 4096,
				}),
			);

			// The file the viewer cannot render is the one most likely to be wanted
			// elsewhere, so the card carries the action too. The bottom bar's button
			// is an icon, so the labelled one is the card's.
			await user.click(screen.getByText("Download"));

			expect(saveRawFile).toHaveBeenCalledWith(
				expect.anything(),
				{ kind: "file", path: "app.zip" },
				"app.zip",
				expect.any(AbortSignal),
			);
		});

		it("reports a failed download in the action banner", async () => {
			const user = userEvent.setup();
			saveRawFile.mockRejectedValue(new Error("File not found"));
			await renderFileView(fileContent({}));

			await user.click(downloadButton());

			expect(
				await screen.findByText("Download failed: File not found"),
			).toBeInTheDocument();
		});

		it("cancels a running download on the next click, without reporting it", async () => {
			const user = userEvent.setup();
			let abortSignal: AbortSignal | undefined;
			saveRawFile.mockImplementation(
				(
					_client: unknown,
					_origin: unknown,
					_name: string,
					signal: AbortSignal,
				) => {
					abortSignal = signal;
					return new Promise((_resolve, reject) => {
						signal.addEventListener("abort", () => {
							const aborted = new Error("The operation was aborted.");
							aborted.name = "AbortError";
							reject(aborted);
						});
					});
				},
			);
			await renderFileView(fileContent({}));

			await user.click(downloadButton());
			const cancel = await screen.findByRole("button", {
				name: "Cancel download",
			});
			await user.click(cancel);

			expect(abortSignal?.aborted).toBe(true);
			await waitFor(() => expect(downloadButton()).toBeInTheDocument());
			expect(screen.queryByText(/Download failed/)).not.toBeInTheDocument();
		});

		it("does not carry one file's failure over to the next", async () => {
			const user = userEvent.setup();
			saveRawFile.mockRejectedValue(new Error("File not found"));
			const { rerender } = await renderFileView(fileContent({}));
			await user.click(downloadButton());
			await screen.findByText("Download failed: File not found");

			// The view is reused across paths, so a banner about the file that was
			// open would otherwise sit above the one that is.
			getFile.mockResolvedValue({
				type: "file",
				file: fileContent({ path: "other.ts", content: "the next file" }),
			});
			rerender(<FileView path="other.ts" onBack={vi.fn()} />);

			// Waiting for the new content matters: while the query is in flight the
			// viewer renders a spinner instead of its children, which would hide a
			// surviving banner and make this pass either way.
			expect(await screen.findByText("the next file")).toBeInTheDocument();
			expect(screen.queryByText(/Download failed/)).not.toBeInTheDocument();
		});
	});

	// docs/file-actions-ui.md: how the file is read at the top, what to do with
	// it where the width and the composer leave room.
	describe("where its controls are", () => {
		const precedes = (a: Node, b: Node) =>
			Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
		const code = () => screen.getByText("const a = 1;");
		const button = (name: string) => screen.getByRole("button", { name });

		it("keeps Delete at the leading edge and Edit in the trailing corner", async () => {
			await renderFileView(fileContent({}));

			const labels = screen
				.getAllByRole("button")
				.map((b) => b.getAttribute("aria-label"))
				.filter((label): label is string =>
					["Delete", "Rename", "Download", "Edit"].includes(label ?? ""),
				);
			expect(labels).toEqual(["Delete", "Rename", "Download", "Edit"]);
		});

		it("puts the toggles above the file and the actions under it, below expanded", async () => {
			await renderFileView(fileContent({ content: "const a = 1;" }));

			expect(precedes(button("Wrap lines"), code())).toBe(true);
			expect(precedes(code(), button("Delete"))).toBe(true);
		});

		it("joins the actions to the toolbar at expanded, keyboard or not", async () => {
			layout.expanded = true;
			await renderFileView(fileContent({ content: "const a = 1;" }), [], {
				keyboardUp: true,
			});

			expect(precedes(button("Wrap lines"), button("Delete"))).toBe(true);
			expect(precedes(button("Edit"), code())).toBe(true);
		});

		it("takes the actions off a phone while the composer has the keyboard, but not the toggles", async () => {
			getFile.mockResolvedValue({
				type: "file",
				file: fileContent({ content: "const a = 1;" }),
			});
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});
			render(
				<QueryClientProvider client={queryClient}>
					<FileView path="src/app.ts" keyboardUp onBack={vi.fn()} />
				</QueryClientProvider>,
			);

			await screen.findByText("const a = 1;", {}, { timeout: 10_000 });
			expect(button("Wrap lines")).toBeInTheDocument();
			expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
			expect(screen.queryByRole("button", { name: /^Edit/ })).toBeNull();
		});
	});

	it("opens an image of a Markdown file in Files, over the document", async () => {
		const user = userEvent.setup();
		await renderFileView(
			fileContent({ name: "guide.md", path: "docs/guide.md" }),
		);

		await user.click(
			screen.getByRole("button", { name: "Image · Open in Files" }),
		);

		// Pushed: Back returns to the document.
		expect(navigate).toHaveBeenCalledWith(
			overlayToNavigation({ type: "file", path: "docs/a.png" }, "", null),
		);
	});

	describe("history of this file", () => {
		afterEach(() => {
			useWorktreeStore.setState({ isGitRepo: null });
		});

		it("opens the file's history in the Git workspace", async () => {
			const user = userEvent.setup();
			useWorktreeStore.setState({ isGitRepo: true });
			await renderFileView(fileContent({ path: "src/app.ts" }));

			await user.click(
				screen.getByRole("button", { name: "History of this file" }),
			);

			// Pushed: Back returns to the file.
			expect(navigate).toHaveBeenCalledWith(
				expect.objectContaining({
					to: "/git",
					search: { segment: "history", file: "src/app.ts" },
				}),
			);
			expect(navigate).toHaveBeenCalledWith(
				expect.not.objectContaining({ replace: true }),
			);
		});

		it("is not offered where the project has no repository", async () => {
			useWorktreeStore.setState({ isGitRepo: false });
			await renderFileView(fileContent({ content: "const a = 1;" }));

			expect(
				screen.queryByRole("button", { name: "History of this file" }),
			).not.toBeInTheDocument();
		});
	});

	describe("renaming", () => {
		// The only way to rename a file opened from search or from a chat link:
		// neither has a tree row, so neither has the row's `…` menu.
		it("renames in place and follows the file to its new path", async () => {
			const user = userEvent.setup();
			await renderFileView(fileContent({ content: "const a = 1;" }));

			await user.click(screen.getByRole("button", { name: "Rename" }));
			const sheet = screen.getByRole("dialog", { name: "Rename file" });
			await user.clear(screen.getByLabelText("Name"));
			await user.type(screen.getByLabelText("Name"), "main.ts");
			await user.click(within(sheet).getByRole("button", { name: "Rename" }));

			expect(renameFile).toHaveBeenCalledWith("src/app.ts", "main.ts");
			// Followed rather than closed: nothing was lost, and the user is still
			// reading the same file.
			await waitFor(() =>
				expect(navigate).toHaveBeenCalledWith(
					expect.objectContaining({ params: { _splat: "src/main.ts" } }),
				),
			);
		});

		it("leaves a reader who moved on while the rename was out", async () => {
			const user = userEvent.setup();
			let answer = () => {};
			renameFile.mockImplementation(
				() =>
					new Promise<void>((resolve) => {
						answer = resolve;
					}),
			);
			await renderFileView(fileContent({ content: "const a = 1;" }));

			await user.click(screen.getByRole("button", { name: "Rename" }));
			const sheet = screen.getByRole("dialog", { name: "Rename file" });
			await user.clear(screen.getByLabelText("Name"));
			await user.type(screen.getByLabelText("Name"), "main.ts");
			await user.click(within(sheet).getByRole("button", { name: "Rename" }));
			await waitFor(() => expect(renameFile).toHaveBeenCalled());

			routerState.location.href = "/settings";
			navigate.mockClear();
			answer();

			await waitFor(() =>
				expect(
					screen.queryByRole("dialog", { name: "Rename file" }),
				).not.toBeInTheDocument(),
			);
			expect(navigate).not.toHaveBeenCalled();
		});

		it("stays available for a file the viewer cannot render", async () => {
			const user = userEvent.setup();
			await renderFileView(
				fileContent({
					path: "src/dump.bin",
					mime: "application/octet-stream",
					encoding: "none",
					omitted: "binary",
					content: "",
					size: 9,
				}),
			);

			// Not being able to preview a file is no reason to be unable to name it.
			await user.click(screen.getByRole("button", { name: "Rename" }));
			expect(screen.getByLabelText("Name")).toHaveValue("dump.bin");
		});

		it("refuses a name the folder already holds, without asking the server", async () => {
			const user = userEvent.setup();
			await renderFileView(fileContent({}), [
				{ name: "main.ts", type: "file", path: "src/main.ts" },
			]);

			await user.click(screen.getByRole("button", { name: "Rename" }));
			await user.clear(screen.getByLabelText("Name"));
			await user.type(screen.getByLabelText("Name"), "main.ts");

			expect(await screen.findByRole("alert")).toHaveTextContent(
				"already exists here",
			);
			expect(renameFile).not.toHaveBeenCalled();
		});

		it("reports a failed rename instead of leaving it looking done", async () => {
			const user = userEvent.setup();
			renameFile.mockRejectedValue(new Error("permission denied"));
			await renderFileView(fileContent({}));

			await user.click(screen.getByRole("button", { name: "Rename" }));
			const sheet = screen.getByRole("dialog", { name: "Rename file" });
			await user.clear(screen.getByLabelText("Name"));
			await user.type(screen.getByLabelText("Name"), "main.ts");
			await user.click(within(sheet).getByRole("button", { name: "Rename" }));

			expect(await screen.findByText("permission denied")).toBeInTheDocument();
			expect(navigate).not.toHaveBeenCalled();
		});
	});

	describe("symlinks", () => {
		/** Renders the viewer at `path` over whatever `file.get` answers there. */
		function renderAt(path: string, answer: unknown) {
			getFile.mockImplementation(async () => answer);
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});
			render(
				<QueryClientProvider client={queryClient}>
					<FileView path={path} onBack={vi.fn()} />
				</QueryClientProvider>,
			);
		}

		afterEach(() => {
			watch.error = null;
			watch.enabled = [];
		});

		it("shows a link that cannot be followed as a link page, deletable as a link", async () => {
			const user = userEvent.setup();
			watch.enabled = [];
			// Refused for the link as a read through it is; not a failure here.
			watch.error = new Error('"notes" leads outside the project');
			deleteFile.mockReset();
			deleteFile.mockResolvedValue(undefined);
			renderAt("notes", {
				type: "link",
				link: {
					name: "notes",
					type: "link",
					path: "notes",
					link: { target: "../../.ssh/id_ed25519", state: "outside" },
				},
			});

			expect(
				await screen.findByRole("heading", {
					name: "Link outside the project",
				}),
			).toBeInTheDocument();
			expect(screen.getByText("../../.ssh/id_ed25519")).toBeInTheDocument();
			expect(
				screen.getByText(/Pockode only opens files inside the project/),
			).toBeInTheDocument();
			expect(
				screen.getByRole("button", { name: "Copy target" }),
			).toBeInTheDocument();
			expect(screen.queryByText(/Not updating/)).toBeNull();
			// Never subscribed at all: the server refuses it for such a link.
			expect(watch.enabled).not.toContain(true);

			await user.click(screen.getByRole("button", { name: "Delete link" }));
			const dialog = await screen.findByRole("dialog");
			expect(
				within(dialog).getByText(
					'Delete the link "notes"? What it points to is not affected.',
				),
			).toBeInTheDocument();
			await user.click(within(dialog).getByRole("button", { name: "Delete" }));
			expect(deleteFile).toHaveBeenCalledWith("notes");
		});

		it("lists a folder opened by its path instead of a blank pane", async () => {
			const user = userEvent.setup();
			renderAt(".claude/skills", {
				type: "directory",
				entries: [
					{ name: "docs", type: "dir", path: ".claude/skills/docs" },
					{ name: "a.md", type: "file", path: ".claude/skills/a.md" },
					{
						name: "gone",
						type: "link",
						path: ".claude/skills/gone",
						link: { target: "missing", state: "broken" },
					},
				],
			});

			await user.click(
				await screen.findByRole("button", { name: "Open: a.md" }),
			);
			expect(navigate).toHaveBeenLastCalledWith(
				overlayToNavigation(
					{ type: "file", path: ".claude/skills/a.md" },
					"",
					null,
				),
			);
			expect(
				screen.getByRole("button", {
					name: "Open: gone, link to missing (broken link)",
				}),
			).toBeInTheDocument();
			expect(
				screen.getByRole("button", { name: "Open: docs" }),
			).toBeInTheDocument();
		});

		it("marks a followed file link and opens its target", async () => {
			const user = userEvent.setup();
			watch.enabled = [];
			await renderFileView(
				fileContent({
					name: "favicon.svg",
					path: "web/favicon.svg",
					link: {
						target: "../site/logo.svg",
						state: "ok",
						resolved: "site/logo.svg",
					},
				}),
			);

			expect(screen.getByText("../site/logo.svg")).toBeInTheDocument();
			// Unlike a link page, the file it reaches is watched.
			expect(watch.enabled.at(-1)).toBe(true);
			await user.click(screen.getByRole("button", { name: "Open target" }));
			expect(navigate).toHaveBeenLastCalledWith(
				overlayToNavigation({ type: "file", path: "site/logo.svg" }, "", null),
			);
		});
	});
});
