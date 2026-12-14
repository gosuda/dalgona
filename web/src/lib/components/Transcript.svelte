<script lang="ts">
import { type Component, onDestroy, tick, untrack } from "svelte";
import ReviewView from "#lib/components/ReviewView.svelte";
import AdvisorNote from "#lib/components/rows/AdvisorNote.svelte";
import CommandCard from "#lib/components/rows/CommandCard.svelte";
import FileChangeRow from "#lib/components/rows/FileChangeRow.svelte";
import MessageRow from "#lib/components/rows/MessageRow.svelte";
import PlanPanel from "#lib/components/rows/PlanPanel.svelte";
import SubagentBlock from "#lib/components/rows/SubagentBlock.svelte";
import TextRow from "#lib/components/rows/TextRow.svelte";
import ThinkingRow from "#lib/components/rows/ThinkingRow.svelte";
import ToolCard from "#lib/components/rows/ToolCard.svelte";
import type { RowProps } from "#lib/components/rows/types.ts";
import { handoffFocus, messageOrTranscript } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import {
	initialScrollFollow,
	onJumpToLatest,
	onScrollPosition,
	onScrollUpIntent,
	onTranscriptItemsAdded,
	type ScrollFollowState,
	shouldFollowResize,
	streamBase,
} from "#lib/reducer.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import {
	consequenceGroupSummary,
	consequenceLabels,
	createTranscriptGrouper,
	findTranscriptMatches,
	groupConsequence,
	transcriptEntryKey,
} from "#lib/transcript.ts";
import type {
	EditReview,
	OutputPage,
	ThreadSummary,
	TranscriptItem,
	TurnPlan,
	TurnStatus,
} from "#lib/types.ts";
import {
	isFinishedEntry,
	isLiveItem,
	isToolGroup,
	presentRow,
	type TranscriptEntry,
	type Verbosity,
} from "#lib/verbosity.ts";

interface Props {
	threadId: string | null;
	items: readonly TranscriptItem[];
	turnStatus: TurnStatus | null;
	error: string | null;
	plan: TurnPlan | null;
	turnReview: EditReview | null;
	connected: boolean;
	loading: boolean;
	awaitingApproval: ReadonlySet<string>;
	timedOutQuestions?: ReadonlySet<string>;
	childThreadIds: readonly string[];
	threads: readonly ThreadSummary[];
	userAgent: string | null;
	starting: boolean;
	onOpenThread: (threadId: string) => void;
	onStart: () => void;
	verbosity?: Verbosity;
	readOutput: (itemId: string, offset: number) => Promise<OutputPage>;
	onFork?: (turnId: string) => void;
	onRewind?: (turnId: string) => void;
	retryRemainingMs?: number | null;
	reviewNote?: string | null;
	onAnnounce?: (text: string) => void;
	panelOpen?: boolean;
	onInspectFlow?: (symbol?: string, path?: string) => void;
	onQuote?: (text: string) => void;
}

const rowComponents: Record<TranscriptItem["kind"], Component<RowProps>> = {
	userMessage: MessageRow,
	agentMessage: MessageRow,
	reasoning: ThinkingRow,
	commandExecution: CommandCard,
	fileChange: FileChangeRow,
	toolCall: ToolCard,
	plan: TextRow,
	advisorNote: AdvisorNote,
	contextCompaction: TextRow,
	unsupported: TextRow,
};

