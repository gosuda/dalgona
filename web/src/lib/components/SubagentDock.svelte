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
	<button type="button" class="quiet" onclick={onOpenTopology}>
		<span>Agents</span>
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

	button {
		gap: var(--space-2);
		min-width: var(--control-height);
		max-width: 100%;
		overflow: hidden;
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

		button {
			min-width: var(--control-height-coarse);
		}
	}
</style>
