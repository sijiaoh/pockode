import { useCoverPage } from "@pockode/shared";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ScrollRestorationContext } from "../../hooks/useScrollRestoration";
import { overlayToNavigation } from "../../lib/navigation";
import FileEditor from "./FileEditor";

const layout = vi.hoisted(() => ({ expanded: false, finePointer: false }));

vi.mock("@pockode/shared", async (importOriginal) => ({
	...(await importOriginal<typeof import("@pockode/shared")>()),
	useIsExpanded: () => layout.expanded,
	useHasFinePointer: () => layout.finePointer,
}));

const writeFile = vi.fn();
const goToParent = vi.fn();

vi.mock("../../lib/wsStore", () => ({
	useWSStore: (selector: (state: unknown) => unknown) =>
		selector({ actions: { writeFile } }),
}));

// One object across renders, as react-query's: a new one re-runs the editor's
// initialisation and drops what was typed.
const contents = vi.hoisted(() => ({
	data: {
		type: "file",
		name: "app.ts",
		path: "src/app.ts",
		size: 12,
		mime: "text/plain; charset=utf-8",
		content: "const a = 1;",
		encoding: "text",
	},
	isLoading: false,
	error: null,
}));

vi.mock("../../hooks/useContents", () => ({
	contentsQueryKey: (path: string) => ["contents", path],
	useContents: () => contents,
}));

vi.mock("../../hooks/useGoToParent", () => ({
	useGoToParent: () => goToParent,
}));

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
	useNavigate: () => navigate,
}));

vi.mock("../../hooks/useRouteState", () => ({
	useCurrentWorktree: () => "",
	useRouteState: () => ({ sessionId: null }),
}));

vi.mock("../Layout/PageHeader", () => ({
	FilePageHeader: () => <header />,
}));

function renderEditor(keyboardUp = false) {
	const queryClient = new QueryClient();
	const ui = (beside?: ReactNode) => (
		<QueryClientProvider client={queryClient}>
			{beside}
			<FileEditor path="src/app.ts" onBack={vi.fn()} keyboardUp={keyboardUp} />
		</QueryClientProvider>
	);
	const { rerender } = render(ui());
	return { rerender: (beside?: ReactNode) => rerender(ui(beside)) };
}

function Cover() {
	useCoverPage(true, { onBack: () => {} });
	return null;
}

const precedes = (a: Node, b: Node) =>
	Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
const editor = () => screen.getByRole("textbox");
const button = (name: string) => screen.getByRole("button", { name });

describe("FileEditor", () => {
	beforeEach(() => {
		layout.expanded = false;
		layout.finePointer = false;
	});
	afterEach(() => {
		vi.clearAllMocks();
	});

	describe("where its actions are", () => {
		it("leads with View and ends with Save", () => {
			renderEditor();
			expect(precedes(button("View"), button("Save"))).toBe(true);
		});

		it("puts them under the editor below expanded", () => {
			renderEditor();
			expect(precedes(editor(), button("Save"))).toBe(true);
		});

		it("puts them above the editor at expanded, keyboard or not", () => {
			layout.expanded = true;
			renderEditor(true);
			expect(precedes(button("Save"), editor())).toBe(true);
		});

		// The composer's keyboard, not the editor's: typing in the file is what
		// Save is for.
		it("takes them off a phone while the composer has the keyboard", () => {
			renderEditor(true);
			expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
			expect(screen.queryByRole("button", { name: "View" })).toBeNull();
		});
	});

	describe("focus on entry", () => {
		beforeEach(() => {
			layout.finePointer = true;
		});

		it("puts the caret at the start of the file once it has loaded", () => {
			const file = contents.data;
			contents.data = undefined as unknown as typeof file;
			contents.isLoading = true;
			try {
				const { rerender } = renderEditor();
				contents.data = file;
				contents.isLoading = false;
				rerender();
				expect(editor()).toHaveFocus();
				expect(editor()).toHaveProperty("selectionEnd", 0);
			} finally {
				contents.data = file;
				contents.isLoading = false;
			}
		});

		// Entered from the view, which has the file cached already.
		it("puts the caret at the start of a file that is already there", () => {
			renderEditor();
			expect(editor()).toHaveFocus();
			expect(editor()).toHaveProperty("selectionEnd", 0);
		});

		// The caret would be at the top, off screen from where the page is put
		// back.
		it("leaves a return to the editor where it was left", () => {
			const saved = new Map([["entry:page", 120]]);
			const memory = {
				get: (entry: string, id: string) => saved.get(`${entry}:${id}`),
				set: (entry: string, id: string, top: number) => {
					saved.set(`${entry}:${id}`, top);
				},
			};
			render(
				<ScrollRestorationContext value={{ memory, entry: "entry" }}>
					<QueryClientProvider client={new QueryClient()}>
						<FileEditor path="src/app.ts" onBack={vi.fn()} />
					</QueryClientProvider>
				</ScrollRestorationContext>,
			);
			expect(editor()).not.toHaveFocus();
		});

		it("leaves a phone's keyboard down until the file is tapped", () => {
			layout.finePointer = false;
			renderEditor();
			expect(editor()).not.toHaveFocus();
		});

		it("does not take focus from a control that holds it", () => {
			const file = contents.data;
			contents.data = undefined as unknown as typeof file;
			contents.isLoading = true;
			try {
				const { rerender } = renderEditor();
				const composer = <input aria-label="Composer" />;
				rerender(composer);
				screen.getByRole("textbox", { name: "Composer" }).focus();
				contents.data = file;
				contents.isLoading = false;
				rerender(composer);
				expect(screen.getByRole("textbox", { name: "Composer" })).toHaveFocus();
			} finally {
				contents.data = file;
				contents.isLoading = false;
			}
		});

		it("does not take focus under a layer drawn over the page", () => {
			const file = contents.data;
			contents.data = undefined as unknown as typeof file;
			contents.isLoading = true;
			try {
				const { rerender } = renderEditor();
				rerender(<Cover />);
				contents.data = file;
				contents.isLoading = false;
				rerender(<Cover />);
				expect(editor()).not.toHaveFocus();
			} finally {
				contents.data = file;
				contents.isLoading = false;
			}
		});
	});

	it("saves the buffer, busy while it does, then goes to the view", async () => {
		const user = userEvent.setup();
		let finish = () => {};
		writeFile.mockImplementation(
			() =>
				new Promise<void>((resolve) => {
					finish = resolve;
				}),
		);
		renderEditor();

		await user.type(editor(), "!");
		await user.click(button("Save"));

		const saving = button("Saving…");
		expect(saving).toHaveAttribute("aria-busy", "true");
		expect(saving).toBeDisabled();
		expect(writeFile).toHaveBeenCalledWith("src/app.ts", "const a = 1;!");

		finish();
		await vi.waitFor(() => expect(goToParent).toHaveBeenCalled());
	});

	it("sends a link that cannot be followed back to the viewer, which shows it", () => {
		const file = contents.data;
		contents.data = {
			name: "app.ts",
			type: "link",
			path: "src/app.ts",
			link: { target: "missing.ts", state: "broken" },
		} as unknown as typeof file;
		try {
			renderEditor();
			expect(navigate).toHaveBeenCalledWith(
				overlayToNavigation({ type: "file", path: "src/app.ts" }, "", null, {
					replace: true,
				}),
			);
		} finally {
			contents.data = file;
		}
	});
});
