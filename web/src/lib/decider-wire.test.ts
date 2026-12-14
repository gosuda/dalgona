import { expect, test } from "vitest";
import { InvalidPayload, parseDeciderCheckResponse } from "./validation";

const pass = { ok: true, model: "m", elapsedMs: 0, error: null };

test("parseDeciderCheckResponse rejects fractional milliseconds between valid integer ticks", () => {
	for (const elapsedMs of [0, 1, Number.MAX_SAFE_INTEGER]) {
		expect(parseDeciderCheckResponse({ ...pass, elapsedMs }).elapsedMs).toBe(
			elapsedMs,
		);
	}
	for (const elapsedMs of [0.5, -1, Number.NaN, Number.POSITIVE_INFINITY]) {
		expect(() => parseDeciderCheckResponse({ ...pass, elapsedMs })).toThrow(
			InvalidPayload,
		);
	}
});

test("parseDeciderCheckResponse rejects an omitted error rather than inferring a successful null", () => {
	expect(parseDeciderCheckResponse(pass).ok).toBe(true);
	const { ok, model, elapsedMs } = pass;
	expect(() => parseDeciderCheckResponse({ ok, model, elapsedMs })).toThrow(
		InvalidPayload,
	);
});
