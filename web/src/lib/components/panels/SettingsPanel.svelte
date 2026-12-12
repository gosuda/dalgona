<script lang="ts">
import { untrack } from "svelte";
import DesktopNotifications from "#lib/components/DesktopNotifications.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import SettingsRow from "#lib/components/panels/SettingsRow.svelte";
import type { Session } from "#lib/session.svelte.ts";
import {
	draftFromSettings,
	draftProblem,
	type SettingsDraft,
	settingEdits,
	visibleSettingGroups,
} from "#lib/settings.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
	readonly onClose: () => void;
}

type EditableDraft = { -readonly [K in keyof SettingsDraft]: SettingsDraft[K] };

let { session, open, onClose }: Props = $props();
const groupName = $props.id();
let draft: EditableDraft = $state(draftFromSettings([]));
let problem: string | null = $state(null);
let saving = $state(false);
let syncedCount = $state(0);

const groups = $derived(
	open ? visibleSettingGroups(session.settingValues) : [],
);
const presentKeys = $derived(
	open
		? new Set(session.settingValues.map((entry) => entry.key))
		: new Set<string>(),
);
const hasNotificationsSetting = $derived(presentKeys.has("notifications"));

$effect(() => {
	if (!open) {
		syncedCount = 0;
		return;
	}
	const current = untrack(() => session.settingValues);
	draft = draftFromSettings(current);
	syncedCount = current.length;
	problem = null;
});

$effect(() => {
	if (!open || syncedCount > 0) return;
	const current = session.settingValues;
	if (current.length === 0) return;
	draft = draftFromSettings(current);
	syncedCount = current.length;
});

function fieldId(key: string): string {
	return `${groupName}-${key.replaceAll(".", "-")}`;
}

async function save(): Promise<void> {
	if (saving) return;
	const saved = draftFromSettings(session.settingValues);
	problem = draftProblem(draft, presentKeys, saved);
	if (problem !== null) return;
	const edits = settingEdits(saved, draft, presentKeys);
	if (edits.length === 0) {
		onClose();
		return;
	}
	saving = true;
	await session.saveSettings(edits);
	saving = false;
}
</script>

