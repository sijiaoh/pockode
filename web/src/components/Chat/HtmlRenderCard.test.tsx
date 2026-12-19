import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { JSONRPCErrorException } from "json-rpc-2.0";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SessionViewProvider } from "../../lib/sessionView";
import { useWSStore, wsActions } from "../../lib/wsStore";
import { reportEverythingInView } from "../../test/imageFixtures";
import type { ToolRun } from "../../types/message";
import { HtmlRenderCard } from "./HtmlRenderCard";

const RUN = {
	id: "tool-page",
	name: "mcp__pockode__html_render",
	input: { title: "Latency report", html: "<h1>p99</h1>" },
	status: "success" as const,
};

describe("HtmlRenderCard page id", () => {
	const initialIntersectionObserver = globalThis.IntersectionObserver;
	const getHtmlPage = vi.fn();
	const sessionViewHtmlPage = vi.fn();
	const initialActions = useWSStore.getState().actions;

	beforeEach(() => {
		reportEverythingInView();
		useWSStore.setState({
			actions: { ...initialActions, getHtmlPage, sessionViewHtmlPage },
		});
	});

	afterEach(() => {
		globalThis.IntersectionObserver = initialIntersectionObserver;
		useWSStore.setState({ actions: initialActions });
		getHtmlPage.mockReset();
		sessionViewHtmlPage.mockReset();
	});

	function renderCard(run: ToolRun, wrap = (node: ReactNode) => node) {
		// `useHtmlPage` passes a `retry` of its own; only the backoff is taken
		// away, so a failure settles at once.
		const client = new QueryClient({
			defaultOptions: { queries: { retryDelay: 0 } },
		});
		return render(
			<QueryClientProvider client={client}>
				{wrap(<HtmlRenderCard run={run} sessionId="session-1" />)}
			</QueryClientProvider>,
		);
	}

	const EDIT: ToolRun = {
		id: "tool-edit",
		name: "pockode:html_edit",
		input: { base: "p2", edits: [{ old: "p99", new: "p50" }] },
		status: "success",
		htmlPage: "p3",
	};

	it("shows a render's id and draws it from its input", () => {
		renderCard({ ...RUN, htmlPage: "p1" });
		const card = screen.getByRole("region", { name: "Latency report" });
		expect(within(card).getByText("p1")).toBeInTheDocument();
		expect(within(card).getByTitle("Latency report")).toBeInTheDocument();
		expect(getHtmlPage).not.toHaveBeenCalled();
	});

	// The edit's input holds only the edits: the page is the server's.
	it("reads an edit's page by its id and names the page it came from", async () => {
		getHtmlPage.mockResolvedValue({
			id: "p3",
			title: "Latency (p50)",
			html: "<h1>p50</h1>",
			base: "p2",
			created_at: "2026-11-02T00:00:00Z",
		});
		renderCard(EDIT);
		expect(screen.getByRole("region", { name: "Loading page…" })).toBeVisible();
		// Nothing to show the source of or open yet.
		expect(screen.queryByRole("button", { name: "Show source" })).toBeNull();
		expect(
			screen.queryByRole("button", { name: "Open page in full screen" }),
		).toBeNull();

		const card = await screen.findByRole("region", { name: "Latency (p50)" });
		expect(getHtmlPage).toHaveBeenCalledWith("session-1", "p3");
		expect(within(card).getByText("p3 · from p2")).toBeInTheDocument();
		expect(within(card).getByTitle("Latency (p50)")).toBeInTheDocument();
	});

	// The file may have changed since: the page is the snapshot the call took.
	it("reads a render by path by its id, and resolves it from the file's directory", async () => {
		vi.spyOn(wsActions, "rawCapability").mockResolvedValue({
			path: "/api/raw/root/",
			expiresAt: Date.now() + 60 * 60 * 1000,
			worktree: "",
		});
		useWSStore.setState({ status: "connected" });
		getHtmlPage.mockResolvedValue({
			id: "p4",
			title: "Run report",
			html: '<img src="chart.png">',
			dir: "out/run 1",
			created_at: "2026-11-02T00:00:00Z",
		});
		try {
			renderCard({
				id: "tool-path",
				name: "pockode:html_render",
				input: { title: "Run report", path: "out/run 1/report.html" },
				status: "success",
				htmlPage: "p4",
			});
			const card = await screen.findByRole("region", { name: "Run report" });
			expect(getHtmlPage).toHaveBeenCalledWith("session-1", "p4");

			const baseOf = () => {
				const wrapper = within(card).getByTitle("Run report");
				const page = new DOMParser()
					.parseFromString(wrapper.getAttribute("srcdoc") ?? "", "text/html")
					.querySelector("iframe")
					?.getAttribute("srcdoc");
				return new DOMParser()
					.parseFromString(page ?? "", "text/html")
					.querySelector("base")
					?.getAttribute("href");
			};
			await waitFor(() =>
				expect(baseOf()).toBe(`${location.origin}/api/raw/root/out/run%201/`),
			);
		} finally {
			useWSStore.setState({ status: "disconnected" });
			vi.restoreAllMocks();
		}
	});

	it("reads an edit's page from the worktree a viewed transcript belongs to", async () => {
		sessionViewHtmlPage.mockResolvedValue({
			id: "p3",
			title: "Elsewhere",
			html: "<p>x</p>",
			created_at: "2026-11-02T00:00:00Z",
		});
		renderCard(EDIT, (node) => (
			<SessionViewProvider
				value={{ worktree: "old", exists: false, label: "old" }}
			>
				{node}
			</SessionViewProvider>
		));
		await screen.findByRole("region", { name: "Elsewhere" });
		expect(sessionViewHtmlPage).toHaveBeenCalledWith("old", "session-1", "p3");
		expect(getHtmlPage).not.toHaveBeenCalled();
	});

	it("says why an edit's page did not load, and reads it again on Retry", async () => {
		const user = userEvent.setup();
		// The server's verdict: final, so shown without a retry first.
		getHtmlPage.mockRejectedValue(
			new JSONRPCErrorException("page not found", -32602),
		);
		renderCard(EDIT);

		const alert = await screen.findByRole("alert", {}, { timeout: 10_000 });
		expect(alert).toHaveTextContent("Couldn't load page p3: page not found");
		expect(getHtmlPage).toHaveBeenCalledTimes(1);
		expect(screen.queryByRole("button", { name: "Show source" })).toBeNull();

		getHtmlPage.mockResolvedValue({
			id: "p3",
			title: "Back",
			html: "<p>ok</p>",
			created_at: "2026-11-02T00:00:00Z",
		});
		await user.click(within(alert).getByRole("button", { name: "Retry" }));
		expect(
			await screen.findByRole("region", { name: "Back" }),
		).toBeInTheDocument();
	});

	it("tries a read the connection lost again by itself", async () => {
		getHtmlPage
			.mockRejectedValueOnce(new JSONRPCErrorException("Connection lost", 0))
			.mockResolvedValue({
				id: "p3",
				title: "Arrived",
				html: "<p>ok</p>",
				created_at: "2026-11-02T00:00:00Z",
			});
		renderCard(EDIT);
		expect(
			await screen.findByRole("region", { name: "Arrived" }),
		).toBeInTheDocument();
		expect(getHtmlPage).toHaveBeenCalledTimes(2);
		expect(screen.queryByRole("alert")).toBeNull();
	});
});
