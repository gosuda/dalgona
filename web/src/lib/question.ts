import { answerScalars, checkText, type TextReason } from "./text/validate";
import type {
	JsonValue,
	QuestionItem,
	QuestionOption,
	QuestionRequest,
	QuestionSelection,
	RequestId,
	SandboxOptionId,
	SandboxQuestionKind,
	ServerRequest,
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
	readonly options?: unknown;
}

interface RawQuestionParams {
	readonly threadId?: unknown;
	readonly turnId?: unknown;
	readonly itemId?: unknown;
	readonly questions?: unknown;
	readonly isBlocking?: unknown;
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
	question: QuestionItem,
	option: QuestionOption,
	index: number,
): boolean {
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
	request.questions.forEach((question, index) => {
		answers[question.id] = {
			answers: answerTexts(question, selections[index]),
		};
	});
	return { answers };
}

export function resolutionNotice(
	resolution: string | null,
	submitted: boolean,
): string | null {
	if (resolution === null || !Object.hasOwn(resolutionNotices, resolution)) {
		return null;
	}
	const notices = submitted ? submittedNotices : resolutionNotices;
	return notices[resolution] ?? null;
}
