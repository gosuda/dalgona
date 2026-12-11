<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { ProviderQuotaSnapshot, UsageReadResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let data = $state<UsageReadResult | null>(null);
let loading = $state(false);
let error = $state("");
let loadSeq = 0;

function clampPct(value: number): number {
	if (!Number.isFinite(value)) return 0;
	return Math.max(0, Math.min(100, Math.round(value)));
}

function normalizedQuotaStatus(quota: ProviderQuotaSnapshot): string {
	return quota.status.trim().toLowerCase();
}

function hasQuotaBar(quota: ProviderQuotaSnapshot): boolean {
	const status = normalizedQuotaStatus(quota);
	return (
		(status === "ok" || status === "warning" || status === "exhausted") &&
		Number.isFinite(quota.usedPct)
	);
}

function quotaStatusLabel(quota: ProviderQuotaSnapshot): string | null {
	switch (normalizedQuotaStatus(quota)) {
		case "warning":
			return "Warning";
		case "exhausted":
			return "Exhausted";
		default:
			return null;
	}
}

function quotaTone(
	quota: ProviderQuotaSnapshot,
): "ok" | "warn" | "high" | "off" {
	if (!hasQuotaBar(quota)) return "off";
	const status = normalizedQuotaStatus(quota);
	if (status === "exhausted" || quota.usedPct >= 90) return "high";
	if (status === "warning" || quota.usedPct >= 75) return "warn";
	return "ok";
}

async function loadUsage(refresh: boolean): Promise<void> {
	const seq = ++loadSeq;
	loading = true;
	error = "";
	try {
		const result = await session.readUsage(refresh);
		if (seq === loadSeq) data = result;
	} catch (failure) {
		if (seq === loadSeq) {
			if (!refresh) data = null;
			error = errorMessage(failure);
		}
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

$effect(() => {
	if (!open) return;
	void loadUsage(false);
	return () => {
		loadSeq += 1;
	};
});
</script>

<Panel title="Usage and quotas" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			{#if data !== null}
				<dl class="usage-kpis">
					<div>
						<dt>Thread spend</dt>
						<dd>${data.threadCostUsd}</dd>
					</div>
					<div>
						<dt>Session spend</dt>
						<dd>${data.totalCostUsd}</dd>
					</div>
					<div>
						<dt>Context reserve</dt>
						<dd>{data.reservePct}%</dd>
					</div>
				</dl>

				<section class="usage-section" aria-label="Model spend">
					<h3>Model spend</h3>
					{#if data.models.length === 0}
						<p class="dim">No model spend recorded yet.</p>
					{:else}
						<div class="table-wrap">
							<table class="usage-table">
								<thead>
									<tr>
										<th>Provider</th>
										<th>Model</th>
										<th>Spend</th>
									</tr>
								</thead>
								<tbody>
									{#each data.models as row (`${row.provider}:${row.model}`)}
										<tr>
											<td>{row.provider}</td>
											<td><code>{row.model}</code></td>
											<td class="num">${row.costUsd}</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					{/if}
				</section>

				<section class="usage-section" aria-label="Provider quotas">
					<h3>Provider quotas</h3>
					{#if data.quotas.length === 0}
						<p class="dim">No provider quota snapshots available.</p>
					{:else}
						<ul class="quota-list">
							{#each data.quotas as quota (`${quota.provider}:${quota.account ?? ""}`)}
								{@const pct = clampPct(quota.usedPct)}
								{@const tone = quotaTone(quota)}
								{@const showBar = hasQuotaBar(quota)}
								{@const statusLabel = quotaStatusLabel(quota)}
								<li class="quota-row" data-tone={tone}>
									<div class="quota-top">
										<span class="quota-name">
											{quota.provider}{#if quota.account} <span class="dim">({quota.account})</span>{/if}
										</span>
										{#if showBar}
											<span class="quota-val">
												{#if statusLabel}<span class="quota-status">{statusLabel}</span> · {/if}{pct}% used
											</span>
										{:else}
											<span class="quota-unavailable">{quota.status || "unavailable"}</span>
										{/if}
									</div>
									{#if showBar}
										<div class="quota-track" aria-hidden="true">
											<span class="quota-fill" style:width={`${pct}%`}></span>
										</div>
									{/if}
									{#if quota.remaining || quota.resetsAt}
										<p class="quota-meta">
											{#if quota.remaining}<span>{quota.remaining}</span>{/if}
											{#if quota.resetsAt}<span>Resets {quota.resetsAt}</span>{/if}
										</p>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				</section>
			{:else if loading}
				<p class="dim">Loading usage and provider quotas…</p>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button
				type="button"
				class="quiet"
				aria-disabled={loading ? "true" : undefined}
				onclick={() => void loadUsage(true)}
			>
				{loading ? "Refreshing…" : "Refresh quotas"}
			</button>
			<button type="button" class="point" onclick={() => session.closePanel()}>
				Done
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.usage-kpis {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(8rem, 1fr));
		gap: var(--space-2);
		margin: 0 0 var(--space-4);
	}

	.usage-kpis div {
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
	}

	.usage-kpis dt {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.usage-kpis dd {
		margin: var(--space-1) 0 0;
		font-size: var(--size-heading);
		font-weight: var(--weight-strong);
		font-variant-numeric: tabular-nums;
	}

	.usage-section {
		margin-block-end: var(--space-4);
	}

	.usage-section h3 {
		margin: 0 0 var(--space-2);
		font-size: var(--size-label);
		color: var(--dim);
		text-transform: uppercase;
		letter-spacing: var(--tracking-caption);
	}

	.table-wrap {
		max-width: 100%;
		overflow-x: auto;
	}

	.usage-table {
		width: 100%;
		border-collapse: collapse;
		font-size: var(--size-small);
	}

	.usage-table th,
	.usage-table td {
		text-align: start;
		padding: var(--space-2) var(--space-2) var(--space-2) 0;
		border-block-end: var(--border-width) solid var(--line);
		overflow-wrap: anywhere;
	}

	.usage-table th {
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.usage-table .num {
		text-align: end;
		font-variant-numeric: tabular-nums;
		white-space: nowrap;
	}

	.quota-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.quota-row {
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-inline-start-width: var(--selection-bar-width);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-1);
	}

	.quota-row[data-tone="ok"] {
		border-inline-start-color: var(--accent-text);
	}

	.quota-row[data-tone="warn"] {
		border-inline-start-color: var(--warning-text);
	}

	.quota-row[data-tone="high"] {
		border-inline-start-color: var(--failed-text);
	}

	.quota-top {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		font-size: var(--size-small);
	}

	.quota-name {
		font-weight: var(--weight-strong);
	}

	.quota-val {
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.quota-row[data-tone="warn"] .quota-val {
		color: var(--warning-text);
	}

	.quota-row[data-tone="high"] .quota-val {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.quota-unavailable {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.quota-track {
		height: var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
		overflow: hidden;
	}

	.quota-fill {
		display: block;
		height: 100%;
		background: var(--tone);
		border-inline-end: var(--selection-bar-width) solid var(--strong);
	}

	.quota-row[data-tone="warn"] .quota-fill {
		border-inline-end-color: var(--warning-text);
	}

	.quota-row[data-tone="high"] .quota-fill {
		border-inline-end-color: var(--failed-text);
	}

	.quota-meta {
		margin: 0;
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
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
