<script lang="ts">
import { onDestroy, tick, untrack } from "svelte";
import EscapedText from "#lib/components/EscapedText.svelte";
import QuestionPage from "#lib/components/QuestionPage.svelte";
import QuestionReview from "#lib/components/QuestionReview.svelte";
import QuestionTime from "#lib/components/QuestionTime.svelte";
import { scrollDetails } from "#lib/decisionScroll.ts";
import { handoffFocus, messageOrTranscript } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import { answerError, questionRemainingMs } from "#lib/question.ts";
import { hasAnswer, validSelection } from "#lib/questionAnswer.ts";
import { QuestionDraft } from "#lib/questionDraft.svelte.ts";
import { projectLine } from "#lib/text/display.ts";
import type {
	QuestionSelection,
	QuestionSubmission,
	StructuredQuestionRequest,
} from "#lib/types.ts";

interface Props {
	request: StructuredQuestionRequest;
	draft?: QuestionDraft | undefined;
	submission: QuestionSubmission | null;
	position: number;
	total: number;
	subagent: string | null;
	holdFocus: boolean;
	onSubmit: (
		request: StructuredQuestionRequest,
		answers: readonly QuestionSelection[],
	) => void;
	onDismiss: (request: StructuredQuestionRequest) => void;
	onAnnounce: ((text: string) => void) | undefined;
}

let {
	request,
	draft = new QuestionDraft(request),
	submission,
	position,
	total,
	subagent,
	holdFocus,
	onSubmit,
	onDismiss,
	onAnnounce,
}: Props = $props();
let card: HTMLElement;
let heading: HTMLElement;
let details: HTMLElement;
let confirming = $state(false);
let composing = $state(false);
let remaining = $state(untrack(() => questionRemainingMs(request)));
const question = $derived(request.questions[draft.page]);
const sent = $derived(submission?.correction === null);
const waiting = $derived(sent || remaining === 0);
const correction = $derived(waiting ? null : submission?.correction);
const issue = $derived(draft.issue(submission));
const rejectedId = $derived(correction?.field.split(".")[1]);
const pageIssue = $derived(
	!question || !rejectedId || rejectedId === question.id ? issue : null,
);
const title = $derived(
	waiting
		? sent
			? "Answer sent"
			: "Waiting for the host"
		: confirming
			? "Dismiss these questions?"
			: question
				? projectLine(question.header)
				: "Review",
);
const progress = $derived(
	question && !waiting && !confirming
		? `Question ${draft.page + 1} of ${request.questions.length}`
		: `${request.questions.length} ${request.questions.length === 1 ? "question" : "questions"}`,
);
const action = $derived(
	draft.editing || draft.page + 1 === request.questions.length
		? "Review"
		: "Next",
);
const canAdvance = $derived(
	question !== undefined &&
		!pageIssue &&
		validSelection(question, draft.answer),
);
const canSkip = $derived(
	question !== undefined &&
		pageIssue?.field !== `answers.${question.id}.note` &&
		(canAdvance || validSkipText(draft.answer)),
);
const restoreFocus = handoffFocus(messageOrTranscript);
onDestroy(() => onAnnounce?.(""));

$effect(() => {
	const warning = correction;
	if (warning) untrack(() => draft.reopen(warning));
});

$effect(() => {
	const label = waiting || confirming || !question ? title : "";
	const step = progress;
	const warning = correction;
	untrack(() => {
		details.scrollTop = 0;
		onAnnounce?.(
			warning && pageIssue
				? "Check the highlighted answer."
				: `${step}. ${label}`,
		);
		if (
			holdFocus ||
			(remaining === 0 &&
				document.activeElement !== document.body &&
				!card.contains(document.activeElement))
		)
			return;
		if (!warning || !pageIssue) {
			heading.focus();
			return;
		}
		void tick().then(() => {
			if (!card?.isConnected || holdFocus || warning !== correction) return;
			const field = document.getElementById(warning.field);
			const target = details.contains(field)
				? field
				: details.querySelector<HTMLElement>("[aria-invalid=true]");
			(target ?? heading).focus();
			target?.scrollIntoView({ block: "nearest" });
		});
	});
});

function canReply(): boolean {
	remaining = questionRemainingMs(request);
	return !waiting && !composing;
}

function dismiss(): void {
	if (!canReply()) return;
	if (draft.dirty && !confirming) {
		confirming = true;
		return;
	}
	confirming = false;
	onDismiss(request);
}

function validSkipText(answer: QuestionSelection): boolean {
	return (
		!answerError(answer.note ?? "") &&
		!answerError(answer.text ?? "") &&
		!answerError(answer.other) &&
		answer.picked.every((id) => !answerError(answer.optionNotes?.[id] ?? ""))
	);
}

function skip(): void {
	if (!canSkip || composing || waiting) return;
	draft.change({
		picked: [],
		other: "",
		note: draft.answer.note ?? "",
		skipped: true,
	});
	draft.next();
}

function submit(): void {
	if (issue || question || !draft.complete || !canReply()) return;
	onSubmit(request, draft.answers);
}

