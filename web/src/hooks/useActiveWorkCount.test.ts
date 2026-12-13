import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { useWorkStore } from "../lib/workStore";
import type { WorkListItem } from "../types/work";
import {
	describeActiveWorkCount,
	useActiveWorkCount,
} from "./useActiveWorkCount";

const row = (overrides: Partial<WorkListItem>): WorkListItem => ({
	id: "w1",
	type: "task",
	title: "Rewire the lifecycle",
	status: "active",
	activity: "running",
	updated_at: "2026-03-04T00:00:00Z",
	...overrides,
});

const count = () => renderHook(() => useActiveWorkCount()).result.current;

describe("useActiveWorkCount", () => {
	beforeEach(() => {
		useWorkStore.getState().reset();
	});

	it("counts every story and task Pockode is driving, whatever its turn is doing", () => {
		useWorkStore.getState().setWorks([
			// A story waiting on its tasks is still being driven, and so are they.
			row({ id: "s1", type: "story", activity: "waiting_children" }),
			row({ id: "t1", story_id: "s1", activity: "running" }),
			row({ id: "t2", story_id: "s1", activity: "idle" }),
			row({ id: "t3", activity: "needs_permission" }),
		]);

		expect(count()).toBe(4);
	});

	it("leaves out works nobody is driving", () => {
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

describe("describeActiveWorkCount", () => {
	it("says what the badge shows, capped the same way", () => {
		expect(describeActiveWorkCount(1)).toBe("1 active work");
		expect(describeActiveWorkCount(3)).toBe("3 active works");
		expect(describeActiveWorkCount(120)).toBe("99+ active works");
	});
});
