<script lang="ts">
import { untrack } from "svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import { oneLine } from "#lib/oneLine.ts";
import { rankItems } from "#lib/rank-items.ts";
import type { Session } from "#lib/session.svelte.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { faultNotices, textFault } from "#lib/text/fields.ts";
import { isBlank } from "#lib/text/validate.ts";
import type { AuthFlowKind, AuthGroup, LoginProvider } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
	readonly onClose: () => void;
}

const flowLabels: Readonly<Record<AuthFlowKind, string>> = {
	apiKey: "API key",
	browserCallback: "Browser",
	manualCode: "Manual code",
	deviceCode: "Device code",
	cursorDeepLink: "Cursor app",
};

const groupOrder: readonly {
	readonly id: AuthGroup;
	readonly title: string;
}[] = [
	{ id: "signedIn", title: "Signed in" },
	{ id: "providers", title: "Providers" },
	{ id: "runners", title: "Runners" },
];

let { session, open, onClose }: Props = $props();
const uid = $props.id();
let filterQuery = $state("");
let picked = $state<string | null>(null);
let pickedMode = $state<"signIn" | "apiKey" | null>(null);
let pickedSignInFlow = $state<AuthFlowKind | null>(null);
let apiKey = $state("");
let pastedCode = $state("");
let loginField = $state<HTMLInputElement>();
let formError = $state<string | null>(null);

const product = $derived(session.userAgent?.split("/")[0] || "dalgona");
const filteredProviders = $derived.by(() => {
	const query = filterQuery.trim();
	const ordered = session.loginProviders.toSorted(compareProviders);
	return rankItems(query, ordered, (provider) => [
		provider.displayName,
		provider.id,
		...(provider.aliases ?? []),
	]).map((ranked) => ranked.item);
});

function resolveGroup(provider: LoginProvider): AuthGroup {
	if (provider.group !== undefined) return provider.group;
	if (provider.signedIn) return "signedIn";
	const kind = provider.kind ?? provider.target?.kind;
	return kind === "mcp" || kind === "reporter" ? "runners" : "providers";
}

function compareProviders(a: LoginProvider, b: LoginProvider): number {
	const orderA = a.order ?? Number.MAX_SAFE_INTEGER;
	const orderB = b.order ?? Number.MAX_SAFE_INTEGER;
	if (orderA !== orderB) return orderA - orderB;
	return a.displayName.localeCompare(b.displayName);
}

const groupedSections = $derived.by(() => {
	return groupOrder
		.map((group) => ({
			...group,
			items: filteredProviders.filter(
				(provider) => resolveGroup(provider) === group.id,
			),
		}))
		.filter((section) => section.items.length > 0);
});

const chosen = $derived(
	session.loginProviders.find((provider) => provider.id === picked) ?? null,
);
const signInFlows = $derived<readonly AuthFlowKind[]>(
	chosen === null ? [] : chosen.flows.filter((flow) => flow !== "apiKey"),
);
const hasApiKey = $derived(chosen?.flows.includes("apiKey") ?? false);
const activeMode = $derived<"signIn" | "apiKey" | null>(
	chosen === null || chosen.flows.length === 0
		? null
		: pickedMode === "apiKey" && hasApiKey
			? "apiKey"
			: pickedMode === "signIn" && signInFlows.length > 0
				? "signIn"
				: chosen.flows[0] === "apiKey"
					? "apiKey"
					: "signIn",
);
const activeMethod = $derived<AuthFlowKind | null>(
	activeMode === null
		? null
		: activeMode === "apiKey"
			? "apiKey"
			: pickedSignInFlow !== null && signInFlows.includes(pickedSignInFlow)
				? pickedSignInFlow
				: (signInFlows[0] ?? null),
);
const flow = $derived(session.login);
const keyBusy = $derived(
	flow !== null && flow.method === "apiKey" && flow.pending,
);
const keyError = $derived(
	flow !== null && flow.method === "apiKey" && flow.provider === picked
		? flow.error
		: null,
);
const manualBusy = $derived(
	flow !== null && flow.method === "manualCode" && flow.pending,
);
const manualError = $derived(
	flow !== null && flow.method === "manualCode" ? flow.error : null,
);

$effect(() => {
	if (open) return;
	filterQuery = "";
	apiKey = "";
	pastedCode = "";
	formError = null;
	picked = null;
	pickedMode = null;
	pickedSignInFlow = null;
});

