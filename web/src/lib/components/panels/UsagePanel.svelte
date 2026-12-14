<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type {
	ProviderQuotaSnapshot,
	QuotaBalance,
	QuotaKind,
	QuotaWindow,
	UsageReadResult,
} from "#lib/types.ts";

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

function resolveQuotaKind(quota: ProviderQuotaSnapshot): QuotaKind {
	if (quota.kind !== undefined) return quota.kind;
	if ((quota.windows?.length ?? 0) > 0) return "windows";
	if (quota.balance !== undefined) return "balance";
	const status = normalizedQuotaStatus(quota);
	if (status === "local" || status === "localonly" || status === "local_only") {
		return "localOnly";
	}
	if (status === "ok" || status === "warning" || status === "exhausted") {
		return "windows";
	}
	return "unavailable";
}

function windowUsedPct(win: QuotaWindow): number | null {
	if (win.exhausted) return 100;
	if (win.hasUsedPct !== false && win.usedPct !== undefined) {
		return clampPct(win.usedPct);
	}
	if (
		win.limit !== undefined &&
		win.limit > 0 &&
		win.used !== undefined &&
		Number.isFinite(win.used)
	) {
		return clampPct((win.used / win.limit) * 100);
	}
	return null;
}

function balanceUsedPct(balance: QuotaBalance): number | null {
	if (!balance.hasLimit || balance.limit === undefined || balance.limit <= 0) {
		return null;
	}
	if (balance.used !== undefined && Number.isFinite(balance.used)) {
		return clampPct((balance.used / balance.limit) * 100);
	}
	const remainingPct = clampPct((balance.amount / balance.limit) * 100);
	return clampPct(100 - remainingPct);
}

function formatBalanceText(balance: QuotaBalance): string {
	if (balance.formatted && balance.formatted.trim() !== "") {
		return balance.formatted;
	}
	if (balance.currency === "USD") {
		return `$${balance.amount.toFixed(2)}`;
	}
	const suffix = balance.unit ?? balance.currency ?? "";
	return suffix === "" ? `${balance.amount}` : `${balance.amount} ${suffix}`;
}

