import { isPlainClick } from "@pockode/shared";
import { useRouter } from "@tanstack/react-router";
import type { Element } from "hast";
import {
	type ComponentPropsWithoutRef,
	type MouseEvent,
	useContext,
} from "react";
import { useRouteState } from "../../hooks/useRouteState";
import { overlayToNavigation } from "../../lib/navigation";
import { useWSStore } from "../../lib/wsStore";
import { resolveMarkdownLink } from "../../utils/markdownTarget";
import { heldImageHosts, MarkdownImageContext } from "./MarkdownImage";

type LinkProps = ComponentPropsWithoutRef<"a"> & {
	node?: Element;
};

/**
 * A link in rendered Markdown (docs/markdown-images-ui.md#links). Only a host
 * that can open files — one that passes `onOpenFile` — follows links inside
 * the app; anywhere else a link stays the plain `<a>` it was written as.
 */
export function MarkdownLink({ node, ...props }: LinkProps) {
	const { onOpenFile } = useContext(MarkdownImageContext);
	return onOpenFile ? <InAppLink {...props} /> : <HeldImageLink {...props} />;
}

// An external image inside a link waits for the reader, and has no button of
// its own there: a button may not nest in an <a>. So the link's first
// activation — a tap, or Enter, which is a click on the <a> — loads what it
// holds, and the next one follows it.
function HeldImageLink({
	href,
	onClick,
	children,
	...props
}: ComponentPropsWithoutRef<"a">) {
	const { allowHost } = useContext(MarkdownImageContext);
	return (
		<a
			{...props}
			href={href}
			onClick={(event) => {
				const hosts = heldImageHosts(event.currentTarget);
				if (hosts.length > 0) {
					event.preventDefault();
					for (const host of hosts) allowHost(host);
					return;
				}
				onClick?.(event);
			}}
		>
			{children}
		</a>
	);
}

function InAppLink({ href, ...props }: ComponentPropsWithoutRef<"a">) {
	const { baseDir } = useContext(MarkdownImageContext);
	const workDir = useWSStore((state) => state.workDir);
	if (href === undefined) return <HeldImageLink {...props} />;

	const target = resolveMarkdownLink(href, {
		baseDir,
		workDir,
		origin: window.location.origin,
	});
	switch (target.kind) {
		case "file":
			return <FileLink {...props} path={target.path} line={target.line} />;
		case "route":
			return <RouteLink {...props} href={target.href} />;
		case "external":
			return (
				<HeldImageLink
					{...props}
					href={target.url}
					target="_blank"
					rel="noopener noreferrer"
				/>
			);
		case "other":
			return <HeldImageLink {...props} href={target.href} />;
		case "unreachable":
			// No href at all: any address it could carry would only load the app
			// again — on a plain click, and on a middle click or a copied link
			// just the same. The title says why it does nothing.
			return (
				<HeldImageLink
					{...props}
					title={props.title ?? `Not something this app can open: ${href}`}
				/>
			);
	}
}

/**
 * A page of the app at `href`, which is also what a modified click, a middle
 * click or a copied link gets. A plain click goes there without a page load.
 */
function RouteLink({
	href,
	onClick,
	...props
}: ComponentPropsWithoutRef<"a"> & { href: string }) {
	const router = useRouter();
	return (
		<HeldImageLink
			{...props}
			href={href}
			onClick={(event: MouseEvent<HTMLAnchorElement>) => {
				onClick?.(event);
				if (event.defaultPrevented || !isPlainClick(event)) return;
				event.preventDefault();
				// Pushed: the reader went somewhere from the text and Back returns
				// to it, as Open in Files from an image does.
				router.navigate({ href });
			}}
		/>
	);
}

/**
 * A work-directory file, as the `file` overlay every host's `onOpenFile`
 * pushes — built here rather than called through it, because the `href` has to
 * be that same page's address and a plain click has to land exactly where a
 * middle click would. In a component of its own so that only a link to a file
 * reads the route.
 */
function FileLink({
	path,
	line,
	...props
}: ComponentPropsWithoutRef<"a"> & { path: string; line?: number }) {
	const router = useRouter();
	const { worktree, sessionId, viewWorktree } = useRouteState();
	// A session viewed from another worktree has no row in this one, which
	// would read its id as a deleted session and redirect; the shell's own
	// file opener leaves it off for the same reason.
	const session = viewWorktree === null ? sessionId : null;
	const href = router.buildLocation(
		overlayToNavigation({ type: "file", path, line }, worktree, session),
	).href;
	return <RouteLink {...props} href={href} />;
}
