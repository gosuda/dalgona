<script lang="ts">
import EscapedText from "#lib/components/EscapedText.svelte";
import { hasLineBreak, oneLine } from "#lib/oneLine.ts";
import { answerError } from "#lib/question.ts";
import { editorError } from "#lib/questionAnswer.ts";
import { escaped, projectLine } from "#lib/text/display.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { newlinesToLF } from "#lib/text/validate.ts";
import type { StructuredQuestion } from "#lib/types.ts";

interface Props {
	id: string;
	label: string;
	value: string;
	question?: StructuredQuestion;
	issue: { field: string; message: string } | null;
	onEdit: (text: string) => void;
}

let { id, label, value, question, issue, onEdit }: Props = $props();
let refusal = $state("");
let composing = false;
const input = $derived(question?.input ?? "textarea");
const min = $derived(question?.min);
const max = $derived(question?.max);
const multiline = $derived(
	input === "textarea" || hasLineBreak(question?.default.text ?? ""),
);
const mode = $derived(
	input === "email" || input === "url"
		? input
		: input === "number" || input === "range"
			? "decimal"
			: "text",
);
const error = $derived(
	answerError(value) ??
		editorError(input, value, min, max) ??
		(issue?.field === id ? issue.message : refusal),
);
const description = $derived(
	[
		min !== undefined || max !== undefined ? `${id}-bounds` : "",
		error ? `${id}-error` : "",
	]
		.filter(Boolean)
		.join(" "),
);
const attributes = $derived({
	id,
	placeholder: escaped(projectLine(question?.placeholder ?? "")),
	"aria-invalid": error ? ("true" as const) : undefined,
	"aria-describedby": description || undefined,
	autocomplete: "off" as const,
	value,
});

function commit(field: HTMLInputElement | HTMLTextAreaElement): void {
	if (composing) return;
	refusal = "";
	const candidate = newlinesToLF(field.value);
	if (candidate !== value) onEdit(candidate);
}

function endComposition(field: HTMLInputElement | HTMLTextAreaElement): void {
	composing = false;
	commit(field);
}
</script>

<div class="editor">
	<label for={id}><EscapedText text={label} /></label>
	{#if question?.default.text}
		<p class="recommendation">Recommended: <EscapedText text={question.default.text} /></p>
	{/if}
	{#if min !== undefined || max !== undefined}
		<p id={`${id}-bounds`}>{min !== undefined ? `Minimum ${min}` : ""}{min !== undefined && max !== undefined ? " · " : ""}{max !== undefined ? `Maximum ${max}` : ""}</p>
	{/if}
	{#if multiline}
		<textarea
			{...attributes}
			rows={question ? 4 : 2}
			oncompositionstart={() => (composing = true)}
			oncompositionend={(event) => endComposition(event.currentTarget)}
			oninput={(event) => commit(event.currentTarget)}
			{@attach clusterDeletion}
		></textarea>
	{:else}
		<input
			{...attributes}
			type={input === "date" ? "date" : "text"}
			inputmode={mode}
			oncompositionstart={() => (composing = true)}
			oncompositionend={(event) => endComposition(event.currentTarget)}
			oninput={(event) => commit(event.currentTarget)}
			{@attach oneLine((message) => (refusal = message))}
			{@attach clusterDeletion}
		/>
	{/if}
	{#if input === "range"}
		<input type="range" {min} {max} step="any" value={value || undefined}
			aria-label={`Adjust ${escaped(label)}`} aria-describedby={`${id}-bounds`}
			aria-valuetext={value || "No value selected"}
			oninput={(event) => commit(event.currentTarget)} />
	{/if}
	{#if escaped(value) !== value}<p><EscapedText text={value} /></p>{/if}
	<p class="field-error" id={`${id}-error`} role="alert">{error}</p>
</div>

<style>
	.editor {
		margin-block-start: var(--space-2);
		min-width: 0;
	}

	label {
		font-size: var(--size-label);
		font-weight: var(--weight-title);
	}

	textarea, input {
		display: block;
		width: 100%;
		min-width: 0;
		min-height: var(--control-height);
		margin-block-start: var(--space-1);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-tag);
		background: var(--surface);
		color: var(--text);
		font: inherit;
		font-size: max(1rem, var(--size-body));
		padding: var(--space-1) var(--space-2);
	}

	textarea {
		resize: vertical;
		white-space: pre-wrap;
	}

	p {
		margin: 0;
		font-size: var(--size-small);
		color: var(--dim);
		white-space: pre-wrap;
	}

	.field-error {
		color: var(--failed-text);
	}
</style>
