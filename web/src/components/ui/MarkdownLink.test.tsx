import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	createMemoryHistory,
	createRouter,
	RouterContextProvider,
} from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useWSStore } from "../../lib/wsStore";
import { routeTree } from "../../router";
import { reportEverythingInView } from "../../test/imageFixtures";
import { MarkdownContent } from "./MarkdownContent";

// The route state is read through matches the app's own pages render; a test
// renders no page, so it says where the reader stands directly.
const route = vi.hoisted(() => ({ viewWorktree: null as string | null }));
vi.mock("../../hooks/useRouteState", () => ({
	useRouteState: () => ({
		worktree: "A",
		sessionId: "a1",
		viewWorktree: route.viewWorktree,
	}),
}));

beforeEach(() => {
	route.viewWorktree = null;
	useWSStore.setState({ workDir: "/work" });
});

const CHAT = "/w/A/s/a1";

function renderMarkdown(
	content: string,
	props: { baseDir?: string; onOpenFile?: (path: string) => void } = {
		onOpenFile: () => {},
	},
) {
	const history = createMemoryHistory({ initialEntries: [CHAT] });
	const router = createRouter({ routeTree, history });
	render(
		<QueryClientProvider client={new QueryClient()}>
			{/* biome-ignore lint/suspicious/noExplicitAny: test router uses a memory history */}
			<RouterContextProvider router={router as any}>
				<MarkdownContent content={content} {...props} />
			</RouterContextProvider>
		</QueryClientProvider>,
	);
	return { history };
}

/**
 * Whether the click that reaches the window still follows the link — read past
 * React's root listener, then stopped: jsdom cannot navigate.
 */
function watchFollow() {
	let followed: boolean | null = null;
	window.addEventListener(
		"click",
		(event) => {
			followed = !event.defaultPrevented;
			event.preventDefault();
		},
		{ once: true },
	);
	return () => followed;
}

function hrefOf(name: string) {
	return screen.getByRole("link", { name }).getAttribute("href");
}

describe("MarkdownLink", () => {
	describe("in a host that opens files", () => {
		it("links a project file to its page in Files, opened in place", async () => {
			const { history } = renderMarkdown("[a](src/a.ts)");
			const href = hrefOf("a");
			expect(href).toBe("/w/A/files/src/a.ts?session=a1");

			const followed = watchFollow();
			await userEvent.click(screen.getByRole("link", { name: "a" }));
			expect(followed()).toBe(false);
			expect(history.location.href).toBe(href);
		});

		it("opens a file at the line its fragment names", () => {
			renderMarkdown("[a](/work/src/a.ts#L10-L20) [b](src/b.ts#intro)");
			expect(hrefOf("a")).toBe("/w/A/files/src/a.ts?session=a1&line=10");
			expect(hrefOf("b")).toBe("/w/A/files/src/b.ts?session=a1");
		});

		it("resolves a relative path against the file the Markdown is in", () => {
			renderMarkdown("[b](../src/b.ts)", {
				baseDir: "docs",
				onOpenFile: () => {},
			});
			expect(hrefOf("b")).toBe("/w/A/files/src/b.ts?session=a1");
		});

		it("leaves off a session viewed from another worktree", () => {
			route.viewWorktree = "B";
			renderMarkdown("[a](src/a.ts)");
			expect(hrefOf("a")).toBe("/w/A/files/src/a.ts");
		});

		it("navigates to a page of the app in place", async () => {
			const { history } = renderMarkdown(
				`[git](${window.location.origin}/w/A/git?segment=history)`,
			);
			expect(hrefOf("git")).toBe("/w/A/git?segment=history");

			const followed = watchFollow();
			await userEvent.click(screen.getByRole("link", { name: "git" }));
			expect(followed()).toBe(false);
			expect(history.location.href).toBe("/w/A/git?segment=history");
		});

		it("opens any other http(s) URL in a new tab", () => {
			renderMarkdown("[docs](https://example.com/a)");
			const link = screen.getByRole("link", { name: "docs" });
			expect(link).toHaveAttribute("href", "https://example.com/a");
			expect(link).toHaveAttribute("target", "_blank");
			expect(link).toHaveAttribute("rel", "noopener noreferrer");
		});

		it("gives a target outside the project no address to load", async () => {
			const { history } = renderMarkdown("[passwd](/etc/passwd)");
			const text = screen.getByText("passwd");
			expect(text).not.toHaveAttribute("href");
			expect(text).toHaveAttribute(
				"title",
				"Not something this app can open: /etc/passwd",
			);

			await userEvent.click(text);
			expect(history.location.href).toBe(CHAT);
		});

		it("leaves a modified click to the browser", async () => {
			const user = userEvent.setup();
			const { history } = renderMarkdown("[a](src/a.ts)");
			const followed = watchFollow();
			await user.keyboard("{Control>}");
			await user.click(screen.getByRole("link", { name: "a" }));
			await user.keyboard("{/Control}");
			expect(followed()).toBe(true);
			expect(history.location.href).toBe(CHAT);
		});

		it("takes the first click as Load when the link holds an external image", async () => {
			reportEverythingInView();
			const { history } = renderMarkdown(
				"[![build](https://held.example.com/b.svg)](src/a.ts)",
			);
			const link = screen.getByRole("link");

			await userEvent.click(link);
			expect(history.location.href).toBe(CHAT);
			expect(
				await screen.findByRole("img", { name: "build" }),
			).toBeInTheDocument();

			await userEvent.click(link);
			expect(history.location.href).toBe("/w/A/files/src/a.ts?session=a1");
		});
	});

	it("keeps links plain in a host that cannot open files", () => {
		renderMarkdown("[a](src/a.ts) [docs](https://example.com/a)", {});
		expect(hrefOf("a")).toBe("src/a.ts");
		expect(screen.getByRole("link", { name: "docs" })).not.toHaveAttribute(
			"target",
		);
	});
});
