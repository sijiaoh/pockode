import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { describe, expect, it } from "vitest";
import { parse } from "yaml";

// The supported browser floor is written once, in the public messaging source,
// and is not a choice of ours: it is the strictest of the toolchain's floors.
// Two tools set one. Vite transpiles scripts and stylesheets for its default
// target (neither config pins build.target or build.cssTarget), and Tailwind
// compiles its CSS for browser versions of its own. An upgrade of either moves
// its floor without touching anything here, and the copy would go on promising
// the old one. So this reads both from each frontend's real toolchain and holds
// the written floor to the stricter version per browser.

const MESSAGING = "../site/data/messaging.yaml";
const PROJECTS = { web: ".", "web-cluster": "../web-cluster" };

/** Browser id (Vite's target name) → version, e.g. `firefox` → `128`. */
type Floor = Record<string, string>;

function writtenFloor(): Floor {
	const { browsers } = parse(
		readFileSync(resolve(process.cwd(), MESSAGING), "utf8"),
	) as { browsers: { id: string; version: string | number }[] };
	return Object.fromEntries(browsers.map((b) => [b.id, String(b.version)]));
}

// Vite's target may also be a single string or `false` (no transpiling); an
// entry that names no browser version is kept whole, so it shows up as a
// mismatch rather than vanishing.
function viteFloor(target: string | string[] | false): Floor {
	return Object.fromEntries(
		[target]
			.flat()
			.map(String)
			.map((t) => {
				const m = /^([a-z_]+)(\d+(?:\.\d+)*)$/.exec(t);
				return m ? [m[1], m[2]] : [t, ""];
			}),
	);
}

async function viteFloors(root: string): Promise<{ js: Floor; css: Floor }> {
	const vitePath = createRequire(resolve(root, "package.json")).resolve("vite");
	const vite: typeof import("vite") = await import(
		pathToFileURL(vitePath).href
	);
	const config = await vite.resolveConfig(
		{ root, configFile: resolve(root, "vite.config.ts"), logLevel: "silent" },
		"build",
		"production",
	);
	return {
		js: viteFloor(config.build.target),
		css: viteFloor(config.build.cssTarget),
	};
}

// Tailwind does not export its targets: they are a literal in
// @tailwindcss/node's `optimize`, in Lightning CSS's encoding (major << 16 |
// minor << 8 | patch) and browser names (`ios_saf` is Vite's `ios`). This reads
// the copy that the project's own @tailwindcss/vite loads, and fails rather
// than passing on nothing when the literal is no longer there.
function tailwindFloor(root: string): Floor {
	const plugin = createRequire(resolve(root, "package.json")).resolve(
		"@tailwindcss/vite",
	);
	const node = createRequire(plugin).resolve("@tailwindcss/node");
	const literals = [
		...readFileSync(node, "utf8").matchAll(/targets:\{([^}]*)\}/g),
	];
	expect(
		literals,
		`expected exactly one \`targets:{…}\` literal in ${node}; Tailwind's build changed, so update how this test reads Tailwind's browser floor`,
	).toHaveLength(1);
	return Object.fromEntries(
		literals[0][1].split(",").map((entry) => {
			const [name, expr] = entry.split(":");
			const encoded = expr
				.split("|")
				.map((term) => term.split("<<").map(Number))
				.reduce((sum, [n, shift = 0]) => sum | (n << shift), 0);
			const parts = [encoded >> 16, (encoded >> 8) & 0xff, encoded & 0xff];
			while (parts.length > 1 && parts[parts.length - 1] === 0) parts.pop();
			return [name === "ios_saf" ? "ios" : name, parts.join(".")];
		}),
	);
}

function newer(a: string, b: string): string {
	const pa = a.split(".").map(Number);
	const pb = b.split(".").map(Number);
	for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
		const d = (pa[i] ?? 0) - (pb[i] ?? 0);
		if (d !== 0) return d > 0 ? a : b;
	}
	return a;
}

function strictest(...floors: Floor[]): Floor {
	const result: Floor = {};
	for (const floor of floors) {
		for (const [id, version] of Object.entries(floor)) {
			result[id] = id in result ? newer(result[id], version) : version;
		}
	}
	return result;
}

describe("the documented browser floor", () => {
	it.each(Object.entries(PROJECTS))(
		"is the strictest of %s's toolchain floors",
		async (name, dir) => {
			const root = resolve(process.cwd(), dir);
			const vite = await viteFloors(root);
			const tailwind = tailwindFloor(root);
			const written = writtenFloor();
			expect(
				written,
				`site/data/messaging.yaml \`browsers\` says ${JSON.stringify(written)}, but ${name}'s toolchain floors are ` +
					`Vite build.target ${JSON.stringify(vite.js)}, Vite build.cssTarget ${JSON.stringify(vite.css)} and Tailwind ${JSON.stringify(tailwind)}. ` +
					"Update `browsers` there to the newest version each browser gets from any of them; every page that states the floor reads it. " +
					"If a vite.config now pins build.target or build.cssTarget, that is a new floor to write there too.",
			).toEqual(strictest(vite.js, vite.css, tailwind));
		},
		30_000,
	);
});
