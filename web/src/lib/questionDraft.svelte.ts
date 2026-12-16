import { correctionText } from "./question";
import { structuredAnswer, validSelection } from "./questionAnswer";
import type {
	QuestionCorrection,
	QuestionSelection,
	QuestionSubmission,
	StructuredQuestion,
	StructuredQuestionRequest,
} from "./types";

export class QuestionDraft {
	readonly questions: readonly StructuredQuestion[];
	answers: readonly QuestionSelection[] = $state.raw([]);
	page: number = $state(0);
	dirty: boolean = $state(false);
	editing: boolean = $state(false);
	private lastWarning: QuestionCorrection | null = null;

	constructor(request: StructuredQuestionRequest) {
		this.questions = request.questions;
		this.answers = request.questions.map(({ default: value }) => ({
			picked: value.picks,
			text: value.text,
			other: "",
		}));
	}

	get answer(): QuestionSelection {
		const answer = this.answers[this.page];
		if (!answer) throw new Error("Review has no current answer");
		return answer;
	}

	get complete(): boolean {
		return this.questions.every((q, index) => {
			const answer = this.answers[index];
			return answer !== undefined && validSelection(q, answer);
		});
	}

	change(answer: QuestionSelection): void {
		this.dirty = true;
		this.answers = this.answers.with(this.page, answer);
	}

	edit(index: number): void {
		this.page = index;
		this.editing = true;
	}

	next(): void {
		this.page = this.editing ? this.questions.length : this.page + 1;
		this.editing = false;
	}

	back(): void {
		this.page =
			this.editing && this.complete
				? this.questions.length
				: Math.max(0, this.page - 1);
		this.editing = false;
	}

	reopen(warning: QuestionCorrection): void {
		if (this.lastWarning === warning) return;
		this.lastWarning = warning;
		const id = warning.field.split(".")[1];
		const index = this.questions.findIndex((question) => question.id === id);
		if (index >= 0) this.edit(index);
	}

	issue(
		submission: QuestionSubmission | null,
	): { field: string; message: string } | null {
		const warning = submission?.correction;
		if (!warning || !submission) return null;
		const path = warning.field.split(".");
		const id = path[1];
		const changed = this.questions.some((question, index) => {
			if (id !== undefined && question.id !== id) return false;
			const prior = submission.selections[index];
			const current = this.answers[index];
			if (current === prior) return false;
			return !prior || !current || fieldChanged(question, current, prior, path);
		});
		return changed
			? null
			: {
					field: warning.field,
					message: correctionText(warning.reason, warning.message),
				};
	}
}

function fieldChanged(
	question: StructuredQuestion,
	current: QuestionSelection,
	prior: QuestionSelection,
	path: readonly string[],
): boolean {
	const [, , key, option] = path;
	if (key === undefined)
		return (
			JSON.stringify(structuredAnswer(question, current)) !==
			JSON.stringify(structuredAnswer(question, prior))
		);
	if (key !== "note" && Boolean(current.skipped) !== Boolean(prior.skipped))
		return true;
	if (key === "text" || key === "other" || key === "note")
		return (current[key] ?? "") !== (prior[key] ?? "");
	return question.options.some(({ id }) => {
		if (key === "picks")
			return current.picked.includes(id) !== prior.picked.includes(id);
		if (option !== undefined && option !== id) return false;
		const note = selectedNote(current, id);
		const oldNote = selectedNote(prior, id);
		return option === undefined
			? (note ?? "") !== (oldNote ?? "")
			: note !== oldNote;
	});
}

function selectedNote(
	answer: QuestionSelection,
	id: string,
): string | undefined {
	return answer.picked.includes(id)
		? (answer.optionNotes?.[id] ?? "")
		: undefined;
}
