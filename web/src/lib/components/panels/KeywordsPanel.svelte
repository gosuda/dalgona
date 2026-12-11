<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { KeywordMatch } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let sample = $state("");
let matches = $state<readonly KeywordMatch[]>([]);
let testing = $state(false);
let error = $state("");

$effect(() => {
	if (!open) return;
	sample = "";
	matches = [];
	error = "";
});

async function testSample(): Promise<void> {
	if (testing) return;
	testing = true;
	error = "";
	try {
		matches = await session.matchKeywords(sample);
	} catch (failure) {
		matches = [];
		error = errorMessage(failure);
	} finally {
		testing = false;
	}
}

function insertKeyword(word: string): void {
	session.insertIntoComposer(word);
	session.closePanel();
}
</script>

<Panel title="Prompt keywords" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p class="dim">
				Keywords underline with accent text in prompt prose. Code fences, attachment chips, and shell lines stay fenced out.
			</p>

			{#if session.keywords.length === 0}
				<p class="dim">No prompt keywords are active.</p>
			{:else}
				<ul class="kw-list">
					{#each session.keywords as item (item.word)}
						<li>
							<code class="kw-word">{item.word}</code>
							<button
								type="button"
								class="quiet"
								onclick={() => insertKeyword(item.word)}
							>
								Insert
							</button>
						</li>
					{/each}
				</ul>
			{/if}

			<form
				class="kw-test"
				onsubmit={(event) => {
					event.preventDefault();
					void testSample();
				}}
			>
				<label class="field">
					<span>Test prompt matching</span>
					<input
						type="text"
						bind:value={sample}
						placeholder="Type sample text to preview matches…"
					/>
				</label>
				<button
					type="submit"
					class="quiet"
					aria-disabled={testing || sample.trim() === "" ? "true" : undefined}
				>
					{testing ? "Testing…" : "Test"}
				</button>
			</form>

			{#if matches.length > 0}
				<p class="match-summary">
					Matched: {matches.map((entry) => entry.word).join(", ")}
				</p>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" onclick={() => session.closePanel()}>
				Done
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.dim {
		margin: 0 0 var(--space-3);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.kw-list {
		list-style: none;
		margin: 0 0 var(--space-4);
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.kw-list li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
	}

	.kw-word {
		color: var(--accent-text);
		text-decoration: underline;
		text-underline-offset: 0.18em;
	}

	.kw-test {
		display: flex;
		flex-wrap: wrap;
		align-items: end;
		gap: var(--space-2);
	}

	.field {
		display: grid;
		gap: var(--space-1);
		flex: 1 1 12rem;
		min-width: 0;
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.field input {
		min-width: 0;
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
	}

	.match-summary {
		margin: var(--space-2) 0 0;
		font-size: var(--size-small);
		color: var(--accent-text);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