let {
	threadId,
	items,
	turnStatus,
	error,
	plan,
	turnReview,
	connected,
	loading,
	awaitingApproval,
	childThreadIds,
	threads,
	userAgent,
	starting,
	onOpenThread,
	onStart,
	verbosity = "medium",
	readOutput,
	timedOutQuestions = new Set<string>(),
	onFork,
	onRewind,
	retryRemainingMs = null,
	reviewNote = null,
	onAnnounce,
	panelOpen = false,
	onInspectFlow,
	onQuote,
}: Props = $props();
let viewport = $state<HTMLElement>();
let inner = $state<HTMLElement>();
let running = $derived(turnStatus === "inProgress");
const announcement = $derived.by(() => {
	if (loading) return "Loading transcript…";
	if (turnStatus === "failed") return error ? `Failed: ${error}` : "Failed";
	if (turnStatus === "completed") return "Done";
	if (turnStatus === "interrupted") return "Stopped";
	if (retryRemainingMs !== null && retryRemainingMs > 0)
		return "Rate limited, retrying";
	if (awaitingApproval.size > 0) return "Waiting for your reply";
	if (reviewNote !== null && reviewNote !== "") return reviewNote;
	if (turnStatus === "inProgress") return "Working";
	return "";
});
const groupTranscript = createTranscriptGrouper();
let paintedItems = $state.raw(untrack(() => items));
let paintedThread = untrack(() => threadId);
let paintFrame: number | undefined;
onDestroy(() => {
	if (paintFrame !== undefined) cancelAnimationFrame(paintFrame);
});
$effect.pre(() => {
	const next = items;
	const previous = untrack(() => paintedItems);
	if (
		paintedThread !== threadId ||
		!running ||
		next.length !== previous.length
	) {
		paintedThread = threadId;
		paintedItems = next;
		return;
	}
	if (next === previous || paintFrame !== undefined) return;
	paintFrame = requestAnimationFrame(() => {
		paintFrame = undefined;
		paintedItems = items;
	});
});
const base = $derived(streamBase(paintedItems));
const entries = $derived(groupTranscript(base, verbosity));
const tail = $derived(
	base === paintedItems ? entries.at(-1) : paintedItems.at(-1),
);
let reviewTarget = $state<TranscriptEntry | null>(null);
let searchOpen = $state(false);
let searchQuery = $state("");
let searchIndex = $state(0);
let searchInput = $state<HTMLInputElement>();
let searchOpener: HTMLElement | null = null;
const matchKeys = $derived(
	searchOpen ? findTranscriptMatches(entries.slice(0, -1), searchQuery) : [],
);
const matchSet = $derived(new Set(matchKeys));
const tailMatch = $derived(
	searchOpen && tail
		? findTranscriptMatches([tail], searchQuery, entries.length - 1)[0]
		: undefined,
);
const matchCount = $derived(matchKeys.length + Number(tailMatch !== undefined));
const activeSearchIndex = $derived(
	matchCount === 0 ? 0 : ((searchIndex % matchCount) + matchCount) % matchCount,
);
const currentMatchKey = $derived(
	matchKeys[activeSearchIndex] ?? tailMatch ?? null,
);
const searchCountText = $derived(
	searchQuery.trim() === ""
		? ""
		: matchCount === 0
			? "0/0"
			: `${activeSearchIndex + 1}/${matchCount}`,
);

let followedThread: string | null = null;
let followState = $state<ScrollFollowState>(initialScrollFollow());
const following = $derived(followState.mode === "following");
const unseen = $derived(followState.unseen);
const showJump = $derived(threadId !== null && !following);
let scrollQueued = false;
let previousItemCount = 0;
let seen: { target: Element; height: number } | null = null;
let lastTouchY: number | null = null;

function remember(target: Element): void {
	seen = { target, height: target.scrollHeight };
}

function scroller(): Element | null {
	for (
		let element = viewport;
		element;
		element = element.parentElement ?? undefined
	) {
		if (element.scrollHeight <= element.clientHeight) continue;
		const overflow = getComputedStyle(element).overflowY;
		if (overflow === "auto" || overflow === "scroll") {
			return element;
		}
	}
	return document.scrollingElement;
}

function isTranscriptInputTarget(target: EventTarget | null): boolean {
	if (!(target instanceof Node)) return false;
	if (target instanceof Element) {
		if (
			target.closest("dialog, .dock, .sidebar, .files-drawer, .thread-head") !==
			null
		) {
			return false;
		}
	}
	if (viewport?.contains(target)) {
		return true;
	}
	return scroller() === document.scrollingElement;
}

function disengageUpward(): void {
	if (threadId === null) return;
	const target = scroller();
	if (!target) return;
	const hasOverflow =
		target.scrollHeight > target.clientHeight || target.scrollTop > 0;
	const next = onScrollUpIntent(
		untrack(() => followState),
		target.scrollTop,
		hasOverflow,
	);
	if (next !== followState) {
		followState = next;
	}
}

function queueFollowScroll(): void {
	if (scrollQueued) return;
	scrollQueued = true;
	requestAnimationFrame(() => {
		scrollQueued = false;
		const target = scroller();
		if (target && shouldFollowResize(followState, threadId !== null)) {
			target.scrollTo({ top: target.scrollHeight, behavior: "auto" });
			remember(target);
		}
	});
}

