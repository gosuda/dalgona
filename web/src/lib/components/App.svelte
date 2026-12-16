<script lang="ts">
import { tick } from "svelte";
import { MediaQuery } from "svelte/reactivity";
import { contextFraction } from "#lib/band.ts";
import ApprovalCard from "#lib/components/ApprovalCard.svelte";
import ChangedFilesDrawer from "#lib/components/ChangedFilesDrawer.svelte";
import CommandPalette from "#lib/components/CommandPalette.svelte";
import Composer from "#lib/components/Composer.svelte";
import NoticeStack from "#lib/components/NoticeStack.svelte";
import KeyListPanel from "#lib/components/panels/KeyListPanel.svelte";
import LoginPanel from "#lib/components/panels/LoginPanel.svelte";
import ModelPanel from "#lib/components/panels/ModelPanel.svelte";
import SandboxPanel from "#lib/components/panels/SandboxPanel.svelte";
import SettingsPanel from "#lib/components/panels/SettingsPanel.svelte";
import ThreadPanels from "#lib/components/panels/ThreadPanels.svelte";
import QuestionCard from "#lib/components/QuestionCard.svelte";
import QuestionTime from "#lib/components/QuestionTime.svelte";
import StateTag from "#lib/components/StateTag.svelte";
import StatusBand from "#lib/components/StatusBand.svelte";
import SubagentDock from "#lib/components/SubagentDock.svelte";
import ThreadList from "#lib/components/ThreadList.svelte";
import Transcript from "#lib/components/Transcript.svelte";
import { messageOrTranscript } from "#lib/focus.ts";
import { threadHue } from "#lib/hue.ts";
import { isImeKey } from "#lib/ime.ts";
import { type StateKey, stateKey, threadTitle } from "#lib/labels.ts";
import { stateWords } from "#lib/language.generated.ts";
import type { PaletteAction } from "#lib/palette.ts";
import { isQuestionRequest } from "#lib/question.ts";
import {
	computeVisualViewportMetrics,
	deriveCandyStatus,
	requestsElsewhere,
} from "#lib/reducer.ts";
import type { Session } from "#lib/session.svelte.ts";
import { effectiveWaitingThreadIds } from "#lib/sidebar.ts";
import { resolveParentThread } from "#lib/subagent-dock.ts";
import type { TurnStatus } from "#lib/types.ts";

interface Props {
	session: Session;
}

let { session }: Props = $props();
const narrowViewport = new MediaQuery("(max-width: 52rem)");
const stackedHeader = new MediaQuery("(max-width: 28rem)");
const shortViewport = new MediaQuery(
	"(max-width: 52rem) and (max-height: 28rem)",
);
let sidebarOpen = $state(true);
let drawerOpen = $state(false);
let paletteOpen = $state(false);
let filesDrawerOpen = $state(false);
let sidebarTrigger = $state<HTMLButtonElement>();
let filesTrigger = $state<HTMLButtonElement>();
let transcriptView = $state<{ openSearch: () => void }>();
let headerHeight = $state(0);
let dockHeight = $state(0);
let vvh = $state("100dvh");
let vvOffset = $state("0px");
let announcement = $state("");
const changedFiles = $derived(session.changedFiles);

$effect(() => {
	const root = document.documentElement;
	root.style.setProperty("--thread-header-height", `${headerHeight}px`);
	return () => {
		root.style.removeProperty("--thread-header-height");
	};
});

$effect(() => {
	const syncViewport = (): void => {
		const metrics = computeVisualViewportMetrics(
			window.innerHeight,
			window.visualViewport,
		);
		if (metrics.height !== vvh) vvh = metrics.height;
		if (metrics.bottomOffset !== vvOffset) vvOffset = metrics.bottomOffset;
	};
	syncViewport();
	const vv = window.visualViewport;
	vv?.addEventListener("resize", syncViewport);
	vv?.addEventListener("scroll", syncViewport);
	window.addEventListener("resize", syncViewport);
	return () => {
		vv?.removeEventListener("resize", syncViewport);
		vv?.removeEventListener("scroll", syncViewport);
		window.removeEventListener("resize", syncViewport);
	};
});

