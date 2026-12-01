import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { ROOTS, repoPath, STYLESHEETS, sourceFiles } from "./sourceScan";

// A modal `<dialog>` is drawn in the browser's top layer, above everything
// z-index can reach, and leaves the rest of the document inert. An overlay that
// covers the page from anywhere but `useOverlayRoot` (@pockode/shared) is drawn
// under such a dialog and cannot be pressed, while still holding its Back entry
// and the scroll lock. The shared hook is the one way above it, and only for a
// dialog shown with `showModalBelowOverlays` — so the rules below are what keep
// a new overlay, or a new modal dialog, from quietly going around it. jsdom has
// no top layer; what the root does in a real browser is held by
// src/components/ui/overlayRoot.browser.test.tsx and its siblings.

/**
 * Portals whose target is a slot inside the page rather than somewhere over
 * it. Content portalled there goes wherever the slot is — under a dialog with
 * it, or inside one with it — which is the point of a slot. Keyed by file, as
 * the portal's target expression.
 */
const IN_PAGE_PORTALS: Record<string, Record<string, string>> = {
	"web/src/components/Layout/PageHeader.tsx": {
		"target.element": "the app header's outlet for the page heading",
	},
	"web/src/components/Media/ImageStage.tsx": {
		toolbarStart: "the media viewer's own toolbar",
	},
	"web/src/components/Media/HtmlStage.tsx": {
		toolbarStart: "the media viewer's own toolbar",
	},
};

/**
 * Files with a `fixed` box that is part of the page, not drawn over it from
 * outside: it sits under a modal dialog the way the rest of the page does, and
 * nothing in a dialog can open it.
 */
const PAGE_FIXED: Record<string, string> = {
	"web/src/components/Layout/Sidebar.tsx":
		"the app shell's drawer — opened only from the shell's own header, which a modal dialog leaves inert",
};

/**
 * Files that put an element of their own straight into `<body>`, each for a
 * moment and never as something to look at.
 */
const BODY_APPENDS: Record<string, string> = {
	"web/src/lib/fileDownload.ts":
		"a hidden link, clicked and removed in the same task to start a download",
	"web/src/bench/streamingCost.bench.tsx":
		"the benchmark's own render container, outside the app",
};

/** Where the overlay root is made, the one place allowed to `showModal()`. */
const ROOT_MODULE = "packages/shared/src/hooks/useOverlayRoot.ts";

const files = ROOTS.flatMap(sourceFiles);

/**
 * The last argument of every `createPortal(...)` call — the container.
 *
 * Brackets are counted without reading strings, which JSX text could unbalance
 * only with a stray parenthesis; a portal whose target comes back garbled fails
 * loudly rather than passing, since a garbled target matches nothing allowed.
 */
