<script lang="ts">
import { messageOrTranscript } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";

interface BtwEntry {
	readonly id: number;
	readonly question: string;
	readonly answer: string;
	readonly model?: string;
}

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
const titleId = $props.id();
let dialog = $state<HTMLDialogElement>();
let input = $state<HTMLInputElement>();
let opener: HTMLElement | null = null;
let composing = $state(false);
let heldEscape = false;
let question = $state("");
let entries = $state<readonly BtwEntry[]>([]);
let busy = $state(false);
let error = $state("");
let seq = 0;

$effect(() => {
	const node = dialog;
	if (node === undefined) return;
	if (open && !node.open) {
		opener =
			document.activeElement instanceof HTMLElement
				? document.activeElement
				: null;
		node.show();
		(input ?? node).focus();
	} else if (!open && node.open) {
		node.close();
		if (
			opener !== null &&
			opener !== document.body &&
			opener.isConnected &&
			!opener.matches(":disabled")
		) {
			opener.focus();
		} else {
			const fallback = messageOrTranscript();
			fallback?.focus({ preventScroll: fallback.id === "transcript" });
		}
		opener = null;
	}
});

function revealFocus(event: FocusEvent): void {
	const target = event.target;
	if (
		!dialog?.open ||
		!(target instanceof HTMLElement) ||
		dialog.contains(target) ||
		!target.matches(":focus-visible")
	)
		return;
	const box = target.getBoundingClientRect();
	const drawer = dialog.getBoundingClientRect();
	if (
		box.left < drawer.left ||
		box.right > drawer.right ||
		box.top < drawer.top ||
		box.bottom > drawer.bottom
	)
		return;
	opener = target;
	session.closePanel();
}

function onKey(event: KeyboardEvent): void {
	if (event.key !== "Escape") return;
	event.preventDefault();
	if (isImeKey(event)) heldEscape = true;
	if (composing || isImeKey(event)) return;
	session.closePanel();
}

function onRelease(event: KeyboardEvent): void {
	if (event.key === "Escape") heldEscape = false;
}

function onCancel(event: Event): void {
	event.preventDefault();
	if (composing || heldEscape) return;
	session.closePanel();
}

async function submitQuestion(): Promise<void> {
	const prompt = question.trim();
	if (busy || prompt === "") return;
	busy = true;
	error = "";
	try {
		const reply = await session.askBtw(prompt);
		entries = [
			...entries,
			{
				id: ++seq,
				question: prompt,
				answer: reply.answer,
				...(reply.model === undefined ? {} : { model: reply.model }),
			},
		];
		question = "";
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		busy = false;
	}
}

async function copyAnswer(text: string): Promise<void> {
	error = "";
	try {
		await navigator.clipboard.writeText(text);
		session.notify("info", "Copied side answer");
	} catch {
		error = "Unable to copy the answer. Select the text and copy it manually.";
	}
}

function insertAnswer(text: string): void {
	session.insertIntoComposer(text);
	session.closePanel();
}
</script>

<svelte:window onfocusin={revealFocus} />

<dialog
	bind:this={dialog}
	class="btw-drawer frosted-chrome"
	aria-labelledby={open ? titleId : undefined}
	onkeydown={onKey}
	onkeyup={onRelease}
	oncancel={onCancel}
	oncompositionstart={() => (composing = true)}
	oncompositionend={() => (composing = false)}
>
	{#if open}
		<header class="btw-head">
			<div>
				<h2 id={titleId}>Side question (/btw)</h2>
				<p class="dim">Answers stay out of thread history.</p>
			</div>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
		</header>
	{/if}

	<div class="btw-body">
		{#if open}
			{#if entries.length === 0}
				<p class="dim">Ask a quick question while reading the thread.</p>
			{:else}
				<ol class="btw-list">
					{#each entries as entry (entry.id)}
						<li class="btw-item">
							<p class="btw-q">{entry.question}</p>
							<div class="btw-a prose">{entry.answer}</div>
							<div class="btw-meta">
								{#if entry.model}
									<span class="dim">{entry.model}</span>
								{/if}
								<div class="btw-actions">
									<button
										type="button"
										class="quiet"
										onclick={() => void copyAnswer(entry.answer)}
									>Copy</button>
									<button
										type="button"
										class="quiet"
										onclick={() => insertAnswer(entry.answer)}
									>Insert</button>
								</div>
							</div>
						</li>
					{/each}
				</ol>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	</div>

	{#if open}
		<form
			class="btw-form"
			onsubmit={(event) => {
				event.preventDefault();
				void submitQuestion();
			}}
		>
			<input
				bind:this={input}
				type="text"
				aria-label="Side question"
				placeholder="What does this function return?"
				bind:value={question}
			/>
			<button
				type="submit"
				class="point"
				aria-disabled={busy || question.trim() === "" ? "true" : undefined}
			>
				{busy ? "Asking…" : "Ask"}
			</button>
		</form>
	{/if}
</dialog>

<style>
	.btw-drawer {
		position: fixed;
		inset-block-start: auto;
		inset-block-end: var(--space-4);
		inset-inline-start: auto;
		inset-inline-end: var(--space-4);
		margin: 0;
		width: min(30rem, calc(100vw - var(--space-8)));
		max-width: calc(100vw - var(--space-4));
		max-height: min(32rem, calc(100dvh - var(--space-8)));
		padding: var(--space-4);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-card);
		color: var(--text);
		z-index: 20;
	}

	.btw-drawer[open] {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
	}

	.btw-head {
		display: flex;
		align-items: start;
		justify-content: space-between;
		gap: var(--space-2);
	}

	.btw-head h2 {
		margin: 0;
		font-size: var(--size-heading);
	}

	.btw-body {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
		display: grid;
		gap: var(--space-2);
	}

	.btw-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-3);
	}

	.btw-item {
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-2);
	}

	.btw-q {
		margin: 0;
		font-weight: var(--weight-strong);
		font-size: var(--size-small);
	}

	.btw-a {
		white-space: pre-wrap;
		font-size: var(--size-small);
	}

	.btw-meta {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		font-size: var(--size-caption);
	}

	.btw-actions {
		display: inline-flex;
		gap: var(--space-1);
	}

	.btw-form {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.btw-form input {
		flex: 1 1 12rem;
		min-width: 0;
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
	}

	.dim {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.error {
		margin: 0;
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}

	@media (max-width: 30rem) {
		.btw-drawer {
			inset-inline: var(--space-2);
			inset-block-end: var(--space-2);
			width: auto;
			max-width: calc(100vw - var(--space-4));
		}
	}
</style>
