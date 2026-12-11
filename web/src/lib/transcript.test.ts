import { describe, expect, test } from "vitest";
import {
	changedFilesTotals,
	collectChangedFiles,
	consequenceGroupSummary,
	createTranscriptGrouper,
	filterChangedFiles,
	findTranscriptMatches,
	groupConsequence,
	smartGroupTranscript,
	toolConsequence,
	transcriptEntryKey,
} from "#lib/transcript.ts";
import type { TranscriptItem } from "#lib/types.ts";

const readCall = (
	id: string,
	name = "read_file",
): Extract<TranscriptItem, { readonly kind: "toolCall" }> => ({
	id,
	kind: "toolCall",
	name,
	arguments: { path: `${id}.ts` },
	output: `contents of ${id}`,
	status: "completed",
	durationMs: 20,
});

const cmdCall: TranscriptItem = {
	id: "cmd-1",
	kind: "commandExecution",
	command: "go test ./...",
	output: "ok",
	status: "completed",
	exitCode: 0,
	durationMs: 400,
};

const editCall: TranscriptItem = {
	id: "fc-1",
	turnId: "turn-1",
	kind: "fileChange",
	changes: [
		{
			path: "web/src/app.css",
			kind: "update",
			diff: "@@ -1 +1 @@\n-old\n+new\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		},
	],
	status: "completed",
	review: null,
};

const otherTool: TranscriptItem = {
	id: "t-1",
	kind: "toolCall",
	name: "todo",
	arguments: {},
	output: "saved",
	status: "completed",
	durationMs: null,
};

describe("consequence-named smart tool grouping", () => {
	test("ranks consequences strictly edit > run > tool > explore", () => {
		expect(toolConsequence(editCall)).toBe("edit");
		expect(toolConsequence(cmdCall)).toBe("run");
		expect(toolConsequence(otherTool)).toBe("tool");
		expect(toolConsequence(readCall("r1", "grep"))).toBe("explore");

		expect(
			groupConsequence({ items: [readCall("r1"), otherTool, cmdCall] }),
		).toBe("run");
		expect(
			groupConsequence({ items: [readCall("r1"), cmdCall, editCall] }),
		).toBe("edit");
		expect(groupConsequence({ items: [readCall("r1"), otherTool] })).toBe(
			"tool",
		);
		expect(
			groupConsequence({ items: [readCall("r1"), readCall("r2", "glob")] }),
		).toBe("explore");

		expect(
			consequenceGroupSummary({
				items: [readCall("r1"), otherTool, cmdCall, editCall],
			}),
		).toBe("Edited 1 file · ran 1 command · called 1 tool · explored 1 step");
	});

	test("collapses consecutive completed explore calls at medium while leaving edits, commands, and failed rows intact", () => {
		const failedExplore: TranscriptItem = {
			...readCall("r-fail", "grep"),
			status: "failed",
		};
		const liveExplore: TranscriptItem = {
			...readCall("r-live", "read"),
			status: "inProgress",
		};
		const entries = smartGroupTranscript(
			[
				readCall("r1", "read_file"),
				readCall("r2", "grep"),
				readCall("r3", "glob"),
				cmdCall,
				readCall("r4", "web_fetch"),
				failedExplore,
				liveExplore,
				editCall,
			],
			"medium",
		);
		expect(entries).toHaveLength(6);
		expect("items" in (entries[0] ?? {})).toBe(true);
		const firstGroup = entries[0];
		if (!firstGroup || !("items" in firstGroup)) {
			throw new Error("expected first entry to be an explore group");
		}
		expect(firstGroup.items).toHaveLength(3);
		expect(groupConsequence(firstGroup)).toBe("explore");
		expect(consequenceGroupSummary(firstGroup)).toBe("Explored 3 steps");
		expect(entries[1]).toEqual(cmdCall);
		expect(entries[2]).toEqual(readCall("r4", "web_fetch"));
		expect(entries[3]).toEqual(failedExplore);
		expect(entries[4]).toEqual(liveExplore);
		expect(entries[5]).toEqual(editCall);
	});

	test("leaves all rows ungrouped at high and groups all non-failed tools at low", () => {
		const items = [readCall("r1"), readCall("r2"), cmdCall, editCall];
		expect(smartGroupTranscript(items, "high")).toEqual(items);
		const low = smartGroupTranscript(items, "low");
		expect(low).toHaveLength(1);
		const group = low[0];
		if (!group || !("items" in group)) throw new Error("expected low group");
		expect(groupConsequence(group)).toBe("edit");
		expect(consequenceGroupSummary(group)).toBe(
			"Edited 1 file · ran 1 command · explored 2 steps",
		);
	});
});

describe("transcript search and changed files", () => {
	test("finds matching entry keys across messages, commands, diffs, and grouped tools", () => {
		const user: TranscriptItem = {
			id: "u1",
			kind: "userMessage",
			text: "Check app.css",
			turnId: "turn-1",
			keywords: [],
		};
		const entries = smartGroupTranscript(
			[user, readCall("r1"), readCall("r2"), cmdCall, editCall],
			"medium",
		);
		const cssMatches = findTranscriptMatches(entries, "APP.CSS");
		expect(cssMatches).toEqual([
			transcriptEntryKey(entries[0] as (typeof entries)[number]),
			transcriptEntryKey(entries[3] as (typeof entries)[number]),
		]);
		expect(findTranscriptMatches(entries, "contents of r2")).toEqual([
			transcriptEntryKey(entries[1] as (typeof entries)[number]),
		]);
		expect(findTranscriptMatches(entries, "   ")).toEqual([]);
	});

	test("collects latest per-path changed files, aggregates totals, and filters by path or kind", () => {
		const secondEdit: TranscriptItem = {
			id: "fc-2",
			turnId: "turn-2",
			kind: "fileChange",
			changes: [
				{
					path: "web/src/app.css",
					kind: "update",
					diff: "@@ -1 +1 @@\n-new\n+final\n",
					additions: 4,
					deletions: 2,
					diffOmitted: false,
				},
				{
					path: "web/src/lib/new.ts",
					kind: "add",
					diff: "@@ -0,0 +1 @@\n+export const x = 1;\n",
					additions: 1,
					deletions: 0,
					diffOmitted: false,
				},
			],
			status: "completed",
			review: null,
		};
		const files = collectChangedFiles([editCall, cmdCall, secondEdit]);
		expect(files).toHaveLength(2);
		expect(files[0]?.path).toBe("web/src/app.css");
		expect(files[0]?.editCount).toBe(2);
		expect(files[0]?.change.additions).toBe(4);
		expect(files[1]?.path).toBe("web/src/lib/new.ts");
		expect(changedFilesTotals(files)).toEqual({ additions: 5, deletions: 2 });
		expect(filterChangedFiles(files, "new.ts").map((f) => f.path)).toEqual([
			"web/src/lib/new.ts",
		]);
		expect(filterChangedFiles(files, "added").map((f) => f.path)).toEqual([
			"web/src/lib/new.ts",
		]);
	});

	test("ignores non-completed file changes without overwriting earlier confirmed edits", () => {
		const unappliedEdit = (
			id: string,
			status: "inProgress" | "failed" | "declined",
		): TranscriptItem => ({
			id,
			turnId: `turn-${id}`,
			kind: "fileChange",
			changes: [
				{
					path: "web/src/app.css",
					kind: "update",
					diff: `@@ -1 +1 @@\n-old\n+${status}\n`,
					additions: 9,
					deletions: 4,
					diffOmitted: false,
				},
				{
					path: "web/src/lib/unapplied.ts",
					kind: "add",
					diff: `@@ -0,0 +1 @@\n+// ${status}\n`,
					additions: 3,
					deletions: 0,
					diffOmitted: false,
				},
			],
			status,
			review: null,
		});
		const inProgressEdit = unappliedEdit("fc-2", "inProgress");
		const failedEdit = unappliedEdit("fc-3", "failed");
		const declinedEdit = unappliedEdit("fc-4", "declined");
		const laterConfirmedEdit: TranscriptItem = {
			id: "fc-5",
			turnId: "turn-3",
			kind: "fileChange",
			changes: [
				{
					path: "web/src/app.css",
					kind: "update",
					diff: "@@ -1 +1 @@\n-new\n+confirmed\n",
					additions: 2,
					deletions: 1,
					diffOmitted: false,
				},
			],
			status: "completed",
			review: null,
		};

		expect(
			collectChangedFiles([inProgressEdit, failedEdit, declinedEdit]),
		).toEqual([]);

		const kept = collectChangedFiles([
			editCall,
			inProgressEdit,
			failedEdit,
			declinedEdit,
		]);
		expect(kept).toHaveLength(1);
		expect(kept[0]?.path).toBe("web/src/app.css");
		expect(kept[0]?.itemId).toBe("fc-1");
		expect(kept[0]?.turnId).toBe("turn-1");
		expect(kept[0]?.editCount).toBe(1);
		expect(kept[0]?.change).toEqual(editCall.changes[0]);
		expect(changedFilesTotals(kept)).toEqual({ additions: 1, deletions: 1 });

		const updated = collectChangedFiles([
			editCall,
			failedEdit,
			laterConfirmedEdit,
		]);
		expect(updated).toHaveLength(1);
		expect(updated[0]?.path).toBe("web/src/app.css");
		expect(updated[0]?.itemId).toBe("fc-5");
		expect(updated[0]?.editCount).toBe(2);
		expect(updated[0]?.change).toEqual(laterConfirmedEdit.changes[0]);
	});

	test("createTranscriptGrouper preserves ToolGroup object identity across streaming deltas", () => {
		const grouper = createTranscriptGrouper();
		const r1 = readCall("r1");
		const r2 = readCall("r2", "grep");
		const msg1: TranscriptItem = {
			id: "m1",
			kind: "agentMessage",
			text: "Hello",
			complete: false,
		};
		const first = grouper([r1, r2, msg1], "medium");
		expect(first).toHaveLength(2);

		const msg2: TranscriptItem = { ...msg1, text: "Hello world" };
		const second = grouper([r1, r2, msg2], "medium");
		expect(second).toHaveLength(2);
		expect(second[0]).toBe(first[0]);
		expect(second[1]).toBe(msg2);
	});
});
