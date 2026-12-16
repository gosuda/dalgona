import { describe, expect, test, vi } from "vitest";
import { transcriptForThread } from "#lib/reducer.ts";
import {
	changedFilesTotals,
	collectChangedFiles,
	filterChangedFiles,
	findTranscriptMatches,
	transcriptEntryKey,
	transcriptRowKeys,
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

test("reused IDs keep search hits separate across turns and disclosure stable across insertion", () => {
	const first = { ...readCall("call-exec"), turnId: "old", output: "alpha" };
	const second = { ...readCall("call-exec"), turnId: "new", output: "bravo" };
	const items = [first, readCall("a"), cmdCall, second];
	const keys = items.map(transcriptEntryKey);
	expect(findTranscriptMatches(items, "alpha")).toEqual([keys[0]]);
	expect(findTranscriptMatches(items, "bravo")).toEqual([keys[3]]);
	expect(findTranscriptMatches(items.slice(-1), "bravo", 3)).toEqual([keys[3]]);
	const rows = transcriptRowKeys(items);
	expect(rows[0]).not.toBe(rows[3]);
	expect(transcriptRowKeys([readCall("prepend"), ...items]).slice(1)).toEqual(
		rows,
	);
});

test("row identity follows surviving duplicates but never a replacement at their ordinal", () => {
	const a = { ...cmdCall, command: "pwd" };
	const b = { ...cmdCall, command: "date" };
	const [first, second] = transcriptRowKeys([a, b]);
	expect(first).not.toBe(second);
	const reordered = transcriptRowKeys([b, a]);
	expect(reordered[0]).toBe(second);
	expect(reordered[1]).toBe(first);
	const replaced = transcriptRowKeys([{ ...b }, { ...a }]);
	expect(replaced).not.toContain(first);
	expect(replaced).not.toContain(second);
	expect(new Set(transcriptRowKeys([a, a, a])).size).toBe(3);
});

test("a collision keeps each view's incumbent and never claims a fresh singleton", () => {
	const a = { ...cmdCall, command: "pwd" };
	const b = { ...cmdCall, command: "date" };
	for (const owner of [a, b]) {
		const other = owner === a ? b : a;
		const history = {};
		const [key] = transcriptRowKeys([owner], history);
		expect(typeof key).toBe("string");
		const [newcomer, survivor] = transcriptRowKeys([other, owner], history);
		expect(survivor).toBe(key);
		expect(newcomer).not.toBe(key);
		const reordered = transcriptRowKeys([owner, other], history);
		expect(reordered).toEqual([key, newcomer]);
		const [fresh] = transcriptRowKeys([{ ...other }], history);
		expect(fresh).not.toBe(key);
		expect(fresh).not.toBe(newcomer);
	}
});

test("neither survivor of a collision can lend its key to a fresh singleton", () => {
	const a = { ...cmdCall, turnId: "turn", command: "pwd" };
	const b = { ...a, command: "date" };
	for (const pair of [
		[a, b],
		[b, a],
	]) {
		for (const survivor of [a, b]) {
			const history = {};
			const [original] = transcriptRowKeys([a], history);
			const keys = transcriptRowKeys(pair, history);
			expect(keys[pair.indexOf(a)]).toBe(original);
			expect(new Set(keys).size).toBe(2);
			expect(transcriptRowKeys([survivor], history)).toEqual([
				keys[pair.indexOf(survivor)],
			]);
			const other = survivor === a ? b : a;
			const [fresh] = transcriptRowKeys([{ ...other }], history);
			expect(keys).not.toContain(fresh);
			const update = { ...other, output: "done" };
			expect(transcriptRowKeys([update], history)).toEqual([fresh]);
		}
	}
});

test("repeated references retain distinct visible slots across appends and moves", () => {
	const history = {};
	const a = { ...cmdCall, turnId: "turn" };
	const c = { ...a, command: "date" };
	const pair = transcriptRowKeys([a, a], history);
	expect(new Set(pair).size).toBe(2);
	const appended = transcriptRowKeys([a, a, c], history);
	expect(appended.slice(0, 2)).toEqual(pair);
	expect(new Set(appended).size).toBe(3);
	const [first, second, third] = appended;
	const moved = transcriptRowKeys([c, a, a, a], history);
	expect(moved.slice(0, 3)).toEqual([third, first, second]);
	expect(new Set(moved).size).toBe(4);
	expect(transcriptRowKeys([a, c], history)).toEqual([first, third]);
	const restored = transcriptRowKeys([a, a, c], history);
	expect(restored[1]).not.toBe(second);
	expect(new Set(restored).size).toBe(3);
});

test("a unique command keeps its key while output and status change", () => {
	const live = { ...cmdCall, status: "inProgress", output: "" };
	const [key] = transcriptRowKeys([live]);
	expect(transcriptRowKeys([{ ...live, output: "first" }])[0]).toBe(key);
	expect(transcriptRowKeys([readCall("other"), cmdCall])[1]).toBe(key);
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

describe("transcript search and changed files", () => {
	test("finds matching entry keys across messages, commands, diffs, and individual tools", () => {
		const user: TranscriptItem = {
			id: "u1",
			kind: "userMessage",
			text: "Check app.css",
			turnId: "turn-1",
			keywords: [],
		};
		const second = readCall("r2");
		const entries = [user, readCall("r1"), second, cmdCall, editCall];
		const cssMatches = findTranscriptMatches(entries, "APP.CSS");
		expect(cssMatches).toEqual([
			transcriptEntryKey(user, 0),
			transcriptEntryKey(editCall, 4),
		]);
		expect(findTranscriptMatches(entries, "contents of r2")).toEqual([
			transcriptEntryKey(second, 2),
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

describe("transcript search over a streaming transcript", () => {
	test("a match follows the text of the item that streams", () => {
		const live = streamingMessage("deployed to Staging");
		const read = readCall("r1");
		expect(
			findTranscriptMatches([read, streamingMessage("deploy")], "deployed"),
		).toEqual([]);
		expect(findTranscriptMatches([read, live], "STAGING")).toEqual([
			transcriptEntryKey(live, 1),
		]);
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

	test("Ask search never matches public-looking question arguments or answer content", () => {
		const ask = {
			...readCall("q", "ask"),
			arguments: { path: "private" },
			output: "private",
		};
		expect(findTranscriptMatches([ask], "private")).toEqual([]);
		expect(findTranscriptMatches([ask], "ask")).toEqual([
			transcriptEntryKey(ask, 0),
		]);
	});
});
