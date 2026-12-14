<script lang="ts">
import { untrack } from "svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import {
	type DeciderCheck,
	type DeciderCheckState,
	type DeciderList,
	type DeciderRow,
	deciderRows,
	failedCheck,
} from "#lib/decider.ts";
import { RpcError } from "#lib/protocol.ts";
import { errorSentence } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type {
	NoticeAction,
	PresetItem,
	PresetListResult,
	PresetRole,
	PresetScope,
	RoleOverrideState,
} from "#lib/types.ts";

interface PanelProblem {
	readonly text: string;
	readonly action?: NoticeAction;
}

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

const roleEffortLevels = ["low", "medium", "high", "xhigh", "max"] as const;

let { session, open }: Props = $props();
const uid = $props.id();
let result = $state<PresetListResult | null>(null);
let scope = $state<PresetScope>("global");
let selected = $state("");
let loading = $state(false);
let saving = $state(false);
let roleBusy = $state<PresetRole | null>(null);
let problem = $state.raw<PanelProblem>();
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
const effortChoices = $derived([
	"",
	...(session.models.some((entry) => entry.efforts.includes("auto")) ||
	Object.values(roleEfforts).includes("auto")
		? ["auto"]
		: []),
	...roleEffortLevels,
]);
let loadSeq = 0;

let decider = $state<DeciderList | null>(null);
let deciderCheck = $state<DeciderCheckState | null>(null);
let deciderSaving = $state<string | null>(null);
let deciderLoadError = $state.raw<PanelProblem>();
let checkError = $state.raw<PanelProblem>();
let deciderLoadSeq = 0;
let deciderCheckSeq = 0;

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
const deciderView = $derived.by(() => {
	if (decider === null) return [];
	const { selected, candidates } = decider;
	if (selected === "" || candidates.some((entry) => entry.spec === selected)) {
		return deciderRows(decider, deciderCheck, deciderSaving);
	}
	const saved = {
		spec: selected,
		label: selected,
		provider: selected.slice(selected.indexOf(":") + 1).split("/")[0] ?? "",
		authenticated: true,
	};
	return deciderRows(
		{ ...decider, candidates: [...candidates, saved] },
		deciderCheck,
		deciderSaving,
	);
});
const deciderAnnouncement = $derived.by(() => {
	if (deciderCheck === null || deciderCheck.phase !== "done") return "";
	const spec = deciderCheck.spec;
	const row = deciderView.find((entry) => entry.spec === spec);
	return row === undefined ? "" : `${row.name} · ${row.status}`;
});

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

function panelFailure(
	action: string,
	failure: unknown,
	retry: () => void,
): PanelProblem {
	const detail = failure instanceof RpcError ? failure.detail : failure;
	return {
		text: `Unable to ${action}: ${errorSentence(detail)}`,
		action:
			session.connection === "connected"
				? { label: "Try again", run: retry }
				: { label: "Reconnect", run: () => void session.connect() },
	};
}

async function refreshPresets(
	preserveScope: boolean,
	targetScope?: PresetScope,
): Promise<void> {
	const seq = ++loadSeq;
	loading = true;
	problem = undefined;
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
		problem = panelFailure(
			"load presets",
			failure,
			() => void refreshPresets(preserveScope, requestedScope),
		);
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

async function loadDecider(): Promise<void> {
	const seq = ++deciderLoadSeq;
	decider = null;
	deciderLoadError = undefined;
	try {
		const loaded = await session.listDeciders();
		if (seq !== deciderLoadSeq) return;
		decider = loaded;
	} catch (failure: unknown) {
		if (seq !== deciderLoadSeq) return;
		deciderLoadError = panelFailure(
			"load deciders",
			failure,
			() => void loadDecider(),
		);
	}
}

$effect(() => {
	if (!open) return;
	deciderCheck = null;
	checkError = undefined;
	void untrack(loadDecider);
	return () => {
		deciderLoadSeq += 1;
		deciderCheckSeq += 1;
		deciderSaving = null;
	};
});

async function saveDecider(row: DeciderRow, opened: number): Promise<boolean> {
	const { spec } = row;
	deciderSaving = spec;
	problem = undefined;
	try {
		const saved = await session.setDecider(spec);
		if (opened !== session.openedPanel) return false;
		decider = saved;
		return true;
	} catch (failure: unknown) {
		if (opened === session.openedPanel)
			problem = panelFailure(
				"save decider",
				failure,
				() => void chooseDecider(row),
			);
		return false;
	} finally {
		if (opened === session.openedPanel) deciderSaving = null;
	}
}

async function runDeciderCheck(spec: string): Promise<void> {
	const seq = ++deciderCheckSeq;
	checkError = undefined;
	deciderCheck = { spec, phase: "checking" };
	let result: DeciderCheck;
	try {
		result = await session.checkDecider(spec);
	} catch (failure: unknown) {
		if (seq !== deciderCheckSeq) return;
		checkError = panelFailure(
			"check decider",
			failure,
			() => void runDeciderCheck(spec),
		);
		result = failedCheck(checkError.text);
	}
	if (seq !== deciderCheckSeq) return;
	deciderCheck = { spec, phase: "done", result };
}

function deciderBusy(spec: string): boolean {
	return (
		deciderSaving !== null ||
		(deciderCheck?.phase === "checking" && deciderCheck.spec === spec)
	);
}

async function chooseDecider(row: DeciderRow): Promise<void> {
	if (deciderBusy(row.spec) || decider === null) return;
	if (row.signIn) {
		session.openLoginFor(row.provider);
		return;
	}
	const opened = session.openedPanel;
	if (row.spec !== decider.selected && !(await saveDecider(row, opened))) {
		return;
	}
	if (!open || opened !== session.openedPanel) return;
	await runDeciderCheck(row.spec);
}

async function applyPreset(preset = selected, target = scope): Promise<void> {
	if (saving || preset === "") return;
	const opened = session.openedPanel;
	saving = true;
	problem = undefined;
	try {
		await session.setPreset(preset, target);
		session.notify("info", `Preset switched to ${preset}`);
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened !== session.openedPanel) return;
		const detail =
			failure instanceof RpcError && failure.code === -32010
				? "Sign in to the preset’s provider."
				: failure;
		problem = panelFailure(
			"apply preset",
			detail,
			() => void applyPreset(preset, target),
		);
	} finally {
		saving = false;
	}
}

