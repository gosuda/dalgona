import { describe, expect, test } from "vitest";
import {
	effectiveWaitingThreadIds,
	groupThreadsByProject,
	projectKey,
	projectLabels,
} from "#lib/sidebar.ts";
import type { ThreadSummary } from "#lib/types.ts";

function makeThread(
	id: string,
	overrides: Partial<ThreadSummary> = {},
): ThreadSummary {
	return {
		id,
		title: `Thread ${id}`,
		preview: "",
		status: "idle",
		updatedAt: 1,
		model: null,
		cwd: "/work/app",
		...overrides,
	};
}

describe("sidebar project grouping and triage", () => {
	test("groups threads by normalized cwd and disambiguates duplicate basenames", () => {
		const threads = [
			makeThread("t1", { cwd: "/home/dev/api/" }),
			makeThread("t2", { cwd: "/home/dev/web" }),
			makeThread("t3", { cwd: "/home/dev/api" }),
			makeThread("t4", { cwd: "/srv/other/api" }),
		];
		const groups = groupThreadsByProject(threads, {
			query: "",
			waitingOnly: false,
			waitingThreadIds: new Set(),
		});
		expect(
			groups.map((group) => [group.label, group.threads.map((t) => t.id)]),
		).toEqual([
			["dev/api", ["t1", "t3"]],
			["web", ["t2"]],
			["other/api", ["t4"]],
		]);
		expect(projectKey("/work/app///")).toBe("/work/app");
		expect(projectKey("")).toBe("");
		expect(projectLabels([""]).get("")).toBe("Workspace");
	});

	test("never hides waiting threads even when inline filter does not match", () => {
		const threads = [
			makeThread("t1", { title: "Alpha build", cwd: "/work/a" }),
			makeThread("t2", { title: "Beta deploy", cwd: "/work/b" }),
			makeThread("t3", {
				title: "Gamma fix",
				cwd: "/work/b",
				status: "active",
				activeFlags: ["waitingOnApproval"],
			}),
		];
		const groups = groupThreadsByProject(threads, {
			query: "alpha",
			waitingOnly: false,
			waitingThreadIds: new Set(["t2"]),
		});
		expect(groups.map((group) => group.threads.map((t) => t.id))).toEqual([
			["t1"],
			["t2", "t3"],
		]);
		expect(groups[1]?.waitingCount).toBe(2);
	});

	test("waiting toggle filters out non-waiting threads while keeping all waiting threads", () => {
		const threads = [
			makeThread("t1", { title: "Idle work" }),
			makeThread("t2", { title: "Needs input" }),
			makeThread("t3", {
				title: "Flagged waiting",
				status: "active",
				activeFlags: ["waitingOnUserInput"],
			}),
		];
		const groups = groupThreadsByProject(threads, {
			query: "nomatch",
			waitingOnly: true,
			waitingThreadIds: new Set(["t2"]),
		});
		expect(groups).toHaveLength(1);
		expect(groups[0]?.threads.map((t) => t.id)).toEqual(["t2", "t3"]);
	});

	test("bubbles subagent waiting attention up to ancestor root threads safely", () => {
		const threads = [
			makeThread("root"),
			makeThread("child"),
			makeThread("grandchild"),
			makeThread("other"),
		];
		const attention = effectiveWaitingThreadIds(
			threads,
			[{ threadId: "grandchild" }],
			{
				root: ["child"],
				child: ["grandchild"],
				grandchild: ["root"],
			},
		);
		expect([...attention.waiting].sort()).toEqual([
			"child",
			"grandchild",
			"root",
		]);
		expect([...attention.bubbled].sort()).toEqual(["child", "root"]);
		expect(attention.waiting.has("other")).toBe(false);
	});
});
