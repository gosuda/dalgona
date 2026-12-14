import { expect, test } from "vitest";
import { rank } from "./completion";
import { emptyTranscript, reduceNotification } from "./reducer";
import { parseUsageReservePct } from "./settings";
import { approvalText } from "./text/display";

test("reduceNotification keeps delimiter-bearing turn and item pairs distinct across interleaved deltas", () => {
	let state = emptyTranscript("thread");
	for (const [turnId, itemId, delta] of [
		["a:b", "c", "first"],
		["a", "b:c", "second"],
		["a:b", "c", "!"],
	] as const) {
		state = reduceNotification(state, {
			type: "delta",
			channel: "agent",
			threadId: "thread",
			turnId,
			itemId,
			delta,
		});
	}
	expect(state.items).toMatchObject([
		{ turnId: "a:b", id: "c", text: "first!" },
		{ turnId: "a", id: "b:c", text: "second" },
	]);
});

test("rank clips an empty query in declaration order even when candidates have no searchable fields", () => {
	const rows = [{ fields: [] }, { fields: ["z"] }, { fields: ["a"] }];
	for (const [limit, indices] of [
		[2, [0, 1]],
		[3, [0, 1, 2]],
		[4, [0, 1, 2]],
	] as const) {
		expect(rank("", rows, limit).map((match) => match.index)).toEqual(indices);
	}
});

test("parseUsageReservePct admits both inclusive endpoints without accepting adjacent outliers", () => {
	for (const value of [0, 1, 99, 100]) {
		expect(parseUsageReservePct(String(value))).toBe(value);
	}
	for (const raw of ["-1", "101", "1e2", "1\u0000", "１"]) {
		expect(parseUsageReservePct(raw)).toBeNull();
	}
});

test("approvalText exposes supplementary variation selectors as single scalars without escaping adjacent printable text or layout", () => {
	expect(approvalText("木\u{E0100}\t\n木\u{E01EF}")).toBe(
		"木<U+E0100>\t\n木<U+E01EF>",
	);
});
