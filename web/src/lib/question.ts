import { editorError, structuredAnswer } from "./questionAnswer";
import { projectLine } from "./text/display";
import { answerScalars, checkText, type TextReason } from "./text/validate";
import type {
	JsonValue,
	QuestionInput,
	QuestionItem,
	QuestionOption,
	QuestionRequest,
	QuestionSelection,
	RequestId,
	SandboxOptionId,
	SandboxQuestionKind,
	ServerRequest,
	StructuredQuestion,
	StructuredQuestionRequest,
} from "./types";
import { QUESTION_METHOD } from "./types";

interface RawOption {
	readonly id?: unknown;
	readonly label?: unknown;
	readonly description?: unknown;
	readonly preview?: unknown;
}

interface RawQuestion {
	readonly id?: unknown;
	readonly kind?: unknown;
	readonly header?: unknown;
	readonly question?: unknown;
	readonly isOther?: unknown;
	readonly multiSelect?: unknown;
	readonly isSecret?: unknown;
	readonly default?: unknown;
	readonly input?: unknown;
	readonly context?: unknown;
	readonly placeholder?: unknown;
	readonly min?: unknown;
	readonly max?: unknown;
	readonly options?: unknown;
}

interface RawQuestionParams {
	readonly threadId?: unknown;
	readonly turnId?: unknown;
	readonly itemId?: unknown;
	readonly questions?: unknown;
	readonly isBlocking?: unknown;
	readonly serverTime?: unknown;
	readonly expiresAt?: unknown;
}

const textErrors: Readonly<Record<TextReason, string>> = {
	text_too_large: `Shorten this answer to ${answerScalars} characters or fewer.`,
	disallowed_control: "Remove the NUL character from this answer.",
	invalid_encoding: "Retype this answer: it holds an incomplete character.",
	line_break_not_allowed: "Remove the line break from this answer.",
	invalid_offset: "Retype this answer.",
};

const resolutionNotices: Readonly<Record<string, string>> = {
	answered: "Question answered in another window",
	cancelled: "Question dismissed in another window",
	interrupted: "Question closed: the turn was interrupted",
	declined: "Question closed: the agent continues without an answer",
	timedOut: "Question timed out",
};

const submittedNotices: Readonly<Record<string, string>> = {
	...resolutionNotices,
	answered: "Question answered",
	cancelled: "Question dismissed",
};

