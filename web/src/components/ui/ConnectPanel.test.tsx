import {
	ConnectPanel,
	type ConnectPanelProps,
	type LanAddress,
	type LanAddresses,
	MEDIA_QUERIES,
} from "@pockode/shared";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

// `ConnectPanel` lives in packages/shared, which has no test runner of its
// own; like `Sheet`, it is verified from web, which draws it. The design every
// case here holds is docs/connect-ui.md.

const REMOTE = "https://abc123.cloud.pockode.com";
const WIFI: LanAddress = { ip: "192.168.1.5", interface: "en0", kind: "lan" };
const ETHERNET: LanAddress = { ip: "10.0.0.7", interface: "en7", kind: "lan" };
const TAILNET: LanAddress = {
	ip: "100.101.102.103",
	interface: "utun4",
	kind: "tailscale",
};
const VPN: LanAddress = { ip: "10.8.0.2", interface: "utun9", kind: "vpn" };

const addresses = (...list: LanAddress[]): ConnectPanelProps["lan"] => ({
	kind: "addresses",
	lan: { addresses: list, port: 8080 } satisfies LanAddresses,
});

const originalMatchMedia = window.matchMedia;
function setWide(wide: boolean) {
	window.matchMedia = ((query: string) => ({
		...originalMatchMedia(query),
		matches: wide && query === MEDIA_QUERIES.atLeastRegular,
	})) as typeof window.matchMedia;
}

afterEach(() => {
	window.matchMedia = originalMatchMedia;
});

function props(overrides: Partial<ConnectPanelProps> = {}): ConnectPanelProps {
	return {
		remoteUrl: REMOTE,
		lan: addresses(WIFI, TAILNET),
		onRetryLan: () => {},
		pageHostname: "localhost",
		renderCopy: (url) => (
			<button type="button" aria-label={`Copy ${url}`}>
				⧉
			</button>
		),
		...overrides,
	};
}

/** The URL the drawn code encodes, or null when none is on screen. */
function codeFor(): string | null {
	const svg = document.querySelector("svg[role=img]");
	if (!svg || svg.closest("[hidden]")) return null;
	return svg.getAttribute("aria-label")?.replace(/^QR code for /, "") ?? null;
}

function caption(): string | null {
	return screen.queryByText("Scan to open")?.parentElement?.textContent ?? null;
}

function toggle(): HTMLElement {
	return screen.getByRole("button", { name: /QR code$/ });
}

