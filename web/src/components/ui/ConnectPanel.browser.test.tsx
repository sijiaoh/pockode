import { ConnectPanel, type ConnectPanelProps } from "@pockode/shared";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page, userEvent } from "vitest/browser";

// Where the code sits is layout, which jsdom does not have: beside the rows
// while the card is wide enough, under the Show button otherwise — the card's
// width, not the window's (docs/connect-ui.md). The rest of the panel is held
// by ConnectPanel.test.tsx.

const REMOTE = "https://abc123.cloud.pockode.com";

const PROPS: ConnectPanelProps = {
	remoteUrl: REMOTE,
	lan: {
		kind: "addresses",
		lan: {
			addresses: [{ ip: "192.168.1.5", interface: "en0", kind: "lan" }],
			port: 8080,
		},
	},
	onRetryLan: () => {},
	pageHostname: "localhost",
	renderCopy: () => null,
};

afterEach(async () => {
	await page.viewport(414, 896);
});

const code = () => screen.getByRole("img", { name: `QR code for ${REMOTE}` });
const box = (el: Element) => el.getBoundingClientRect();

describe("ConnectPanel layout", () => {
	it("draws the code in a column left of the rows in a wide card", async () => {
		await page.viewport(800, 800);
		render(<ConnectPanel {...PROPS} />);

		const qr = box(code());
		const url = box(screen.getByText(REMOTE));
		const button = box(screen.getByRole("button", { name: "Hide QR code" }));
		expect(qr.right).toBeLessThanOrEqual(url.left);
		expect(qr.top).toBeLessThanOrEqual(url.top);
		expect(button.top).toBeGreaterThanOrEqual(qr.bottom);

		await userEvent.click(screen.getByRole("button", { name: "Hide QR code" }));
		expect(screen.queryByRole("img")).toBeNull();
		// The rows take the width back.
		expect(box(screen.getByText(REMOTE)).left).toBeLessThan(qr.right);
	});

	// Settings' column (SettingsPage: `max-w-2xl px-4`) at the narrowest
	// regular viewport, where the code starts shown and has to fit beside.
	it("keeps the code beside the rows in Settings from 640px", async () => {
		await page.viewport(640, 800);
		render(
			<div className="mx-auto max-w-2xl px-4">
				<ConnectPanel {...PROPS} />
			</div>,
		);

		const url = box(screen.getByText(REMOTE));
		expect(box(code()).right).toBeLessThanOrEqual(url.left);
		// One line: the remote URL is not broken to make room.
		expect(url.height).toBeLessThan(
			2 *
				Number.parseFloat(
					getComputedStyle(screen.getByText(REMOTE)).lineHeight,
				),
		);
	});

	// The cluster's modal Sheet: a ~400px card at a desktop viewport. Shown at
	// mount by the viewport, under the button by the card.
	it("puts the code under the button in a narrow card at a wide viewport", async () => {
		await page.viewport(1280, 800);
		render(
			<div style={{ width: 416 }}>
				<ConnectPanel {...PROPS} />
			</div>,
		);

		const hide = screen.getByRole("button", { name: "Hide QR code" });
		expect(box(code()).top).toBeGreaterThanOrEqual(box(hide).bottom);
	});

	it("opens the code under the Show button below it, which stays put", async () => {
		await page.viewport(414, 896);
		render(<ConnectPanel {...PROPS} />);
		expect(screen.queryByRole("img")).toBeNull();

		const show = screen.getByRole("button", { name: "Show QR code" });
		const before = box(show).top;
		await userEvent.click(show);

		const hide = screen.getByRole("button", { name: "Hide QR code" });
		expect(box(code()).top).toBeGreaterThanOrEqual(box(hide).bottom);
		// The radios come in above it, so the button moves by their height at
		// most — not by the code's.
		expect(box(hide).top - before).toBeLessThan(box(code()).height);
	});

	// A copy control's hit area (`touch-target`) reaches past its 24px box;
	// on a line no taller than the box it would lie over the radio label
	// above, and a tap meant for the radio would copy instead.
	it("keeps the copy control's hit area off the radio label above it", async () => {
		await page.viewport(800, 800);
		render(
			<ConnectPanel
				{...PROPS}
				renderCopy={() => (
					<button
						type="button"
						aria-label="Copy URL"
						className="touch-target size-6"
					/>
				)}
			/>,
		);

		const copy = screen.getAllByRole("button", { name: "Copy URL" })[1];
		const label = screen.getAllByRole("radio")[1].closest("label");
		if (!label) throw new Error("radio is not in a label");
		const reach = Number.parseFloat(getComputedStyle(copy, "::after").height);
		expect(reach).toBeGreaterThan(box(copy).height);
		const centre = box(copy).top + box(copy).height / 2;
		expect(centre - reach / 2).toBeGreaterThanOrEqual(box(label).bottom);
	});
});
