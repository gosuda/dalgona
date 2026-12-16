<script lang="ts">
import StateTag from "#lib/components/StateTag.svelte";
import { handoffFocus, messageOrTranscript } from "#lib/focus.ts";
import { threadHue } from "#lib/hue.ts";
import {
	type StateKey,
	stateKey,
	threadTitle,
	waitingReason,
} from "#lib/labels.ts";
import { oneLine } from "#lib/oneLine.ts";
import { groupThreadsByProject, isThreadWaiting } from "#lib/sidebar.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { faultNotices, textFault } from "#lib/text/fields.ts";
import type { ThreadSummary } from "#lib/types.ts";

interface Props {
	threads: readonly ThreadSummary[];
	activeId: string | null;
	loading: boolean;
	hasMore: boolean;
	connected: boolean;
	disabled: boolean;
	starting: boolean;
	waitingThreadIds: ReadonlySet<string>;
	bubbledWaitingIds?: ReadonlySet<string>;
	completedThreadIds: ReadonlySet<string>;
	onNew: () => void;
	onSelect: (threadId: string) => void;
	onLoadMore: () => void;
	onCloseDrawer?: () => void;
	drawerOpen?: boolean;
}

const emptySet: ReadonlySet<string> = new Set();

let {
	threads,
	activeId,
	loading,
	hasMore,
	connected,
	disabled,
	starting,
	waitingThreadIds,
	bubbledWaitingIds = emptySet,
	completedThreadIds,
	onNew,
	onSelect,
	onLoadMore,
	onCloseDrawer,
	drawerOpen = false,
}: Props = $props();

const uid = $props.id();
let closeButton = $state<HTMLButtonElement>();
$effect(() => {
	if (drawerOpen) closeButton?.focus();
});
let filter = $state("");
let pasteError = $state("");
let waitingOnly = $state(false);

const filterError = $derived.by(() => {
	const fault = textFault(filter);
	return fault === null ? pasteError : faultNotices[fault];
});

const groups = $derived(
	groupThreadsByProject(threads, {
		query: filter,
		waitingOnly,
		waitingThreadIds,
	}),
);

const visibleCount = $derived(
	groups.reduce((sum, group) => sum + group.threads.length, 0),
);

const waitingCount = $derived(
	threads.filter((thread) => isThreadWaiting(thread, waitingThreadIds)).length,
);

const filteredActive = $derived(filter.trim() !== "" || waitingOnly);

const dateFormatter = new Intl.DateTimeFormat(undefined, {
	month: "short",
	day: "numeric",
});

function rowKey(thread: ThreadSummary): StateKey | null {
	if (isThreadWaiting(thread, waitingThreadIds)) {
		return "awaitingApproval";
	}
	const key = stateKey(thread.status, thread.activeFlags);
	return key === "idle" && completedThreadIds.has(thread.id)
		? "completed"
		: key;
}

function clearFilters(): void {
	filter = "";
	pasteError = "";
	waitingOnly = false;
}
</script>

