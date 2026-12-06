import { describe, expect, test } from "vitest";
import { threadHue } from "#lib/hue.ts";

function fnv1a32Oracle(text: string): number {
	let hash = 2166136261n;
	for (const byte of new TextEncoder().encode(text)) {
		hash = ((hash ^ BigInt(byte)) * 16777619n) & 0xffffffffn;
	}
	return Number(hash % 4n);
}

describe("threadHue", () => {
	test.each([
		["", 0x811c9dc5, 1],
		["a", 0xe40c292c, 0],
		["foobar", 0xbf9cf968, 0],
		["t1", 0x0844ecd6, 2],
		["thread-42", 0x1d0bf7d6, 2],
		["스레드", 0x6e70fd8c, 0],
	] as const)("the id %j with FNV-1a hash %i has hue %i", (id, hash, hue) => {
		expect(hash % 4).toBe(hue);
		expect(threadHue(id)).toBe(hue);
	});

	test("matches an independent BigInt FNV-1a for each id", () => {
		for (const id of [
			"thread-1",
			"thread-2",
			"é",
			"スレッド",
			"t-long-identifier-0042",
		]) {
			expect(threadHue(id)).toBe(fnv1a32Oracle(id));
		}
	});
});
