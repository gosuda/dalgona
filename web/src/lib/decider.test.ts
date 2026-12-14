import { describe, expect, test } from "vitest";
import { type DeciderList, deciderRows, failedCheck } from "./decider";
import {
	InvalidPayload,
	parseDeciderCheckResponse,
	parseDeciderListResponse,
	parseDeciderSetResponse,
} from "./validation";

const typesafe = {
	spec: "decisions:typesafe/jev-latest",
	label: "TypeSafe",
	provider: "typesafe",
	authenticated: true,
};

const smol = {
	spec: "llm:smol",
	label: "Smol model",
	provider: "",
	authenticated: true,
};

describe("decider list parsing", () => {
	test("accepts the list and set results and keeps candidate order", () => {
		const body = {
			selected: "",
			resolved: typesafe.spec,
			candidates: [typesafe, smol],
		};
		const parsed = parseDeciderListResponse(body);
		expect(parsed.candidates.map((c) => c.spec)).toEqual([
			typesafe.spec,
			"llm:smol",
		]);
		const saved = { ...body, selected: smol.spec, resolved: smol.spec };
		expect(parseDeciderSetResponse(saved)).toEqual(saved);
	});

	test("rejects duplicate specs that would collide as keyed rows", () => {
		expect(() =>
			parseDeciderListResponse({
				selected: "",
				resolved: "",
				candidates: [typesafe, typesafe],
			}),
		).toThrow(InvalidPayload);
	});

	test("rejects a candidate with an empty spec, which would shadow the automatic row", () => {
		expect(() =>
			parseDeciderListResponse({
				selected: "",
				resolved: "",
				candidates: [{ ...typesafe, spec: "" }],
			}),
		).toThrow(InvalidPayload);
	});

	test("rejects a candidate whose authenticated flag is not a boolean", () => {
		expect(() =>
			parseDeciderListResponse({
				selected: "",
				resolved: "",
				candidates: [{ ...typesafe, authenticated: "yes" }],
			}),
		).toThrow(InvalidPayload);
	});

	test("rejects a list without candidates", () => {
		expect(() =>
			parseDeciderListResponse({ selected: "", resolved: "" }),
		).toThrow(InvalidPayload);
	});
});

describe("decider check parsing", () => {
	test("accepts a pass with a null error member", () => {
		expect(
			parseDeciderCheckResponse({
				ok: true,
				model: "jev-latest",
				elapsedMs: 312,
				error: null,
			}),
		).toEqual({ ok: true, model: "jev-latest", elapsedMs: 312 });
	});

	test("accepts a failure with a known kind", () => {
		expect(
			parseDeciderCheckResponse({
				ok: false,
				model: "",
				elapsedMs: 8000,
				error: { kind: "timeout", message: "no answer" },
			}).error,
		).toEqual({ kind: "timeout", message: "no answer" });
	});

	test("rejects a failure kind the clients cannot name", () => {
		expect(() =>
			parseDeciderCheckResponse({
				ok: false,
				model: "",
				elapsedMs: 1,
				error: { kind: "teapot", message: "x" },
			}),
		).toThrow(InvalidPayload);
	});

	test("rejects a pass that carries an error and a failure that carries none", () => {
		expect(() =>
			parseDeciderCheckResponse({
				ok: true,
				model: "m",
				elapsedMs: 1,
				error: { kind: "network", message: "x" },
			}),
		).toThrow(InvalidPayload);
		expect(() =>
			parseDeciderCheckResponse({
				ok: false,
				model: "m",
				elapsedMs: 1,
				error: null,
			}),
		).toThrow(InvalidPayload);
	});

	test("rejects a negative elapsed time", () => {
		expect(() =>
			parseDeciderCheckResponse({
				ok: true,
				model: "m",
				elapsedMs: -1,
				error: null,
			}),
		).toThrow(InvalidPayload);
	});
});

describe("decider rows", () => {
	const list: DeciderList = {
		selected: "",
		resolved: typesafe.spec,
		candidates: [typesafe, { ...smol, provider: "x", authenticated: false }],
	};

	test("an unauthenticated candidate is a sign-in row even after an ok check for its spec", () => {
		const rows = deciderRows(
			list,
			{
				spec: "llm:smol",
				phase: "done",
				result: { ok: true, model: "m", elapsedMs: 1 },
			},
			null,
		);
		const row = rows.find((entry) => entry.spec === "llm:smol");
		expect(row?.signIn).toBe(true);
		expect(row?.status).toBe("Sign in with /login x");
	});

	test("a check applies only to the row it was run for and unchecked rows never read Ready", () => {
		const rows = deciderRows(
			list,
			{ spec: typesafe.spec, phase: "checking" },
			null,
		);
		expect(rows.map((row) => `${row.name} · ${row.status}`)).toEqual([
			"Automatic · TypeSafe · Not checked",
			"TypeSafe · Checking",
			"Smol model · Sign in with /login x",
		]);
	});

	test("a save in flight reads Saving on that row alone", () => {
		const rows = deciderRows(list, null, typesafe.spec);
		expect(rows.map((row) => row.status)).toEqual([
			"Not checked",
			"Saving",
			"Sign in with /login x",
		]);
		expect(deciderRows(list, null, "")[0]?.status).toBe("Saving");
	});

	test("a failed network check is Unavailable and keeps the server message", () => {
		const rows = deciderRows(
			list,
			{
				spec: typesafe.spec,
				phase: "done",
				result: failedCheck("connection closed"),
			},
			null,
		);
		const row = rows.find((entry) => entry.spec === typesafe.spec);
		expect(row?.word).toBe("unavailable");
		expect(row?.detail).toBe("connection closed");
		expect(row?.signIn).toBe(false);
	});
});
