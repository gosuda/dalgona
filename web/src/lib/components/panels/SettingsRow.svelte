<script lang="ts">
import type { Snippet } from "svelte";

interface Props {
	readonly title: string;
	readonly description?: string;
	readonly settingKey?: string;
	readonly forId?: string;
	readonly titleId?: string;
	readonly descriptionId?: string;
	readonly align?: "center" | "start";
	readonly children: Snippet;
	readonly extra?: Snippet;
}

let {
	title,
	description,
	settingKey,
	forId,
	titleId,
	descriptionId,
	align = "center",
	children,
	extra,
}: Props = $props();
</script>

<div
	class="settings-row"
	data-setting-row={settingKey}
	data-align={align === "start" ? "start" : undefined}
>
	<div class="settings-row-copy">
		{#if forId !== undefined}
			<label class="settings-row-title" for={forId} id={titleId}>{title}</label>
		{:else}
			<span class="settings-row-title" id={titleId}>{title}</span>
		{/if}
		{#if description !== undefined && description !== ""}
			<p class="settings-row-description" id={descriptionId}>{description}</p>
		{/if}
		{#if extra !== undefined}
			<div class="settings-row-extra">
				{@render extra()}
			</div>
		{/if}
	</div>
	<div class="settings-row-control">
		{@render children()}
	</div>
</div>

<style>
	.settings-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-3) var(--space-4);
		padding-block: var(--space-3);
		border-block-end: var(--border-width) solid var(--line);
	}

	.settings-row[data-align="start"] {
		align-items: flex-start;
	}

	.settings-row:last-child {
		border-block-end: none;
		padding-block-end: 0;
	}

	.settings-row:first-child {
		padding-block-start: 0;
	}

	@media (min-width: 36rem) {
		.settings-row {
			flex-wrap: nowrap;
		}
	}

	.settings-row-copy {
		display: flex;
		flex: 1 1 16rem;
		min-width: 0;
		flex-direction: column;
		gap: var(--space-1);
	}

	.settings-row-title {
		color: var(--text);
		font-size: var(--size-body);
		font-weight: var(--weight-title);
		line-height: var(--leading-label);
	}

	.settings-row-description {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-small);
		line-height: var(--leading-description);
	}

	.settings-row-extra {
		margin-block-start: var(--space-1);
	}

	.settings-row-control {
		display: flex;
		flex: none;
		align-items: center;
		justify-content: flex-end;
	}
</style>
