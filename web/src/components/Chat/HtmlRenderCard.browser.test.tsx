import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import {
	afterAll,
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	onTestFinished,
	vi,
} from "vitest";
import { page, userEvent } from "vitest/browser";
import {
	resetChatUIConfig,
	setChatUIConfig,
} from "../../lib/registries/chatUIRegistry";
import {
	msg,
	resetItems,
	text,
	tool,
	page as transcriptPage,
	turn,
} from "../../test/chatItemsFixture";
import { isOnTop } from "../../test/topLayer";
import { renderTranscript } from "../../test/transcriptFixture";
import type { ChatPage } from "../../types/chatItems";
import { HtmlRenderCard } from "./HtmlRenderCard";

vi.mock("../../lib/wsStore", async (importOriginal) =>
	(await import("../../test/chatHistoryServer")).stubChatHistoryRpc(
		await importOriginal<typeof import("../../lib/wsStore")>(),
	),
);

const TITLE = "Wide table";
const PROSE = "Here is the table you asked for.";
const WIDE_PX = 3000;

/**
 * How the page sees its own viewport, posted to the test whenever it changes:
 * whether it scrolls each way, and how far it is scrolled sideways.
 */
const REPORTER = `<script>function say(){parent.parent.postMessage({viewport:{x:document.documentElement.scrollWidth>document.documentElement.clientWidth,y:document.documentElement.scrollHeight>document.documentElement.clientHeight,scrollX:scrollX}},"*")}addEventListener("resize",say);addEventListener("scroll",say);addEventListener("message",function(e){if(e.data==="scroll-right"){scrollTo(500,0)}});addEventListener("load",say);</script>`;

/**
 * Taller than the card's placeholder, so the frame is sized after it loads.
 * The scrollbar is styled so that it takes room where the engine draws one:
 * WebKit does; headless Chromium hides scrollbars whatever their style, so
 * there the frame's height is the page's alone.
 */
const WIDE_PAGE = `<style>::-webkit-scrollbar{width:20px;height:20px;background:#ccc}</style><div style="width:${WIDE_PX}px;height:300px;background:linear-gradient(90deg,#eee,#999)">wide</div>${REPORTER}`;

interface Viewport {
	x: boolean;
	y: boolean;
	scrollX: number;
}

/** Each report with the window it came from, every page in a test posting. */
let reports: { source: MessageEventSource | null; viewport: Viewport }[] = [];
function onReport(event: MessageEvent) {
	const data: unknown = event.data;
	if (data && typeof data === "object" && "viewport" in data) {
		reports.push({ source: event.source, viewport: data.viewport as Viewport });
	}
}
const lastReport = (from?: Window | null) =>
	reports.filter((report) => !from || report.source === from).at(-1)?.viewport;

beforeAll(() => window.addEventListener("message", onReport));
afterAll(() => window.removeEventListener("message", onReport));
beforeEach(() => {
	reports = [];
});

function pageRecords(html: string): ChatPage[] {
	resetItems();
	return [
		transcriptPage([
			turn(
				{},
				msg("Show me the table"),
				text(PROSE),
				tool(
					"mcp__pockode__html_render",
					{ title: TITLE, html },
					{ tool_use_id: "page-1", result: { text: "p1" } },
				),
			),
		]),
	];
}

const card = () => screen.getByRole("region", { name: TITLE });
const pageFrame = () =>
	card().querySelector("iframe")?.contentWindow?.frames[0] ?? null;

