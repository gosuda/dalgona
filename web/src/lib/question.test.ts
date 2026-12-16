import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, test } from "vitest";
import batch from "../../../internal/dal/tool/ask/testdata/transitions/client-batch.json";
import correction from "../../../internal/dal/tool/ask/testdata/transitions/correction.json";
import {
	answerError,
	correctedQuestion,
	correctionText,
	isCautionQuestionOption,
	isRecommendedQuestionOption,
	parseQuestionRequest,
	questionKicker,
	questionResponse,
	resolutionNotice,
	sandboxOptionId,
	sandboxQuestionKind,
} from "./question";
import type { JsonValue, QuestionRequest } from "./types";

const corpus = JSON.parse(
	readFileSync(
		fileURLToPath(
			new URL("../../../docs/dal/spec/input-text-cases.json", import.meta.url),
		),
		"utf8",
	),
) as { vectors: { id: string; text: string; policy: string }[] };

const vendored: JsonValue = {
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "call-q",
	isBlocking: true,
	autoResolutionMs: null,
	questions: [
		{
			id: "q1",
			header: "Database",
			question: "Which database should the service use?",
			isOther: true,
			isSecret: false,
			multiSelect: false,
			options: [
				{ label: "SQLite", description: "One file, no server to run." },
				{
					label: "Postgres",
					description: "A server with replication.",
					preview: "services:\n  db:\n    image: postgres:17",
				},
			],
		},
		{
			id: "q2",
			header: "Name",
			question: "What should the service be called?",
			isOther: false,
			isSecret: false,
			options: null,
		},
	],
};

function requestOf(params: JsonValue): QuestionRequest {
	const request = parseQuestionRequest("req-1", params);
	if (request === null) throw new Error("the request did not parse");
	return request;
}

describe("question request", () => {
	test("parses a vendored request", () => {
		expect(parseQuestionRequest("req-k3", vendored)).toEqual({
			id: "req-k3",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "call-q",
			questions: [
				{
					id: "q1",
					header: "Database",
					question: "Which database should the service use?",
					isOther: true,
					multiSelect: false,
					options: [
						{
							label: "SQLite",
							description: "One file, no server to run.",
							preview: null,
						},
						{
							label: "Postgres",
							description: "A server with replication.",
							preview: "services:\n  db:\n    image: postgres:17",
						},
					],
				},
				{
					id: "q2",
					header: "Name",
					question: "What should the service be called?",
					isOther: false,
					multiSelect: false,
					options: [],
				},
			],
		});
	});

	test("rejects absent, non-array, empty, or malformed questions when other fields are valid", () => {
		const validQuestion = {
			id: "q1",
			header: "Database",
			question: "Which database?",
			isOther: false,
			options: [{ label: "SQLite", description: "Embedded." }],
		};
		const base = {
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "call-q",
			isBlocking: true,
		};
		expect(
			parseQuestionRequest(1, { ...base, questions: [validQuestion] }),
		).not.toBeNull();
		const invalidPayloads: readonly unknown[] = [
			base,
			{ ...base, questions: null },
			{ ...base, questions: "q1" },
			{ ...base, questions: {} },
			{ ...base, questions: [] },
			{ ...base, questions: [{ ...validQuestion, id: 1 }] },
			{ ...base, questions: [{ ...validQuestion, isOther: "no" }] },
			{ ...base, questions: [{ ...validQuestion, options: "SQLite" }] },
			{
				...base,
				questions: [{ ...validQuestion, options: [{ label: "SQLite" }] }],
			},
		];
		for (const payload of invalidPayloads) {
			expect(parseQuestionRequest(1, payload)).toBeNull();
		}
	});

	test("orders labels then the typed text exactly as typed", () => {
		const request = requestOf(vendored);
		const typed = `  ${"x".repeat(2100)}  `;
		expect(
			questionResponse(request, [
				{ picked: ["Postgres", "SQLite"], other: typed },
				{ picked: [], other: "\u3000 " },
			]),
		).toEqual({
			answers: {
				q1: { answers: ["SQLite", "Postgres", typed] },
				q2: { answers: ["\u3000 "] },
			},
		});
	});

	test("sends an empty list for an unanswered question", () => {
		const request = requestOf(vendored);
		expect(questionResponse(request, [])).toEqual({
			answers: { q1: { answers: [] }, q2: { answers: [] } },
		});
	});

	test.each(corpus.vectors.filter((v) => v.policy === "accept"))(
		"$id reaches the response unchanged",
		(v) => {
			const request = requestOf(vendored);
			const response = questionResponse(request, [
				{ picked: [], other: "" },
				{ picked: [], other: v.text },
			]);
			expect(response).toEqual({
				answers: { q1: { answers: [] }, q2: { answers: [v.text] } },
			});
			expect(answerError(v.text)).toBeNull();
		},
	);

	test("returns distinct notices for known resolutions, separates local and remote submission, and rejects unknown or prototype keys", () => {
		const known = [
			"answered",
			"cancelled",
			"interrupted",
			"declined",
			"timedOut",
		] as const;
		const remote = known.map((resolution) =>
			resolutionNotice(resolution, false),
		);
		const local = known.map((resolution) => resolutionNotice(resolution, true));
		for (const notice of [...remote, ...local]) {
			expect(typeof notice).toBe("string");
			expect((notice ?? "").length).toBeGreaterThan(0);
		}
		expect(new Set(remote).size).toBe(known.length);
		expect(new Set(local).size).toBe(known.length);
		expect(resolutionNotice("timedOut", false)).toBe("Question timed out");
		expect(resolutionNotice("timedOut", true)).toBe("Question timed out");
		expect(resolutionNotice("answered", true)).toBe("Question answered");
		expect(resolutionNotice("answered", true)).not.toBe(
			resolutionNotice("answered", false),
		);
		expect(resolutionNotice("cancelled", true)).not.toBe(
			resolutionNotice("cancelled", false),
		);
		for (const shared of ["interrupted", "declined", "timedOut"] as const) {
			expect(resolutionNotice(shared, true)).toBe(
				resolutionNotice(shared, false),
			);
		}
		for (const invalid of [
			null,
			"",
			"unknown",
			"toString",
			"constructor",
			"valueOf",
			"hasOwnProperty",
		]) {
			expect(resolutionNotice(invalid, false)).toBeNull();
			expect(resolutionNotice(invalid, true)).toBeNull();
		}
	});

	test("does not name a window after this window submitted", () => {
		expect(resolutionNotice("answered", true)).toBe("Question answered");
		expect(resolutionNotice("cancelled", true)).toBe("Question dismissed");
		expect(resolutionNotice("timedOut", true)).toBe("Question timed out");
	});
});

