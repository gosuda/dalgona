<script lang="ts">
import StateTag from "#lib/components/StateTag.svelte";
import { stateKey, threadTitle, waitingReason } from "#lib/labels.ts";
import type { ThreadSummary } from "#lib/types.ts";

interface Props {
	readonly childIds: readonly string[];
	readonly threads: readonly ThreadSummary[];
	readonly onOpen: (threadId: string) => void;
}

let { childIds, threads, onOpen }: Props = $props();
</script>

<section class="subagents" aria-label="Subagents">
	<span class="item-label">Subagents</span>
	<ul>
		{#each childIds as childId (childId)}
			{@const child = threads.find((thread) => thread.id === childId)}
			{@const status = child ? stateKey(child.status, child.activeFlags) : null}
			<li>
				<span class="child-title">{child ? threadTitle(child) : childId}</span>
				{#if status === null}
					<span>{child?.status ?? "Status unavailable"}</span>
				{:else}
					<StateTag state={status} />
					{#if status === "awaitingApproval"}
						<span>{waitingReason(child?.activeFlags)}</span>
					{/if}
				{/if}
				<button type="button" onclick={() => onOpen(childId)}>Open</button>
			</li>
		{/each}
	</ul>
</section>

<style>
	.subagents {
		max-width: 70ch;
		margin-block-start: var(--space-6);
		font-size: var(--size-small);
	}

	.item-label {
		display: block;
		margin-block-end: var(--space-2);
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: 650;
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.subagents ul {
		display: grid;
		gap: var(--space-2);
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.subagents li {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-2) var(--space-3);
	}

	.child-title {
		min-width: 0;
		overflow-wrap: anywhere;
	}
</style>