function isRecord<T extends object>(value: unknown): value is T {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function parseOption(value: unknown): QuestionOption | null {
	if (!isRecord<RawOption>(value)) return null;
	const { id, label, description, preview } = value;
	if (typeof label !== "string" || typeof description !== "string") return null;
	if (id !== undefined && id !== null && typeof id !== "string") return null;
	if (
		preview !== undefined &&
		preview !== null &&
		typeof preview !== "string"
	) {
		return null;
	}
	return {
		...(typeof id === "string" && id !== "" ? { id } : {}),
		label,
		description,
		preview: typeof preview === "string" ? preview : null,
	};
}

function parseOptions(value: unknown): readonly QuestionOption[] | null {
	if (value === undefined || value === null) return [];
	if (!Array.isArray(value)) return null;
	const options: QuestionOption[] = [];
	for (const entry of value) {
		const option = parseOption(entry);
		if (option === null) return null;
		options.push(option);
	}
	return options;
}

function parseQuestion(value: unknown): QuestionItem | null {
	if (!isRecord<RawQuestion>(value)) return null;
	const { id, kind, header, question, isOther, multiSelect } = value;
	if (
		typeof id !== "string" ||
		typeof header !== "string" ||
		typeof question !== "string" ||
		typeof isOther !== "boolean"
	) {
		return null;
	}
	if (kind !== undefined && kind !== null && typeof kind !== "string") {
		return null;
	}
	if (multiSelect !== undefined && typeof multiSelect !== "boolean")
		return null;
	const options = parseOptions(value.options);
	if (options === null) return null;
	return {
		id,
		...(typeof kind === "string" && kind !== "" ? { kind } : {}),
		header,
		question,
		options,
		multiSelect: multiSelect === true,
		isOther,
	};
}

function offeredText(raw: unknown, limit: number): raw is string {
	return typeof raw === "string" && !checkText(raw, { maxScalars: limit });
}
function requiredText(raw: string, limit: number): boolean {
	return (
		offeredText(raw, limit) &&
		/[^\p{White_Space}\p{Cc}\p{Default_Ignorable_Code_Point}]/u.test(
			projectLine(raw),
		)
	);
}

function validBlock(text: unknown): text is string {
	return offeredText(text, answerScalars) && text.split("\n").length <= 40;
}

function foldedLiteral(text: string): RegExp {
	const literal = text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
	return new RegExp(`^${literal}$`, "iu");
}

function modelOptions(
	options: readonly QuestionOption[],
): options is StructuredQuestion["options"] {
	if (options.length > 6 || options.length === 1) return false;
	const labels = ["Other"];
	return options.every((option, index) => {
		if (option.id !== `o${index + 1}` || !requiredText(option.label, 80))
			return false;
		if (
			!requiredText(option.description, 300) ||
			(option.preview !== null && !validBlock(option.preview))
		)
			return false;
		const match = foldedLiteral(option.label);
		if (labels.some((label) => match.test(label))) return false;
		labels.push(option.label);
		return true;
	});
}

function questionInput(
	raw: RawQuestion,
	item: QuestionItem,
): QuestionInput | null {
	if (item.options.length > 0) {
		if (raw.placeholder !== undefined) return null;
		if (item.isOther && raw.input === undefined) return "choice";
		if (
			raw.input === "boolean" &&
			!item.isOther &&
			!item.multiSelect &&
			item.options.length === 2
		)
			return "boolean";
		return null;
	}
	if (item.isOther || item.multiSelect) return null;
	if (raw.input === undefined) return "text";
	const inputs: readonly QuestionInput[] = [
		"text",
		"textarea",
		"date",
		"number",
		"range",
		"email",
		"url",
	];
	return inputs.find((input) => input === raw.input) ?? null;
}

function isBound(value: unknown): value is number | undefined {
	return (
		value === undefined || (typeof value === "number" && Number.isFinite(value))
	);
}

function validBounds(
	input: QuestionInput,
	min: number | undefined,
	max: number | undefined,
): boolean {
	if (input === "range")
		return min !== undefined && max !== undefined && min < max;
	if (input === "number")
		return min === undefined || max === undefined || min <= max;
	return min === undefined && max === undefined;
}

function recommendation(
	raw: unknown,
	item: QuestionItem,
): StructuredQuestion["default"] | null {
	if (!isRecord<{ picks?: unknown; text?: unknown }>(raw)) return null;
	if (Object.keys(raw).some((key) => key !== "text" && key !== "picks"))
		return null;
	if (item.options.length === 0) {
		const { text = "" } = raw;
		return raw.picks === undefined && offeredText(text, answerScalars)
			? { picks: [], text }
			: null;
	}
	const { picks = [] } = raw;
	return raw.text === undefined ? defaultPicks(picks, item) : null;
}

function defaultPicks(
	picks: unknown,
	item: QuestionItem,
): StructuredQuestion["default"] | null {
	if (!Array.isArray(picks)) return null;
	if (
		(!item.multiSelect && picks.length > 1) ||
		picks.length > item.options.length
	)
		return null;
	if (
		!picks.every((id) => item.options.some((option) => option.id === id)) ||
		new Set(picks).size !== picks.length
	)
		return null;
	return { picks, text: "" };
}

function structuredItem(
	raw: RawQuestion,
	item: QuestionItem,
): StructuredQuestion | null {
	const { context = "", placeholder = "", min, max } = raw;
	if (!validBlock(context) || !offeredText(placeholder, 80)) return null;
	if (!isBound(min) || !isBound(max)) return null;
	const input = questionInput(raw, item);
	if (input === null || !validBounds(input, min, max)) return null;
	const value = recommendation(raw.default, item);
	if (value === null || editorError(input, value.text, min, max) !== null)
		return null;
	const { options } = item;
	if (!modelOptions(options)) return null;
	return {
		...item,
		options,
		input,
		context,
		placeholder,
		min,
		max,
		default: value,
	};
}

function parseStructuredItem(
	raw: unknown,
	index: number,
): StructuredQuestion | null {
	if (
		!isRecord<RawQuestion>(raw) ||
		raw.kind !== undefined ||
		raw.isSecret !== false
	)
		return null;
	if (typeof raw.multiSelect !== "boolean" || raw.options === undefined)
		return null;
	const item = parseQuestion(raw);
	if (!item || item.id !== `q${index + 1}`) return null;
	if (!requiredText(item.header, 30) || !requiredText(item.question, 500))
		return null;
	return structuredItem(raw, item);
}

function isUnixMillis(value: unknown): value is number {
	return Number.isSafeInteger(value);
}

function timedQuestions(
	params: RawQuestionParams,
	questions: readonly unknown[],
): Pick<
	StructuredQuestionRequest,
	"expiresAt" | "serverTime" | "receivedAt" | "questions"
> | null {
	const receivedAt = performance.now();
	const { expiresAt, serverTime } = params;
	if (!isUnixMillis(expiresAt) || !isUnixMillis(serverTime)) return null;
	if (questions.length > 4 || params.isBlocking !== true) return null;
	const parsed: StructuredQuestion[] = [];
	for (const raw of questions) {
		const item = parseStructuredItem(raw, parsed.length);
		if (!item) return null;
		const match = foldedLiteral(item.question);
		if (
			parsed.some(
				(q) =>
					match.test(q.question) ||
					(q.input === "boolean") !== (item.input === "boolean"),
			)
		)
			return null;
		parsed.push(item);
	}
	return { expiresAt, serverTime, receivedAt, questions: parsed };
}

export function questionRemainingMs(
	request: StructuredQuestionRequest,
): number {
	const { expiresAt, serverTime, receivedAt } = request;
	return Math.max(0, expiresAt - serverTime - (performance.now() - receivedAt));
}

function hasDecisionFields(raw: unknown): boolean {
	return (
		isRecord<RawQuestion>(raw) &&
		["default", "input", "context", "placeholder", "min", "max"].some((key) =>
			Object.hasOwn(raw, key),
		)
	);
}

function isTimedOffer(
	params: RawQuestionParams,
	questions: readonly unknown[],
): boolean {
	return (
		params.expiresAt !== undefined ||
		params.serverTime !== undefined ||
		questions.some(hasDecisionFields)
	);
}

export function parseQuestionRequest(
	id: RequestId,
	params: unknown,
): QuestionRequest | null {
	if (!isRecord<RawQuestionParams>(params)) return null;
	const { threadId, turnId, itemId, questions, isBlocking } = params;
	if (
		typeof isBlocking !== "boolean" ||
		typeof threadId !== "string" ||
		typeof turnId !== "string" ||
		typeof itemId !== "string" ||
		!Array.isArray(questions) ||
		questions.length === 0
	) {
		return null;
	}
	if (isTimedOffer(params, questions)) {
		const timed = timedQuestions(params, questions);
		return timed === null
			? null
			: { id, method: QUESTION_METHOD, threadId, turnId, itemId, ...timed };
	}
	const parsed: QuestionItem[] = [];
	for (const entry of questions) {
		const question = parseQuestion(entry);
		if (question === null) return null;
		parsed.push(question);
	}
	return {
		id,
		method: QUESTION_METHOD,
		threadId,
		turnId,
		itemId,
		questions: parsed,
	};
}

export function isQuestionRequest(
	request: ServerRequest,
): request is QuestionRequest {
	return request.method === QUESTION_METHOD;
}

const SANDBOX_CHOICE_IDS = new Set<string>(["accept", "dangerously_accept"]);
const SANDBOX_ROOT_GRANT_IDS = new Set<string>([
	"grant_once",
	"grant_thread",
	"deny",
]);

export function sandboxQuestionKind(
	question: QuestionItem,
): SandboxQuestionKind | null {
	if (question.kind === "sandbox_choice") return "sandbox_choice";
	if (question.kind === "sandbox_root_grant") return "sandbox_root_grant";
	return null;
}

export function sandboxOptionId(
	question: QuestionItem,
	option: QuestionOption,
): SandboxOptionId | null {
	const kind = sandboxQuestionKind(question);
	if (kind === null || option.id === undefined) return null;
	if (kind === "sandbox_choice" && SANDBOX_CHOICE_IDS.has(option.id)) {
		return option.id as SandboxOptionId;
	}
	if (kind === "sandbox_root_grant" && SANDBOX_ROOT_GRANT_IDS.has(option.id)) {
		return option.id as SandboxOptionId;
	}
	return null;
}

export function questionKicker(request: QuestionRequest): string {
	for (const question of request.questions) {
		const kind = sandboxQuestionKind(question);
		if (kind === "sandbox_choice") return "Sandbox unavailable";
		if (kind === "sandbox_root_grant") return "Sandbox write access";
	}
	return "Question required";
}

export function isRecommendedQuestionOption(
	question: QuestionItem | StructuredQuestion,
	option: QuestionOption,
	index: number,
): boolean {
	if ("default" in question)
		return (
			option.id !== undefined && question.default.picks.includes(option.id)
		);
	const kind = sandboxQuestionKind(question);
	if (kind === "sandbox_choice") {
		return sandboxOptionId(question, option) === "accept";
	}
	if (kind === "sandbox_root_grant") {
		return sandboxOptionId(question, option) === "grant_once";
	}
	return index === 0;
}

export function isCautionQuestionOption(
	question: QuestionItem,
	option: QuestionOption,
): boolean {
	return (
		sandboxQuestionKind(question) === "sandbox_choice" &&
		sandboxOptionId(question, option) === "dangerously_accept"
	);
}

function answerTexts(
	question: QuestionItem,
	selection: QuestionSelection | undefined,
): readonly string[] {
	const picked = question.options
		.map((option) => option.id ?? option.label)
		.filter((value) => selection?.picked.includes(value) === true);
	return [...picked, selection?.other ?? ""].filter((text) => text !== "");
}

export function answerError(text: string): string | null {
	const reason = checkText(text, { maxScalars: answerScalars });
	return reason === undefined ? null : textErrors[reason];
}

export function correctionText(reason: string, message: string): string {
	return Object.hasOwn(textErrors, reason)
		? textErrors[reason as TextReason]
		: message;
}

export function correctedQuestion(field: string): string | null {
	return /^answers\.(.+)\.answers\[\d+\]$/s.exec(field)?.[1] ?? null;
}

export function questionResponse(
	request: QuestionRequest,
	selections: readonly QuestionSelection[],
): JsonValue {
	const answers: Record<string, JsonValue> = {};
	if (request.expiresAt !== undefined) {
		request.questions.forEach((question, index) => {
			const selection = selections[index];
			if (selection === undefined) throw new Error("Missing answer or skip.");
			answers[question.id] = structuredAnswer(question, selection);
		});
		return { answers };
	}
	request.questions.forEach((question, index) => {
		answers[question.id] = {
			answers: answerTexts(question, selections[index]),
		};
	});
	return { answers };
}

export function resolutionNotice(
	resolution: string | null,
	submitted: boolean | null,
): string | null {
	if (resolution === null || !Object.hasOwn(resolutionNotices, resolution)) {
		return null;
	}
	const notices = submitted === false ? resolutionNotices : submittedNotices;
	return notices[resolution] ?? null;
}