describe("structured question offers", () => {
	test.each(["option labels", "question text"])(
		"compares %s as whole literals under Unicode simple folding",
		(target) => {
			const [choice, number] = batch.questions;
			if (!choice || !number) throw new Error("missing fixture questions");
			function parse(first: string, second: string) {
				const questions =
					target === "option labels"
						? [
								{
									...choice,
									options: [
										{ id: "o1", label: first, description: "First." },
										{ id: "o2", label: second, description: "Second." },
									],
								},
							]
						: [
								{ ...choice, question: first },
								{ ...number, question: second },
							];
				return parseQuestionRequest("r", { ...batch, questions });
			}
			expect(parse("Σ", "ς")).toBeNull();
			expect(parse("K", "K")).toBeNull();
			expect(parse("I", "ı")).not.toBeNull();
			expect(parse("İ", "i\u0307")).not.toBeNull();
			expect(parse("a.[Σ](x)+\\", "A.[ς](x)+\\")).toBeNull();
			expect(parse("AxB", "a.b")).not.toBeNull();
			expect(parse("prefixA", "A")).not.toBeNull();
			if (target === "option labels") expect(parse("oThEr", "A")).toBeNull();
		},
	);

	test("retains explicit defaults and serializes IDs, Other, notes and skip without basic lists", () => {
		const request = requestOf(batch);
		const [choice] = request.questions;
		if (!choice) throw new Error("no choice");
		expect(
			choice.options.map((option, index) =>
				isRecommendedQuestionOption(choice, option, index),
			),
		).toEqual([false, true]);
		expect(request).toMatchObject({
			serverTime: batch.serverTime,
			expiresAt: batch.expiresAt,
			questions: [
				{
					default: { picks: ["o2"] },
					context: "Choose where to keep this draft.",
				},
				{ default: { text: "7" }, input: "number", min: 1, max: 30 },
				{ default: { picks: [] } },
			],
		});
		expect(
			questionResponse(request, [
				{ picked: [], other: "", skipped: true, note: "Not yet" },
				{ picked: [], other: "", text: "7.00" },
				{
					picked: ["o2", "o1"],
					other: "Local",
					optionNotes: { o2: "A", o1: "B" },
				},
			]),
		).toEqual({
			answers: {
				q1: { note: "Not yet" },
				q2: { text: "7.00" },
				q3: {
					picks: ["o1", "o2"],
					other: "Local",
					optionNotes: { o1: "B", o2: "A" },
				},
			},
		});
	});

	test("rejects malformed structured metadata, mismatched IDs and invalid recommendations rather than downgrading", () => {
		const [choice, number] = batch.questions;
		if (!choice || !number) throw new Error("missing fixture questions");
		const first = { ...choice, id: "q1" };
		const second = { ...number, id: "q1" };
		for (const question of [
			{ ...first, default: undefined },
			{ ...first, default: null },
			{ ...first, default: { picks: ["o1", "o2"] } },
			{ ...first, default: { picks: ["o9"] } },
			{ ...first, default: { text: "Disk" } },
			{ ...first, id: "q2" },
			{ ...first, kind: "sandbox_choice" },
			{ ...first, isSecret: true },
			{
				...first,
				options: first.options?.map((option) => ({ ...option, id: "o1" })),
			},
			{ ...first, input: "boolean" },
			{ ...first, context: "\u0000" },
			{ ...second, default: { text: "0" } },
			{ ...second, default: { text: "1e999" } },
			{ ...second, default: { text: "01" } },
			{ ...second, input: "unknown" },
			{ ...second, input: "range", min: 30 },
			{
				...second,
				input: "date",
				min: undefined,
				max: undefined,
				default: { text: "2025-02-29" },
			},
		])
			expect(
				parseQuestionRequest("r", { ...batch, questions: [question] }),
			).toBeNull();
		for (const timing of [
			{ expiresAt: undefined },
			{ serverTime: undefined },
			{ serverTime: NaN },
			{ expiresAt: "123" },
			{ isBlocking: false },
			{ expiresAt: undefined, serverTime: undefined },
		])
			expect(parseQuestionRequest("r", { ...batch, ...timing })).toBeNull();
		expect(
			parseQuestionRequest("r", {
				...batch,
				questions: [{ ...choice, input: "boolean", isOther: false }, number],
			}),
		).toBeNull();
	});

	test("keeps an explicit skip distinct from dismiss in the shared correction transition", () => {
		const request = requestOf({
			...batch,
			questions: batch.questions
				.slice(0, 2)
				.reverse()
				.map((entry, index) => ({ ...entry, id: `q${index + 1}` })),
		});
		expect(
			questionResponse(request, [
				{
					picked: [],
					other: "",
					text: correction.correction.answers.q1.text,
					note: correction.correction.answers.q1.note,
				},
				{ picked: [], other: "", skipped: true },
			]),
		).toEqual({
			answers: { q1: { text: "3.0", note: "private-correction" }, q2: {} },
		});
	});
});

