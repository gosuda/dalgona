import { describe, expect, test, vi } from "vitest";
import { transcriptForThread } from "#lib/reducer.ts";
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

test.each(["declined", "interrupted", "completed"])(
	"reused call ids after %s keep distinct, append-stable history keys",
	(status) => {
		const call = { ...cmdCall, id: "call-exec", status };
		const accepted = { ...cmdCall, id: "call-exec" };
		const { items } = transcriptForThread({
			summary: {
				id: "thread",
				title: "",
				preview: "",
				status: "idle",
				updatedAt: 0,
				model: null,
				cwd: "/",
			},
			turns: [
				{
					id: "one",
					status: status === "interrupted" ? "interrupted" : "completed",
					error: null,
					items: [call],
				},
				{
					id: "two",
					status: "completed",
					error: null,
					items: [call, accepted],
				},
			],
		});
		const keys = items.map(transcriptEntryKey);
		expect(new Set(keys.slice(0, 2)).size).toBe(2);
		expect([...new Set(keys)]).toEqual(keys);
		expect(keys.slice(0, 2)).toEqual(items.slice(0, 2).map(transcriptEntryKey));
	},
);

test("reused ids keep search hits and settled groups separate after append", () => {
	const first = { ...readCall("call-exec"), output: "alpha" };
	const second = { ...readCall("call-exec"), output: "bravo" };
	const items = [first, readCall("a"), cmdCall, second, readCall("b")];
	const group = createTranscriptGrouper();
	const entries = group(items, "medium");
	const keys = entries.map(transcriptEntryKey);
	expect(keys[0]).not.toBe(keys[2]);
	expect(findTranscriptMatches(entries, "alpha")).toEqual([keys[0]]);
	expect(findTranscriptMatches(entries, "bravo")).toEqual([keys[2]]);
	expect(findTranscriptMatches(entries.slice(-1), "bravo", 2)).toEqual([
		keys[2],
	]);
	const appended = group([...items, otherTool], "medium");
	expect(appended[0]).toBe(entries[0]);
	expect(appended[2]).toBe(entries[2]);
});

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
	test.each([
		[" svc__HEAD ", "explore"],
		["fs/TAIL", "explore"],
		["net:read_url", "explore"],
		["tool.rename_file", "edit"],
		["ZSH", "run"],
		["rewrite", "edit"],
	])("classifies %s by its base name", (name, consequence) => {
		expect(toolConsequence(readCall("x", name))).toBe(consequence);
	});
	test.each(["low", "medium"] as const)(
		"keeps declined reads separate at %s",
		(level) => {
			const declined = { ...readCall("b"), status: "declined" };
			expect(
				smartGroupTranscript([readCall("a"), declined, readCall("c")], level),
			).toContain(declined);
		},
	);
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
			transcriptEntryKey(entries[0] as (typeof entries)[number], 0),
			transcriptEntryKey(entries[3] as (typeof entries)[number], 3),
		]);
		expect(findTranscriptMatches(entries, "contents of r2")).toEqual([
			transcriptEntryKey(entries[1] as (typeof entries)[number], 1),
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

function streamingMessage(text: string): TranscriptItem {
	return {
		id: "live",
		turnId: "t1",
		kind: "agentMessage",
		text,
		complete: false,
	};
}

function liveCommand(
	output: string,
): Extract<TranscriptItem, { readonly kind: "commandExecution" }> {
	return {
		id: "run",
		turnId: "t1",
		kind: "commandExecution",
		command: "make",
		output,
		status: "inProgress",
		exitCode: null,
		durationMs: null,
	};
}

function countingItem(item: TranscriptItem): {
	readonly item: TranscriptItem;
	readonly reads: () => number;
} {
	let reads = 0;
	const proxy = new Proxy(item, {
		get(target, key, receiver) {
			reads += 1;
			return Reflect.get(target, key, receiver);
		},
	});
	return { item: proxy, reads: () => reads };
}

test("reusing an entry key never rereads settled identity fields or conflates boundaries", () => {
	const settled = countingItem({ ...readCall("c"), turnId: "a:b" });
	const key = transcriptEntryKey(settled.item, 0);
	const before = settled.reads();
	expect(transcriptEntryKey(settled.item, 0)).toBe(key);
	expect(settled.reads()).toBe(before);
	expect(transcriptEntryKey({ ...readCall("b:c"), turnId: "a" }, 0)).not.toBe(
		key,
	);
});

describe("incremental transcript grouping", () => {
	const users: TranscriptItem[] = [
		{ id: "u1", turnId: "t1", kind: "userMessage", text: "go", keywords: [] },
	];

	test("a delta after many settled rows leaves their entries and their data untouched", () => {
		const grouper = createTranscriptGrouper();
		const settled = Array.from({ length: 40 }, (_, index) =>
			countingItem(index % 3 === 0 ? cmdCall : readCall(`r${index}`)),
		);
		const base = [...users, ...settled.map((entry) => entry.item)];
		const first = grouper([...base, streamingMessage("a")], "medium");
		const readsBefore = settled.map((entry) => entry.reads());

		const grown = streamingMessage("ab");
		const second = grouper([...base, grown], "medium");
		const readsAfter = settled.map((entry) => entry.reads());

		expect(readsAfter).toEqual(readsBefore);
		expect(second.at(-1)).toBe(grown);
		expect(second.slice(0, -1)).toEqual(first.slice(0, -1));
	});

	test("a delta inside a group rebuilds that group only and keeps the others", () => {
		const grouper = createTranscriptGrouper();
		const read1 = readCall("r1");
		const read2 = readCall("r2");
		const msg: TranscriptItem = {
			id: "m1",
			turnId: "t1",
			kind: "agentMessage",
			text: "between",
			complete: true,
		};
		const read3 = readCall("r3");
		const read4 = readCall("r4");
		const first = grouper([read1, read2, msg, read3, read4], "medium");
		expect(first).toHaveLength(3);

		const grownRead4: TranscriptItem = { ...read4, output: "more output" };
		const second = grouper([read1, read2, msg, read3, grownRead4], "medium");

		expect(second).toEqual(
			smartGroupTranscript([read1, read2, msg, read3, grownRead4], "medium"),
		);
		expect(second[0]).toBe(first[0]);
		expect(second[1]).toBe(msg);
		expect(second[2]).not.toBe(first[2]);
		const rebuilt = second[2];
		expect(rebuilt && "items" in rebuilt ? rebuilt.items[1] : null).toBe(
			grownRead4,
		);
		const third = grouper([read1, read2, msg, read3, grownRead4], "medium");
		expect(third).toBe(second);
	});

	test("running and failed commands separate completed groups at low verbosity", () => {
		const grouper = createTranscriptGrouper();
		const running = liveCommand("building");
		const first = readCall("r1");
		const last = readCall("r2");
		expect(grouper([first, running, last], "low")).toContain(running);
		const failed: TranscriptItem = {
			...running,
			status: "failed",
			exitCode: 2,
		};
		const items = [first, failed, last];
		expect(grouper(items, "low")).toContain(failed);
	});

	test("a status change inside a group never leaves the old grouping in place", () => {
		const grouper = createTranscriptGrouper();
		const read1 = readCall("r1");
		const read2 = readCall("r2");
		const pending: TranscriptItem = {
			...readCall("r3"),
			status: "inProgress",
		};
		const before = [read1, read2, pending];
		expect(grouper(before, "medium")).toEqual(
			smartGroupTranscript(before, "medium"),
		);

		const settled: TranscriptItem = { ...pending, status: "completed" };
		const after = [read1, read2, settled];
		expect(grouper(after, "medium")).toEqual(
			smartGroupTranscript(after, "medium"),
		);
	});

	test("items that are appended or removed regroup from scratch", () => {
		const grouper = createTranscriptGrouper();
		const read1 = readCall("r1");
		const read2 = readCall("r2");
		grouper([read1, streamingMessage("a")], "medium");
		const appended = [read1, read2, streamingMessage("ab")];
		expect(grouper(appended, "medium")).toEqual(
			smartGroupTranscript(appended, "medium"),
		);
		const trimmed = [read1, read2];
		expect(grouper(trimmed, "medium")).toEqual(
			smartGroupTranscript(trimmed, "medium"),
		);
		const removed = [read2];
		expect(grouper(removed, "medium")).toEqual(
			smartGroupTranscript(removed, "medium"),
		);
	});

	test("changing verbosity regroups even when the items did not change", () => {
		const grouper = createTranscriptGrouper();
		const items = [readCall("r1"), readCall("r2"), cmdCall];
		const medium = grouper(items, "medium");
		const low = grouper(items, "low");
		expect(low).toEqual(smartGroupTranscript(items, "low"));
		expect(low).not.toEqual(medium);
		const high = grouper(items, "high");
		expect(high).toEqual(items);
	});
});

describe("transcript search over a streaming transcript", () => {
	test("a match follows the text of the item that streams", () => {
		const grouper = createTranscriptGrouper();
		const first = grouper(
			[readCall("r1"), streamingMessage("deploy")],
			"medium",
		);
		expect(findTranscriptMatches(first, "deployed")).toEqual([]);

		const second = grouper(
			[readCall("r1"), streamingMessage("deployed to Staging")],
			"medium",
		);
		expect(findTranscriptMatches(second, "STAGING")).toEqual([
			transcriptEntryKey(second[1] as TranscriptItem, 1),
		]);
		expect(findTranscriptMatches(second, "deploy")).toHaveLength(1);
	});

	test("settled entries are lowercased once across repeated searches", () => {
		const settled: TranscriptItem[] = Array.from(
			{ length: 30 },
			(_, index) => ({
				id: `m${index}`,
				kind: "agentMessage",
				text: `Settled Reply Number ${index}`,
				complete: true,
			}),
		);
		findTranscriptMatches(settled, "warm");
		const lower = vi.spyOn(String.prototype, "toLowerCase");
		try {
			findTranscriptMatches(settled, "number 7");
			findTranscriptMatches(settled, "number 12");
			expect(lower).toHaveBeenCalledTimes(2);
		} finally {
			lower.mockRestore();
		}
	});

	test("a grouped entry matches on its summary and on the text of its members", () => {
		const read1 = readCall("r1");
		const read2 = { ...readCall("r2", "grep"), output: "Needle In Output" };
		const entries = smartGroupTranscript([read1, read2], "medium");
		expect(findTranscriptMatches(entries, "needle in")).toHaveLength(1);
		expect(findTranscriptMatches(entries, "explore")).toHaveLength(1);
	});
});
