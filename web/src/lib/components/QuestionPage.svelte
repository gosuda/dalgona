<script lang="ts">
import EscapedText from "#lib/components/EscapedText.svelte";
import QuestionField from "#lib/components/QuestionField.svelte";
import { isImeKey } from "#lib/ime.ts";
import { isRecommendedQuestionOption } from "#lib/question.ts";
import type { QuestionDraft } from "#lib/questionDraft.svelte.ts";
import { distinctLines, projectBlock, projectLine } from "#lib/text/display.ts";
import type { StructuredQuestion } from "#lib/types.ts";

interface Props {
	question: StructuredQuestion;
	draft: QuestionDraft;
	issue: { field: string; message: string } | null;
}

let { question, draft, issue }: Props = $props();
let focused = $state<number | null>(null);
let options: HTMLElement;
const prefix = $derived(`answers.${question.id}`);
const header = $derived(projectLine(question.header));
const answer = $derived(draft.answer);
const labels = $derived(
	distinctLines(question.options.map((option) => option.label)),
);
const hasPreview = $derived(
	question.options.some((option) => option.preview !== null),
);
const previewIndex = $derived(
	focused ??
		question.options.findIndex((option) => answer.picked.includes(option.id)),
);
const preview = $derived(question.options[previewIndex]?.preview);
const choiceError = $derived(
	issue?.field === `${prefix}.picks` || issue?.field === `${prefix}.optionNotes`
		? issue.message
		: "",
);

function choose(id: string): void {
	const picked = answer.picked;
	if (!question.multiSelect) {
		draft.change({ ...answer, picked: [id], other: "", skipped: false });
		return;
	}
	draft.change({
		...answer,
		skipped: false,
		picked: picked.includes(id)
			? picked.filter((key) => key !== id)
			: [...picked, id],
	});
}

function setOther(other: string): void {
	const picked = question.multiSelect || !other ? answer.picked : [];
	draft.change({ ...answer, picked, other, skipped: false });
}

function focusOption(event: KeyboardEvent, index: number): void {
	if (isImeKey(event) || event.altKey || event.ctrlKey || event.metaKey) return;
	const offsets: Record<string, number> = {
		ArrowDown: 1,
		ArrowRight: 1,
		ArrowUp: -1,
		ArrowLeft: -1,
	};
	const step = offsets[event.key];
	if (step === undefined) return;
	event.preventDefault();
	const count = question.options.length;
	const controls = options.querySelectorAll<HTMLInputElement>(
		"input[type=radio],input[type=checkbox]",
	);
	controls[(index + step + count) % count]?.focus();
}
</script>

<fieldset>
	<legend><EscapedText text={projectLine(question.question)} /></legend>
	{#if question.context}<p class="context"><EscapedText text={projectBlock(question.context)} /></p>{/if}
	{#if question.multiSelect}<p>Choose one or more.</p>{/if}
	{#if answer.skipped}<p>Skipped</p>{/if}
	<div class:compare={hasPreview}>
		<div class="options" bind:this={options}>
			{#each question.options as option, i (option.id)}
				{@const selected = answer.picked.includes(option.id)}
				{@const label = labels[i] ?? ""}
				<label class="option" class:selected>
					<input type={question.multiSelect ? "checkbox" : "radio"}
						name={`${prefix}.picks`} checked={selected}
						aria-labelledby={`choice-${option.id}`}
						aria-describedby={`description-${option.id}${choiceError ? " choice-error" : ""}`}
						aria-invalid={choiceError ? "true" : undefined}
						onfocus={()=>focused=i} onkeydown={(event)=>focusOption(event,i)}
						onchange={()=>{focused=i;choose(option.id);}} />
					<span id={`choice-${option.id}`}>
						<EscapedText text={label} />
						{#if question.input === "boolean"}<span class="verdict">{i === 0 ? "True" : "False"}</span>{/if}
						{#if isRecommendedQuestionOption(question, option, i)}<strong>Recommended</strong>{/if}
					</span>
					<span class="description" id={`description-${option.id}`}><EscapedText text={projectLine(option.description)} /></span>
				</label>
				{#if selected}
					<QuestionField {issue} id={`${prefix}.optionNotes.${option.id}`} label={`Note for ${label}`}
						value={answer.optionNotes?.[option.id] ?? ""}
						onEdit={text=>draft.change({...answer,optionNotes:{...answer.optionNotes,[option.id]:text}})} />
				{/if}
			{/each}
			<p class="field-error" id="choice-error" role="alert">{choiceError}</p>
			{#if question.isOther}
				<QuestionField {issue} id={`${prefix}.other`} label={`Other answer for ${header}`} value={answer.other} onEdit={setOther} />
			{:else if question.options.length === 0}
				<QuestionField {question} {issue} id={`${prefix}.text`} label={header} value={answer.text ?? ""}
					onEdit={text=>draft.change({...answer,text,skipped:false})} />
			{/if}
		</div>
		{#if hasPreview && previewIndex >= 0}
			<figure aria-labelledby="preview-label">
				<figcaption id="preview-label">Preview · <EscapedText text={labels[previewIndex] ?? ""} /></figcaption>
				<pre class="preview"><EscapedText text={preview ? projectBlock(preview) : "No preview"} /></pre>
			</figure>
		{/if}
	</div>
	<QuestionField {issue} id={`${prefix}.note`} label={`Note for ${header}`} value={answer.note ?? ""}
		onEdit={note=>draft.change({...answer,note})} />
</fieldset>

<style>
	fieldset, legend, .options, figure {
		margin: 0;
		min-width: 0;
		border: 0;
		padding: 0;
	}

	legend, p {
		margin: 0 0 var(--space-2);
		max-width: 100%;
	}

	.context, figcaption, .description, .verdict {
		font-weight: var(--weight-text);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.context, pre {
		white-space: pre-wrap;
		unicode-bidi: isolate;
	}

	.option {
		display: grid;
		grid-template-columns: var(--option-mark-column) minmax(0, 1fr);
		column-gap: var(--option-gap);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-tag);
		padding: var(--option-padding-block) var(--option-padding-inline);
		min-height: var(--option-height);
		margin-block-start: var(--space-2);
		font-size: var(--size-label);
		font-weight: var(--weight-title);
		line-height: var(--leading-option);
		cursor: pointer;
	}

	.option.selected {
		background: var(--tone);
		border-inline-start: var(--selection-bar-width) solid var(--text);
	}

	.option:focus-within {
		outline: var(--focus-width) solid var(--text);
		outline-offset: var(--focus-offset);
	}

	.option input {
		grid-row: span 2;
		width: var(--option-mark-size);
		height: var(--option-mark-size);
		margin: var(--space-1) 0 0;
		accent-color: var(--text);
	}

	.description { line-height: var(--leading-description); }
	.verdict, strong { margin-inline-start: var(--space-2); }
	strong { font-size: var(--size-small); }
	.field-error { color: var(--failed-text); }
	.field-error:empty { margin: 0; }

	figure {
		margin-block-start: var(--space-2);
		align-self: start;
		border-radius: var(--radius-tag);
		background: var(--tone);
		padding: var(--space-3);
	}

	pre {
		margin: var(--space-2) 0 0;
		font-family: var(--face-mono);
		font-size: var(--size-small);
		line-height: var(--leading-code);
	}

	@media (min-width: 52rem) {
		.compare {
			display: grid;
			grid-template-columns: repeat(2, minmax(0, 1fr));
			gap: var(--space-4);
		}

		figure {
			max-height: 36dvh;
			overflow: auto;
		}
	}
</style>
