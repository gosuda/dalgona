<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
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
let loadSeq = 0;

async function loadFlow(nextSymbol: string, nextPath: string): Promise<void> {
	const seq = ++loadSeq;
	loading = true;
	error = "";
	try {
		const next = await session.queryFlow(
			nextSymbol.trim() || undefined,
			nextPath.trim() || undefined,
		);
		if (seq === loadSeq) result = next;
	} catch (failure) {
		if (seq === loadSeq) {
			result = null;
			error = errorMessage(failure);
		}
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

$effect(() => {
	if (!open) return;
	const target = session.flowTarget;
	const nextSymbol = target?.symbol ?? "";
	const nextPath = target?.path ?? "";
	symbol = nextSymbol;
	path = nextPath;
	void loadFlow(nextSymbol, nextPath);
	return () => {
		loadSeq += 1;
	};
});
</script>

<Panel title="Callers and flow" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<form
				class="flow-form"
				onsubmit={(event) => {
					event.preventDefault();
					void loadFlow(symbol, path);
				}}
			>
				<label class="field">
					<span>Symbol (optional)</span>
					<input
						type="text"
						bind:value={symbol}
						placeholder="parseConfig"
					/>
				</label>
				<label class="field">
					<span>File path (optional)</span>
					<input
						type="text"
						bind:value={path}
						placeholder="src/config.ts"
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
									void loadFlow(sym, path);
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
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
		{/if}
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
		border-inline-start-width: var(--selection-bar-width);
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
