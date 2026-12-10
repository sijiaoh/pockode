import { describe, expect, it } from "vitest";
import { workEventWording } from "./systemMessage";

describe("workEventWording", () => {
	it("names what happened, in the past tense", () => {
		expect(workEventWording("kickoff", { title: "Ship it" })).toEqual({
			label: "Started",
			summary: "Ship it",
		});
	});

	it("makes the step itself the action word", () => {
		expect(
			workEventWording("step_advance", {
				title: "Ship it",
				step: { current: 2, total: 3 },
			}),
		).toEqual({ label: "Step 2/3", summary: "Ship it" });
	});

	it("falls back when a step advance recorded no step", () => {
		expect(workEventWording("step_advance", { title: "Ship it" }).label).toBe(
			"Next step",
		);
	});

	it("names the child rather than the work the message went to", () => {
		expect(
			workEventWording("child_done", {
				title: "Parent story",
				child: { id: "c1", title: "Sub task" },
			}),
		).toEqual({ label: "Subtask done", summary: "Sub task" });
	});

	// Same rule as child_done, and for the same reason: the message went to the
	// parent but reports on a subtask.
	it("names the child for a stranded wait too", () => {
		expect(
			workEventWording("wait_stranded", {
				title: "Parent story",
				child: { id: "c1", title: "Sub task" },
			}),
		).toEqual({ label: "Wait cleared", summary: "Sub task" });
	});

	// And again for a subtask's question: the story is the receiver, the subtask
	// is what the line is about.
	it("names the child for a subtask's question", () => {
		expect(
			workEventWording("child_question", {
				title: "Parent story",
				child: { id: "c1", title: "Sub task" },
			}),
		).toEqual({ label: "Subtask asked", summary: "Sub task" });
	});

	it("names the child for a subtask's settled question", () => {
		expect(
			workEventWording("child_question_settled", {
				title: "Parent story",
				child: { id: "c1", title: "Sub task" },
			}),
		).toEqual({ label: "Question settled", summary: "Sub task" });
	});

	// A watcher is often a plain chat with no title of its own, and when it does
	// run a work, that title is not what the message is about.
	it("names the watched story for its news", () => {
		expect(
			workEventWording("watched_story_closed", {
				title: "Watcher's own work",
				story: { id: "s1", title: "Watched story" },
			}),
		).toEqual({ label: "Story done", summary: "Watched story" });
	});

	it("names the watched story for its settled question", () => {
		expect(
			workEventWording("watched_story_question_settled", {
				story: { id: "s1", title: "Watched story" },
			}),
		).toEqual({ label: "Question settled", summary: "Watched story" });
	});

	// Changes to the work the message went to: its own title is what the line
	// is about.
	it("names the updated work", () => {
		expect(workEventWording("work_updated", { title: "Ship it" })).toEqual({
			label: "Updated",
			summary: "Ship it",
		});
	});

	it("leaves an auto-continue's summary blank", () => {
		expect(workEventWording("auto_continue", { title: "Ship it" })).toEqual({
			label: "Continued",
			summary: "",
		});
	});

	it("falls back for an unknown subtype", () => {
		expect(workEventWording("something_new", undefined).label).toBe(
			"System Message",
		);
	});
});
