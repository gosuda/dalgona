import { describe, expect, test } from "vitest";
import {
	effortView,
	noEffortPicks,
	pickableLevels,
	pickForTurn,
	withSeed,
	withTurnPick,
} from "#lib/session/effort.ts";
import {
	parseModelListResponse,
	parseRoleSetResponse,
	parseThreadStartResponse,
} from "#lib/validation.ts";

describe("effortView", () => {
	test("shows auto alone before a pick and auto with the level after", () => {
		expect(effortView("auto", null)).toEqual({ label: "auto", level: null });
		expect(effortView("auto", { effort: "high", auto: true })).toEqual({
			label: "auto · high",
			level: "high",
		});
	});

	test("shows the plain level when auto is false", () => {
		expect(effortView("auto", { effort: "low", auto: false })).toEqual({
			label: "low",
			level: "low",
		});
		expect(effortView("medium", null)).toEqual({
			label: "medium",
			level: "medium",
		});
	});

	test("an empty auto pick keeps the word auto without a level", () => {
		expect(effortView("auto", { effort: null, auto: true })).toEqual({
			label: "auto",
			level: null,
		});
	});

	test("auto never counts as a glyph level", () => {
		expect(pickableLevels(["auto", "low", "high"])).toEqual(["low", "high"]);
	});
});

describe("pickForTurn", () => {
	const pick = { effort: "high", auto: true };

	test("keys picks by thread and turn", () => {
		const picks = withTurnPick(noEffortPicks, "t1", "u1", pick);
		expect(pickForTurn(picks, "t1", "u1", true)).toEqual(pick);
		expect(pickForTurn(picks, "t2", "u1", true)).toBeNull();
		expect(pickForTurn(picks, "t1", "u0", true)).toBeNull();
		expect(pickForTurn(picks, "t1", "u1", false)).toBeNull();
	});

	test("a resume seed applies only while the turn runs", () => {
		const picks = withSeed(noEffortPicks, "t1", pick);
		expect(pickForTurn(picks, "t1", "u1", true)).toEqual(pick);
		expect(pickForTurn(picks, "t1", "u1", false)).toBeNull();
		expect(
			pickForTurn(withSeed(picks, "t1", null), "t1", "u1", true),
		).toBeNull();
	});
});

describe("boundary parsers", () => {
	test("model list keeps auto exactly once as supplied", () => {
		const [model] = parseModelListResponse({
			data: [
				{
					id: "m",
					model: "m",
					supportedReasoningEfforts: [
						{ reasoningEffort: "auto", description: "auto" },
						{ reasoningEffort: "low", description: "low" },
					],
				},
			],
		});
		expect(model?.efforts).toEqual(["auto", "low"]);
	});

	test("role set accepts auto as an effort", () => {
		const result = parseRoleSetResponse({
			scope: "thread",
			threadId: "t1",
			role: "default",
			effort: "auto",
			inherited: false,
		});
		expect(result.effort).toBe("auto");
	});

	test("thread start carries the running turn pick and the configured auto", () => {
		const base = {
			approvalPolicy: "on-request",
			approvalsReviewer: "user",
			cwd: "/w",
			model: "m",
			modelProvider: "p",
			sandbox: "workspace-write",
			thread: { id: "t1", updatedAt: 1, turns: [], status: { type: "idle" } },
			reasoningEffort: "auto",
		};
		const withPick = parseThreadStartResponse({
			...base,
			turnEffort: "high",
			turnEffortAuto: true,
		});
		expect(withPick.status.effort).toBe("auto");
		expect(withPick.turnEffort).toEqual({ effort: "high", auto: true });
		expect(
			parseThreadStartResponse({ ...base, turnEffortAuto: true }).turnEffort,
		).toEqual({ effort: null, auto: true });
		expect(parseThreadStartResponse(base).turnEffort).toBeNull();
	});
});
