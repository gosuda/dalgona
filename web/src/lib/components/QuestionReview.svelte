<script lang="ts">
import EscapedText from "#lib/components/EscapedText.svelte";
import type { QuestionDraft } from "#lib/questionDraft.svelte.ts";
import { distinctLines, escaped, projectLine } from "#lib/text/display.ts";
import type { QuestionSelection, StructuredQuestion } from "#lib/types.ts";

interface Props {
	draft: QuestionDraft;
	issue: { field: string; message: string } | null;
}

let { draft, issue }: Props = $props();
const rejectedId = $derived(issue?.field.split(".")[1]);

function status(
	question: StructuredQuestion,
	answer: QuestionSelection,
): string {
	if (answer.skipped) return "Skipped";
	const initial = question.default;
	if (
		answer.other ||
		answer.text !== initial.text ||
		answer.picked.length !== initial.picks.length
	)
		return "Edited";
	return initial.picks.every((id) => answer.picked.includes(id))
		? "Recommendation"
		: "Edited";
}
</script>

<ol>
	{#each draft.questions as question, index (question.id)}
		{@const answer = draft.answers[index]}
		{@const title = projectLine(question.header)}
		{@const error = question.id === rejectedId ? issue?.message : undefined}
		{@const labels = distinctLines(question.options.map(option=>option.label))}
		{#if answer}
			<li>
				<div class="summary">
					<h3><EscapedText text={title} /></h3>
					<span>{status(question,answer)}</span>
					<button class="quiet" aria-label={`Edit ${escaped(title)}`} aria-describedby={error ? "question-review-error" : undefined} onclick={()=>draft.edit(index)}>Edit</button>
				</div>
				{#if error}<p class="field-error" id="question-review-error" role="alert">{error}</p>{/if}
				{#if !answer.skipped}
					{#each question.options as option, i (option.id)}
						{#if answer.picked.includes(option.id)}
							<p>{#if question.input === "boolean"}{i === 0 ? "True" : "False"} · {/if}<EscapedText text={labels[i] ?? ""} /></p>
							{#if answer.optionNotes?.[option.id]}
								<p class="note">Option note: <span><EscapedText text={answer.optionNotes[option.id] ?? ""} /></span></p>
							{/if}
						{/if}
					{/each}
					{#if answer.text}<p><EscapedText text={answer.text} /></p>{/if}
					{#if answer.other}<p>Other: <EscapedText text={answer.other} /></p>{/if}
				{/if}
				{#if answer.note}<p class="note">Note: <span><EscapedText text={answer.note} /></span></p>{/if}
			</li>
		{/if}
	{/each}
</ol>

<style>
	ol {
		margin: 0;
		padding-inline-start: var(--space-5);
	}

	li {
		padding-block: var(--space-2);
		border-bottom: var(--border-width) solid var(--line);
	}

	.summary {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		font-size: var(--size-small);
		color: var(--dim);
	}

	h3 {
		margin: 0 auto 0 0;
		color: var(--text);
		font-size: var(--size-body);
		font-weight: var(--weight-title);
	}

	p {
		margin: var(--space-1) 0;
		white-space: pre-wrap;
		unicode-bidi: isolate;
	}

	.field-error { color: var(--failed-text); }

	.note {
		color: var(--dim);
		font-size: var(--size-small);
	}
</style>
