<script lang="ts">
import { untrack } from "svelte";
import DesktopNotifications from "#lib/components/DesktopNotifications.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import type { Session } from "#lib/session.svelte.ts";
import {
	approvalOptions,
	draftFromSettings,
	draftProblem,
	hasSandboxSettings,
	hideableItemOptions,
	type SettingsDraft,
	sandboxModeOptions,
	sandboxNetworkOptions,
	sandboxOnUnavailableOptions,
	settingEdits,
	themeOptions,
	verbosityOptions,
} from "#lib/settings.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
	readonly onClose: () => void;
}

type EditableDraft = { -readonly [K in keyof SettingsDraft]: SettingsDraft[K] };

let { session, open, onClose }: Props = $props();
const groupName = $props.id();
const reviewRecipientId = `${groupName}-review-recipient`;
const writableRootsId = `${groupName}-sandbox-writable-roots`;
let draft: EditableDraft = $state(draftFromSettings([]));
let writableRootsText = $state("");
let problem: string | null = $state(null);
let saving = $state(false);
const showSandboxSettings = $derived(hasSandboxSettings(session.settingValues));

function parseWritableRoots(text: string): string[] {
	return text
		.split(/\r?\n/)
		.map((entry) => entry.trim())
		.filter((entry) => entry !== "");
}

$effect(() => {
	if (!open) return;
	const next = draftFromSettings(untrack(() => session.settingValues));
	draft = next;
	writableRootsText = next.sandboxWritableRoots.join("\n");
	problem = null;
});

async function save(): Promise<void> {
	if (saving) return;
	const nextDraft: SettingsDraft = showSandboxSettings
		? { ...draft, sandboxWritableRoots: parseWritableRoots(writableRootsText) }
		: draft;
	problem = draftProblem(nextDraft);
	if (problem !== null) return;
	const edits = settingEdits(
		draftFromSettings(session.settingValues),
		nextDraft,
	);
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
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			{#if open}
				<fieldset>
					<legend>Approval</legend>
					{#each approvalOptions as option (option.value)}
						<label>
							<input
								type="radio"
								name="{groupName}-approval"
								value={option.value}
								bind:group={draft.approval}
							/>
							{option.label}
						</label>
					{/each}
				</fieldset>
				{#if showSandboxSettings}
					<fieldset>
						<legend>Sandbox mode</legend>
						{#each sandboxModeOptions as option (option.value)}
							<label>
								<input
									type="radio"
									name="{groupName}-sandbox-mode"
									value={option.value}
									bind:group={draft.sandboxMode}
								/>
								{option.label}
							</label>
						{/each}
					</fieldset>
					<fieldset>
						<legend>Sandbox network</legend>
						{#each sandboxNetworkOptions as option (option.value)}
							<label>
								<input
									type="radio"
									name="{groupName}-sandbox-network"
									value={option.value}
									bind:group={draft.sandboxNetwork}
								/>
								{option.label}
							</label>
						{/each}
					</fieldset>
					<fieldset>
						<legend>When sandbox is unavailable</legend>
						{#each sandboxOnUnavailableOptions as option (option.value)}
							<label>
								<input
									type="radio"
									name="{groupName}-sandbox-on-unavailable"
									value={option.value}
									bind:group={draft.sandboxOnUnavailable}
								/>
								{option.label}
							</label>
						{/each}
					</fieldset>
					<fieldset>
						<legend>Sandbox writable roots</legend>
						<label class="roots-label" for={writableRootsId}>
							One path per line
						</label>
						<textarea
							id={writableRootsId}
							class="roots-input"
							rows={3}
							bind:value={writableRootsText}
						></textarea>
					</fieldset>
				{/if}
				<fieldset>
					<legend>Verbosity</legend>
					{#each verbosityOptions as option (option.value)}
						<label>
							<input
								type="radio"
								name="{groupName}-verbosity"
								value={option.value}
								bind:group={draft.verbosity}
							/>
							{option.label}
						</label>
					{/each}
				</fieldset>
				<fieldset>
					<legend>Theme</legend>
					{#each themeOptions as option (option.value)}
						<label>
							<input
								type="radio"
								name="{groupName}-theme"
								value={option.value}
								bind:group={draft.theme}
							/>
							{option.label}
						</label>
					{/each}
				</fieldset>
				<fieldset>
					<legend>Hidden status items</legend>
					{#each hideableItemOptions as option (option.value)}
						<label>
							<input
								type="checkbox"
								value={option.value}
								bind:group={draft.statusHide}
							/>
							{option.label}
						</label>
					{/each}
				</fieldset>
				<label class="single">
					<input
						type="checkbox"
						bind:checked={draft.editReview}
						aria-describedby={reviewRecipientId}
					/>
					Review edits
				</label>
				<p id={reviewRecipientId} class="describe">
					Sends each edit's masked diff to the decider model.
				</p>
				<DesktopNotifications
					value={session.desktopNotifications}
					onAllow={() => void session.requestDesktopNotifications()}
				/>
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
		gap: var(--space-3);
	}

	fieldset {
		display: grid;
		gap: var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		padding: var(--space-2) var(--space-3);
	}

	legend {
		font-weight: var(--weight-title);
	}

	label {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control-height);
	}

	@media (pointer: coarse) {
		label {
			min-height: var(--control-height-coarse);
			min-width: var(--control-height-coarse);
		}
	}

	.single {
		justify-content: flex-start;
	}

	.describe {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.roots-label {
		min-height: 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.roots-input {
		width: 100%;
		min-width: 0;
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
		padding: var(--space-2) var(--space-3);
		font-family: var(--face-mono);
		font-size: var(--size-small);
		line-height: var(--leading-code);
		resize: vertical;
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