function onWheel(event: WheelEvent): void {
	if (event.deltaY >= 0) return;
	if (!isTranscriptInputTarget(event.target)) return;
	disengageUpward();
}

function onTouchStart(event: TouchEvent): void {
	if (!isTranscriptInputTarget(event.target)) {
		lastTouchY = null;
		return;
	}
	lastTouchY = event.touches[0]?.clientY ?? null;
}

function onTouchMove(event: TouchEvent): void {
	if (lastTouchY === null) return;
	const currentY = event.touches[0]?.clientY;
	if (currentY === undefined) return;
	if (currentY > lastTouchY) {
		disengageUpward();
	}
	lastTouchY = currentY;
}

function onTouchEnd(): void {
	lastTouchY = null;
}

$effect(() => {
	const text = announcement;
	untrack(() => onAnnounce?.(text));
});

$effect(() => {
	document.addEventListener("scroll", trackFollowing, true);
	document.addEventListener("wheel", onWheel, { capture: true, passive: true });
	document.addEventListener("touchstart", onTouchStart, {
		capture: true,
		passive: true,
	});
	document.addEventListener("touchmove", onTouchMove, {
		capture: true,
		passive: true,
	});
	document.addEventListener("touchend", onTouchEnd, {
		capture: true,
		passive: true,
	});
	document.addEventListener("touchcancel", onTouchEnd, {
		capture: true,
		passive: true,
	});
	return () => {
		document.removeEventListener("scroll", trackFollowing, true);
		document.removeEventListener("wheel", onWheel, true);
		document.removeEventListener("touchstart", onTouchStart, true);
		document.removeEventListener("touchmove", onTouchMove, true);
		document.removeEventListener("touchend", onTouchEnd, true);
		document.removeEventListener("touchcancel", onTouchEnd, true);
	};
});

$effect(() => {
	const node = inner;
	if (node === undefined || typeof ResizeObserver === "undefined") return;
	const observer = new ResizeObserver(() => {
		if (scrollQueued) return;
		if (
			!shouldFollowResize(
				untrack(() => followState),
				untrack(() => threadId !== null),
			)
		) {
			return;
		}
		queueFollowScroll();
	});
	observer.observe(node);
	return () => {
		observer.unobserve(node);
		observer.disconnect();
	};
});

$effect(() => {
	const currentItems = items;
	const switched = threadId !== followedThread;
	if (switched) {
		followedThread = threadId;
		followState = initialScrollFollow();
		reviewTarget = null;
		searchOpen = false;
		searchQuery = "";
		searchIndex = 0;
		previousItemCount = 0;
		seen = null;
	}
	if (threadId === null) return;
	const addedCount = Math.max(0, currentItems.length - previousItemCount);
	const reengage =
		!switched && addedCount > 0 && currentItems.at(-1)?.kind === "userMessage";
	previousItemCount = currentItems.length;
	if (!switched) {
		followState = onTranscriptItemsAdded(
			untrack(() => followState),
			addedCount,
			reengage,
		);
	}
	if (
		!shouldFollowResize(
			untrack(() => followState),
			true,
		)
	)
		return;
	queueFollowScroll();
});

$effect(() => {
	const key = currentMatchKey;
	if (!searchOpen || key === null || viewport === undefined) return;
	const rows = viewport.querySelectorAll<HTMLElement>(".items > li");
	for (const row of rows) {
		if (row.getAttribute("data-entry-key") === key) {
			row.scrollIntoView?.({ block: "nearest" });
			break;
		}
	}
});

function trackFollowing(): void {
	const target = scroller();
	if (!target) return;
	const current = untrack(() => followState);
	const known =
		current.mode === "following" && seen?.target === target
			? seen.height
			: Infinity;
	const height = Math.min(known, target.scrollHeight);
	const distance = height - target.scrollTop - target.clientHeight;
	remember(target);
	followState = onScrollPosition(current, target.scrollTop, distance);
}

function openReview(target: TranscriptEntry): void {
	reviewTarget = target;
}

function validSearchOpener(element: Element | null): HTMLElement | null {
	if (!(element instanceof HTMLElement)) return null;
	if (!element.isConnected || element === document.body) return null;
	if (element.closest("dialog") !== null) return null;
	if (element.matches(":disabled")) return null;
	return element;
}

