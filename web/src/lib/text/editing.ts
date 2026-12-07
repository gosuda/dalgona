import type { Attachment } from "svelte/attachments";
import { isImeKey } from "../ime";
import { nextBoundary, previousBoundary } from "./graphemes";

export interface TextRange {
	readonly start: number;
	readonly end: number;
}

type TextField = HTMLInputElement | HTMLTextAreaElement;

export function deletionRange(
	text: string,
	caret: number,
	direction: "backward" | "forward",
): TextRange | null {
	const index = direction === "backward" ? caret - 1 : caret;
	if (index < 0 || index >= text.length) return null;
	const start = previousBoundary(text, index + 1);
	return { start, end: nextBoundary(text, start) };
}

function deletionDirection(key: string): "backward" | "forward" | null {
	if (key === "Backspace") return "backward";
	return key === "Delete" ? "forward" : null;
}

function selectDeletedCluster(event: KeyboardEvent, field: TextField): void {
	const direction = deletionDirection(event.key);
	if (direction === null || isImeKey(event)) return;
	if (event.altKey || event.ctrlKey || event.metaKey) return;
	if (event.key === "Delete" && event.shiftKey) return;
	const caret = field.selectionStart;
	if (caret === null || caret !== field.selectionEnd) return;
	const range = deletionRange(field.value, caret, direction);
	if (range !== null) field.setSelectionRange(range.start, range.end);
}

export const clusterDeletion: Attachment<TextField> = (field) => {
	const select = (event: KeyboardEvent): void => {
		selectDeletedCluster(event, field);
	};
	const target: HTMLElement = field;
	target.addEventListener("keydown", select);
	return () => target.removeEventListener("keydown", select);
};