describe("answer text", () => {
	test("counts the quota in Unicode scalars", () => {
		expect(answerError("a".repeat(2000))).toBeNull();
		expect(answerError("\u{1F600}".repeat(2000))).toBeNull();
		expect(answerError("a".repeat(2001))).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
		expect(answerError(`e${"\u0301".repeat(2000)}`)).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
	});

	test("refuses NUL and a lone surrogate", () => {
		expect(answerError("keep\u0000this")).toBe(
			"Remove the NUL character from this answer.",
		);
		expect(answerError("bad\ud800")).toBe(
			"Retype this answer: it holds an incomplete character.",
		);
	});

	test("reads the question from a correction field", () => {
		expect(correctedQuestion("answers.q1.answers[0]")).toBe("q1");
		expect(correctedQuestion("answers.a.answers[1].answers[12]")).toBe(
			"a.answers[1]",
		);
		expect(correctedQuestion("answers.q1")).toBeNull();
		expect(correctedQuestion("input")).toBeNull();
	});

	test("explains a correction by its reason", () => {
		expect(correctionText("text_too_large", "invalid text")).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
		expect(correctionText("something_new", "invalid text: q1")).toBe(
			"invalid text: q1",
		);
	});
});

describe("typed sandbox question matching", () => {
	test("parses typed kind and option ids and dispatches without English label matching", () => {
		const choiceReq = requestOf({
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-1",
			isBlocking: true,
			questions: [
				{
					id: "sandbox",
					kind: "sandbox_choice",
					header: "샌드박스",
					question: "샌드박스 없이 실행할까요?",
					isOther: false,
					multiSelect: false,
					options: [
						{
							id: "dangerously_accept",
							label: "자동 승인으로 계속",
							description: "위험 옵션",
						},
						{
							id: "accept",
							label: "매번 확인하고 계속",
							description: "안전 옵션",
						},
					],
				},
			],
		});
		const choiceQ = choiceReq.questions[0];
		expect(choiceQ).toBeDefined();
		if (choiceQ === undefined) return;
		expect(sandboxQuestionKind(choiceQ)).toBe("sandbox_choice");
		expect(questionKicker(choiceReq)).toBe("Sandbox unavailable");
		const firstOpt = choiceQ.options[0];
		const secondOpt = choiceQ.options[1];
		if (firstOpt === undefined || secondOpt === undefined) return;
		expect(sandboxOptionId(choiceQ, firstOpt)).toBe("dangerously_accept");
		expect(sandboxOptionId(choiceQ, secondOpt)).toBe("accept");
		expect(isCautionQuestionOption(choiceQ, firstOpt)).toBe(true);
		expect(isCautionQuestionOption(choiceQ, secondOpt)).toBe(false);
		expect(isRecommendedQuestionOption(choiceQ, firstOpt, 0)).toBe(false);
		expect(isRecommendedQuestionOption(choiceQ, secondOpt, 1)).toBe(true);

		const grantReq = requestOf({
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-2",
			isBlocking: true,
			questions: [
				{
					id: "root",
					kind: "sandbox_root_grant",
					header: "쓰기 권한",
					question: "/tmp/out 경로 쓰기를 허용할까요?",
					isOther: false,
					multiSelect: false,
					options: [
						{
							id: "grant_once",
							label: "이번만 허용",
							description: "한 번 허용",
						},
						{
							id: "grant_thread",
							label: "스레드 동안 허용",
							description: "스레드 범위 허용",
						},
						{
							id: "deny",
							label: "거부",
							description: "허용 안 함",
						},
					],
				},
			],
		});
		const grantQ = grantReq.questions[0];
		expect(grantQ).toBeDefined();
		if (grantQ === undefined) return;
		expect(sandboxQuestionKind(grantQ)).toBe("sandbox_root_grant");
		expect(questionKicker(grantReq)).toBe("Sandbox write access");
		expect(
			grantQ.options.map((option) => sandboxOptionId(grantQ, option)),
		).toEqual(["grant_once", "grant_thread", "deny"]);
		const g0 = grantQ.options[0];
		const g1 = grantQ.options[1];
		if (g0 === undefined || g1 === undefined) return;
		expect(isRecommendedQuestionOption(grantQ, g0, 0)).toBe(true);
		expect(isRecommendedQuestionOption(grantQ, g1, 1)).toBe(false);
		expect(sandboxOptionId(choiceQ, g0)).toBeNull();
		expect(
			questionResponse(choiceReq, [{ picked: ["accept"], other: "" }]),
		).toEqual({
			answers: { [choiceQ.id]: { answers: ["accept"] } },
		});
		expect(
			questionResponse(grantReq, [{ picked: ["grant_once"], other: "" }]),
		).toEqual({
			answers: { [grantQ.id]: { answers: ["grant_once"] } },
		});
	});

	test("rejects non-string kind or option id", () => {
		const base = {
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-3",
			isBlocking: true,
		};
		expect(
			parseQuestionRequest("r1", {
				...base,
				questions: [
					{
						id: "q1",
						kind: 42,
						header: "Sandbox",
						question: "Choose",
						isOther: false,
						options: [],
					},
				],
			}),
		).toBeNull();
		expect(
			parseQuestionRequest("r2", {
				...base,
				questions: [
					{
						id: "q1",
						kind: "sandbox_choice",
						header: "Sandbox",
						question: "Choose",
						isOther: false,
						options: [{ id: 7, label: "A", description: "B" }],
					},
				],
			}),
		).toBeNull();
	});
});
