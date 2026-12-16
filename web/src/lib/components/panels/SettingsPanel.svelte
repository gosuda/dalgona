<script lang="ts">
import DesktopNotifications from "#lib/components/DesktopNotifications.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import SettingsRow from "#lib/components/panels/SettingsRow.svelte";
import type { Session } from "#lib/session.svelte.ts";
import {
	draftFromSettings,
	prepareSettingsSave,
	rebaseSettingsDraft,
	type SettingKey,
	type SettingsDraft,
	visibleSettingGroups,
} from "#lib/settings.ts";
import type { SettingValue } from "#lib/validation.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
	readonly onClose: () => void;
}

type EditableDraft = { -readonly [K in keyof SettingsDraft]: SettingsDraft[K] };

let { session, open, onClose }: Props = $props();
const groupName = $props.id();
let draft: EditableDraft = $state(draftFromSettings([]));
let problem: { key?: SettingKey; message: string } | null = $state(null);
let saving = $state(false);
let opened = $state.raw<readonly SettingValue[]>([]);

const groups = $derived(open ? visibleSettingGroups(opened) : []);
const hasNotificationsSetting = $derived(
	opened.some((entry) => entry.key === "notifications"),
);
const problemId = `${groupName}-problem`;

$effect.pre(() => {
	if (!open) {
		opened = [];
		problem = null;
		return;
	}
	if (opened.length > 0 || session.settingValues.length === 0) return;
	opened = session.settingValues;
	draft = draftFromSettings(opened);
});

function fieldId(key: string): string {
	return `${groupName}-${key.replaceAll(".", "-")}`;
}

function refreshDraft(): void {
	if (opened === session.settingValues) return;
	draft = rebaseSettingsDraft(opened, draft, session.settingValues);
	opened = session.settingValues;
}

async function save(): Promise<void> {
	if (!open || saving) return;
	const plan = prepareSettingsSave(opened, draft, session.settingValues);
	if ("problem" in plan) {
		const key = plan.problem.key;
		const baseline = opened.filter((entry) => entry.key === key);
		if ("edits" in prepareSettingsSave(baseline, draft, baseline)) {
			const latest = session.settingValues.find((entry) => entry.key === key);
			opened =
				latest === undefined
					? opened.filter((entry) => entry.key !== key)
					: opened.map((entry) => (entry.key === key ? latest : entry));
		}
		problem = plan.problem;
		document.getElementById(fieldId(plan.problem.key))?.focus();
		return;
	}
	if (plan.edits.length === 0) {
		onClose();
		return;
	}
	problem = null;
	saving = true;
	const panel = session.openedPanel;
	try {
		const saved = await session.saveSettings(
			plan.edits,
			() => void save(),
			session.settingsVersion,
		);
		if (!saved && panel === session.openedPanel) {
			if (session.settingsConflict) refreshDraft();
			const notice = session.settingsFailure;
			problem = {
				message:
					notice?.text ??
					"Unable to save settings. Check your edits and try again.",
			};
		}
	} finally {
		saving = false;
	}
}
</script>

<Panel title="/settings" {open} {onClose}>
	{#snippet children()}
		<form
			id={groupName}
			class="settings"
			novalidate
			oninput={() => (problem = null)}
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			{#if open}
				{#if groups.length === 0}
					<p class="empty">Loading settings…</p>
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
									{@const invalid = problem?.key === spec.key}
									{@const describedBy = invalid ? `${descId} ${problemId}` : descId}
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
												aria-describedby={describedBy}
												aria-invalid={invalid || undefined}
												value={draft[spec.key]}
												onchange={(event) => {
													draft[spec.key] = event.currentTarget.value;
												}}
											>
												{#if !spec.validValues.includes(draft[spec.key])}
													<option value={draft[spec.key]} disabled={spec.key === "icons"}>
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
												aria-describedby={describedBy}
												aria-invalid={invalid || undefined}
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
													aria-describedby={describedBy}
													aria-invalid={invalid || undefined}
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
												aria-describedby={describedBy}
											>
												{#each spec.options as option (option.value)}
													<label class="check">
														<input
															type="checkbox"
															value={option.value}
															bind:group={draft.statusHide}
															aria-invalid={invalid || undefined}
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
													aria-describedby={describedBy}
													aria-invalid={invalid || undefined}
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
													aria-describedby={describedBy}
													aria-invalid={invalid || undefined}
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
		</form>
	{/snippet}
	{#snippet footer()}
		<div class="actions">
			<p id={problemId} class="problem" role="alert">{problem?.message ?? ""}</p>
			<button type="button" class="quiet" onclick={() => onClose()}>
				Close
			</button>
			{#each session.settingsFailure?.actions ?? [] as action (action.label)}
				<button type="button" class="quiet" onclick={action.run}>{action.label}</button>
			{/each}
			<button type="submit" form={groupName} class="point" aria-disabled={saving ? "true" : undefined}>Save</button>
		</div>
	{/snippet}
</Panel>

<style>
	.settings {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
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
		grid-template-columns: minmax(0, 1fr);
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
		grid-template-columns: minmax(0, 1fr);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		padding: var(--space-3) var(--space-4);
		background: var(--canvas);
	}

	.settings-list :global(.settings-row-control) {
		min-width: 0;
		max-width: 100%;
	}

	.settings-list :global([data-setting-row="statusHide"]) {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
	}

	.settings-list :global([data-setting-row="statusHide"] .settings-row-control) {
		justify-content: flex-start;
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
		min-width: min(11rem, 100%);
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
		text-align: end;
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
		width: 100%;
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
		overflow-wrap: anywhere;
		flex-basis: 100%;
	}

	.problem:empty {
		position: absolute;
	}

	.actions {
		display: flex;
		min-width: 0;
		flex-wrap: wrap;
		justify-content: flex-end;
		gap: var(--space-3);
	}

	.actions button {
		max-width: 100%;
		white-space: normal;
		overflow-wrap: anywhere;
	}
</style>
