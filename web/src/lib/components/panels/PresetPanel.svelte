<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { PresetItem } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let presets = $state<readonly PresetItem[]>([]);
let activeName = $state("");
let selected = $state("");
let loading = $state(false);
let saving = $state(false);
let error = $state("");

$effect(() => {
	if (!open) return;
	let cancelled = false;
	loading = true;
	error = "";
	session
		.listPresets()
		.then((result) => {
			if (cancelled) return;
			presets = result.presets;
			activeName = result.active;
			selected =
				result.active ||
				result.presets.find((item) => item.active)?.name ||
				result.presets[0]?.name ||
				"";
		})
		.catch((failure: unknown) => {
			if (cancelled) return;
			presets = [];
			error = errorMessage(failure);
		})
		.finally(() => {
			if (!cancelled) loading = false;
		});
	return () => {
		cancelled = true;
	};
});

async function applyPreset(): Promise<void> {
	if (saving || selected === "") return;
	saving = true;
	error = "";
	try {
		await session.setPreset(selected);
		activeName = selected;
		session.notify("info", `Preset switched to ${selected}`);
		session.closePanel();
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		saving = false;
	}
}
</script>

<Panel title="Presets" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			{#if loading}
				<p class="dim">Loading presets…</p>
			{:else if presets.length === 0 && error === ""}
				<p class="dim">No model presets are configured.</p>
			{:else if presets.length > 0}
				<ul class="preset-list">
					{#each presets as preset (preset.name)}
						{@const isSelected = selected === preset.name}
						{@const isActive = activeName === preset.name || preset.active}
						<li>
							<button
								type="button"
								class="preset-row"
								aria-pressed={isSelected}
								onclick={() => (selected = preset.name)}
							>
								<span class="preset-head">
									<span class="preset-name">{preset.name}</span>
									<span class="preset-badges">
										{#if isActive}
											<span class="tag active-tag">Active</span>
										{/if}
										<span class="tag">{preset.builtin ? "Built-in" : "Custom"}</span>
									</span>
								</span>
								<span class="preset-models">
									<span>Default: <code>{preset.default || "unset"}</code></span>
									<span>Slow: <code>{preset.slow || "unset"}</code></span>
									<span>Smol: <code>{preset.smol || "unset"}</code></span>
								</span>
								{#if preset.roles && Object.keys(preset.roles).length > 0}
									<span class="preset-roles">
										{#each Object.entries(preset.roles) as [role, spec] (role)}
											<span class="role-chip">
												{role}: <code>{spec.model}</code>{#if spec.effort} ({spec.effort}){/if}
											</span>
										{/each}
									</span>
								{/if}
							</button>
						</li>
					{/each}
				</ul>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Cancel
			</button>
			<button
				type="button"
				class="point"
				aria-disabled={saving || selected === "" ? "true" : undefined}
				onclick={() => void applyPreset()}
			>
				{saving ? "Applying…" : "Apply preset"}
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.preset-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.preset-row {
		width: 100%;
		display: grid;
		gap: var(--space-2);
		text-align: start;
		justify-items: stretch;
		white-space: normal;
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		color: var(--text);
	}

	.preset-row[aria-pressed="true"] {
		border-color: var(--accent-text);
		background: var(--tone);
	}

	.preset-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.preset-name {
		font-weight: var(--weight-strong);
		font-size: var(--size-body);
	}

	.preset-badges {
		display: inline-flex;
		gap: var(--space-1);
		flex-wrap: wrap;
	}

	.tag {
		padding: 0 var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.active-tag {
		border-color: var(--accent-text);
		color: var(--accent-text);
	}

	.preset-models,
	.preset-roles {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1) var(--space-3);
		font-size: var(--size-caption);
		color: var(--dim);
		overflow-wrap: anywhere;
	}

	.role-chip {
		font-size: var(--size-caption);
	}

	.dim {
		color: var(--dim);
		margin: 0 0 var(--space-2);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
