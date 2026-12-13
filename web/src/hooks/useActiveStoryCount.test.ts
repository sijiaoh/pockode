import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { useWorkStore } from "../lib/workStore";
import type { WorkListItem } from "../types/work";
import {
	describeActiveStoryCount,
	useActiveStoryCount,
} from "./useActiveStoryCount";

const row = (overrides: Partial<WorkListItem>): WorkListItem => ({
	id: "w1",
	type: "story",
	title: "Rewire the lifecycle",
	status: "active",
	activity: "running",
	updated_at: "2026-03-04T00:00:00Z",
	...overrides,
});

const count = () => renderHook(() => useActiveStoryCount()).result.current;

describe("useActiveStoryCount", () => {
	beforeEach(() => {
		useWorkStore.getState().reset();
	});

	it("counts every story Pockode is driving, whatever its turn is doing", () => {
		useWorkStore.getState().setWorks([
			// A story waiting on its tasks is still being driven.
			row({ id: "s1", activity: "waiting_children" }),
			row({ id: "s2", activity: "idle" }),
			row({ id: "s3", activity: "needs_permission" }),
		]);

		expect(count()).toBe(3);
	});

	it("leaves out tasks, however many are running", () => {
		useWorkStore
			.getState()
			.setWorks([
				row({ id: "s1", activity: "waiting_children" }),
				row({ id: "t1", type: "task", story_id: "s1" }),
				row({ id: "t2", type: "task", story_id: "s1" }),
			]);

		expect(count()).toBe(1);
	});

	it("leaves out stories nobody is driving", () => {
		useWorkStore
			.getState()
			.setWorks([
				row({ id: "o", status: "open", activity: "open" }),
				row({ id: "s", status: "stopped", activity: "stopped" }),
				row({ id: "c", status: "closed", activity: "closed" }),
			]);

		expect(count()).toBe(0);
	});

	it("keeps the last count when a refresh fails", () => {
		useWorkStore.getState().setWorks([row({})]);
		useWorkStore.getState().setError("socket closed");

		expect(count()).toBe(1);
	});
});

describe("describeActiveStoryCount", () => {
	it("says what the badge shows, capped the same way", () => {
		expect(describeActiveStoryCount(1)).toBe("1 active story");
		expect(describeActiveStoryCount(3)).toBe("3 active stories");
		expect(describeActiveStoryCount(120)).toBe("99+ active stories");
	});
});