$effect(() => {
	if (session.activeThreadId === null) {
		filesDrawerOpen = false;
	}
});
const waitingAttention = $derived(
	effectiveWaitingThreadIds(
		session.threads,
		session.requests,
		session.knownChildren,
	),
);
const waitingThreadIds = $derived(waitingAttention.waiting);
const bubbledWaitingIds = $derived(waitingAttention.bubbled);
const activeThread = $derived(
	session.threads.find((thread) => thread.id === session.activeThreadId),
);
const parentThread = $derived(
	resolveParentThread(
		session.activeThreadId,
		session.knownChildren,
		session.threads,
	),
);
const openHue = $derived(
	session.activeThreadId === null
		? undefined
		: threadHue(session.activeThreadId),
);
const openThreadFlags = $derived(activeThread?.activeFlags ?? []);
const folder = $derived(
	(activeThread?.cwd ?? "").split(/[\\/]/).findLast((part) => part !== "") ??
		"",
);
const usage = $derived(
	session.activeThreadId === null
		? null
		: (session.usage[session.activeThreadId] ?? null),
);
const contextPct = $derived.by(() => {
	if (usage === null) return null;
	const fraction = contextFraction(usage);
	return fraction === null ? null : Math.round(fraction * 100);
});
const candy = $derived(
	session.connection === "disconnected"
		? { state: "intact" as const, label: stateWords.disconnected }
		: deriveCandyStatus(session.transcript, contextPct),
);

const turnStates: Record<TurnStatus, StateKey> = {
	inProgress: "inProgress",
	completed: "completed",
	interrupted: "interrupted",
	failed: "failed",
};
const headerState: StateKey = $derived(
	session.connection === "disconnected"
		? "disconnected"
		: session.transcript.turnStatus === null
			? "idle"
			: session.transcript.turnStatus === "inProgress"
				? (stateKey("active", openThreadFlags) ?? "inProgress")
				: turnStates[session.transcript.turnStatus],
);
const titleText = $derived(
	`dalgona · ${session.activeTitle} · ${stateWords[headerState]}`,
);
const elsewhere = $derived(
	new Set(
		requestsElsewhere(
			session.requests,
			session.activeThreadId,
			session.transcript.childThreadIds,
		),
	),
);
let composing = $state(false);
const openRequests = $derived(
	session.requests.filter((request) => !elsewhere.has(request)),
);
const shownPosition = $derived(
	session.currentRequest === null
		? 0
		: openRequests.indexOf(session.currentRequest) + 1,
);
const subagentTitle = $derived.by(() => {
	const request = session.currentRequest;
	if (request === null || request.threadId === session.activeThreadId) {
		return null;
	}
	const thread = session.threads.find((entry) => entry.id === request.threadId);
	return thread === undefined ? request.threadId : threadTitle(thread);
});

function isTyping(target: EventTarget | null): boolean {
	return (
		target instanceof HTMLElement &&
		target.matches("input, textarea, select, [contenteditable]")
	);
}

$effect(() => {
	if (!narrowViewport.current && drawerOpen) closeDrawer();
});

function toggleSidebar(): void {
	if (!narrowViewport.current) {
		sidebarOpen = !sidebarOpen;
		return;
	}
	if (drawerOpen) closeDrawer();
	else drawerOpen = true;
}

function closeDrawer(): void {
	drawerOpen = false;
	void tick().then(() => sidebarTrigger?.focus());
}

function leaveDrawer(): void {
	if (!drawerOpen) return;
	drawerOpen = false;
	void tick().then(() => messageOrTranscript()?.focus({ preventScroll: true }));
}

function toggleFilesDrawer(): void {
	if (session.activeThreadId === null) {
		filesDrawerOpen = false;
		return;
	}
	filesDrawerOpen = !filesDrawerOpen;
}