$effect(() => {
	if (!open) return;
	const focus = untrack(() => session.loginFocus);
	if (focus === null) return;
	session.loginFocus = null;
	picked = focus;
});

$effect(() => {
	if (flow === null || flow.method === "apiKey") return;
	queueMicrotask(() => {
		const active = document.activeElement;
		if (active === null || active === document.body) {
			document.getElementById(`${uid}-cancel`)?.focus();
		}
	});
});

function providerKindBadge(provider: LoginProvider): string | null {
	const hasInteractive = provider.flows.some((entry) => entry !== "apiKey");
	const supportsKey = provider.flows.includes("apiKey");
	if (hasInteractive && supportsKey) return "Sign in · API key";
	if (hasInteractive) return "Sign in";
	if (supportsKey) return "API key";
	return null;
}

function providerStatusText(provider: LoginProvider): string {
	const count = provider.slots?.length ?? 0;
	if (count > 1) return `${count} accounts`;
	return provider.signedIn ? "Signed in" : "Not signed in";
}

function selectProvider(id: string): void {
	if (picked !== id) {
		picked = id;
		pickedMode = null;
		pickedSignInFlow = null;
		formError = null;
	}
}

function rejectField(message: string): void {
	formError = message;
	loginField?.focus();
}

function submitKey(event: SubmitEvent): void {
	event.preventDefault();
	if (keyBusy) return;
	const provider = picked;
	if (provider === null) return;
	if (isBlank(apiKey)) {
		rejectField("Enter the API key.");
		return;
	}
	const fault = textFault(apiKey);
	if (fault !== null) {
		rejectField(faultNotices[fault]);
		return;
	}
	formError = null;
	void session.startLogin(provider, "apiKey", apiKey);
}

function submitManual(event: SubmitEvent): void {
	event.preventDefault();
	if (manualBusy) return;
	if (isBlank(pastedCode)) {
		rejectField("Paste the redirect URL or authorization code.");
		return;
	}
	const fault = textFault(pastedCode);
	if (fault !== null) {
		rejectField(faultNotices[fault]);
		return;
	}
	formError = null;
	void session.submitLoginCode(pastedCode);
}

function startSelected(provider: string, method: AuthFlowKind): void {
	pastedCode = "";
	formError = null;
	void session.startLogin(provider, method);
}

function copyCode(): void {
	const code = session.login?.userCode;
	if (code === null || code === undefined) return;
	void navigator.clipboard?.writeText(code).catch(() => undefined);
}

function close(): void {
	onClose();
}
</script>

