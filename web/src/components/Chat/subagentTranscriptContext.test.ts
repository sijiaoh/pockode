import { describe, expect, it } from "vitest";
import { openerOrSuccessor } from "./subagentTranscriptContext";

function chat(html: string): HTMLElement {
	const root = document.createElement("div");
	root.innerHTML = html;
	document.body.replaceChildren(root);
	return root;
}

/** An opener for run `a` that has left the DOM, as an unmounted entry has. */
function goneOpener(): HTMLElement {
	const opener = document.createElement("button");
	opener.setAttribute("data-subagent-opener", "a");
	return opener;
}

const row = (body: string) =>
	`<div data-tool-use-id="a"><button id="row">Explore</button>${body}</div>`;

describe("openerOrSuccessor", () => {
	it("is the opener while it is still there", () => {
		const root = chat(row(""));
		const opener = root.querySelector<HTMLElement>("#row");
		expect(opener && openerOrSuccessor(opener, "a", root)).toBe(opener);
	});

	it("is the ⤢ now standing for the same run when the opener has gone", () => {
		const root = chat(
			row('<div><button id="open" data-subagent-opener="a">⤢</button></div>'),
		);
		expect(openerOrSuccessor(goneOpener(), "a", root)?.id).toBe("open");
	});

	// An agents-list entry opens a transcript without its row ever opening.
	it("is the run's row when its ⤢ is in a closed body or not drawn", () => {
		const closed = chat(
			row(
				'<div hidden><button id="open" data-subagent-opener="a">⤢</button></div>',
			),
		);
		expect(openerOrSuccessor(goneOpener(), "a", closed)?.id).toBe("row");
		const never = chat(row(""));
		expect(openerOrSuccessor(goneOpener(), "a", never)?.id).toBe("row");
	});

	// A place in the running-agents list passes from one agent to the next.
	it("is not an opener that now stands for another agent, but the agent's row, else its card", () => {
		const card = (rows: string) => `
			<button id="entry" data-subagent-opener="workflow_agent:wf:1:9"></button>
			<div id="card" data-workflow-phase="wf:1">${rows}</div>`;
		const opened = "workflow_agent:wf:1:3";
		const from = (root: HTMLElement) =>
			openerOrSuccessor(
				root.querySelector<HTMLElement>("#entry") ?? goneOpener(),
				opened,
				root,
			)?.id;
		expect(
			from(chat(card(`<button id="r" data-subagent-opener="${opened}">`))),
		).toBe("r");
		expect(from(chat(card("")))).toBe("card");
	});
});