describe("ConnectPanel", () => {
	describe("fold", () => {
		it("shows the code from the regular width up", () => {
			setWide(true);
			render(<ConnectPanel {...props()} />);

			expect(codeFor()).toBe(REMOTE);
			expect(toggle()).toHaveTextContent("Hide QR code");
			expect(toggle()).toHaveAttribute("aria-expanded", "true");
		});

		it("starts hidden below it, behind a button that controls a mounted box", () => {
			setWide(false);
			render(<ConnectPanel {...props()} />);

			expect(codeFor()).toBeNull();
			expect(toggle()).toHaveTextContent("Show QR code");
			expect(toggle()).toHaveAttribute("aria-expanded", "false");
			const controlled = document.getElementById(
				toggle().getAttribute("aria-controls") ?? "",
			);
			expect(controlled).toHaveAttribute("hidden");
		});

		it("is read once: a resize after mount does not take the choice back", () => {
			setWide(false);
			const { rerender } = render(<ConnectPanel {...props()} />);
			setWide(true);
			rerender(<ConnectPanel {...props({ remoteUrl: `${REMOTE}/` })} />);

			expect(codeFor()).toBeNull();
		});

		it("opens below the button on Show and closes on Hide", async () => {
			setWide(false);
			const user = userEvent.setup();
			render(<ConnectPanel {...props()} />);

			await user.click(toggle());
			expect(codeFor()).toBe(REMOTE);
			expect(toggle()).toHaveAttribute("aria-expanded", "true");
			const box = document.getElementById(
				toggle().getAttribute("aria-controls") ?? "",
			);
			if (!box) throw new Error("the code's box is not in the document");
			expect(
				toggle().compareDocumentPosition(box) &
					Node.DOCUMENT_POSITION_FOLLOWING,
			).toBeTruthy();

			await user.click(toggle());
			expect(codeFor()).toBeNull();
			expect(toggle()).toHaveAttribute("aria-expanded", "false");
		});

		it("draws no button when there is no row to encode", () => {
			render(
				<ConnectPanel
					{...props({ remoteUrl: "", lan: { kind: "reading" } })}
				/>,
			);
			expect(screen.queryByRole("button", { name: /QR code$/ })).toBeNull();
		});
	});

	describe("picking the address", () => {
		it("has no radios while the code is hidden, or with one row", async () => {
			setWide(false);
			const user = userEvent.setup();
			const { rerender } = render(<ConnectPanel {...props()} />);
			expect(screen.queryAllByRole("radio")).toHaveLength(0);

			await user.click(toggle());
			expect(screen.getAllByRole("radio")).toHaveLength(3);
			expect(screen.getByRole("radiogroup")).toHaveAccessibleName(
				"QR code shows",
			);

			rerender(<ConnectPanel {...props({ lan: addresses() })} />);
			expect(screen.queryAllByRole("radio")).toHaveLength(0);
			expect(codeFor()).toBe(REMOTE);
		});

		it("moves the code and its caption to the picked row, not to selected text", async () => {
			setWide(true);
			const user = userEvent.setup();
			render(<ConnectPanel {...props()} />);
			expect(caption()).toBe("Scan to open Remote");

			await user.click(screen.getByLabelText(/Tailscale/));
			expect(codeFor()).toBe("http://100.101.102.103:8080");
			expect(caption()).toBe("Scan to open Tailscale");

			await user.tripleClick(screen.getByText("http://192.168.1.5:8080"));
			expect(codeFor()).toBe("http://100.101.102.103:8080");
		});

		it("moves to the first row when the picked address goes", async () => {
			setWide(true);
			const user = userEvent.setup();
			const { rerender } = render(<ConnectPanel {...props()} />);
			await user.click(screen.getByLabelText(/Tailscale/));

			rerender(<ConnectPanel {...props({ lan: addresses(WIFI) })} />);
			expect(codeFor()).toBe(REMOTE);
			expect(screen.getByLabelText(/Remote/)).toBeChecked();
		});

		it("holds its row while the relay comes up and the list reorders", () => {
			setWide(true);
			const { rerender } = render(
				<ConnectPanel
					{...props({ remoteUrl: "", lan: addresses(WIFI, ETHERNET) })}
				/>,
			);
			expect(codeFor()).toBe("http://192.168.1.5:8080");

			rerender(<ConnectPanel {...props({ lan: addresses(ETHERNET, WIFI) })} />);
			expect(codeFor()).toBe("http://192.168.1.5:8080");
		});

		it("holds nothing while hidden: Show after the relay came up gives Remote", async () => {
			setWide(false);
			const user = userEvent.setup();
			const { rerender } = render(
				<ConnectPanel {...props({ remoteUrl: "" })} />,
			);
			await user.click(toggle());
			await user.click(toggle());

			rerender(<ConnectPanel {...props()} />);
			await user.click(toggle());
			expect(codeFor()).toBe(REMOTE);
		});
	});

	describe("rows", () => {
		it("names each row, with the interface on every row but Remote", () => {
			render(<ConnectPanel {...props()} />);

			expect(screen.getByText("Remote")).toBeInTheDocument();
			expect(screen.getByText("Local network")).toBeInTheDocument();
			expect(screen.getByText("en0")).toBeInTheDocument();
			expect(screen.getByText("utun4")).toBeInTheDocument();
		});

		// Loopback never reaches the list (server/internal/lanaddr drops it); what
		// the panel must not do is offer the page's own location.
		it("does not add the page's own origin", () => {
			render(<ConnectPanel {...props({ pageHostname: "localhost" })} />);
			expect(screen.queryByText(/localhost/)).toBeNull();
		});

		it("draws the whole URL selectable whether or not there is a copy control", () => {
			render(<ConnectPanel {...props({ renderCopy: () => null })} />);

			expect(screen.getByText(REMOTE)).toHaveClass("select-all");
			expect(screen.getByText("http://192.168.1.5:8080")).toHaveClass(
				"select-all",
			);
			expect(screen.queryByRole("button", { name: /^Copy/ })).toBeNull();
		});

		it("puts the frontend's copy control beside each URL", () => {
			render(<ConnectPanel {...props()} />);
			expect(
				screen.getByRole("button", { name: `Copy ${REMOTE}` }),
			).toBeInTheDocument();
		});
	});

	describe("the HTTP note", () => {
		const NOTE = /Local network links use plain HTTP/;

		it("is under a lan row", () => {
			render(<ConnectPanel {...props()} />);
			expect(screen.getByText(NOTE)).toBeInTheDocument();
		});

		it("is not said for tailscale or vpn rows alone", () => {
			render(<ConnectPanel {...props({ lan: addresses(TAILNET, VPN) })} />);
			expect(screen.queryByText(NOTE)).toBeNull();
		});
	});

	describe("states", () => {
		const OFF = /Remote access is off, so only devices/;
		const NONE = /No address another device can use/;
		const DEV = /don't open the development build/;

		it("says remote access is off under the LAN rows when there is no remote URL", () => {
			const { rerender } = render(
				<ConnectPanel {...props({ remoteUrl: "" })} />,
			);
			expect(screen.getByText(OFF)).toBeInTheDocument();

			rerender(<ConnectPanel {...props()} />);
			expect(screen.queryByText(OFF)).toBeNull();
		});

		it("shows a spinner while reading, beside the remote row or not", () => {
			const { rerender } = render(
				<ConnectPanel {...props({ lan: { kind: "reading" } })} />,
			);
			expect(
				screen.getByText("Reading network addresses…"),
			).toBeInTheDocument();
			expect(screen.getByText(REMOTE)).toBeInTheDocument();
			expect(screen.queryByText(OFF)).toBeNull();

			rerender(
				<ConnectPanel
					{...props({ remoteUrl: "", lan: { kind: "reading" } })}
				/>,
			);
			expect(
				screen.getByText("Reading network addresses…"),
			).toBeInTheDocument();
			expect(screen.getByText(OFF)).toBeInTheDocument();
		});

		it("says why a read failed and retries it", async () => {
			const user = userEvent.setup();
			const onRetryLan = vi.fn();
			render(
				<ConnectPanel
					{...props({
						remoteUrl: "",
						lan: { kind: "failed", error: "socket closed" },
						onRetryLan,
					})}
				/>,
			);
			expect(
				screen.getByText(
					"Couldn't read this machine's network addresses: socket closed",
				),
			).toBeInTheDocument();
			expect(screen.getByText(OFF)).toBeInTheDocument();

			await user.click(screen.getByRole("button", { name: "Retry" }));
			expect(onRetryLan).toHaveBeenCalledOnce();
		});

		it("draws only the remote row beside an empty list", () => {
			render(<ConnectPanel {...props({ lan: addresses() })} />);
			expect(screen.getByText(REMOTE)).toBeInTheDocument();
			expect(screen.queryByText(OFF)).toBeNull();
			expect(screen.queryByText(NONE)).toBeNull();
		});

		it("is one line, with no button, when there is no address at all", () => {
			render(<ConnectPanel {...props({ remoteUrl: "", lan: addresses() })} />);
			expect(screen.getByText(NONE)).toBeInTheDocument();
			expect(screen.queryByText(OFF)).toBeNull();
			expect(screen.queryByRole("button")).toBeNull();
		});

		it("replaces the LAN part in a dev build, and says nothing else without a remote URL", () => {
			const { rerender } = render(
				<ConnectPanel {...props({ lan: { kind: "dev" } })} />,
			);
			expect(screen.getByText(DEV)).toBeInTheDocument();
			expect(screen.getByText(REMOTE)).toBeInTheDocument();

			rerender(
				<ConnectPanel {...props({ remoteUrl: "", lan: { kind: "dev" } })} />,
			);
			expect(screen.getByText(DEV)).toBeInTheDocument();
			expect(screen.queryByText(OFF)).toBeNull();
			expect(screen.queryByText(NONE)).toBeNull();
			expect(screen.queryByRole("button")).toBeNull();
		});
	});
});
