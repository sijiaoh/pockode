import type { ConnectPanelLan, LanAddress } from "@pockode/shared";
import { describe, expect, it } from "vitest";
import { nodeOpen } from "./nodeOpen";

const WIFI: LanAddress = { ip: "192.168.1.5", interface: "en0", kind: "lan" };
const TAILNET: LanAddress = {
	ip: "100.64.0.3",
	interface: "utun4",
	kind: "tailscale",
};

const addresses = (...list: LanAddress[]): ConnectPanelLan => ({
	kind: "addresses",
	lan: { addresses: list, port: 9871 },
});
const http = (hostname: string) => ({ protocol: "http:", hostname });
const RELAY = { protocol: "https:", hostname: "cluster.example" };

const port = 9870;
const remote_url = "https://my-app.example";

describe("nodeOpen on an http: page", () => {
	it.each([
		["localhost", "http://localhost:9870"],
		["192.168.1.5", "http://192.168.1.5:9870"],
		// A name the list cannot hold: the page has just proved it reaches the machine.
		["mac.local", "http://mac.local:9870"],
		["[fe80::1]", "http://[fe80::1]:9870"],
	])(
		"on %s opens the node at the page's own hostname, never the relay",
		(hostname, url) => {
			expect(
				nodeOpen({ port, remote_url }, addresses(WIFI), http(hostname)),
			).toEqual({ kind: "open", url });
		},
	);

	it("needs no LAN read", () => {
		expect(nodeOpen({ port }, { kind: "reading" }, http("localhost"))).toEqual({
			kind: "open",
			url: "http://localhost:9870",
		});
	});

	it("has nothing to open without a port", () => {
		expect(nodeOpen({}, addresses(WIFI), http("localhost"))).toEqual({
			kind: "unreachable",
		});
	});
});

describe("nodeOpen on an https: page", () => {
	it("opens the relay URL with the preferred LAN address beside it", () => {
		expect(
			nodeOpen({ port, remote_url }, addresses(TAILNET, WIFI), RELAY),
		).toEqual({
			kind: "open",
			url: remote_url,
			lan: { url: "http://100.64.0.3:9870", title: "Tailscale" },
		});
	});

	it.each<[string, ConnectPanelLan]>([
		["while the list is read", { kind: "reading" }],
		["when the read failed", { kind: "failed", error: "boom" }],
		["with no address", addresses()],
		["in a dev build", { kind: "dev" }],
	])("opens the relay URL alone %s", (_, lan) => {
		expect(nodeOpen({ port, remote_url }, lan, RELAY)).toEqual({
			kind: "open",
			url: remote_url,
		});
	});

	it("opens the preferred LAN URL when the node has no relay URL", () => {
		expect(nodeOpen({ port }, addresses(WIFI, TAILNET), RELAY)).toEqual({
			kind: "open",
			url: "http://192.168.1.5:9870",
		});
	});

	it("waits for the list before saying there is no address", () => {
		expect(nodeOpen({ port }, { kind: "reading" }, RELAY)).toEqual({
			kind: "reading",
		});
	});

	it.each<[string, ConnectPanelLan]>([
		["the read failed", { kind: "failed", error: "boom" }],
		["the machine is on no network", addresses()],
	])("has no address to open when %s", (_, lan) => {
		expect(nodeOpen({ port }, lan, RELAY)).toEqual({ kind: "unreachable" });
	});
});
