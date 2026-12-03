import type { Element, ElementContent, Root } from "hast";

/** Set on an image alone on its line; every other image is inline. */
export const BLOCK_IMAGE_PROPERTY = "dataMarkdownImageBlock";
/** Set on an image inside a link, which a tap follows instead of opening it. */
export const LINKED_IMAGE_PROPERTY = "dataMarkdownImageLinked";

function isWhitespace(node: ElementContent): boolean {
	return node.type === "text" && node.value.trim() === "";
}

/**
 * Marks each image of `parent` that stands alone on its line. A line ends at a
 * `<br>` — which is what `remark-breaks` makes of a newline — or at a newline
 * left in the text.
 */
function markBlockImages(parent: Element): void {
	let line: ElementContent[] = [];
	const endLine = () => {
		const content = line.filter((node) => !isWhitespace(node));
		const only = content[0];
		if (
			content.length === 1 &&
			only.type === "element" &&
			only.tagName === "img"
		) {
			only.properties[BLOCK_IMAGE_PROPERTY] = true;
		}
		line = [];
	};
	for (const child of parent.children) {
		if (child.type === "element" && child.tagName === "br") {
			endLine();
		} else if (child.type === "text" && child.value.includes("\n")) {
			child.value.split("\n").forEach((part, i) => {
				if (i > 0) endLine();
				line.push({ type: "text", value: part });
			});
		} else {
			line.push(child);
		}
	}
	endLine();
}

/**
 * Drops the line break after each block image: the image is a box of its own,
 * so the next line starts below it anyway, and a `<br>` leading that line
 * would draw an empty one.
 */
function dropBreaksAfterBlockImages(parent: Element): void {
	let afterBlock = false;
	parent.children = parent.children.filter((child) => {
		if (afterBlock && child.type === "element" && child.tagName === "br") {
			afterBlock = false;
			return false;
		}
		if (!isWhitespace(child)) {
			afterBlock =
				child.type === "element" &&
				child.tagName === "img" &&
				child.properties[BLOCK_IMAGE_PROPERTY] === true;
		}
		return true;
	});
}

function walk(parent: Root | Element, inLink: boolean): void {
	for (const child of parent.children) {
		if (child.type !== "element") continue;
		const linked = inLink || child.tagName === "a";
		if (child.tagName === "img" && linked) {
			child.properties[LINKED_IMAGE_PROPERTY] = true;
		}
		// Only paragraphs and list items: a table cell or a heading is where a
		// README puts small images, so an image there is inline even alone.
		if (child.tagName === "p" || child.tagName === "li") {
			markBlockImages(child);
			dropBreaksAfterBlockImages(child);
		}
		walk(child, linked);
	}
}

/**
 * Decides each image's shape from where it stands in the text, so it is known
 * on the first frame rather than when the bytes arrive
 * (docs/markdown-images-ui.md#block-or-inline).
 */
export function rehypeMarkdownImages() {
	return (tree: Root) => walk(tree, false);
}