function closeFilesDrawer(restoreFocus = false): void {
	filesDrawerOpen = false;
	if (!restoreFocus) return;
	void tick().then(() => {
		if (filesTrigger?.isConnected && !filesTrigger.disabled) {
			filesTrigger.focus();
			return;
		}
		const fallback = messageOrTranscript();
		fallback?.focus({ preventScroll: fallback.id === "transcript" });
	});
}

function selectSidebarThread(threadId: string): void {
	leaveDrawer();
	void session.selectThread(threadId);
}

function startSidebarThread(): void {
	leaveDrawer();
	void session.createThread();
}

let closed = $state(false);
let reconnectButton = $state<HTMLButtonElement>();
let exitPrefix = "";

function exit(): void {
	if (closed) return;
	closed = true;
	paletteOpen = false;
	drawerOpen = false;
	filesDrawerOpen = false;
	session.closePanel();
	session.exit();
	window.close();
	void tick().then(() => reconnectButton?.focus());
}

function reconnect(): void {
	closed = false;
	void session.connect();
	void tick().then(() =>
		document.querySelector<HTMLElement>("#prompt, #local-command")?.focus(),
	);
}

function exitCommand(event: KeyboardEvent): void {
	const target = event.target;
	const prefix = exitPrefix;
	exitPrefix = "";
	if (
		closed ||
		isImeKey(event) ||
		event.metaKey ||
		((event.ctrlKey || event.altKey) && !event.getModifierState("AltGraph"))
	)
		return;
	const field =
		target instanceof HTMLTextAreaElement ||
		(target instanceof HTMLInputElement &&
			(target.selectionStart !== null ||
				target.type === "email" ||
				target.type === "number"));
	if (field || (target instanceof HTMLElement && target.isContentEditable))
		return;
	if (event.key === "Enter" && !event.shiftKey && prefix === "/exit") {
		event.preventDefault();
		event.stopImmediatePropagation();
		exit();
		return;
	}
	const next = prefix + event.key;
	if ("/exit".startsWith(next)) {
		exitPrefix = next;
		event.preventDefault();
		event.stopImmediatePropagation();
	}
}

function runPaletteAction(action: PaletteAction): void {
	switch (action.kind) {
		case "panel":
			session.openPanel(action.panel);
			return;
		case "exit":
			exit();
			return;
		case "toggleSidebar":
			toggleSidebar();
			return;
		case "searchTranscript":
			transcriptView?.openSearch();
			return;
		case "toggleFilesDrawer":
			toggleFilesDrawer();
			return;
	}
}

function onWindowKeydown(event: KeyboardEvent): void {
	if (closed || event.defaultPrevented || isImeKey(event)) return;
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key === ","
	) {
		event.preventDefault();
		if (session.panel === "settings") {
			session.closePanel();
			return;
		}
		paletteOpen = false;
		session.openPanel("settings");
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key.toLowerCase() === "k"
	) {
		event.preventDefault();
		if (paletteOpen) {
			paletteOpen = false;
			return;
		}
		if (session.panel !== null) session.closePanel();
		paletteOpen = true;
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		event.shiftKey &&
		event.key.toLowerCase() === "d" &&
		session.activeThreadId !== null
	) {
		event.preventDefault();
		toggleFilesDrawer();
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key.toLowerCase() === "b"
	) {
		event.preventDefault();
		toggleSidebar();
		return;
	}
	if (
		event.key === "Escape" &&
		drawerOpen &&
		session.panel === null &&
		!paletteOpen
	) {
		event.preventDefault();
		closeDrawer();
		return;
	}
	if (event.key !== "?") return;
	if (event.ctrlKey || event.metaKey || event.altKey) return;
	if (session.panel !== null || paletteOpen || isTyping(document.activeElement))
		return;
	session.openPanel("keys");
}
</script>

<svelte:head>
	<title>{titleText}</title>