describe("an HTML card in the transcript", () => {
	beforeEach(async () => {
		await page.viewport(1600, 900);
	});
	afterEach(async () => {
		await page.viewport(414, 896);
	});

	it("takes the transcript's width up to its cap, centered, while prose keeps the column", async () => {
		const { scroller } = await renderTranscript({
			pages: pageRecords("<p>narrow</p>"),
			width: 1600,
		});
		const pane = scroller.getBoundingClientRect();
		const box = card().getBoundingClientRect();

		expect(box.width).toBe(1280);
		const center = pane.left + scroller.clientWidth / 2;
		expect(Math.abs(box.left + box.width / 2 - center)).toBeLessThanOrEqual(1);
		// The reading column: `max-w-3xl` inside the track's `sm:px-4`.
		expect(screen.getByText(PROSE).getBoundingClientRect().width).toBe(736);
	});

	it("stays in the column beside an extension's avatar, which it would cover", async () => {
		setChatUIConfig({
			AssistantAvatar: ({ className }) => (
				<div className={className} data-testid="avatar" />
			),
		});
		try {
			await renderTranscript({
				pages: pageRecords("<p>narrow</p>"),
				width: 1600,
			});
			const avatar = screen.getByTestId("avatar").getBoundingClientRect();
			const box = card().getBoundingClientRect();
			expect(box.left).toBeGreaterThanOrEqual(avatar.right);
			expect(box.width).toBe(
				screen.getByText(PROSE).getBoundingClientRect().width,
			);
		} finally {
			resetChatUIConfig();
		}
	});

	it("fills the transcript inside its gutters when the transcript is narrower than the cap", async () => {
		const { scroller } = await renderTranscript({
			pages: pageRecords("<p>narrow</p>"),
			width: 900,
		});
		const pane = scroller.getBoundingClientRect();
		const box = card().getBoundingClientRect();

		// `sm:px-4` on the track.
		expect(box.left - pane.left).toBeCloseTo(16, 0);
		expect(box.width).toBeCloseTo(scroller.clientWidth - 32, 0);
	});

	it("scrolls a page wider than itself sideways inside its frame, never the transcript", async () => {
		const { scroller } = await renderTranscript({
			pages: pageRecords(WIDE_PAGE),
			width: 900,
		});
		await expect.poll(() => lastReport()?.x).toBe(true);

		pageFrame()?.postMessage("scroll-right", "*");
		await expect.poll(() => lastReport()?.scrollX).toBe(500);
		expect(scroller.scrollWidth).toBe(scroller.clientWidth);
		// Its sideways scrollbar is under the page, not over its last rows: the
		// frame is sized to both, so the page never scrolls down.
		await expect.poll(() => lastReport()?.y).toBe(false);
	});
});

/**
 * Says on every load which document it is, and answers a ping with that and
 * what it was told to keep — so a test can tell the same document from a new
 * one across the sandbox, which no script outside can reach into. Its text
 * wraps, so it is shorter at the screen's width than at the card's.
 */
const STATEFUL_PAGE = `<body style="margin:0;font:16px/20px sans-serif"><p style="margin:0">${"word ".repeat(160)}</p><script>var doc=Math.random(),kept="";function say(m){parent.parent.postMessage(m,"*")}addEventListener("load",function(){say({hello:doc})});addEventListener("message",function(e){if(typeof e.data==="string"&&e.data.indexOf("keep:")===0)kept=e.data.slice(5);if(e.data==="ping")say({pong:doc,kept:kept})});</script></body>`;

const HEIGHT_MESSAGE = "pockode:html-height";

/** As tall at any width; grows by 100px when told to. */
const GROWING_PAGE = `<body style="margin:0"><div style="height:120px"></div><script>addEventListener("message",function(e){if(e.data==="grow"){var d=document.createElement("div");d.style.height="100px";document.body.append(d)}});</script></body>`;

let hellos: unknown[] = [];
let pongs: { pong: unknown; kept: string }[] = [];
let heights = 0;
function onPageMessage(event: MessageEvent) {
	const data: unknown = event.data;
	if (!data || typeof data !== "object") return;
	if ("hello" in data) hellos.push(data.hello);
	if ("pong" in data) pongs.push(data as { pong: unknown; kept: string });
	if ("type" in data && data.type === HEIGHT_MESSAGE) heights += 1;
}

const AFTER = "That is the whole report.";

function statefulRecords(): ChatPage[] {
	resetItems();
	return [
		transcriptPage([
			turn(
				{},
				msg("Show me the report"),
				tool(
					"mcp__pockode__html_render",
					{ title: TITLE, html: STATEFUL_PAGE },
					{ tool_use_id: "page-1", result: { text: "p1" } },
				),
				text(AFTER),
			),
		]),
	];
}

async function ping(): Promise<{ pong: unknown; kept: string }> {
	const before = pongs.length;
	pageFrame()?.postMessage("ping", "*");
	await expect.poll(() => pongs.length).toBe(before + 1);
	return pongs[before];
}

const nextFrame = () =>
	new Promise<void>((resolve) =>
		requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
	);

/** The dialog the card is drawn in, full screen or not. */
function cardDialog(): HTMLDialogElement {
	const dialog = card().querySelector("dialog");
	if (!dialog) throw new Error("the card is drawn in no dialog");
	return dialog;
}

const headerToggle = () =>
	screen.getByRole("button", { name: "Open page in full screen" });

