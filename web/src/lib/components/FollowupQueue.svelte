<script lang="ts">
interface Props {
	items: readonly string[];
	running?: boolean;
	onSteerNow?: ((index: number) => void) | undefined;
	onEdit: (index: number) => void;
	onRemove: (index: number) => void;
}

let { items, running = false, onSteerNow, onEdit, onRemove }: Props = $props();

function firstLine(text: string): string {
	return text.split("\n", 1)[0] ?? "";
}
</script>

{#if items.length > 0}
	<div class="queue-tray">
		<div class="queue-head">
			<span class="queue-label">Queued</span>
			<span class="count">{items.length}</span>
			<span class="queue-hint">Ctrl+↑ recalls latest</span>
		</div>
		<ol class="queue" aria-label="Queued follow-ups">
			{#each items as item, index (index)}
				<li>
					<span class="text">{firstLine(item)}</span>
					<span class="queue-actions">
						{#if running && onSteerNow !== undefined}
							<button
								class="quiet"
								type="button"
								onclick={() => onSteerNow(index)}
							>Steer now</button>
						{/if}
						<button class="quiet" type="button" onclick={() => onEdit(index)}>Edit</button>
						<button class="quiet" type="button" onclick={() => onRemove(index)}>Remove</button>
					</span>
				</li>
			{/each}
		</ol>
	</div>
{/if}

<style>
	.queue-tray {
		border: var(--border-width) solid var(--line);
		border-block-end: 0;
		border-radius: var(--radius-card) var(--radius-card) 0 0;
		background: var(--surface);
		padding: var(--space-2) var(--space-3);
	}

	.queue-head {
		display: flex;
		align-items: baseline;
		gap: var(--space-2);
		margin-block-end: var(--space-1);
		color: var(--dim);
		font-size: var(--size-caption);
		letter-spacing: var(--tracking-caption);
	}

	.queue-label {
		font-family: var(--face-title);
		font-weight: var(--weight-title);
		text-transform: uppercase;
	}

	.queue-hint {
		margin-inline-start: auto;
	}

	.queue {
		display: grid;
		gap: var(--space-1);
		margin: 0;
		padding: 0;
		list-style: none;
		font-size: var(--size-small);
	}

	li {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		min-width: 0;
	}

	.text {
		flex: 1 1 12rem;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.queue-actions {
		display: inline-flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
	}
</style>
