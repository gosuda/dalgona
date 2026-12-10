<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import type { Session } from "#lib/session.svelte.ts";
import type { FlowQueryResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let symbol = $state("");
let path = $state("");
let result = $state<FlowQueryResult | null>(null);
let loading = $state(false);
let error = $state("");

function message(failure: unknown): string {
	return failure instanceof Error ? failure.message : String(failure);
}

async function runQuery(): Promise<void> {
	loading = true;
	error = "";
	try {
		result = await session.queryFlow(
			symbol.trim() || undefined,
			path.trim() || undefined,
		);
	} catch (failure) {
		result = null;
		error = message(failure);
	} finally {
		loading = false;
	}
}

$effect(() => {
	if (!open) return;
	const target = session.flowTarget;
	symbol = target?.symbol ?? "";
	path = target?.path ?? "";
	let cancelled = false;
	loading = true;
	error = "";
	session
		.queryFlow(symbol || undefined, path || undefined)
		.then((next) => {
			if (!cancelled) result = next;
		})
		.catch((failure: unknown) => {
			if (!cancelled) {
				result = null;
				error = message(failure);
			}
		})
		.finally(() => {
			if (!cancelled) loading = false;
		});
	return () => {
		cancelled = true;
	};
});
</script>

<Panel title="Callers and flow" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		<form
			class="flow-form"
			onsubmit={(event) => {
				event.preventDefault();
				void runQuery();
			}}
		>
			<label class="field">
				<span>Symbol</span>
				<input
					type="text"
					bind:value={symbol}
					placeholder="Optional symbol name"
				/>
			</label>
			<label class="field">
				<span>File path</span>
				<input
					type="text"
					bind:value={path}
					placeholder="Optional file path"
				/>
			</label>
			<button type="submit" class="point" aria-disabled={loading ? "true" : undefined}>
				{loading ? "Checking…" : "Check callers"}
			</button>
		</form>

		{#if result !== null}
			{#if result.symbols.length > 0}
				<p class="symbols-line">
					Changed symbols:
					{#each result.symbols as sym (sym)}
						<button
							type="button"
							class="quiet sym-chip"
							onclick={() => {
								symbol = sym;
								void runQuery();
							}}
						><code>{sym}</code></button>
					{/each}
				</p>
			{/if}

			<section class="caller-group" aria-label="Untouched callers">
				<h3>
					Untouched callers
					<span class="count untouched-count">{result.untouched.length}</span>
				</h3>
				{#if result.untouched.length === 0}
					<p class="dim">No untouched callers detected.</p>
				{:else}
					<ul class="caller-list">
						{#each result.untouched as caller (`u:${caller.path}:${caller.line}:${caller.symbol}`)}
							<li class="caller-row untouched">
								<div class="caller-head">
									<span class="file-path">{caller.path}:{caller.line}</span>
									<span class="caller-sym">{caller.symbol}</span>
								</div>
								{#if caller.snippet}
									<pre class="caller-snippet">{caller.snippet}</pre>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</section>

			<section class="caller-group" aria-label="Updated callers">
				<h3>
					Updated callers
					<span class="count updated-count">{result.updated.length}</span>
				</h3>
				{#if result.updated.length === 0}
					<p class="dim">No updated callers in this turn.</p>
				{:else}
					<ul class="caller-list">
						{#each result.updated as caller (`c:${caller.path}:${caller.line}:${caller.symbol}`)}
							<li class="caller-row updated">
								<div class="caller-head">
									<span class="file-path">{caller.path}:{caller.line}</span>
									<span class="caller-sym">{caller.symbol}</span>
								</div>
								{#if caller.snippet}
									<pre class="caller-snippet">{caller.snippet}</pre>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</section>
		{:else if loading}
			<p class="dim">Analyzing callers…</p>
		{/if}
		<p class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		<button type="button" class="quiet" onclick={() => session.closePanel()}>
			Close
		</button>
	{/snippet}
</Panel>

<style>
	.flow-form {
		display: flex;
		flex-wrap: wrap;
		align-items: end;
		gap: var(--space-2);
		margin-block-end: var(--space-4);
	}

	.field {
		display: grid;
		gap: var(--space-1);
		flex: 1 1 11rem;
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

	.symbols-line {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1);
		margin: 0 0 var(--space-3);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.sym-chip {
		padding: 0 var(--space-2);
	}

	.caller-group {
		margin-block-end: var(--space-4);
	}

	.caller-group h3 {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		margin: 0 0 var(--space-2);
		font-size: var(--size-label);
	}

	.count {
		padding: 0 var(--space-2);
		border-radius: var(--radius-tag);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.untouched-count {
		background: var(--tone);
		color: var(--warning-text);
	}

	.updated-count {
		background: var(--tone);
		color: var(--added-text);
	}

	.caller-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.caller-row {
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-inline-start-width: 3px;
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-1);
	}

	.caller-row.untouched {
		border-inline-start-color: var(--warning-text);
	}

	.caller-row.updated {
		border-inline-start-color: var(--added-text);
	}

	.caller-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		font-size: var(--size-caption);
	}

	.file-path {
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.caller-sym {
		color: var(--dim);
	}

	.caller-snippet {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.dim {
		color: var(--dim);
		margin: 0;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
