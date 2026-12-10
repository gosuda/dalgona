<script lang="ts">
import EscapedText from "#lib/components/EscapedText.svelte";

interface CompletionItem {
	readonly id: string;
	readonly primary: string;
	readonly secondary: string;
}

interface Props {
	readonly id: string;
	readonly label: string;
	readonly items: readonly CompletionItem[];
	readonly active: number;
	readonly onSelect?: (index: number) => void;
}

let { id, label, items, active, onSelect }: Props = $props();
</script>

<ul {id} class="completion" role="listbox" aria-label={label}>
	{#each items as item, index (item.id)}
		<li
			id="{id}-{index}"
			role="option"
			tabindex={-1}
			aria-selected={index === active ? "true" : "false"}
			class:active={index === active}
			onpointerdown={(event) => {
				if (onSelect === undefined) return;
				event.preventDefault();
				onSelect(index);
			}}
		>
			<span class="primary"><EscapedText text={item.primary} /></span>
			<span class="secondary"><EscapedText text={item.secondary} /></span>
		</li>
	{/each}
</ul>

<style>
	.completion {
		display: grid;
		margin: 0;
		padding: 0;
		max-height: 16rem;
		overflow-y: auto;
		overscroll-behavior: contain;
		list-style: none;
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-card);
		background: var(--surface);
	}

	li {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		min-height: var(--control-height);
		gap: var(--space-2) var(--space-3);
		padding: var(--space-2) var(--space-3);
		font-size: var(--size-small);
		cursor: pointer;
	}

	@media (pointer: coarse) {
		li {
			min-height: var(--control-height-coarse);
			min-width: var(--control-height-coarse);
		}
	}

	li.active {
		background: var(--tone);
		box-shadow: inset var(--selection-bar-width) 0 0 var(--text);
	}

	.primary {
		font-family: var(--face-mono);
		font-weight: var(--weight-strong);
	}

	.secondary {
		color: var(--dim);
		overflow-wrap: anywhere;
	}
</style>