function onKeydown(event: KeyboardEvent): void {
	if (event.defaultPrevented || composing || isImeKey(event)) return;
	const target = event.target;
	if (!(target instanceof HTMLElement) || !card.contains(target)) return;
	if (event.key !== "Escape") {
		scrollDetails(event, target, details);
		return;
	}
	if (waiting) return;
	event.preventDefault();
	if (target.matches("textarea,input:not([type=checkbox],[type=radio])"))
		heading.focus();
	else leavePage();
}

function leavePage(): void {
	if (confirming) confirming = false;
	else if (draft.page > 0 || draft.editing) draft.back();
	else dismiss();
}

function composition(event: CompositionEvent): void {
	if (event.target instanceof Node && card.contains(event.target))
		composing = event.type === "compositionstart";
}
</script>

<svelte:window onkeydown={onKeydown} oncompositionstart={composition} oncompositionend={composition} />

<section class="question-card" aria-labelledby="question-title" bind:this={card} {@attach restoreFocus}>
	<header>
		<span>{progress}{total > 1 ? ` · Request ${position} of ${total}` : ""}</span>
		<QuestionTime {request} bind:remaining />
	</header>
	<h2 id="question-title" tabindex="-1" bind:this={heading}><EscapedText text={title} /></h2>
	<p class="timeout">Recommendations apply at timeout</p>
	<div role="region" aria-label="Question details" class="question-body" bind:this={details}>
		{#if subagent !== null}<p>From subagent <EscapedText text={projectLine(subagent)} /></p>{/if}
		{#if waiting}
			<p>{sent ? "Waiting for the question to close." : "This window can no longer send a reply."}</p>
		{:else if confirming}
			<p>Your answers and notes will not be sent.</p>
		{:else}
			<p class="field-error" role="alert">{issue && (issue.field === "answers" || issue.field === `answers.${question?.id}`) ? issue.message : ""}</p>
			{#if question}
				{#key question.id}<QuestionPage {question} {draft} issue={pageIssue} />{/key}
				{#if !hasAnswer(draft.answer)}<p id="answer-needed">Answer or skip this question to continue.</p>{/if}
			{:else}
				<QuestionReview {draft} {issue} />
			{/if}
		{/if}
	</div>
	{#if !waiting}
		<footer>
			{#if confirming}
				<button class="quiet" onclick={()=>confirming = false}>Keep editing</button>
				<button class="danger" onclick={dismiss}>Confirm dismissal</button>
			{:else}
				<div class="secondary-actions">
					{#if draft.page > 0 || draft.editing}<button class="quiet" disabled={composing} onclick={()=>draft.back()}>Back</button>{/if}
					{#if question}<button class="quiet" disabled={!canSkip || composing} onclick={skip}>Skip</button>{/if}
					<button class="quiet" disabled={composing} onclick={dismiss}>Dismiss</button>
				</div>
				{#if question}
					<button class="point" disabled={!canAdvance || composing} aria-describedby={!hasAnswer(draft.answer) ? "answer-needed" : undefined} onclick={()=>draft.next()}>{action}</button>
				{:else}
					<button class="point" disabled={!!issue || !draft.complete} onclick={submit}>Submit</button>
				{/if}
			{/if}
		</footer>
	{/if}
</section>

<style>
	.question-card {
		display: flex;
		flex: none;
		flex-direction: column;
		min-width: 0;
		max-width: 100%;
		margin: var(--space-2) var(--space-6) 0;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		padding: var(--space-4);
		background: var(--surface);
		color: var(--text);
		font-size: var(--size-body);
		line-height: var(--leading-body);
		overflow-wrap: anywhere;
	}

	header, .secondary-actions {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		justify-content: space-between;
		gap: var(--space-1);
	}

	header, .timeout, #answer-needed {
		color: var(--dim);
		font-size: var(--size-small);
	}

	h2 {
		margin: var(--question-margin) 0 var(--space-1);
		font-family: var(--face-title);
		font-size: var(--size-heading);
		line-height: var(--leading-question);
		font-weight: var(--weight-title);
	}

	p { margin: 0 0 var(--space-2); }
	.field-error { color: var(--failed-text); }
	.field-error:empty { margin: 0; }

	.question-body {
		--body-floor: calc(var(--control-height) * 2 + var(--space-6));
		min-width: 0;
		max-height: clamp(var(--body-floor), calc(var(--vvh, 100dvh) * 0.4), 40rem);
		margin-inline: calc(-1 * var(--space-1));
		padding: var(--space-1);
		scroll-padding-block: var(--space-1);
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	footer {
		display: grid;
		position: sticky;
		inset-block-end: 0;
		background: var(--surface);
		gap: var(--space-2);
		grid-template-columns: auto minmax(0,1fr);
		align-items: center;
		margin-block-start: var(--space-3);
	}

	button {
		min-width: 0;
		max-width: 100%;
		border-radius: var(--radius-decision);
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.point {
		min-height: var(--primary-decision-height);
		font-size: var(--size-body);
	}

	@media (max-height: 30rem) {
		.question-body { max-height: var(--body-floor); }
	}

	@media (max-width: 52rem) {
		.question-card { margin-inline: var(--space-2); padding: var(--space-3); }
	}

	@media (max-width: 28rem) {
		footer { grid-template-columns: minmax(0, 1fr); }
		.secondary-actions button { flex: 1; padding-inline: var(--space-1); }
	}
</style>