describe("an HTML card in full screen", () => {
	beforeAll(() => window.addEventListener("message", onPageMessage));
	afterAll(() => window.removeEventListener("message", onPageMessage));
	beforeEach(async () => {
		hellos = [];
		pongs = [];
		heights = 0;
		await page.viewport(1600, 900);
	});
	afterEach(async () => {
		await page.viewport(414, 896);
	});

	it("draws the card's own page over the whole screen, and brings it back as it was left", async () => {
		await renderTranscript({ pages: statefulRecords(), width: 600 });
		await expect.poll(() => hellos.length).toBe(1);
		const frameElement = card().querySelector("iframe");
		pageFrame()?.postMessage("keep:typed", "*");
		const { pong: doc } = await ping();
		await expect.poll(() => heights).toBeGreaterThan(0);
		await nextFrame();

		const before = card().getBoundingClientRect();
		const afterTop = () => screen.getByText(AFTER).getBoundingClientRect().top;
		const afterBefore = afterTop();
		// Every height the card is drawn at from here on, frame by frame.
		const drawn = new Set<number>();
		const section = card();
		const observer = new ResizeObserver(() =>
			drawn.add(section.getBoundingClientRect().height),
		);
		observer.observe(section);
		onTestFinished(() => observer.disconnect());

		const heightsInline = heights;
		await userEvent.click(headerToggle());
		const dialog = screen.getByRole("dialog", { name: TITLE });
		expect(dialog.matches(":modal")).toBe(true);
		const box = dialog.getBoundingClientRect();
		expect([box.left, box.top]).toEqual([0, 0]);
		expect(box.width).toBe(document.documentElement.clientWidth);
		expect(box.height).toBe(window.innerHeight);
		expect(isOnTop(within(dialog).getByRole("button", { name: "Close" }))).toBe(
			true,
		);
		// The page is laid out to the screen's width, and says so.
		await expect.poll(() => heights).toBeGreaterThan(heightsInline);
		expect(card().getBoundingClientRect().top).toBe(before.top);
		expect(afterTop()).toBe(afterBefore);

		const heightsOpen = heights;
		await userEvent.keyboard("{Escape}");
		expect(cardDialog().matches(":modal")).toBe(false);
		// Back at the card's width, the page says its height again.
		await expect.poll(() => heights).toBeGreaterThan(heightsOpen);
		await nextFrame();
		observer.disconnect();

		const after = card().getBoundingClientRect();
		expect([after.top, after.height]).toEqual([before.top, before.height]);
		expect(afterTop()).toBe(afterBefore);
		expect([...drawn].every((height) => height === before.height)).toBe(true);
		// One document all along, which kept what it was told.
		expect(card().querySelector("iframe")).toBe(frameElement);
		expect(hellos).toHaveLength(1);
		expect(await ping()).toEqual({ pong: doc, kept: "typed" });
		// Focus is back on what opened it.
		expect(document.activeElement).toBe(headerToggle());
	});

	// The case the frame re-reporting on every resize is for: a page grown
	// full screen to a height its card would have had said to it already.
	it("takes the height a page grew to full screen once it is back", async () => {
		resetItems();
		await renderTranscript({
			pages: [
				transcriptPage([
					turn(
						{},
						msg("Show me the report"),
						tool(
							"mcp__pockode__html_render",
							{ title: TITLE, html: GROWING_PAGE },
							{ tool_use_id: "page-grow", result: { text: "p1" } },
						),
					),
				]),
			],
			width: 600,
		});
		const box = () => {
			const frame = card().querySelector("iframe");
			if (!frame?.parentElement) throw new Error("no frame");
			return frame.parentElement.getBoundingClientRect().height;
		};
		await expect.poll(box).toBe(120);

		await userEvent.click(headerToggle());
		const heightsGrown = heights;
		pageFrame()?.postMessage("grow", "*");
		await expect.poll(() => heights).toBeGreaterThan(heightsGrown);
		await userEvent.click(screen.getByRole("button", { name: "Close" }));

		await expect.poll(box).toBe(220);
	});

	it("shows the source on both sides once switched to on either", async () => {
		await renderTranscript({ pages: statefulRecords(), width: 600 });
		await expect.poll(() => hellos.length).toBe(1);
		const frameElement = card().querySelector("iframe");
		if (!frameElement) throw new Error("no frame");

		// Switched in the card, the full screen view opens on the source.
		await userEvent.click(screen.getByRole("button", { name: "Show source" }));
		await userEvent.click(headerToggle());
		const dialog = screen.getByRole("dialog", { name: TITLE });
		expect(within(dialog).getByRole("region", { name: "page" })).toBeVisible();
		expect(frameElement).not.toBeVisible();
		// The card's switch is the full screen view's: there is one.
		const toggle = within(dialog).getByRole("button", { name: "Show source" });
		expect(screen.getAllByRole("button", { name: "Show source" })).toEqual([
			toggle,
		]);

		// Switched back full screen, the card shows the page when it closes.
		await userEvent.click(toggle);
		expect(frameElement).toBeVisible();
		await userEvent.click(
			within(dialog).getByRole("button", { name: "Close" }),
		);
		expect(cardDialog().matches(":modal")).toBe(false);
		expect(frameElement).toBeVisible();
		expect(screen.getByRole("button", { name: "Show source" })).toHaveAttribute(
			"aria-pressed",
			"false",
		);

		// And switched on full screen, the card shows the source.
		await userEvent.click(headerToggle());
		await userEvent.click(screen.getByRole("button", { name: "Show source" }));
		await userEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(frameElement).not.toBeVisible();
		expect(screen.getByRole("button", { name: "Show source" })).toHaveAttribute(
			"aria-pressed",
			"true",
		);

		// Never another document: hidden under the source, not drawn again.
		expect(card().querySelector("iframe")).toBe(frameElement);
		expect(hellos).toHaveLength(1);
	});

	// A rendered page is out of find's reach, so find comes and goes with the
	// source — and never lingers out of sight to take the Escape that closes.
	it("offers find on the source alone, and Escape closes it before the view", async () => {
		await renderTranscript({ pages: statefulRecords(), width: 600 });
		await userEvent.click(
			await screen.findByRole("button", { name: "Open page in full screen" }),
		);
		const dialog = screen.getByRole("dialog", { name: TITLE });
		expect(within(dialog).queryByRole("button", { name: "Find" })).toBeNull();

		await userEvent.click(
			within(dialog).getByRole("button", { name: "Show source" }),
		);
		await userEvent.click(within(dialog).getByRole("button", { name: "Find" }));
		const field = within(dialog).getByRole("textbox", { name: "Find in page" });
		expect(field).toHaveFocus();

		await userEvent.keyboard("{Escape}");
		expect(within(dialog).queryByRole("textbox")).toBeNull();
		expect(dialog.matches(":modal")).toBe(true);

		// Put away with the source it searched, too.
		await userEvent.click(within(dialog).getByRole("button", { name: "Find" }));
		await userEvent.click(
			within(dialog).getByRole("button", { name: "Show source" }),
		);
		expect(within(dialog).queryByRole("textbox")).toBeNull();
		expect(within(dialog).queryByRole("button", { name: "Find" })).toBeNull();
		await userEvent.keyboard("{Escape}");
		expect(dialog.matches(":modal")).toBe(false);
	});

	it("gives focus back to the cut's line when it was opened from there", async () => {
		render(
			<QueryClientProvider client={new QueryClient()}>
				<HtmlRenderCard
					run={{
						id: "tool-tall",
						name: "mcp__pockode__html_render",
						input: { title: TITLE, html: '<div style="height:3000px"></div>' },
						status: "success",
					}}
					sessionId="session-1"
				/>
			</QueryClientProvider>,
		);
		await userEvent.click(
			await screen.findByRole("button", { name: "Full screen" }),
		);
		expect(screen.getByRole("dialog", { name: TITLE })).toBeInTheDocument();
		await userEvent.keyboard("{Escape}");
		expect(screen.queryByRole("dialog")).toBeNull();
		// Still said — the card was not measured full screen — and focused.
		const line = screen.getByRole("button", { name: "Full screen" });
		expect(line).toBeVisible();
		expect(line).toHaveFocus();

		// Closed by the browser — Back — with the reader in the page: the
		// dialog has nothing to hand focus back to, and it would stay there.
		await userEvent.click(screen.getByRole("button", { name: "Full screen" }));
		const dialog = screen.getByRole("dialog", { name: TITLE });
		const frame = dialog.querySelector("iframe");
		frame?.focus();
		expect(frame).toHaveFocus();
		(dialog as HTMLDialogElement).close();
		await expect
			.poll(() => screen.queryByRole("button", { name: "Full screen" }))
			.toHaveFocus();
	});

	it("scrolls a page wider than the screen sideways", async () => {
		await page.viewport(414, 896);
		render(
			<QueryClientProvider client={new QueryClient()}>
				<HtmlRenderCard
					run={{
						id: "tool-wide",
						name: "mcp__pockode__html_render",
						input: { title: TITLE, html: WIDE_PAGE },
						status: "success",
					}}
					sessionId="session-1"
				/>
			</QueryClientProvider>,
		);
		await userEvent.click(
			await screen.findByRole("button", { name: "Open page in full screen" }),
		);
		const dialog = screen.getByRole("dialog", { name: TITLE });
		const frame = within(dialog).getByTitle(TITLE) as HTMLIFrameElement;
		const fullScreenPage = () => frame.contentWindow?.frames[0] ?? null;
		reports = [];
		fullScreenPage()?.postMessage("scroll-right", "*");
		await expect.poll(() => lastReport(fullScreenPage())?.scrollX).toBe(500);
		expect(lastReport(fullScreenPage())?.x).toBe(true);
	});
});
