import type { ShellName } from "./shellName";

/**
 * A Shell's name in an element that truncates it: cut by the element, at the
 * end, the whole name its tooltip (docs/shell-ui.md#a-shells-name).
 */
export default function ShellNameText({
	name,
	className = "",
}: {
	name: ShellName;
	className?: string;
}) {
	return (
		<span
			title={name.text}
			className={`${className} ${name.command ? "font-mono" : ""}`.trim()}
		>
			{name.text}
		</span>
	);
}
