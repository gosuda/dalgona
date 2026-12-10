<script lang="ts">
import {
	buildSubagentDockSnapshot,
	createDockThrottler,
	formatDockSummary,
	SUBAGENT_DOCK_THROTTLE_MS,
	type SubagentDockSnapshot,
} from "#lib/subagent-dock.ts";
import type { ThreadSummary, TopologyReadResult } from "#lib/types.ts";

interface Props {
	readonly childIds: readonly string[];
	readonly threads: readonly ThreadSummary[];
	readonly waitingThreadIds: ReadonlySet<string>;
	readonly topology?: TopologyReadResult | null;
	readonly onOpenTopology: () => void;
	readonly onOpenThread?: (threadId: string) => void;
}

let {
	childIds,
	threads,
	waitingThreadIds,
	topology = null,
	onOpenTopology,
	onOpenThread,
}: Props = $props();

const liveSnapshot = $derived(
	buildSubagentDockSnapshot(childIds, threads, waitingThreadIds, topology),
);

let displayed = $state<SubagentDockSnapshot>({
	entries: [],
	waiting: 0,
	working: 0,
	failed: 0,
	done: 0,
});

const throttler = createDockThrottler<SubagentDockSnapshot>((next) => {
	displayed = next;
}, SUBAGENT_DOCK_THROTTLE_MS);

let prevWaiting = 0;

$effect(() => {
	const next = liveSnapshot;
	const urgent =
		next.waiting > prevWaiting ||
		(next.entries.length === 0 && displayed.entries.length > 0);
	prevWaiting = next.waiting;
	throttler.push(next, urgent);
});

$effect(() => {
	return () => {
		throttler.cancel();
	};
});

const summary = $derived(formatDockSummary(displayed));
const visibleEntries = $derived(displayed.entries.slice(0, 3));
</script>

{#if displayed.entries.length > 0}
	<section class="subagent-dock" aria-label="Subagent activity">
		<div class="dock-summary">
			<span class="dock-label">Agents</span>
			<span class="dock-counts">{summary}</span>
		</div>
		<div class="dock-pills">
			{#each visibleEntries as entry (entry.id)}
				<button
					type="button"
					class="dock-pill quiet"
					data-state={entry.state}
					title={`${entry.label} (${entry.state})`}
					onclick={() => (onOpenThread ? onOpenThread(entry.id) : onOpenTopology())}
				>
					<span class="dock-mark" aria-hidden="true">•</span>
					<span class="dock-name">{entry.label}</span>
				</button>
			{/each}
		</div>
		<button type="button" class="quiet dock-action" onclick={onOpenTopology}>
			Topology
		</button>
	</section>
{/if}

<style>
	.subagent-dock {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-width: 0;
		min-height: var(--control-height);
		padding: var(--space-1) var(--space-4);
		border-block-start: var(--border-width) solid var(--line);
		background: var(--surface);
		color: var(--text);
		overflow: hidden;
	}

	.dock-summary {
		display: flex;
		align-items: baseline;
		gap: var(--space-2);
		flex: none;
		min-width: 0;
	}

	.dock-label {
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-strong);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.dock-counts {
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		color: var(--text);
		white-space: nowrap;
	}

	.dock-pills {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		flex: 1 1 auto;
		min-width: 0;
		overflow: hidden;
	}

	.dock-pill {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
		max-width: 12rem;
		min-width: 0;
		padding: 0 var(--space-2);
		font-size: var(--size-caption);
		color: var(--text);
	}

	.dock-name {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.dock-mark {
		flex: none;
		color: var(--dim);
		font-weight: var(--weight-strong);
		line-height: 1;
	}

	.dock-pill[data-state="waiting"] .dock-mark {
		color: var(--warning-text);
	}

	.dock-pill[data-state="working"] .dock-mark {
		color: var(--accent-text);
	}

	.dock-pill[data-state="failed"] .dock-mark {
		color: var(--failed-text);
	}

	.dock-pill[data-state="done"] .dock-mark {
		color: var(--added-text);
	}

	.dock-action {
		flex: none;
	}

	@media (max-width: 40rem) {
		.dock-pills {
			display: none;
		}
	}

	@media (pointer: coarse) {
		.subagent-dock {
			min-height: var(--control-height-coarse);
		}
	}
</style>