function formatResetRelative(raw: string | undefined): string | null {
	if (raw === undefined) return null;
	const trimmed = raw.trim();
	if (trimmed === "") return null;
	const parsedMs = Date.parse(trimmed);
	if (!Number.isFinite(parsedMs)) return `Resets ${trimmed}`;
	const diffMs = parsedMs - Date.now();
	if (diffMs <= 0) return "Resets soon";
	const totalMinutes = Math.ceil(diffMs / 60000);
	if (totalMinutes < 60) return `Resets in ${totalMinutes}m`;
	const hours = Math.floor(totalMinutes / 60);
	const mins = totalMinutes % 60;
	if (hours < 24) {
		return mins > 0 ? `Resets in ${hours}h ${mins}m` : `Resets in ${hours}h`;
	}
	const days = Math.floor(hours / 24);
	const remHours = hours % 24;
	return remHours > 0
		? `Resets in ${days}d ${remHours}h`
		: `Resets in ${days}d`;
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

function quotaUnavailableText(quota: ProviderQuotaSnapshot): string {
	const kind = resolveQuotaKind(quota);
	if (kind === "localOnly") return "Local only";
	const raw = quota.status.trim();
	if (raw === "" || raw === "unavailable") return "unavailable";
	if (raw === "auth_required") return "Sign in required";
	return raw;
}

function quotaPeakPct(quota: ProviderQuotaSnapshot): number {
	const kind = resolveQuotaKind(quota);
	if (kind === "windows" && quota.windows && quota.windows.length > 0) {
		let maxPct = 0;
		for (const win of quota.windows) {
			const pct = windowUsedPct(win);
			if (pct !== null && pct > maxPct) maxPct = pct;
		}
		return maxPct;
	}
	if (kind === "balance" && quota.balance !== undefined) {
		return balanceUsedPct(quota.balance) ?? 0;
	}
	return clampPct(quota.usedPct);
}

function quotaTone(
	quota: ProviderQuotaSnapshot,
): "ok" | "warn" | "high" | "off" {
	const kind = resolveQuotaKind(quota);
	if (kind === "localOnly" || kind === "unavailable") return "off";
	const status = normalizedQuotaStatus(quota);
	const peak = quotaPeakPct(quota);
	if (
		status === "exhausted" ||
		peak >= 90 ||
		(quota.windows?.some((win) => win.exhausted) ?? false)
	) {
		return "high";
	}
	if (status === "warning" || peak >= 75) return "warn";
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
						<dt>Total spend</dt>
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
						<p class="dim">No model spend yet. Send a message to start tracking usage.</p>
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
						<p class="dim">No quota data yet. Refresh quotas to check again.</p>
					{:else}
						<ul class="quota-list">
							{#each data.quotas as quota (`${quota.provider}:${quota.account ?? ""}`)}
								{@const kind = resolveQuotaKind(quota)}
								{@const tone = quotaTone(quota)}
								{@const statusLabel = quotaStatusLabel(quota)}
								{@const windows = quota.windows ?? []}
								{@const pct = clampPct(quota.usedPct)}
								<li class="quota-row" data-tone={tone} data-kind={kind}>
									<div class="quota-top">
										<span class="quota-name">
											{quota.provider}{#if quota.account} <span class="dim">({quota.account})</span>{/if}{#if quota.plan} <span class="quota-plan">{quota.plan}</span>{/if}
										</span>
										{#if kind === "windows"}
											{#if windows.length === 0}
												<span class="quota-val">
													{#if statusLabel}<span class="quota-status">{statusLabel}</span> · {/if}{pct}% used
												</span>
											{:else if statusLabel}
												<span class="quota-val"><span class="quota-status">{statusLabel}</span></span>
											{/if}
										{:else if kind === "balance" && quota.balance}
											<span class="quota-val">
												{#if statusLabel}<span class="quota-status">{statusLabel}</span> · {/if}{formatBalanceText(quota.balance)}
											</span>
										{:else}
											<span class="quota-unavailable">{quotaUnavailableText(quota)}</span>
										{/if}
									</div>
									{#if kind === "windows"}
										{#if windows.length > 0}
											<div class="quota-windows">
												{#each windows as win (`${win.id ?? win.label}`)}
													{@const winPct = windowUsedPct(win)}
													{@const resetText = formatResetRelative(win.resetsAt)}
													<div class="quota-window">
														<div class="quota-window-head">
															<span class="quota-window-label">{win.label}</span>
															<span class="quota-val">
																{#if winPct !== null}{winPct}% used{:else if win.remaining !== undefined}{win.remaining}{win.unit ? ` ${win.unit}` : ""}{/if}
															</span>
														</div>
														{#if winPct !== null}
															<div class="quota-track" aria-hidden="true">
																<span class="quota-fill" style:width={`${winPct}%`}></span>
															</div>
														{/if}
														{#if resetText}
															<p class="quota-meta"><span>{resetText}</span></p>
														{/if}
													</div>
												{/each}
											</div>
										{:else}
											<div class="quota-track" aria-hidden="true">
												<span class="quota-fill" style:width={`${pct}%`}></span>
											</div>
										{/if}
									{:else if kind === "balance" && quota.balance}
										{@const balPct = balanceUsedPct(quota.balance)}
										{#if balPct !== null}
											<div class="quota-track" aria-hidden="true">
												<span class="quota-fill" style:width={`${balPct}%`}></span>
											</div>
											<p class="quota-meta">
												<span>{balPct}% used</span>
												{#if quota.balance.limit !== undefined}
													<span>Limit {quota.balance.limit}</span>
												{/if}
											</p>
										{/if}
									{/if}
									{#if quota.remaining || quota.resetsAt}
										{@const quotaReset = formatResetRelative(quota.resetsAt)}
										<p class="quota-meta">
											{#if quota.remaining}<span>{quota.remaining}</span>{/if}
											{#if quotaReset}<span>{quotaReset}</span>{/if}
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
				Close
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
		overscroll-behavior-x: contain;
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
		display: inline-flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: var(--space-1);
	}

	.quota-plan {
		font-size: var(--size-caption);
		font-weight: var(--weight-body);
		color: var(--dim);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		padding: 0 var(--space-1);
	}

	.quota-windows {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(11rem, 1fr));
		gap: var(--space-2);
		margin-block-start: var(--space-1);
	}

	.quota-window {
		display: grid;
		gap: var(--space-1);
	}

	.quota-window-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-2);
		font-size: var(--size-caption);
	}

	.quota-window-label {
		color: var(--dim);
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
