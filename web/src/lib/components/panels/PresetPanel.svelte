<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type {
	PresetItem,
	PresetListResult,
	PresetRole,
	PresetScope,
	RoleOverrideState,
} from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

const roleOrder: readonly {
	readonly id: PresetRole;
	readonly title: string;
}[] = [
	{ id: "default", title: "Default" },
	{ id: "slow", title: "Slow" },
	{ id: "smol", title: "Smol" },
	{ id: "advisor", title: "Advisor" },
];

const effortChoices = ["", "low", "medium", "high", "xhigh", "max"] as const;

let { session, open }: Props = $props();
const uid = $props.id();
let result = $state<PresetListResult | null>(null);
let scope = $state<PresetScope>("global");
let selected = $state("");
let loading = $state(false);
let saving = $state(false);
let roleBusy = $state<PresetRole | null>(null);
let error = $state("");
let roleModels = $state<Record<PresetRole, string>>({
	default: "",
	slow: "",
	smol: "",
	advisor: "",
});
let roleEfforts = $state<Record<PresetRole, string>>({
	default: "",
	slow: "",
	smol: "",
	advisor: "",
});
let loadSeq = 0;

const presets = $derived<readonly PresetItem[]>(result?.presets ?? []);
const activeName = $derived(result?.active ?? "");
const hasThread = $derived(session.activeThreadId !== null);
const currentPreset = $derived(
	presets.find((item) => item.name === activeName) ??
		presets.find((item) => item.active) ??
		presets[0] ??
		null,
);
const canResetPreset = $derived(
	scope === "thread" &&
		hasThread &&
		result !== null &&
		(result.presetInherited === false ||
			(result.threadPreset !== undefined && result.threadPreset !== "")),
);

function syncDrafts(next: PresetListResult): void {
	const base =
		next.presets.find((item) => item.name === next.active) ??
		next.presets.find((item) => item.active) ??
		next.presets[0];
	const nextModels: Record<PresetRole, string> = {
		default: "",
		slow: "",
		smol: "",
		advisor: "",
	};
	const nextEfforts: Record<PresetRole, string> = {
		default: "",
		slow: "",
		smol: "",
		advisor: "",
	};
	for (const { id } of roleOrder) {
		const override = next.roles?.[id];
		const baseModel =
			id === "advisor"
				? (base?.advisor ?? next.advisor ?? base?.roles?.[id]?.model ?? "")
				: (base?.[id] ?? base?.roles?.[id]?.model ?? "");
		nextModels[id] = override?.model ?? baseModel;
		nextEfforts[id] = override?.effort ?? base?.roles?.[id]?.effort ?? "";
	}
	roleModels = nextModels;
	roleEfforts = nextEfforts;
}

function effectiveRoleState(role: PresetRole): RoleOverrideState {
	const explicit = result?.roles?.[role];
	if (explicit !== undefined) return explicit;
	const fallbackModel =
		role === "advisor"
			? (currentPreset?.advisor ?? result?.advisor ?? "")
			: (currentPreset?.[role] ?? "");
	const fallbackEffort = currentPreset?.roles?.[role]?.effort;
	return {
		role,
		model: fallbackModel,
		...(fallbackEffort === undefined ? {} : { effort: fallbackEffort }),
		inherited: true,
	};
}

