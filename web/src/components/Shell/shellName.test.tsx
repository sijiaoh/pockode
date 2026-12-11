import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	resetShellStore,
	shellActions,
	useShellStore,
} from "../../lib/shellStore";
import type { ShellListItem } from "../../types/shell";
import { shellName, useShellName } from "./shellName";

const ROOT = "/Users/me/pockode";

const item = (extra: Partial<ShellListItem> = {}): ShellListItem => ({
	id: "s1",
	created_at: "2026-12-10T09:00:00Z",
	process: "ready",
	ended: false,
	cwd: ROOT,
	...extra,
});

describe("shellName", () => {
	it.each([
		[ROOT, "pockode"],
		[`${ROOT}/web/src`, "src"],
		["/tmp/x", "x"],
		["/", "/"],
	])("names a Shell in %s after %s", (cwd, name) => {
		expect(shellName(item({ cwd }), true)).toEqual({
			text: name,
			command: false,
		});
	});

	it("names a busy Shell after its command, whole, once it may", () => {
		const busy = item({ process: "busy", command: "FOO=1 npm test" });
		expect(shellName(busy, true)).toEqual({
			text: "FOO=1 npm test",
			command: true,
		});
		expect(shellName(busy, false).text).toBe("pockode");
		// A line Pockode did not write has no command to be named after.
		expect(shellName(item({ process: "busy" }), true).text).toBe("pockode");
	});
});

function Name({ id = "s1" }: { id?: string }) {
	const shell = useShellStore((s) => s.list.shells.find((x) => x.id === id));
	const name = useShellName(shell ?? null);
	return <p>{name?.text}</p>;
}

describe("useShellName", () => {
	beforeEach(() => {
		resetShellStore();
		vi.useFakeTimers();
	});
	afterEach(() => vi.useRealTimers());

	const update = (shell: ShellListItem) =>
		act(() =>
			shellActions.listChanged({ id: "x", operation: "update", shell }),
		);

	it("takes a command only after a second busy, and gives it back at once", () => {
		shellActions.listSubscribed({ supported: true, shells: [item()] }, "");
		render(<Name />);
		expect(screen.getByText("pockode")).toBeInTheDocument();

		update(item({ process: "busy", command: "ls" }));
		expect(screen.getByText("pockode")).toBeInTheDocument();
		act(() => vi.advanceTimersByTime(999));
		expect(screen.getByText("pockode")).toBeInTheDocument();
		act(() => vi.advanceTimersByTime(1));
		expect(screen.getByText("ls")).toBeInTheDocument();

		// Another command starts the count again.
		update(item({ process: "busy", command: "make" }));
		expect(screen.getByText("pockode")).toBeInTheDocument();

		update(item({ cwd: `${ROOT}/web` }));
		expect(screen.getByText("web")).toBeInTheDocument();
	});

	it("names a Shell already busy when the list answers after its command at once", () => {
		shellActions.listSubscribed(
			{
				supported: true,
				shells: [item({ process: "busy", command: "npm run dev" })],
			},
			"",
		);
		render(<Name />);
		expect(screen.getByText("npm run dev")).toBeInTheDocument();
	});
});