</svelte:head>
<svelte:window onkeydowncapture={exitCommand} onkeydown={onWindowKeydown} oncompositionstart={() => (composing = true)} oncompositionend={() => (composing = false)} />
{#if closed}
	<main>
		<h1>Client closed</h1>
		<p>You can close this tab or reconnect to resume.</p>
		<button bind:this={reconnectButton} type="button" onclick={reconnect}>Reconnect</button>
	</main>
{:else}

<a inert={drawerOpen} class="skip-link" href="#transcript">Skip to transcript</a>

<div
	class="shell"
	data-hue={openHue}
	class:sidebar-collapsed={!sidebarOpen}
	class:drawer-open={drawerOpen}
	style:--dock-height="{dockHeight}px"
	style:--vvh={vvh}
	style:--vv-offset={vvOffset}
>
	{#if drawerOpen}
		<div
			class="drawer-scrim"
			aria-hidden="true"
			onpointerdown={closeDrawer}
		></div>
	{/if}
	<ThreadList
		threads={session.threads}
		activeId={session.activeThreadId}
		loading={session.loadingThreads}
		hasMore={session.nextThreadCursor !== null}
		connected={session.connection === "connected"}
		disabled={session.connection !== "connected"}
		starting={session.startingThread}
		waitingThreadIds={waitingThreadIds}
		bubbledWaitingIds={bubbledWaitingIds}
		completedThreadIds={session.completedThreadIds}
		onNew={startSidebarThread}
		onSelect={selectSidebarThread}
		onLoadMore={() => void session.loadMoreThreads()}
		onCloseDrawer={closeDrawer}
		{drawerOpen}
	/>

	<main id="main-content" class="workspace" inert={drawerOpen}>
		<header class="thread-head frosted-chrome" bind:offsetHeight={headerHeight}>
			{#snippet heading()}
				<div class="thread-title">
					<h2 title={session.activeTitle}>{session.activeTitle}</h2>
					<StateTag
						state={headerState}
						startedAtMs={session.transcript.turnStartedAtMs}
						retryRemainingMs={session.retryRemainingMs}
						tick={session.transcriptRevision}
						point={session.running && session.currentRequest === null && session.panel === null && !paletteOpen}
					/>
				</div>
			{/snippet}
			{#if stackedHeader.current}{@render heading()}{/if}
			<button
				bind:this={sidebarTrigger}
				type="button"
				class="quiet sidebar-toggle"
				aria-controls="sidebar-nav"
				aria-expanded={narrowViewport.current
					? drawerOpen
						? "true"
						: "false"
					: sidebarOpen
						? "true"
						: "false"}
				onclick={toggleSidebar}
			>
				{narrowViewport.current ? "Threads" : sidebarOpen ? "Hide sidebar" : "Show sidebar"}
			</button>
			{#if !stackedHeader.current}{@render heading()}{/if}
			{#snippet actions()}
				<button
					type="button"
					class="quiet palette-trigger"
					aria-haspopup="dialog"
					title="Command palette (Ctrl+K)"
					onclick={() => {
						if (session.panel !== null) session.closePanel();
						paletteOpen = true;
					}}
				>Commands</button>
				<button
					type="button"
					class="quiet settings-trigger"
					aria-haspopup="dialog"
					title="Settings (Ctrl+,)"
					onclick={() => {
						paletteOpen = false;
						session.openPanel("settings");
					}}
				>Settings</button>
				{#if session.activeThreadId !== null && (changedFiles.length > 0 || filesDrawerOpen)}
					<button
						bind:this={filesTrigger}
						type="button"
						class="quiet files-trigger"
						aria-expanded={filesDrawerOpen ? "true" : "false"}
						title="Changed files (Ctrl+Shift+D)"
						onclick={toggleFilesDrawer}
					>Files · {changedFiles.length}</button>
				{/if}
			{/snippet}
			{#snippet band()}
				<StatusBand
					threadTitle={session.activeTitle}
					status={session.status}
					effortPick={session.effortPick}
					models={session.models}
					selectedModel={session.selectedModel}
					modelDisabled={session.connection !== "connected"}
					usage={usage}
					statusHide={session.statusHide}
					folder={folder}
					queued={session.queuedFollowups.length}
					{candy}
					onOpenModel={() => session.openPanel("model")}
				/>
			{/snippet}
			{#if narrowViewport.current}
				<button class="quiet" type="button" popovertarget="thread-actions">More</button>
				<div id="thread-actions" popover="auto">
					{@render actions()}
					{#if shortViewport.current}
						{@render band()}
					{/if}
				</div>
			{:else}
				{@render actions()}
			{/if}
			{#if !shortViewport.current}
				{@render band()}
			{/if}
		</header>

		{#if parentThread !== null}
			<nav class="parent-bar" aria-label="Parent thread">
				<button
					type="button"
					class="quiet parent-back"
					onclick={() => void session.selectThread(parentThread.id)}
				>
					<span aria-hidden="true">←</span>
					<span class="parent-back-label">Back to {parentThread.title}</span>
				</button>
			</nav>
		{/if}

		<div class="workspace-body" class:files-open={filesDrawerOpen}>
			<Transcript
				bind:this={transcriptView}
				onQuote={(text) => session.insertIntoComposer(text)}
				threadId={session.activeThreadId}
				items={session.transcript.items}
				turnStatus={session.transcript.turnStatus}
				error={session.transcript.error}
				plan={session.transcript.plan}
				turnReview={session.transcript.turnReview}
				connected={session.connection === "connected"}
				childThreadIds={session.transcript.childThreadIds}
				threads={session.threads}
				userAgent={session.userAgent}
				starting={session.startingThread}
				onOpenThread={(threadId) => void session.selectThread(threadId)}
				onStart={() => void session.createThread()}
				loading={session.loadingTranscript}
				awaitingApproval={session.awaitingApproval}
				questionFacts={session.questionFacts}
				verbosity={session.verbosity}
				readOutput={(itemId, offset) => session.readItemOutput(itemId, offset)}
				onFork={(turnId) => session.openPanel("fork", turnId)}
				onRewind={(turnId) => session.openPanel("rewind", turnId)}
				retryRemainingMs={session.retryRemainingMs}
				reviewNote={session.reviewNote}
				onAnnounce={(text) => (announcement = text)}
				panelOpen={session.panel !== null || paletteOpen}
				onInspectFlow={(symbol, path) => session.openFlow(symbol, path)}
			/>
			<ChangedFilesDrawer
				open={filesDrawerOpen}
				threadId={session.activeThreadId}
				files={changedFiles}
				onClose={() => closeFilesDrawer(true)}
				onInspectFlow={(symbol, path) => session.openFlow(symbol, path)}
			/>
		</div>

		<div class="dock" class:deciding={session.currentRequest !== null} bind:clientHeight={dockHeight}>
			<NoticeStack
				notices={session.notices}
				waiting={session.waitingElsewhere}
				onDismiss={(id) => session.dismiss(id)}
				onOpenWaiting={(threadId) => void session.selectThread(threadId)}
				announcement={announcement}
			/>

			{#each openRequests as pending (pending.id)}
				{#if pending !== session.currentRequest && isQuestionRequest(pending) && pending.expiresAt !== undefined}
					<div class="queued-question">Question waiting · <QuestionTime request={pending} /></div>
				{/if}
			{/each}
			{#if session.currentRequest !== null && isQuestionRequest(session.currentRequest)}
				<QuestionCard
					request={session.currentRequest}
					draft={session.questionDrafts.get(session.currentRequest.id)}
					holdFocus={composing || session.panel !== null || paletteOpen || drawerOpen}
					position={shownPosition}
					total={openRequests.length}
					subagent={subagentTitle}
					submission={session.questionSubmissions.get(session.currentRequest.id) ?? null}
					onSubmit={(request, selections) => session.answerQuestion(request, selections)}
					onDismiss={(request) => session.cancelQuestion(request)}
					onAnnounce={(text) => (announcement = text)}
				/>
			{:else if session.currentRequest !== null && !isQuestionRequest(session.currentRequest)}
				<ApprovalCard
					request={session.currentRequest}
					changes={session.approvalChanges}
					position={shownPosition}
					total={openRequests.length}
					subagent={subagentTitle}
					onDecision={(request, decision) => session.respondApproval(request, decision)}
				/>
			{/if}

			{#if session.activeThreadId !== null}
				<SubagentDock
					childIds={session.transcript.childThreadIds}
					threads={session.threads}
					waitingThreadIds={waitingThreadIds}
					topology={session.topology}
					onOpenTopology={() => session.openPanel("agents")}
					onOpenThread={(threadId) => void session.selectThread(threadId)}
				/>
			{/if}

			<Composer
				effortPick={session.effortPick}
				threadOpen={session.activeThreadId !== null}
				deciding={session.currentRequest !== null}
				panelOpen={session.panel !== null || paletteOpen}
				disabled={session.connection !== "connected" || session.activeThreadId === null || session.loadingTranscript}
				running={session.running}
				followups={session.queuedFollowups}
				history={session.history}
				onEditFollowup={(index) => session.editFollowup(index)}
				onRemoveFollowup={(index) => session.removeFollowup(index)}
				onSteerFollowup={(index) => void session.steerFollowup(index)}
				onMatch={(text) => session.matchKeywords(text)}
				fileSearchRoot={session.fileSearchRoot}
				onFileSearch={(query) => session.searchFiles(query)}
				onSymbolSearch={(query) => session.searchSymbols(query).catch(() => [])}
				onSend={(text, attachments) => void session.sendMessage(text, attachments)}
				onSteer={(text, attachments) => void session.steerMessage(text, attachments)}
				onFollowup={(text) => session.queueFollowup(text)}
				onInterrupt={() => void session.interruptTurn()}
				retrying={session.retryRemainingMs !== null}
				acceptsImages={session.modelAcceptsImages}
				onOpenPanel={(kind) => session.openPanel(kind)}
				onBusyCommand={(name) => session.refuseCommandWhileRunning(name)}
				onExit={exit}
				onRunRecipe={(target, prompt) => session.runRecipe(target, prompt)}
				cwd={activeThread?.cwd ?? ""}
				onShell={(command) => session.runShell(command)}
				onLocalShell={(command) => session.runLocalShell(command)}
				onCycleMode={() => void session.cycleComposerMode()}
				draftKey={session.activeThreadId}
				insertion={session.composerInsertion}
				onMentionRoles={() => session.listPresets()}
				status={session.status}
				models={session.models}
				selectedModel={session.selectedModel}
				connected={session.connection === "connected"}
				onPickEffort={(effort) =>
					void session.saveModel(session.selectedModel || session.status.model, effort)
				}
				onPickApproval={(value) =>
					void session.saveSettings([{ keyPath: "approval", value }])
				}
				onPickSandbox={(value) => session.setThreadSandboxMode(value)}
				requestedSandboxMode={session.requestedSandboxMode}
				sandboxCapabilities={session.sandboxCapabilities}
			/>
		</div>
	</main>

	<CommandPalette
		open={paletteOpen}
		connected={session.connection === "connected"}
		activeThreadId={session.activeThreadId}
		running={session.running}
		threads={session.threads}
		waitingThreadIds={waitingThreadIds}
		completedThreadIds={session.completedThreadIds}
		onClose={() => (paletteOpen = false)}
		onAction={runPaletteAction}
		onSelectThread={selectSidebarThread}
	/>
	<KeyListPanel open={session.panel === "keys"} onClose={() => session.closePanel()} />
	<LoginPanel {session} open={session.panel === "login"} onClose={() => session.closePanel()} />
	<ModelPanel {session} open={session.panel === "model"} onClose={() => session.closePanel()} />
	<SandboxPanel {session} open={session.panel === "sandbox"} onClose={() => session.closePanel()} />
	<SettingsPanel
		{session}
		open={session.panel === "settings"}
		onClose={() => session.closePanel()}
	/>
	<ThreadPanels {session} />
</div>

{/if}
<style>
	.shell {
		display: grid;
		grid-template-columns: minmax(16rem, 19rem) minmax(0, 1fr);
		height: var(--vvh, 100dvh);
		min-height: 0;
		overflow-x: clip;
	}

	.shell.sidebar-collapsed {
		grid-template-columns: minmax(0, 1fr);
	}

	.shell.sidebar-collapsed :global(.sidebar) {
		display: none;
	}

	.drawer-scrim {
		display: none;
	}

	.sidebar-toggle,
	.palette-trigger,
	.settings-trigger,
	.files-trigger {
		flex: none;
	}

	.workspace {
		display: flex;
		min-width: 0;
		min-height: 0;
		flex-direction: column;
		outline: none;
	}

	.workspace-body {
		display: grid;
		flex: 1 1 0;
		min-width: 0;
		min-height: 0;
		grid-template-columns: minmax(0, 1fr);
	}

	.workspace-body.files-open {
		grid-template-columns: minmax(0, 1fr) minmax(20rem, 32rem);
	}

	@media (max-width: 70rem) {
		.workspace-body.files-open {
			grid-template-columns: minmax(0, 1fr);
		}
	}

	.thread-head {
		position: sticky;
		inset-block-start: 0;
		z-index: 4;
		display: flex;
		flex: none;
		min-width: 0;
		max-width: 100%;
		align-items: center;
		flex-wrap: nowrap;
		gap: var(--space-3);
		border-block-end: var(--border-width) solid var(--line);
		padding: calc(var(--space-2) + env(safe-area-inset-top, 0px))
			calc(var(--space-5) + env(safe-area-inset-right, 0px))
			var(--space-2)
			calc(var(--space-5) + env(safe-area-inset-left, 0px));
	}

	.thread-title {
		display: flex;
		flex: 1 1 auto;
		min-width: 0;
		flex-direction: row;
		align-items: center;
		gap: var(--space-2);
	}

	.thread-title h2 {
		display: -webkit-box;
		max-width: 48rem;
		min-width: 0;
		margin: 0;
		overflow: hidden;
		overflow-wrap: anywhere;
		-webkit-box-orient: vertical;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		font-size: var(--size-heading);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-title);
		line-height: var(--leading-card-title);
		text-wrap-style: stable;
	}

	.parent-bar {
		display: flex;
		flex: none;
		align-items: center;
		min-width: 0;
		min-height: var(--control-height);
		border-block-end: var(--border-width) solid var(--line);
		background: var(--surface);
		padding: 0 calc(var(--space-5) + env(safe-area-inset-right, 0px)) 0
			calc(var(--space-5) + env(safe-area-inset-left, 0px));
	}

	.parent-back {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		min-width: var(--control-height);
		max-width: 100%;
		min-height: var(--control-height);
		padding: 0 var(--space-2);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.parent-back:dir(rtl) > [aria-hidden="true"] {
		scale: -1 1;
	}

	.parent-back-label {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	@media (pointer: coarse) {
		.parent-bar {
			min-height: var(--control-height-coarse);
		}

		.parent-back {
			min-width: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}
	}

	.dock {
		display: flex;
		max-height: var(--vvh, 100dvh);
		min-width: 0;
		flex-direction: column;
		padding-left: env(safe-area-inset-left, 0px);
		padding-right: env(safe-area-inset-right, 0px);
		padding-block-end: env(safe-area-inset-bottom, 0px);
	}

	.queued-question {
		margin: var(--space-1) var(--space-4) 0;
		font-size: var(--size-small);
		color: var(--dim);
	}

	.dock.deciding {
		flex: 0 1 auto;
		max-height: calc(var(--vvh, 100dvh) - 6rem);
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.dock :global(.request-card) {
		width: min(calc(100% - 2 * var(--space-6)), calc(56rem - 2 * var(--space-6)));
		margin-inline: auto;
	}

	:global(form.model fieldset) {
		min-inline-size: 0;
		overflow-wrap: anywhere;
	}

	@media (max-width: 40rem) {
		.dock :global(.request-card) {
			width: calc(100% - 2 * var(--space-4));
		}
	}

	@media (max-width: 52rem) {
		:global(html) {
			scroll-padding-block-start: var(--thread-header-height, 0px);
		}

		.shell {
			grid-template-columns: minmax(0, 1fr);
			grid-template-rows: minmax(0, 1fr);
			height: auto;
			min-height: var(--vvh, 100dvh);
			padding-block-end: calc(var(--dock-height) + var(--vv-offset, 0px));
			overflow-x: clip;
		}

		.workspace-body {
			flex: 1 1 auto;
		}

		.shell.sidebar-collapsed :global(.sidebar) {
			display: flex;
		}

		.shell :global(.sidebar) {
			position: fixed;
			inset-block: 0;
			inset-inline-start: 0;
			z-index: 20;
			width: min(20rem, calc(100% - var(--space-8)));
			max-width: 100%;
			height: var(--vvh, 100dvh);
			transform: translateX(-100%);
			visibility: hidden;
			pointer-events: none;
		}

		:global(html[dir="rtl"]) .shell:not(.drawer-open) :global(.sidebar) {
			transform: translateX(100%);
		}

		.shell.drawer-open :global(.sidebar) {
			transform: translateX(0);
			visibility: visible;
			pointer-events: auto;
		}

		.drawer-scrim {
			display: block;
			position: fixed;
			inset: 0;
			z-index: 19;
			background: color-mix(
				in srgb,
				var(--canvas) calc(var(--scrim-opacity) * 100%),
				transparent
			);
		}

		@media (prefers-reduced-motion: no-preference) {
			.shell :global(.sidebar) {
				transition-property: transform, visibility;
				transition-duration: var(--motion-quick);
				transition-timing-function: var(--ease-out-curve);
			}

			.shell.drawer-open :global(.sidebar) {
				transition-duration: var(--motion-enter);
			}
		}

		@media (prefers-reduced-motion: reduce) {
			.shell :global(.sidebar) {
				transform: none;
				opacity: 0;
				transition-property: opacity, visibility;
				transition-duration: var(--motion-fade);
				transition-timing-function: var(--ease);
			}

			.shell.drawer-open :global(.sidebar) {
				opacity: 1;
			}
		}

		@media (prefers-reduced-transparency: reduce),
			(prefers-contrast: more),
			(forced-colors: active) {
			.drawer-scrim {
				background: var(--canvas);
			}
		}

		.dock {
			position: fixed;
			inset-inline: 0;
			inset-block-end: var(--vv-offset, 0px);
			z-index: 4;
			max-height: calc(var(--vvh, 100dvh) - 6rem);
			overflow-y: auto;
			background-color: color-mix(
				in srgb,
				var(--surface) calc(var(--chrome-opacity) * 100%),
				transparent
			);
			-webkit-backdrop-filter: blur(var(--chrome-blur));
			backdrop-filter: blur(var(--chrome-blur));
			border-block-start: var(--border-width) solid var(--line);
		}

		.dock.deciding {
			max-height: var(--vvh, 100dvh);
		}
	}

	@media (prefers-reduced-transparency: reduce),
		(prefers-contrast: more),
		(forced-colors: active) {
		.thread-head,
		.dock {
			background-color: var(--surface);
			-webkit-backdrop-filter: none;
			backdrop-filter: none;
		}
	}

	#thread-actions {
		margin: 0;
		inset: auto;
		inset-block-start: calc(env(safe-area-inset-top, 0px) + var(--control-height-coarse));
		inset-inline-end: var(--space-2);
		max-width: calc(100% - var(--space-4));
		max-height: 75dvh;
		padding: var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: inherit;
	}

	#thread-actions:popover-open {
		display: grid;
		gap: var(--space-1);
	}

	@media (max-width: 52rem) {
		.thread-head {
			gap: 0 var(--space-1);
			padding: env(safe-area-inset-top, 0px)
				calc(var(--space-2) + env(safe-area-inset-right, 0px))
				0 calc(var(--space-2) + env(safe-area-inset-left, 0px));
		}

		.thread-title {
			flex: 1 1 0;
		}
	}

	@media (max-width: 40rem) {
		.thread-head {
			flex-wrap: wrap;
		}
	}

	@media (max-width: 28rem) {
		.thread-title {
			flex-basis: 100%;
		}

		.sidebar-toggle {
			margin-inline-end: auto;
		}
	}
</style>