<Panel title="Log in" {open} onClose={close}>
	{#snippet children()}
		{#if open}
			{#if flow !== null && flow.method !== "apiKey"}
				<div class="login-challenge">
					{#if flow.method === "deviceCode"}
						{#if flow.verificationUrl !== null && flow.userCode !== null}
							<p>Open <a href={flow.verificationUrl} target="_blank" rel="noopener noreferrer">{flow.verificationUrl}</a> and enter this code:</p>
							<p><code>{flow.userCode}</code> <button type="button" class="quiet" onclick={copyCode}>Copy code</button></p>
						{:else}
							<p>Starting sign-in…</p>
						{/if}
					{:else if flow.authorizationUrl !== null}
						<p><a href={flow.authorizationUrl} target="_blank" rel="noopener noreferrer">{flow.method === "cursorDeepLink" ? "Open Cursor" : "Open sign-in page"}</a></p>
						{#if flow.method === "manualCode" && flow.transactionId !== null}
							<form onsubmit={submitManual}>
								<label for="{uid}-code">Redirect URL or authorization code</label>
								<input
									id="{uid}-code"
									type="password"
									autocomplete="off"
									spellcheck="false"
									bind:value={pastedCode}
									bind:this={loginField}
									aria-invalid={formError !== null || undefined}
									readonly={manualBusy}
									aria-describedby="{uid}-error"
									oninput={() => (formError = null)}
									{@attach oneLine((message) => (formError = message))}
									{@attach clusterDeletion}
								/>
								<button type="submit" class="point" aria-disabled={manualBusy ? "true" : undefined}>Submit code</button>
							</form>
						{/if}
					{:else}
						<p>Starting sign-in…</p>
					{/if}
					<p>Waiting for sign-in…</p>
					<button type="button" class="quiet" id="{uid}-cancel" onclick={() => session.cancelLogin()}>End login</button>
				</div>
			{:else}
				<div class="login-shell">
					<div class="login-master">
						<div class="filter-field">
							<label for="{uid}-filter">Filter providers</label>
							<input
								id="{uid}-filter"
								type="search"
								bind:value={filterQuery}
								placeholder="OpenAI"
								autocomplete="off"
								spellcheck="false"
							/>
						</div>
						{#if groupedSections.length === 0}
							<p class="dim">
								{session.loginProviders.length === 0
									? "No providers available. Check your provider configuration and reopen /login."
									: `No providers match “${filterQuery}”. Clear the filter.`}
							</p>
						{:else}
							<div class="login-groups">
								{#each groupedSections as section (section.id)}
									<section class="login-group" aria-label={section.title}>
										<h3>{section.title}</h3>
										{#each section.items as provider (provider.id)}
											{@const badge = providerKindBadge(provider)}
											<label class="provider-row" class:selected={picked === provider.id}>
												<input
													type="radio"
													name="{uid}-provider"
													value={provider.id}
													checked={picked === provider.id}
													onchange={() => selectProvider(provider.id)}
												/>
												<span class="provider-main">
													<span class="provider-title">
														<span>{provider.displayName}</span>
														{#if provider.displayName !== provider.id}
															<span class="provider-id">{provider.id}</span>
														{/if}
													</span>
													<span class="provider-meta">
														<span>{providerStatusText(provider)}</span>
														{#if badge}
															<span class="tag">{badge}</span>
														{/if}
													</span>
												</span>
											</label>
										{/each}
									</section>
								{/each}
							</div>
						{/if}
					</div>

					<div class="login-detail">
						{#if chosen === null}
							<p class="dim">Select a provider or runner to manage credentials.</p>
						{:else}
							<header class="detail-head">
								<h3>{chosen.displayName}</h3>
								{#if chosen.accountLabel}
									<p class="dim">{chosen.accountLabel}</p>
								{/if}
								{#if chosen.aliases && chosen.aliases.length > 0}
									<p class="dim">Aliases: {chosen.aliases.join(", ")}</p>
								{/if}
							</header>

							{#if chosen.slots && chosen.slots.length > 0}
								<section class="slot-section" aria-label="Accounts">
									<h4>Accounts</h4>
									<ul class="slot-list">
										{#each chosen.slots as slot (`${slot.index}:${slot.id ?? slot.label}`)}
											<li class="slot-row">
												<div class="slot-info">
													<span class="slot-label">{slot.label}</span>
													<span class="slot-meta">
														{#if slot.kind}<span>{slot.kind}</span>{/if}
														{#if slot.source}<span>{slot.source}</span>{/if}
														{#if slot.status}<span>{slot.status}</span>{/if}
														{#if slot.active}<span class="tag active-tag">Active</span>{/if}
													</span>
												</div>
												<button
													type="button"
													class="quiet"
													aria-label={`Remove ${slot.label}`}
													onclick={() => void session.logoutProvider(chosen.id, slot.id || slot.label)}
												>
													Remove
												</button>
											</li>
										{/each}
									</ul>
								</section>
							{/if}

							{#if hasApiKey && signInFlows.length > 0}
								<fieldset class="method-group">
									<legend>{chosen.signedIn ? "Add account" : "Method"}</legend>
									<label>
										<input
											type="radio"
											name="{uid}-mode"
											value="apiKey"
											checked={activeMode === "apiKey"}
											onchange={() => {
												pickedMode = "apiKey";
												formError = null;
											}}
										/>
										<span>API key</span>
									</label>
									<label>
										<input
											type="radio"
											name="{uid}-mode"
											value="signIn"
											checked={activeMode === "signIn"}
											onchange={() => {
												pickedMode = "signIn";
												formError = null;
											}}
										/>
										<span>Sign in</span>
									</label>
								</fieldset>
							{/if}

							{#if activeMode === "signIn" && signInFlows.length > 1}
								<fieldset class="method-group">
									<legend>Sign-in option</legend>
									{#each signInFlows as method (method)}
										<label>
											<input
												type="radio"
												name="{uid}-method"
												value={method}
												checked={activeMethod === method}
												onchange={() => {
													pickedSignInFlow = method;
													formError = null;
												}}
											/>
											<span>{flowLabels[method]}</span>
										</label>
									{/each}
								</fieldset>
							{/if}

							{#if activeMethod === "apiKey"}
								<form class="detail-form" onsubmit={submitKey}>
									<label for="{uid}-key">API key for {chosen.displayName}</label>
									<input
										id="{uid}-key"
										type="password"
										autocomplete="off"
										spellcheck="false"
										bind:value={apiKey}
										bind:this={loginField}
										aria-invalid={formError !== null || undefined}
										readonly={keyBusy}
										aria-describedby={chosen.keyHint ? `${uid}-hint ${uid}-error` : `${uid}-error`}
										oninput={() => (formError = null)}
										{@attach oneLine((message) => (formError = message))}
										{@attach clusterDeletion}
									/>
									{#if chosen.keyHint}
										<p id="{uid}-hint" class="dim">{chosen.keyHint}</p>
									{/if}
									<div class="detail-actions">
										<button type="submit" class="point" aria-disabled={keyBusy ? "true" : undefined}>Log in</button>
									</div>
								</form>
							{:else if activeMethod !== null}
								<div class="detail-actions">
									<button type="button" class="point" onclick={() => startSelected(chosen.id, activeMethod)}>Continue</button>
								</div>
							{:else}
								<p class="dim">{chosen.unavailableReason ?? `${product} login ${chosen.id}`}</p>
							{/if}

							{#if chosen.signedIn}
								<div class="detail-actions">
									<button type="button" class="quiet" onclick={() => void session.logoutProvider(chosen.id)}>Sign out</button>
								</div>
							{/if}
						{/if}
					</div>
				</div>
			{/if}
		{/if}
		<p id="{uid}-error" class="field-error" role="alert">{open ? (formError ?? manualError ?? keyError ?? "") : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={close}>Close</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.login-shell {
		display: grid;
		gap: var(--space-4);
	}

	@media (min-width: 640px) {
		.login-shell {
			grid-template-columns: minmax(14rem, 1fr) minmax(16rem, 1.35fr);
			align-items: start;
		}
	}

	.login-master,
	.login-detail,
	.login-challenge,
	.login-groups,
	.login-group,
	.detail-form,
	.slot-section {
		display: grid;
		gap: var(--space-2);
	}

	.login-detail {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		background: var(--canvas);
	}

	.filter-field {
		display: grid;
		gap: var(--space-1);
	}

	.filter-field label {
		font-size: var(--size-caption);
		color: var(--dim);
		min-height: auto;
	}

	.login-group h3,
	.slot-section h4,
	.detail-head h3 {
		margin: 0;
		font-size: var(--size-label);
	}

	.login-group h3,
	.slot-section h4 {
		color: var(--dim);
		text-transform: uppercase;
		letter-spacing: var(--tracking-caption);
	}

	.provider-row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control-height);
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-inline-start-width: var(--selection-bar-width);
		border-radius: var(--radius-tag);
		background: var(--canvas);
	}

	.provider-row.selected {
		border-color: var(--accent-text);
		border-inline-start-color: var(--accent-text);
		background: var(--tone);
	}

	.provider-main {
		display: grid;
		gap: var(--space-1);
		flex: 1;
		min-width: 0;
	}

	.provider-title,
	.provider-meta {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.provider-title {
		font-weight: var(--weight-strong);
	}

	.provider-id,
	.provider-meta,
	.slot-meta {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.tag {
		padding: 0 var(--space-1);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.active-tag {
		border-color: var(--accent-text);
		color: var(--accent-text);
	}

	.slot-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.slot-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
	}

	.slot-info {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.slot-label {
		font-weight: var(--weight-strong);
		overflow-wrap: anywhere;
	}

	.slot-meta {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.method-group {
		display: grid;
		gap: var(--space-1);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-card);
		padding: var(--space-2) var(--space-3);
	}

	.method-group legend {
		font-size: var(--size-caption);
		font-weight: var(--weight-strong);
		color: var(--dim);
	}

	.detail-actions {
		display: flex;
		justify-content: flex-start;
		gap: var(--space-2);
	}

	label {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control-height);
	}

	.dim {
		margin: 0;
		color: var(--dim);
	}

	.field-error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.field-error:empty {
		position: absolute;
	}

	@media (pointer: coarse) {
		label {
			min-height: var(--control-height-coarse);
			min-width: var(--control-height-coarse);
		}
	}
</style>
