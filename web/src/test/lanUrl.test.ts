import { type LanAddress, lanUrl, preferredLanAddress } from "@pockode/shared";
import { describe, expect, it } from "vitest";

// lanAddresses lives in packages/shared, which has no test runner of its own;
// web is where it is consumed, so it is verified from here.

const WIFI: LanAddress = { ip: "192.168.1.5", interface: "en0", kind: "lan" };
const ETHERNET: LanAddress = { ip: "10.0.0.7", interface: "en7", kind: "lan" };

describe("lanUrl", () => {
	// The same address serves every node of a cluster, each on its own port.
	it("opens the given port on the address, over plain HTTP", () => {
		expect(lanUrl(WIFI, 9870)).toBe("http://192.168.1.5:9870");
		expect(lanUrl(WIFI, 9871)).toBe("http://192.168.1.5:9871");
	});
});

describe("preferredLanAddress", () => {
	// A phone that opened the cluster on its Wi-Fi address opens a node there
	// too, even when the machine's default route is its Ethernet.
	it("takes the address the page was opened on", () => {
		expect(preferredLanAddress([ETHERNET, WIFI], "192.168.1.5")).toBe(WIFI);
	});

	it("falls back to the best address for a page opened elsewhere", () => {
		expect(preferredLanAddress([ETHERNET, WIFI], "localhost")).toBe(ETHERNET);
		expect(preferredLanAddress([], "localhost")).toBeUndefined();
	});
});