export function openSearch(): void {
	if (threadId === null) return;
	if (!searchOpen) {
		searchOpener = validSearchOpener(document.activeElement);
		searchOpen = true;
	}
	void tick().then(() => {
		searchInput?.focus();
		searchInput?.select();
	});
}

function closeSearch(): void {
	searchOpen = false;
	searchQuery = "";
	searchIndex = 0;
	const opener = searchOpener;
	searchOpener = null;
	if (
		opener?.isConnected &&
		!opener.matches(":disabled") &&
		opener.closest("dialog:not([open])") === null
	) {
		opener.focus({ preventScroll: opener.id === "transcript" });
		return;
	}
	const fallback = messageOrTranscript() ?? viewport;
	fallback?.focus({ preventScroll: fallback.id === "transcript" });
}

function stepSearch(delta: number): void {
	if (matchCount === 0) return;
	searchIndex = (activeSearchIndex + delta + matchCount) % matchCount;
}

function onSearchKeydown(event: KeyboardEvent): void {
	if (isImeKey(event)) return;
	if (event.key === "Escape") {
		event.preventDefault();
		event.stopPropagation();
		closeSearch();
		return;
	}
	if (event.key === "Enter") {
		event.preventDefault();
		stepSearch(event.shiftKey ? -1 : 1);
	}
}

function onWindowKeydown(event: KeyboardEvent): void {
	if (event.defaultPrevented || isImeKey(event)) return;
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key.toLowerCase() === "f" &&
		threadId !== null &&
		!panelOpen &&
		reviewTarget === null
	) {
		event.preventDefault();
		if (searchOpen) closeSearch();
		else openSearch();
		return;
	}
	if (
		event.key === "PageUp" &&
		threadId !== null &&
		!panelOpen &&
		reviewTarget === null &&
		isTranscriptInputTarget(event.target) &&
		!(
			event.target instanceof HTMLElement &&
			event.target.matches("input, textarea, select, [contenteditable]")
		)
	) {
		disengageUpward();
		return;
	}
	if (reviewTarget !== null) return;
	if (!event.ctrlKey || event.key.toLowerCase() !== "o") return;
	const focused = document.activeElement;
	const inTranscript =
		viewport !== undefined && focused !== null && viewport.contains(focused);
	const inComposer = focused !== null && focused.id === "prompt";
	if (!inTranscript && !inComposer) return;
	const latest = groupTranscript(items, verbosity).findLast(isFinishedEntry);
	if (latest === undefined) return;
	event.preventDefault();
	openReview(latest);
}

function lastRow(): HTMLElement | undefined {
	const rows = viewport?.querySelectorAll<HTMLElement>(".items > li");
	const row = rows?.[rows.length - 1];
	if (row) row.tabIndex = -1;
	return row;
}

function jumpToLatest(): void {
	const target = scroller();
	if (target) {
		target.scrollTo({ top: target.scrollHeight, behavior: "auto" });
		remember(target);
		followState = onJumpToLatest(target.scrollTop);
	} else {
		followState = onJumpToLatest(0);
	}
	lastRow()?.focus({ preventScroll: true });
}
</script>

<svelte:window onkeydown={onWindowKeydown} />

