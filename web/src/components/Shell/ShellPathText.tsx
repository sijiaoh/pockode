/**
 * A directory that gives way from the left, as `PathLine` cuts a path: the
 * parents truncate first and the last segment only once they are gone, since
 * the end of a path is the part that says where it is. `full` is the tooltip
 * and what a screen reader hears.
 *
 * Not `ToolRow`'s `Detail`: its tail is capped at a share of a row-wide box,
 * and here the box is as wide as the path, so the cap cut paths with room
 * to spare.
 */
export default function ShellPathText({
	shown,
	full,
}: {
	shown: string;
	full: string;
}) {
	const slash = shown.lastIndexOf("/");
	const parents = shown.slice(0, slash + 1);
	const last = shown.slice(slash + 1);
	return (
		<span title={full} className="flex min-w-0">
			<span className="sr-only">{full}</span>
			<span aria-hidden="true" className="flex min-w-0">
				{parents && (
					<span className="min-w-0 shrink-[1000] truncate">{parents}</span>
				)}
				{last && <span className="min-w-0 truncate">{last}</span>}
			</span>
		</span>
	);
}