<Panel title="/settings" {open} {onClose}>
	{#snippet children()}
		<form
			class="settings"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			{#if open}
				{#if groups.length === 0}
					<p class="empty">Loading settings.</p>
				{:else}
					{#each groups as group (group.id)}
						{@const headingId = `${groupName}-group-${group.id}`}
						<section class="settings-group" aria-labelledby={headingId}>
							<h3 id={headingId}>{group.title}</h3>
							<div class="settings-list">
								{#each group.specs as spec (spec.key)}
									{@const controlId = fieldId(spec.key)}
									{@const titleId = `${controlId}-title`}
									{@const descId = `${controlId}-desc`}
									{#if spec.kind === "enum"}
										<SettingsRow
											title={spec.title}
											description={spec.description}
											settingKey={spec.key}
											forId={controlId}
											descriptionId={descId}
										>
											<select
												id={controlId}
												aria-describedby={descId}
												value={draft[spec.key]}
												onchange={(event) => {
													draft[spec.key] = event.currentTarget.value;
												}}
											>
												{#if !spec.validValues.includes(draft[spec.key])}
													<option value={draft[spec.key]}>
														{draft[spec.key] === "" ? "Select…" : draft[spec.key]}
													</option>
												{/if}
												{#each spec.options as option (option.value)}
													<option value={option.value}>{option.label}</option>
												{/each}
											</select>
										</SettingsRow>
									{:else if spec.kind === "paths"}
										<SettingsRow
											title={spec.title}
											description={spec.description}
											settingKey={spec.key}
											forId={controlId}
											descriptionId={descId}
											align="start"
										>
											<textarea
												id={controlId}
												class="roots-input"
												rows={3}
												aria-describedby={descId}
												bind:value={draft["sandbox.writable_roots"]}
											></textarea>
										</SettingsRow>
									{:else if spec.kind === "integer"}
										<SettingsRow
											title={spec.title}
											description={spec.description}
											settingKey={spec.key}
											forId={controlId}
											descriptionId={descId}
										>
											<div class="number-field">
												<input
													id={controlId}
													type="number"
													min={spec.min}
													max={spec.max}
													step="1"
													inputmode="numeric"
													aria-describedby={descId}
													value={draft.usage_reserve_pct}
													oninput={(event) => {
														draft.usage_reserve_pct = event.currentTarget.value;
													}}
												/>
												<span class="unit" aria-hidden="true">%</span>
											</div>
										</SettingsRow>
									{:else if spec.kind === "multi"}
										<SettingsRow
											title={spec.title}
											description={spec.description}
											settingKey={spec.key}
											{titleId}
											descriptionId={descId}
											align="start"
										>
											<div
												class="checks"
												role="group"
												aria-labelledby={titleId}
												aria-describedby={descId}
											>
												{#each spec.options as option (option.value)}
													<label class="check">
														<input
															type="checkbox"
															value={option.value}
															bind:group={draft.statusHide}
														/>
														{option.label}
													</label>
												{/each}
											</div>
										</SettingsRow>
									{:else if spec.key === "notifications"}
										<SettingsRow
											title={spec.title}
											description={spec.description}
											settingKey={spec.key}
											{titleId}
											descriptionId={descId}
										>
											{#snippet extra()}
												<DesktopNotifications
													value={session.desktopNotifications}
													onAllow={() => void session.requestDesktopNotifications()}
												/>
											{/snippet}
											<label class="toggle">
												<input
													id={controlId}
													type="checkbox"
													aria-labelledby={titleId}
													aria-describedby={descId}
													bind:checked={draft.notifications}
												/>
												<span>{draft.notifications ? "On" : "Off"}</span>
											</label>
										</SettingsRow>
									{:else}
										<SettingsRow
											title={spec.title}
											description={spec.description}
											settingKey={spec.key}
											{titleId}
											descriptionId={descId}
										>
											<label class="toggle">
												<input
													id={controlId}
													type="checkbox"
													aria-labelledby={titleId}
													aria-describedby={descId}
													bind:checked={draft[spec.key]}
												/>
												<span>{draft[spec.key] ? "On" : "Off"}</span>
											</label>
										</SettingsRow>
									{/if}
								{/each}
							</div>
						</section>
					{/each}
				{/if}
				{#if !hasNotificationsSetting && session.desktopNotifications !== "unsupported"}
					<section class="settings-group" aria-label="Notifications">
						<div class="settings-list">
							<SettingsRow
								title="Desktop notifications"
								settingKey="notifications"
							>
								<DesktopNotifications
									value={session.desktopNotifications}
									onAllow={() => void session.requestDesktopNotifications()}
								/>
							</SettingsRow>
						</div>
					</section>
				{/if}
			{/if}
			<p class="problem" role="alert">{problem ?? ""}</p>
			{#if open}
				<div class="actions">
					<button type="button" class="quiet" onclick={() => onClose()}>
						Cancel
					</button>
					<button type="submit" class="point" aria-disabled={saving ? "true" : undefined}>Save</button>
				</div>
			{/if}
		</form>
	{/snippet}
</Panel>

<style>
	.settings {
		display: grid;
		gap: var(--space-4);
	}

	.empty {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.roots-input {
		width: 100%;
		min-width: 0;
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--tone);
		color: var(--text);
		padding: var(--space-2) var(--space-3);
		font-family: var(--face-mono);
		font-size: var(--size-small);
		line-height: var(--leading-code);
		resize: vertical;
	}

	.settings-group {
		display: grid;
		gap: var(--space-2);
	}

	.settings-group h3 {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.settings-list {
		display: grid;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		padding: var(--space-3) var(--space-4);
		background: var(--canvas);
	}

	.settings-list :global(.settings-row-control) {
		min-width: 0;
		max-width: 100%;
	}

	.settings-list :global([data-setting-row="statusHide"] .settings-row-control) {
		width: 100%;
	}

	@media (min-width: 36rem) {
		.settings-list :global([data-setting-row="statusHide"] .settings-row-control) {
			width: auto;
		}
	}

	select,
	input[type="number"] {
		min-height: var(--control-height);
		padding: var(--space-1) var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--tone);
		color: var(--text);
		font-family: var(--face-text);
	}

	select {
		min-width: 11rem;
		max-width: 100%;
	}

	.number-field {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
	}

	input[type="number"] {
		width: 6rem;
		font-family: var(--face-mono);
		font-variant-numeric: tabular-nums;
		text-align: right;
	}

	.unit {
		color: var(--dim);
		font-family: var(--face-mono);
		font-size: var(--size-small);
	}

	.toggle {
		min-width: 4.5rem;
		justify-content: flex-end;
		font-size: var(--size-label);
		color: var(--dim);
	}

	.checks {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(8rem, 100%), 1fr));
		gap: var(--space-1) var(--space-3);
		width: min(17rem, 100%);
		max-width: 100%;
		min-width: 0;
	}

	.check {
		font-size: var(--size-small);
	}

	@media (pointer: coarse) {
		select,
		input[type="number"],
		.toggle,
		.check {
			min-height: var(--control-height-coarse);
			min-width: var(--control-height-coarse);
		}
	}

	.problem {
		margin: 0;
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.problem:empty {
		position: absolute;
	}

	.actions {
		display: flex;
		justify-content: flex-end;
		gap: var(--space-3);
	}
</style>