<section id="transcript" class="transcript" aria-label="Transcript" tabindex="-1" bind:this={viewport}>
	{#if searchOpen && threadId !== null}
		<div class="transcript-search frosted-chrome" role="search" aria-label="Search transcript">
			<input
				bind:this={searchInput}
				type="search"
				class="search-field"
				aria-label="Search transcript"
				placeholder="Search transcript…"
				bind:value={searchQuery}
				oninput={() => (searchIndex = 0)}
				onkeydown={onSearchKeydown}
				{@attach clusterDeletion}
			/>
			{#if searchCountText !== ""}
				<span class="search-count">{searchCountText}</span>
			{/if}
			<button
				type="button"
				class="quiet"
				disabled={matchCount === 0}
				onclick={() => stepSearch(-1)}
			>Previous</button>
			<button
				type="button"
				class="quiet"
				disabled={matchCount === 0}
				onclick={() => stepSearch(1)}
			>Next</button>
			<button type="button" class="quiet" onclick={closeSearch}>Close</button>
		</div>
	{/if}
	<div class="transcript-inner" bind:this={inner}>
		{#if !threadId}
			<section class="empty-state" aria-labelledby="empty-title">
				<p class="kicker">No thread open</p>
				<h2 id="empty-title">Pick a thread or start a new one</h2>
				<p>{connected ? "Earlier threads appear in the list." : "Connect to dalgona to see your threads."}</p>
				<button class={panelOpen ? "quiet" : "point"} type="button" aria-disabled={!connected || starting ? "true" : undefined} onclick={() => { if (connected && !starting) onStart(); }} {@attach handoffFocus(messageOrTranscript)}>Start thread</button>
				{#if userAgent}
					<p class="version">{userAgent}</p>
				{/if}
			</section>
		{:else if !loading && items.length === 0}
			<section class="empty-state" aria-labelledby="new-thread-title">
				<p class="kicker">Thread ready</p>
				<h2 id="new-thread-title">Start with the outcome.</h2>
				<p>Describe the task, the constraints, and what the agent should verify.</p>
			</section>
		{:else}
			<ol class="items">
				{#each entries as original, index (transcriptEntryKey(original, index))}
					{@const entry = index === entries.length - 1 ? tail ?? original : original}
					{@const key = transcriptEntryKey(entry, index)}
					{@const isMatch = index === entries.length - 1 ? tailMatch === key : matchSet.has(key)}
					{@const isCurrent = currentMatchKey === key}
					{#if isToolGroup(entry)}
						{@const consequence = groupConsequence(entry)}
						<li
							class="tool-group-row"
							data-entry-key={key}
							data-search-match={isMatch ? "true" : undefined}
							data-search-current={isCurrent ? "true" : undefined}
						>
							<details class="tool-group-card">
								<summary>
									<span class="consequence-label" data-consequence={consequence}>
										{consequenceLabels[consequence]}
									</span>
									<span class="tool-group">{consequenceGroupSummary(entry)}</span>
								</summary>
								<ol class="group-members">
									{#each entry.items as member, memberIndex (transcriptEntryKey(member, memberIndex))}
										{@const MemberRow = rowComponents[member.kind]}
										<li>
											<MemberRow
												item={member}
												{running}
												awaiting={awaitingApproval}
												{timedOutQuestions}
												presentation={presentRow(member, "medium", isLiveItem(member))}
												onOpen={() => openReview(member)}
												{onInspectFlow}
											/>
										</li>
									{/each}
								</ol>
							</details>
							<button type="button" class="quiet" aria-label="Open full text" onclick={() => openReview(entry)}>Open</button>
						</li>
					{:else}
						{@const Row = rowComponents[entry.kind]}
						{@const presentation = presentRow(entry, verbosity, isLiveItem(entry))}
						{#if presentation.mode !== "hidden"}
							<li
								class:from-user={entry.kind === "userMessage"}
								data-entry-key={key}
								data-search-match={isMatch ? "true" : undefined}
								data-search-current={isCurrent ? "true" : undefined}
							>
								<Row
									item={entry}
									{running}
									awaiting={awaitingApproval}
									{timedOutQuestions}
									{presentation}
									onOpen={() => openReview(entry)}
									{onFork}
									{onRewind}
									{onInspectFlow}
								/>
							</li>
						{/if}
					{/if}
				{/each}
			</ol>
		{/if}

		{#if childThreadIds.length > 0}
			<SubagentBlock childIds={childThreadIds} {threads} onOpen={onOpenThread} />
		{/if}

		{#if turnReview !== null}
			<p class="turn-review prose" data-verdict={turnReview.verdict}>{turnReview.summary}</p>
		{/if}
		<PlanPanel {plan} />

		{#if running}
			<p class="turn-outcome prose">
				{error ? `Retrying after an error: ${error}` : "Working · new output appears here"}
			</p>
		{:else if turnStatus === "failed"}
			<p class="turn-outcome prose failed">
				The turn failed{error ? `: ${error}` : ""}. Send your message again to retry, or start a new thread.
			</p>
		{:else if turnStatus === "interrupted"}
			<p class="turn-outcome prose">Turn interrupted. Send a message to continue.</p>
		{/if}
	</div>

	<ReviewView target={reviewTarget} {readOutput} {onQuote} onClose={() => (reviewTarget = null)} />
</section>
{#if showJump}
	<div class="jump-bar">
		<button class="jump" type="button" onclick={jumpToLatest} {@attach handoffFocus(lastRow)}>Jump to latest{unseen > 0 ? ` · ${unseen} new` : ""}</button>
	</div>
{/if}

<style>
	.transcript {
		min-width: 0;
		min-height: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
		scroll-padding-block-start: var(--space-6);
	}

	.transcript-search {
		position: sticky;
		inset-block-start: 0;
		z-index: 3;
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		border-block-end: var(--border-width) solid var(--line);
		padding: var(--space-2) var(--space-5);
	}

	.search-field {
		flex: 1 1 12rem;
		min-width: 0;
		min-height: var(--control-height);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
		padding: 0 var(--space-3);
		font-size: max(1rem, var(--size-body));
	}

	.search-count {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		min-width: 3ch;
		text-align: end;
	}

	.transcript-inner {
		width: min(100%, 56rem);
		margin-inline: auto;
		padding: var(--space-8) var(--space-6);
	}

	.items {
		display: grid;
		gap: var(--space-6);
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.items > li {
		min-width: 0;
	}

	.items :global(.thinking-row) {
		width: fit-content;
		max-width: 100%;
		align-items: baseline;
	}

	.items > li[data-search-match="true"] {
		outline: var(--border-width) solid var(--strong);
		outline-offset: var(--space-1);
		border-radius: var(--radius-tag);
	}

	.items > li[data-search-current="true"] {
		outline: 2px solid var(--accent-text);
		outline-offset: var(--space-1);
		border-radius: var(--radius-tag);
	}

	.from-user {
		padding-inline-start: var(--space-8);
	}

	.tool-group-row {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-2);
	}

	.tool-group-card {
		flex: 1 1 auto;
		min-width: 0;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
		padding: var(--space-2) var(--space-3);
	}

	.tool-group-card summary {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-2);
		cursor: pointer;
	}

	.consequence-label {
		color: var(--dim);
		font-family: var(--face-title);
		font-size: var(--size-caption);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.consequence-label[data-consequence="edit"] {
		color: var(--accent-text);
	}

	.consequence-label[data-consequence="run"] {
		color: var(--text);
	}

	.tool-group {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.group-members {
		display: grid;
		gap: var(--space-3);
		list-style: none;
		margin: var(--space-3) 0 0;
		padding: 0;
	}

	.turn-outcome {
		max-width: 70ch;
		margin: var(--space-6) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: 600;
	}

	.turn-outcome.failed {
		border-inline-start: var(--selection-bar-width) solid var(--failed-text);
		background: var(--surface);
		color: var(--text);
		padding: var(--space-2) var(--space-3);
	}

	.empty-state {
		max-width: 38rem;
		padding-block-start: var(--space-8);
	}

	.kicker {
		margin: 0 0 var(--space-3);
		color: var(--accent-text);
		font-size: var(--size-caption);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.empty-state h2 {
		margin: 0;
		font-size: var(--size-title);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-display);
		line-height: var(--leading-card-title);
		text-wrap-style: stable;
	}

	.empty-state p:last-child {
		max-width: 55ch;
		margin: var(--space-4) 0 0;
		color: var(--dim);
		line-height: var(--leading-body);
		text-wrap-style: stable;
	}

	.version {
		color: var(--dim);
		font-size: var(--size-caption);
	}

	@media (max-width: 40rem) {
		.transcript-search {
			padding: var(--space-2) var(--space-4);
		}

		.transcript-inner {
			padding: var(--space-6) var(--space-4);
		}

		.from-user {
			padding-inline-start: 0;
		}
	}

	.turn-review {
		margin: var(--space-4) 0 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.turn-review[data-verdict="flagged"] {
		color: var(--warning-text);
	}

	.turn-review[data-verdict="error"] {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.jump-bar {
		grid-area: 2 / 1;
		display: flex;
		justify-content: center;
		padding-block: var(--space-1);
		background: var(--surface);
	}

	@media (max-width: 52rem) {
		.transcript {
			overflow-y: visible;
			overscroll-behavior: auto;
		}

		.jump-bar {
			position: fixed;
			inset-inline: 0;
			inset-block-end: calc(var(--dock-height, 6rem) + var(--vv-offset, 0px));
		}
	}

	@media (pointer: coarse) {
		.search-field {
			min-height: var(--control-height-coarse);
		}
	}
</style>