<div id="sidebar-nav" class="sidebar" role={drawerOpen ? "dialog" : "complementary"} aria-modal={drawerOpen ? "true" : undefined} aria-label="Thread navigation">
	<header class="brand">
		<div class="brand-copy">
			<p class="eyebrow">Agent workbench</p>
			<h1>dalgona<span aria-hidden="true">/</span></h1>
		</div>
		<div class="brand-actions">
			<button
				type="button"
				class="quiet"
				aria-disabled={starting ? "true" : undefined}
				onclick={() => {
					if (!starting && connected) onNew();
				}}
			>Start thread</button>
			{#if onCloseDrawer !== undefined}
				<button
					type="button"
					class="quiet drawer-close"
					bind:this={closeButton}
					onclick={onCloseDrawer}
				>Close</button>
			{/if}
		</div>
	</header>

	<div class="sidebar-triage">
		<input
			type="search"
			class="sidebar-filter"
			bind:value={filter}
			placeholder="Parser cleanup"
			aria-label="Filter sidebar threads"
			aria-invalid={filterError === "" ? undefined : "true"}
			aria-describedby={filterError === "" ? undefined : `${uid}-error`}
			oninput={() => (pasteError = "")}
			{@attach oneLine((message) => (pasteError = message))}
			{@attach clusterDeletion}
		/>
		<button
			type="button"
			class={waitingOnly ? "waiting-toggle" : "quiet waiting-toggle"}
			aria-pressed={waitingOnly ? "true" : "false"}
			onclick={() => (waitingOnly = !waitingOnly)}
		>
			Waiting{#if waitingCount > 0}<span class="waiting-badge">{waitingCount}</span>{/if}
		</button>
	</div>
	{#if filterError !== ""}
		<p id="{uid}-error" class="filter-error">{filterError}</p>
	{/if}

	<div class="thread-heading">
		<h2>Threads</h2>
		<span class="count">{visibleCount}</span>
	</div>

	<p class="loading">{loading ? "Loading threads…" : ""}</p>

	{#if !loading && threads.length === 0 && !connected}
		<div class="empty">
			<p>Threads unavailable</p>
			<p>Connect to dalgona to see your threads.</p>
		</div>
	{:else if !loading && threads.length === 0}
		<div class="empty">
			<p>No threads yet</p>
			<p>Start a thread to give the agent a task.</p>
		</div>
	{:else if !loading && visibleCount === 0 && filteredActive}
		<div class="empty">
			<p>{filter.trim() ? `No threads match “${filter}”` : "No threads waiting"}</p>
			<p>Clear the filter to see all threads.</p>
			<button type="button" class="quiet clear-filter" onclick={clearFilters}>
				Clear filter
			</button>
		</div>
	{:else}
		<nav aria-label="Conversation threads">
			{#each groups as group (group.key)}
				<section class="project-group" aria-label={group.label}>
					<div class="project-head">
						<h3 class="project-name" title={group.cwd || group.label}>{group.label}</h3>
						<span class="project-count">{group.threads.length}</span>
					</div>
					<ul>
						{#each group.threads as thread (thread.id)}
							{@const key = rowKey(thread)}
							{@const waiting = isThreadWaiting(thread, waitingThreadIds)}
							{@const bubbled = waiting && bubbledWaitingIds.has(thread.id)}
							<li>
								<button
									type="button"
									class="thread"
									aria-current={thread.id === activeId ? "true" : undefined}
									data-attention={waiting ? "true" : undefined}
									disabled={disabled || starting}
									onclick={() => onSelect(thread.id)}
								>
									<span class="thread-topline">
										<span class="name">
											<span
												class="hue-dot"
												data-hue={threadHue(thread.id)}
												aria-hidden="true"
											></span>
											<strong class="title">{threadTitle(thread)}</strong>
										</span>
									</span>
									{#if thread.preview && thread.preview !== threadTitle(thread)}
										<span class="preview prose">{thread.preview}</span>
									{/if}
									<span class="meta">
										<span class="state-line">
											{#if key === null}
												<span>{thread.status}</span>
											{:else}
												<StateTag state={key} />
											{/if}
											{#if waiting}
												<span class="attention-cue">
													{bubbled ? "Subagent waiting" : (waitingReason(thread.activeFlags) ?? "Needs attention")}
												</span>
											{/if}
											<time datetime={new Date(thread.updatedAt * 1000).toISOString()}>
												{dateFormatter.format(new Date(thread.updatedAt * 1000))}
											</time>
										</span>
										<span>{thread.model ?? "Default model"}</span>
									</span>
								</button>
							</li>
						{/each}
					</ul>
				</section>
			{/each}
			{#if hasMore}
				<button
					type="button"
					class="quiet"
					aria-disabled={loading || !connected ? "true" : undefined}
					onclick={() => {
						if (!loading && connected) onLoadMore();
					}}
					{@attach handoffFocus(messageOrTranscript, { preventScroll: true })}
				>Load more threads</button>
			{/if}
		</nav>
	{/if}
</div>

<style>
	.sidebar {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		overflow: hidden;
		padding: var(--space-5) var(--space-4);
		background: var(--tone);
		border-inline-end: var(--border-width) solid var(--line);
	}

	.brand {
		display: flex;
		flex: none;
		align-items: end;
		justify-content: space-between;
		gap: var(--space-2);
		margin-block-end: var(--space-4);
	}

	.brand-copy {
		min-width: 0;
	}

	.brand-actions {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		flex: none;
	}

	.drawer-close {
		display: none;
	}

	.eyebrow {
		margin: 0 0 var(--space-1);
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	h1 {
		margin: 0;
		font-size: var(--size-title);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-display);
		line-height: var(--leading-card-title);
	}

	h1 span {
		color: var(--accent-text);
		margin-inline-start: var(--space-1);
	}

	.sidebar-triage {
		display: flex;
		flex: none;
		align-items: center;
		gap: var(--space-2);
		margin-block-end: var(--space-3);
		min-width: 0;
	}

	.sidebar-filter {
		flex: 1 1 0;
		min-width: 0;
		min-height: var(--control-height);
		padding: var(--space-1) var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
	}

	.sidebar-filter[aria-invalid="true"] {
		border-color: var(--failed-text);
	}

	.waiting-toggle {
		flex: none;
		gap: var(--space-1);
	}

	.waiting-badge {
		font-variant-numeric: tabular-nums;
		color: var(--accent-text);
	}

	.filter-error {
		flex: none;
		margin: 0 0 var(--space-2);
		color: var(--failed-text);
		font-size: var(--size-caption);
	}

	.thread-heading {
		display: flex;
		flex: none;
		align-items: baseline;
		justify-content: space-between;
		border-block-end: var(--border-width) solid var(--line);
		padding-block-end: var(--space-2);
	}

	.thread-heading h2 {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.thread-heading span {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.loading {
		flex: none;
		min-height: 1.25em;
		margin: var(--space-2) 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	nav {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.project-group {
		margin-block-end: var(--space-4);
	}

	.project-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-2);
		margin-block-end: var(--space-1);
		padding-inline: var(--space-2);
	}

	.project-name {
		margin: 0;
		min-width: 0;
		overflow-wrap: anywhere;
		color: var(--dim);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
	}

	.project-count {
		flex: none;
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	ul {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-2);
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.thread {
		display: grid;
		width: 100%;
		min-width: 0;
		min-height: 0;
		gap: var(--space-2);
		border-color: transparent;
		border-inline-start: 0 solid var(--text);
		background: transparent;
		padding: var(--space-3);
		padding-inline-start: calc(var(--space-3) + var(--selection-bar-width));
		text-align: start;
	}

	.thread:disabled {
		opacity: 0.55;
	}

	.thread[data-attention="true"] {
		border-inline-start: var(--selection-bar-width) solid var(--accent-text);
		padding-inline-start: var(--space-3);
		background: var(--surface);
	}

	.thread[aria-current="true"] {
		border-inline-start: var(--selection-bar-width) solid var(--text);
		padding-inline-start: var(--space-3);
		background: var(--surface);
	}

	.thread[aria-current="true"] .title {
		font-weight: var(--weight-strong);
	}

	@media (hover: hover) and (pointer: fine) {
		.thread[aria-current="true"]:not(:disabled):hover {
			border-color: transparent;
			border-inline-start-color: var(--text);
			background: var(--tone);
		}
	}

	@media (forced-colors: active) {
		.thread[aria-current="true"] {
			border-inline-start-color: Highlight;
		}
	}

	.thread-topline {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		min-width: 0;
		gap: var(--space-2);
	}

	.name {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
	}

	.hue-dot {
		flex: none;
		width: var(--thread-dot-size);
		height: var(--thread-dot-size);
		border-radius: 50%;
		background: var(--point);
	}

	.thread-topline strong {
		min-width: 0;
		overflow-wrap: anywhere;
		font-size: var(--size-small);
		font-weight: var(--weight-control);
		line-height: var(--leading-label);
	}

	time,
	.meta,
	.preview {
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
		min-width: 0;
		overflow-wrap: anywhere;
	}

	time {
		flex: none;
		font-variant-numeric: tabular-nums;
	}

	.state-line {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-2);
		min-width: 0;
	}

	.attention-cue {
		color: var(--accent-text);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
	}

	.preview {
		line-height: var(--leading-body);
	}

	.meta {
		display: flex;
		flex-wrap: wrap;
		justify-content: space-between;
		gap: var(--space-2);
	}

	.empty {
		padding-block: var(--space-6);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.empty p {
		margin: 0;
	}

	.empty p:first-child {
		color: var(--text);
		font-weight: var(--weight-control);
	}

	.empty p + p {
		margin-block-start: var(--space-1);
	}

	.clear-filter {
		margin-block-start: var(--space-3);
	}

	@media (max-width: 52rem) {
		.sidebar {
			--safe-start: env(safe-area-inset-left, 0px);
			padding-block-start: calc(var(--space-4) + env(safe-area-inset-top, 0px));
			padding-block-end: calc(var(--space-4) + env(safe-area-inset-bottom, 0px));
			padding-inline: calc(var(--space-4) + var(--safe-start)) var(--space-4);
		}

		:global(html[dir="rtl"]) .sidebar {
			--safe-start: env(safe-area-inset-right, 0px);
		}

		.brand {
			flex-direction: column;
			align-items: start;
		}

		.drawer-close {
			display: inline-flex;
		}
	}

	@media (pointer: coarse) {
		.sidebar-filter {
			min-height: var(--control-height-coarse);
		}
	}
</style>
