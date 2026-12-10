import { describe, expect, test } from "vitest";
import {
	activeRequest,
	itemsAwaitingApproval,
	type KnownChildThreads,
	recordChildThread,
	trackRequest,
	transcriptForThread,
} from "./reducer";
import type { ApprovalRequest, ThreadDetail } from "./types";

const childRequest: ApprovalRequest = {
	id: "child-request-1",
	method: "item/commandExecution/requestApproval",
	threadId: "child-9",
	turnId: "turn-9",
	itemId: "cmd-9",
	title: "Run ls",
	detail: "ls",
	reason: null,
};

function parentDetail(id: string): ThreadDetail {
	return {
		summary: {
			id,
			title: "notes",
			preview: "notes",
			status: "idle",
			updatedAt: 10,
			model: "gpt",
			cwd: "/work",
		},
		turns: [],
	};
}

describe("child approvals", () => {
	test("still hides approvals from unrelated threads", () => {
		const approvals = trackRequest([], {
			...childRequest,
			threadId: "thread-2",
		});
		expect(activeRequest(approvals, "thread-1", ["child-9"])).toBeNull();
	});

	test("keeps a child approval visible after the parent reopens", () => {
		let known: KnownChildThreads = {};
		known = recordChildThread(known, "thread-1", "child-9");
		const approvals = trackRequest([], childRequest);
		const reopened = transcriptForThread(parentDetail("thread-1"), known);
		expect(
			activeRequest(approvals, reopened.threadId, reopened.childThreadIds),
		).toStrictEqual(childRequest);
		expect(
			itemsAwaitingApproval(
				approvals,
				reopened.threadId,
				reopened.childThreadIds,
			).has("cmd-9"),
		).toBe(true);
	});

	test("scopes reopened child links to the reopened thread", () => {
		let known: KnownChildThreads = {};
		known = recordChildThread(known, "thread-1", "child-9");
		const reopened = transcriptForThread(parentDetail("thread-2"), known);
		expect(reopened.childThreadIds).toEqual([]);
	});
});
