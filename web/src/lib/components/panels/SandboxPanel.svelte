<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import type { Session } from "#lib/session.svelte.ts";
import { SANDBOX_MODES } from "#lib/settings.ts";
import type { SandboxMode } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
	readonly onClose: () => void;
}

let { session, open, onClose }: Props = $props();

const caps = $derived(session.sandboxCapabilities);
const selectedMode = $derived(
	session.requestedSandboxMode ?? session.status.sandbox,
);
const fallback = $derived(session.status.sandboxFallback ?? null);

const backendText = $derived.by(() => {
	if (caps === null) return "unknown";
	const name = caps.backend || "unknown";
	if (caps.available) return `${name} (available)`;
	if (caps.unavailableCause) {
		return `${name} (unavailable: ${caps.unavailableCause})`;
	}
	return `${name} (unavailable)`;
});

const outerText = $derived.by(() => {
	if (caps === null || !caps.outerSandbox) return "no";
	return caps.outerSandboxReason ? `yes (${caps.outerSandboxReason})` : "yes";
});

const fallbackText = $derived.by(() => {
	if (fallback === null) return null;
	if (fallback.cause && fallback.choice) {
		return `${fallback.cause} (${fallback.choice})`;
	}
	return fallback.cause || fallback.choice || null;
});

function chooseMode(mode: SandboxMode): void {
	session.setThreadSandboxMode(mode);
	onClose();
}
</script>

<Panel title="Sandbox" {open} {onClose} instant>
	{#snippet children()}
		{#if open}
			<dl class="facts">
				<div class="row">
					<dt>Effective mode</dt>
					<dd>{session.status.sandbox}</dd>
				</div>
				{#if session.requestedSandboxMode !== null}
					<div class="row">
						<dt>Requested mode</dt>
						<dd>{session.requestedSandboxMode}</dd>
					</div>
				{/if}
				<div class="row">
					<dt>Backend</dt>
					<dd>{backendText}</dd>
				</div>
				<div class="row">
					<dt>Outer sandbox</dt>
					<dd>{outerText}</dd>
				</div>
				{#if fallbackText !== null}
					<div class="row">
						<dt>Fallback</dt>
						<dd class="fallback">{fallbackText}</dd>
					</div>
				{/if}
			</dl>
			<div class="modes" role="radiogroup" aria-label="Requested sandbox mode">
				{#each SANDBOX_MODES as mode (mode)}
					<button
						type="button"
						class="mode"
						class:active={selectedMode === mode}
						role="radio"
						aria-checked={selectedMode === mode}
						onclick={() => chooseMode(mode)}
					>
						{mode}
					</button>
				{/each}
			</div>
		{/if}
	{/snippet}
</Panel>

<style>
	.facts {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		margin: 0 0 var(--space-4);
	}

	.row {
		display: flex;
		justify-content: space-between;
		gap: var(--space-4);
		font-size: var(--size-small);
	}

	dt {
		color: var(--dim);
	}

	dd {
		margin: 0;
		color: var(--text);
		text-align: right;
	}

	.fallback {
		color: var(--warning-text);
	}

	.modes {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.mode {
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
		color: var(--text);
		padding: var(--space-1) var(--space-3);
		font-size: var(--size-small);
		cursor: pointer;
	}

	.mode.active {
		border-color: var(--text);
		font-weight: var(--weight-title);
	}
</style>
