<script lang="ts">
import {
	buildSubagentDockSnapshot,
	createDockThrottler,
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
	onOpenThread: _onOpenThread,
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
let prevCount = 0;

$effect(() => {
	const next = liveSnapshot;
	const urgent =
		next.waiting > prevWaiting ||
		(next.entries.length === 0) !== (prevCount === 0);
	prevWaiting = next.waiting;
	prevCount = next.entries.length;
	throttler.push(next, urgent);
});

$effect(() => {
	return () => {
		throttler.cancel();
	};
});
</script>

<section
	class="subagent-dock"
	data-empty={displayed.entries.length === 0 ? "true" : undefined}
	aria-label="Subagent activity"
>
	<button
		type="button"
		class="quiet dock-capsule"
		onclick={onOpenTopology}
	>
		<span class="dock-label">Agents</span>
		<span class="dock-sep" aria-hidden="true">·</span>
		<span class="dock-slot" data-state="waiting">{displayed.waiting} waiting</span>
		<span class="dock-sep" aria-hidden="true">·</span>
		<span class="dock-slot" data-state="working">{displayed.working} working</span>
		{#if displayed.failed > 0}
			<span class="dock-sep" aria-hidden="true">·</span>
			<span class="dock-slot dock-failed" data-state="failed">{displayed.failed} failed</span>
		{/if}
	</button>
</section>

<style>
	.subagent-dock {
		display: flex;
		align-items: center;
		min-width: 0;
		height: var(--control-height);
		min-height: var(--control-height);
		padding: 0 var(--space-4);
		border-block-start: var(--border-width) solid var(--line);
		background: var(--surface);
		color: var(--dim);
		overflow: hidden;
	}

	.dock-capsule {
		display: inline-flex;
		align-items: center;
		justify-content: flex-start;
		gap: var(--space-2);
		min-width: var(--control-height);
		max-width: 100%;
		height: var(--control-height);
		min-height: var(--control-height);
		padding: 0 var(--space-2);
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
		font-variant-numeric: tabular-nums;
		letter-spacing: var(--tracking-caption);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.dock-label {
		color: var(--dim);
		font-weight: var(--weight-title);
	}

	.dock-sep {
		color: var(--faint);
	}

	.dock-slot {
		color: var(--dim);
		font-variant-numeric: tabular-nums;
	}

	.dock-failed {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	@media (pointer: coarse) {
		.subagent-dock {
			height: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}

		.dock-capsule {
			min-width: var(--control-height-coarse);
			height: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}
	}
</style>
