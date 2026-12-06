import { connectTargets, type LanAddress } from "@pockode/shared";
import { describe, expect, it } from "vitest";

// connectTargets lives in packages/shared, which has no test runner of its own;
// web is where it is consumed, so it is verified from here.

const ETHERNET: LanAddress = { ip: "10.0.0.7", interface: "en7", kind: "lan" };
const WIFI: LanAddress = { ip: "192.168.1.5", interface: "en0", kind: "lan" };
const TAILNET: LanAddress = {
	ip: "100.101.102.103",
	interface: "utun4",
	kind: "tailscale",
};
const LAN = { addresses: [ETHERNET, WIFI, TAILNET], port: 8080 };
const REMOTE = "https://abc123.cloud.pockode.com";

const keys = (input: Parameters<typeof connectTargets>[0]) =>
	connectTargets(input).map((t) => t.key);

describe("connectTargets", () => {
	it("puts the remote URL first, then the LAN addresses in server order", () => {
		expect(
			connectTargets({ remoteUrl: REMOTE, lan: LAN, pageHostname: "x" }),
		).toEqual([
			{ key: "remote", kind: "remote", url: REMOTE },
			{
				key: "10.0.0.7",
				kind: "lan",
				url: "http://10.0.0.7:8080",
				interface: "en7",
			},
			{
				key: "192.168.1.5",
				kind: "lan",
				url: "http://192.168.1.5:8080",
				interface: "en0",
			},
			{
				key: "100.101.102.103",
				kind: "tailscale",
				url: "http://100.101.102.103:8080",
				interface: "utun4",
			},
		]);
	});

	it("leaves the remote row out when remote access is off", () => {
		expect(keys({ remoteUrl: "", lan: LAN, pageHostname: "x" })).toEqual([
			"10.0.0.7",
			"192.168.1.5",
			"100.101.102.103",
		]);
	});

	it("puts the address the page was opened on first among the LAN rows", () => {
		expect(
			keys({ remoteUrl: REMOTE, lan: LAN, pageHostname: "192.168.1.5" }),
		).toEqual(["remote", "192.168.1.5", "10.0.0.7", "100.101.102.103"]);
	});

	// A page opened through the relay has the relay's host, which no LAN
	// address matches.
	it("keeps the server's order for a page opened elsewhere", () => {
		expect(
			keys({
				remoteUrl: REMOTE,
				lan: LAN,
				pageHostname: "abc123.cloud.pockode.com",
			}),
		).toEqual(["remote", "10.0.0.7", "192.168.1.5", "100.101.102.103"]);
	});

	it("gives nothing when there is nothing to offer", () => {
		expect(
			connectTargets({ remoteUrl: "", lan: null, pageHostname: "x" }),
		).toEqual([]);
		expect(
			connectTargets({
				remoteUrl: "",
				lan: { addresses: [], port: 8080 },
				pageHostname: "x",
			}),
		).toEqual([]);
	});
});