async function resetThreadPreset(): Promise<void> {
	if (saving || !canResetPreset) return;
	const opened = session.openedPanel;
	saving = true;
	problem = undefined;
	try {
		await session.setPreset("", "thread", true);
		session.notify("info", "Thread preset reset to global default");
		await refreshPresets(true);
	} catch (failure) {
		if (opened === session.openedPanel)
			problem = panelFailure(
				"reset thread preset",
				failure,
				() => void resetThreadPreset(),
			);
	} finally {
		saving = false;
	}
}

async function saveRoleOverride(
	role: PresetRole,
	draft: { model: string; effort: string } | null = {
		model: roleModels[role].trim(),
		effort: roleEfforts[role].trim(),
	},
	target = scope,
): Promise<void> {
	if (roleBusy !== null) return;
	if (draft?.model === "" && draft.effort === "") {
		problem = { text: `Choose a model or effort for ${role}.` };
		return;
	}
	const opened = session.openedPanel;
	roleBusy = role;
	problem = undefined;
	try {
		if (draft === null) await session.setRole(role, "", "", target, true);
		else await session.setRole(role, draft.model, draft.effort, target);
		if (opened === session.openedPanel) await refreshPresets(true, scope);
	} catch (failure) {
		if (opened !== session.openedPanel) return;
		problem = panelFailure(
			`${draft === null ? "reset" : "save"} ${role} override`,
			failure,
			() => void saveRoleOverride(role, draft, target),
		);
	} finally {
		roleBusy = null;
	}
}
</script>

{#snippet recovery(notice: PanelProblem | undefined)}
	{#if notice?.action}
		<button type="button" class="quiet" onclick={notice.action.run}>{notice.action.label}</button>
	{/if}
{/snippet}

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
											if (!state.inherited) void saveRoleOverride(id, null);
										}}
									>
										Reset
									</button>
								</div>
							</li>
						{/each}
					</ul>
				</section>
			{:else if !problem}
				<p class="dim">No model presets are configured.</p>
			{/if}

			<section class="role-section" aria-label="Decider">
				<h3>Decider</h3>
				{#if decider === null && !deciderLoadError}
					<p class="dim">Loading</p>
				{:else if decider === null}
					<ul class="preset-list">
						<li>
							<button
								type="button"
								class="preset-row"
								aria-describedby="{uid}-decider-load"
								onclick={() => void loadDecider()}
							>
								<span class="decider-line">
									<span class="preset-name">Decider</span>
									· <span class="decider-unavailable">Unavailable</span>
								</span>
							</button>
							<span id="{uid}-decider-load" class="preset-models decider-detail">{deciderLoadError?.text}</span>
							{@render recovery(deciderLoadError)}
						</li>
					</ul>
				{:else}
					<ul class="preset-list">
						{#each deciderView as row, index (row.spec)}
							<li>
								<button
									type="button"
									class="preset-row"
									aria-pressed={row.selected}
									aria-disabled={deciderBusy(row.spec) ? "true" : undefined}
									aria-describedby={row.detail === "" ? undefined : `${uid}-decider-${index}`}
									onclick={() => void chooseDecider(row)}
								>
									<span class="decider-line">
										<span class="preset-name">{row.name}</span>
										· <span class="decider-{row.word}">{row.status}</span>
										{#if row.selected}
											<span class="tag active-tag">Active</span>
										{/if}
									</span>
								</button>
								{#if row.detail !== ""}
									<span id="{uid}-decider-{index}" class="preset-models decider-detail">{row.detail}</span>
									{#if row.spec === deciderCheck?.spec}{@render recovery(checkError)}{/if}
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</section>
		{/if}
		<p class="sr-only" role="status">{open ? deciderAnnouncement : ""}</p>
		<p class="error" role="alert">{open ? problem?.text : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			{@render recovery(problem)}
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
		grid-template-columns: minmax(0, 1fr);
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

	.decider-detail {
		display: block;
		padding: var(--space-1) var(--space-3) 0;
	}

	.decider-line {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto min(50%, 19rem);
		gap: var(--space-2);
		width: 100%;
		white-space: normal;
		text-align: start;
	}

	.decider-line .preset-name {
		overflow-wrap: anywhere;
	}

	.decider-line .active-tag {
		justify-self: start;
	}

	.decider-checking,
	.decider-unchecked {
		color: var(--dim);
	}

	.decider-ready {
		color: var(--accent-text);
	}

	.decider-signin {
		color: var(--warning-text);
	}

	.decider-unavailable {
		color: var(--failed-text);
	}

	@media (pointer: coarse) {
		.scope-btn {
			min-height: var(--control-height-coarse);
		}
	}
</style>
