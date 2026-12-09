import { describe, expect, test } from "vitest";
import { newOperationId } from "./uuidv7";

const uuidV7Pattern =
	/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("newOperationId", () => {
	test("produces canonical RFC 9562 UUIDv7 encoding the millisecond timestamp", () => {
		const when = 1_760_000_123_456;
		const id = newOperationId(when);
		expect(id).toMatch(uuidV7Pattern);
		const compact = id.replaceAll("-", "");
		const decodedMs = Number.parseInt(compact.slice(0, 12), 16);
		expect(decodedMs).toBe(when);
	});

	test("produces distinct values across consecutive calls", () => {
		const seen = new Set<string>();
		for (let i = 0; i < 64; i += 1) {
			const id = newOperationId();
			expect(id).toMatch(uuidV7Pattern);
			seen.add(id);
		}
		expect(seen.size).toBe(64);
	});
});