async function refreshPresets(
	preserveScope: boolean,
	targetScope?: PresetScope,
): Promise<void> {
	const seq = ++loadSeq;
	loading = true;
	error = "";
	const requestedScope = targetScope ?? (preserveScope ? scope : undefined);
	try {
		const loaded = await session.listPresets(requestedScope);
		if (seq !== loadSeq) return;
		result = loaded;
		if (targetScope !== undefined) {
			scope =
				targetScope === "thread" && session.activeThreadId === null
					? "global"
					: targetScope;
		} else if (!preserveScope) {
			scope =
				session.activeThreadId !== null ? (loaded.scope ?? "thread") : "global";
		} else if (scope === "thread" && session.activeThreadId === null) {
			scope = "global";
		}
		selected =
			loaded.active ||
			loaded.presets.find((item) => item.active)?.name ||
			loaded.presets[0]?.name ||
			"";
		syncDrafts(loaded);
	} catch (failure: unknown) {
		if (seq !== loadSeq) return;
		result = null;
		error = errorMessage(failure);
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

function switchScope(next: PresetScope): void {
	if (next === "thread" && !hasThread) return;
	if (scope === next) return;
	scope = next;
	void refreshPresets(true, next);
}

$effect(() => {
	if (!open) return;
	void refreshPresets(false);
	return () => {
		loadSeq += 1;
	};
});

async function applyPreset(): Promise<void> {
	if (saving || selected === "") return;
	const opened = session.openedPanel;
	const preset = selected;
	saving = true;
	error = "";
	try {
		await session.setPreset(preset, scope);
		session.notify("info", `Preset switched to ${preset}`);
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened === session.openedPanel) error = errorMessage(failure);
	} finally {
		saving = false;
	}
}

async function resetThreadPreset(): Promise<void> {
	if (saving || !canResetPreset) return;
	saving = true;
	error = "";
	try {
		await session.setPreset("", "thread", true);
		session.notify("info", "Thread preset reset to global default");
		await refreshPresets(true);
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		saving = false;
	}
}

async function saveRoleOverride(role: PresetRole): Promise<void> {
	if (roleBusy !== null) return;
	const model = roleModels[role].trim();
	const effort = roleEfforts[role].trim();
	if (model === "" && effort === "") {
		error = `Choose a model or effort for ${role}.`;
		return;
	}
	roleBusy = role;
	error = "";
	try {
		await session.setRole(role, model, effort, scope);
		await refreshPresets(true, scope);
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		roleBusy = null;
	}
}

async function resetRoleOverride(role: PresetRole): Promise<void> {
	if (roleBusy !== null) return;
	roleBusy = role;
	error = "";
	try {
		await session.setRole(role, "", "", scope, true);
		await refreshPresets(true, scope);
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		roleBusy = null;
	}
}
</script>

<Panel title="Presets" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			{#if loading && result === null}
				<p class="dim">Loading presets…</p>
			{:else if result !== null || presets.length > 0}
				<div class="scope-bar" role="group" aria-label="Preset scope">
					<button
						type="button"
						class="scope-btn"
						aria-pressed={scope === "thread"}
						aria-disabled={hasThread ? undefined : "true"}
						onclick={() => switchScope("thread")}
					>
						This thread
					</button>
					<button
						type="button"
						class="scope-btn"
						aria-pressed={scope === "global"}
						onclick={() => switchScope("global")}
					>
						Global default
					</button>
					{#if canResetPreset}
						<button
							type="button"
							class="quiet"
							aria-disabled={saving ? "true" : undefined}
							onclick={() => void resetThreadPreset()}
						>
							Reset to global
						</button>
					{/if}
				</div>

				{#if result?.globalActive}
					<p class="dim">
						Global default: <code>{result.globalActive}</code>
						{#if hasThread}
							· {result.presetInherited === false ? "Overridden on this thread" : "Inherited by thread"}
						{/if}
					</p>
				{/if}

				{#if presets.length === 0}
					<p class="dim">No model presets are configured.</p>
				{:else}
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
										{#if preset.advisor}
											<span>Advisor: <code>{preset.advisor}</code></span>
										{/if}
									</span>
								</button>
							</li>
						{/each}
					</ul>
				{/if}

				<section class="role-section" aria-label="Role overrides">
					<h3>Role overrides ({scope === "thread" ? "This thread" : "Global default"})</h3>
					<datalist id="{uid}-models">
						{#each session.models as entry (entry.id)}
							<option value={entry.id}>{entry.label}</option>
						{/each}
					</datalist>
					<ul class="role-list">
						{#each roleOrder as { id, title } (id)}
							{@const state = effectiveRoleState(id)}
							{@const busy = roleBusy === id}
							<li class="role-row">
								<div class="role-head">
									<span class="role-title">{title}</span>
									<span class="tag" class:active-tag={!state.inherited}>
										{state.inherited
											? "Inherited"
											: `Custom (${state.scope ?? scope})`}
									</span>
								</div>
								<div class="role-controls">
									<input
										type="text"
										aria-label={`${id} model`}
										list="{uid}-models"
										value={roleModels[id]}
										oninput={(event) => {
											roleModels = {
												...roleModels,
												[id]: event.currentTarget.value,
											};
										}}
										placeholder="Model ID"
									/>
									<select
										aria-label={`${id} effort`}
										value={roleEfforts[id]}
										onchange={(event) => {
											roleEfforts = {
												...roleEfforts,
												[id]: event.currentTarget.value,
											};
										}}
									>
										{#each effortChoices as level (level)}
											<option value={level}>{level === "" ? "Default effort" : level}</option>
										{/each}
									</select>
									<button
										type="button"
										class="quiet"
										aria-label={`Save ${id}`}
										aria-disabled={busy ? "true" : undefined}
										onclick={() => void saveRoleOverride(id)}
									>
										Save
									</button>
									<button
										type="button"
										class="quiet"
										aria-label={`Reset ${id}`}
										aria-disabled={busy || state.inherited ? "true" : undefined}
										onclick={() => {
											if (!state.inherited) void resetRoleOverride(id);
										}}
									>
										Reset
									</button>
								</div>
							</li>
						{/each}
					</ul>
				</section>
			{:else if error === ""}
				<p class="dim">No model presets are configured.</p>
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
	.scope-bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		margin-block-end: var(--space-3);
	}

	.scope-btn {
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
	}

	.scope-btn[aria-pressed="true"] {
		border-color: var(--accent-text);
		background: var(--tone);
		font-weight: var(--weight-strong);
	}

	.preset-list,
	.role-list {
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

	.preset-head,
	.role-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.preset-name,
	.role-title {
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

	.preset-models {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1) var(--space-3);
		font-size: var(--size-caption);
		color: var(--dim);
		overflow-wrap: anywhere;
	}

	.role-section {
		margin-block-start: var(--space-4);
		display: grid;
		gap: var(--space-2);
	}

	.role-section h3 {
		margin: 0;
		font-size: var(--size-label);
		color: var(--dim);
		text-transform: uppercase;
		letter-spacing: var(--tracking-caption);
	}

	.role-row {
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-2);
	}

	.role-controls {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		align-items: center;
	}

	.role-controls input {
		flex: 1 1 11rem;
		min-width: 0;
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

	@media (pointer: coarse) {
		.scope-btn {
			min-height: var(--control-height-coarse);
		}
	}
</style>
