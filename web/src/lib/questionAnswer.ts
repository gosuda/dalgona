import { answerScalars, checkText } from "./text/validate";
import type {
	JsonValue,
	QuestionInput,
	QuestionSelection,
	StructuredQuestion,
	StructuredQuestionRequest,
} from "./types";

function dateError(text: string): string | null {
	const date = new Date(`${text}T00:00:00Z`);
	return /^\d{4}-\d{2}-\d{2}$/.test(text) &&
		Number.isFinite(date.getTime()) &&
		date.toISOString().startsWith(text)
		? null
		: "Enter a calendar date as YYYY-MM-DD.";
}

export function editorError(
	input: QuestionInput,
	text: string,
	min?: number,
	max?: number,
): string | null {
	if (text === "") return null;
	if (input === "date") return dateError(text);
	if (input !== "number" && input !== "range") return null;
	const value = Number(text);
	if (
		!Number.isFinite(value) ||
		!/^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(text)
	)
		return "Enter a finite JSON number.";
	if (min !== undefined && value < min)
		return `Enter a number of at least ${min}.`;
	if (max !== undefined && value > max)
		return `Enter a number no greater than ${max}.`;
	return null;
}

export function hasAnswer(answer: QuestionSelection): boolean {
	return (
		answer.skipped === true ||
		answer.picked.length > 0 ||
		answer.other !== "" ||
		!!answer.text
	);
}

export function validSelection(
	question: StructuredQuestion,
	answer: QuestionSelection,
): boolean {
	if (checkText(answer.note ?? "", { maxScalars: answerScalars })) return false;
	if (answer.skipped) return true;
	if (!hasAnswer(answer)) return false;
	const text = answer.text ?? "";
	if (
		checkText(text, { maxScalars: answerScalars }) ||
		checkText(answer.other, { maxScalars: answerScalars })
	)
		return false;
	if (question.options.length > 0)
		return text === "" && validChoices(question, answer);
	return (
		answer.picked.length === 0 &&
		answer.other === "" &&
		editorError(question.input, text, question.min, question.max) === null
	);
}

function validChoices(
	question: StructuredQuestion,
	answer: QuestionSelection,
): boolean {
	if (!question.isOther && answer.other !== "") return false;
	if (
		!question.multiSelect &&
		answer.picked.length + Number(answer.other !== "") > 1
	)
		return false;
	if (new Set(answer.picked).size !== answer.picked.length) return false;
	return answer.picked.every(
		(id) =>
			question.options.some((option) => option.id === id) &&
			!checkText(answer.optionNotes?.[id] ?? "", { maxScalars: answerScalars }),
	);
}

export function structuredAnswer(
	question: StructuredQuestion,
	answer: QuestionSelection,
): JsonValue {
	const result: {
		note?: string;
		text?: string;
		other?: string;
		picks?: string[];
		optionNotes?: Record<string, string>;
	} = {};
	if (answer.note) result.note = answer.note;
	if (answer.skipped) return result;
	if (answer.text) result.text = answer.text;
	if (answer.other) result.other = answer.other;
	if (answer.picked.length === 0) return result;
	const picks: string[] = [];
	const notes: Record<string, string> = {};
	for (const { id } of question.options) {
		if (!answer.picked.includes(id)) continue;
		picks.push(id);
		const note = answer.optionNotes?.[id];
		if (note) notes[id] = note;
	}
	result.picks = picks;
	if (Object.keys(notes).length > 0) result.optionNotes = notes;
	return result;
}

export function matchesField(
	request: StructuredQuestionRequest,
	field: string,
): boolean {
	if (field === "answers") return true;
	const [root, id, key, option, ...rest] = field.split(".");
	const question = request.questions.find((q) => q.id === id);
	if (root !== "answers" || !question || rest.length) return false;
	return matchesQuestionField(question, key, option);
}

function matchesQuestionField(
	question: StructuredQuestion,
	key: string | undefined,
	option: string | undefined,
): boolean {
	if (option !== undefined)
		return (
			key === "optionNotes" &&
			question.options.some((entry) => entry.id === option)
		);
	if (key === "text") return question.options.length === 0;
	if (key === "other") return question.isOther;
	if (key === "picks" || key === "optionNotes")
		return question.options.length > 0;
	return key === undefined || key === "note";
}
