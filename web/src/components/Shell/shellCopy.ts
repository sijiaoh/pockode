import type { ShellListItem } from "../../types/shell";

/**
 * The words of the Delete confirmation (docs/shell-ui.md#deleting-a-shell):
 * no name, which may be a command too long for a title.
 */
export const DELETE_SHELL_TITLE = "Delete this shell?";

/**
 * Read from the Shell's list item, which the row and the page both hold; the
 * queue is not mentioned, because the row does not know it.
 */
export function deleteShellMessage(
	shell: Pick<ShellListItem, "process" | "command">,
): string {
	switch (shell.process) {
		case "busy":
			return shell.command
				? `Its history is deleted. ${shell.command} is running and will be stopped.`
				: "Its history is deleted. The running command will be stopped.";
		case "starting":
			return "Its history is deleted. Its shell is starting and will be stopped.";
		default:
			return "Its history is deleted.";
	}
}

/** Said where the press was made (docs/shell-ui.md#creating). */
export const WORKTREE_DELETING_MESSAGE = "This worktree is being deleted.";