function portalTargets(source: string): string[] {
	const out: string[] = [];
	for (const m of source.matchAll(/\bcreatePortal\(/g)) {
		let depth = 1;
		let lastComma = -1;
		let i = m.index + m[0].length;
		for (; i < source.length && depth > 0; i++) {
			const c = source[i];
			if ("([{".includes(c)) depth++;
			else if (")]}".includes(c)) depth--;
			else if (c === "," && depth === 1) lastComma = i;
		}
		const args = source.slice(lastComma + 1, i - 1).trim();
		// A trailing comma leaves an empty last argument; take the one before.
		out.push(
			args === ""
				? (source
						.slice(m.index + m[0].length, lastComma)
						.split(",")
						.at(-1)
						?.trim() ?? "")
				: args,
		);
	}
	return out;
}

/**
 * Lines with a `fixed` class (any variant: `sm:fixed`) or a fixed position in
 * a style, read from the file's own strings with its comments taken out — the
 * word is ordinary English in a comment. A class kept in a constant is caught
 * in the file that writes the string, which is the one to portal or list.
 *
 * Except `[&:modal]:fixed`: fixed only while the element is itself in the top
 * layer — a modal dialog, shown with `showModalBelowOverlays` (which the
 * `showModal()` check holds) so the overlays go above it, or the element of
 * the Fullscreen API, which `:modal` matches too and nothing here uses.
 */
function fixedLines(source: string): number[] {
	const code = source
		.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, " "))
		.replace(/(^|[^:"'`\w])\/\/[^\n]*/g, "$1")
		.replaceAll("[&:modal]:fixed", "");
	const out: number[] = [];
	code.split("\n").forEach((line, i) => {
		if (
			/["'`][^"'`]*(?<=["'`\s:])fixed(?=["'`\s])/.test(line) ||
			/position:\s*["'`]fixed/.test(line)
		) {
			out.push(i + 1);
		}
	});
	return out;
}

function isOverlayRoot(source: string, target: string): boolean {
	if (/^useOverlayRoot\(/.test(target)) return true;
	if (!/^[A-Za-z_$][\w$]*$/.test(target)) return false;
	return new RegExp(`\\bconst\\s+${target}\\s*=\\s*useOverlayRoot\\(`).test(
		source,
	);
}

describe("overlays and the top layer", () => {
	it("portals every overlay into the overlay root", () => {
		const faults = files.flatMap((file) => {
			const path = repoPath(file);
			const source = readFileSync(file, "utf8");
			return portalTargets(source)
				.filter(
					(target) =>
						!isOverlayRoot(source, target) &&
						IN_PAGE_PORTALS[path]?.[target] === undefined,
				)
				.map(
					(target) =>
						`${path}\n  createPortal into \`${target}\`: an overlay goes into \`useOverlayRoot(active)\` from @pockode/shared, or it is drawn under — and cannot be pressed over — a modal dialog. A slot inside the page belongs in IN_PAGE_PORTALS.`,
				);
		});
		expect(faults).toEqual([]);
	});

	// By file: a file that portals into the root is taken to draw its fixed
	// boxes there. Which element ends up inside the portal is more than a text
	// scan can tell, so a second, unportalled overlay in such a file is left to
	// review.
	it("draws nothing fixed over the page except from the overlay root", () => {
		const faults = files.flatMap((file) => {
			const path = repoPath(file);
			const source = readFileSync(file, "utf8");
			if (path === ROOT_MODULE || path in PAGE_FIXED) return [];
			if (portalTargets(source).some((t) => isOverlayRoot(source, t))) {
				return [];
			}
			return fixedLines(source).map(
				(line) =>
					`${path}:${line}\n  a fixed box outside the overlay root: covering the page from here leaves it under a modal dialog. Portal it into \`useOverlayRoot(active)\`, or list the file in PAGE_FIXED if it is part of the page.`,
			);
		});
		expect(faults).toEqual([]);
	});

	it("puts no fixed box over the page from a stylesheet", () => {
		const faults = Object.entries(STYLESHEETS)
			.filter(([, path]) =>
				/position:\s*fixed/.test(
					readFileSync(path, "utf8").replace(/\/\*[\s\S]*?\*\//g, ""),
				),
			)
			.map(([name]) => name);
		expect(faults).toEqual([]);
	});

	it("appends nothing to the body but the overlay root", () => {
		const faults = files
			.filter((file) => {
				const path = repoPath(file);
				return (
					path !== ROOT_MODULE &&
					!(path in BODY_APPENDS) &&
					/document\.body\.(append|appendChild|prepend|insertBefore|insertAdjacentElement|insertAdjacentHTML)\(/.test(
						readFileSync(file, "utf8"),
					)
				);
			})
			.map(
				(file) =>
					`${repoPath(file)}\n  appends to <body>: anything shown over the page goes through \`useOverlayRoot\``,
			);
		expect(faults).toEqual([]);
	});

	it("shows every modal dialog through showModalBelowOverlays", () => {
		const faults = files
			.filter(
				(file) =>
					repoPath(file) !== ROOT_MODULE &&
					/\.showModal\(/.test(readFileSync(file, "utf8")),
			)
			.map(
				(file) =>
					`${repoPath(file)}\n  calls showModal(): use \`showModalBelowOverlays(dialog)\` from @pockode/shared, or every overlay opened over this dialog is drawn under it`,
			);
		expect(faults).toEqual([]);
	});

	it("lists nothing that is no longer there", () => {
		const stale = [
			...Object.entries(IN_PAGE_PORTALS).flatMap(([path, targets]) => {
				const file = files.find((f) => repoPath(f) === path);
				const found = file ? portalTargets(readFileSync(file, "utf8")) : [];
				return Object.keys(targets)
					.filter((t) => !found.includes(t))
					.map((t) => `IN_PAGE_PORTALS: ${path} → ${t}`);
			}),
			...Object.keys(PAGE_FIXED)
				.filter((path) => !files.some((f) => repoPath(f) === path))
				.map((path) => `PAGE_FIXED: ${path}`),
			...Object.keys(BODY_APPENDS)
				.filter((path) => !files.some((f) => repoPath(f) === path))
				.map((path) => `BODY_APPENDS: ${path}`),
		];
		expect(stale).toEqual([]);
	});
});
