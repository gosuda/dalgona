<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { oneLine } from "#lib/oneLine.ts";
import type { Session } from "#lib/session.svelte.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { faultNotices, textFault } from "#lib/text/fields.ts";
import { isBlank } from "#lib/text/validate.ts";
import type { AuthFlowKind } from "#lib/types.ts";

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

let { session, open, onClose }: Props = $props();
const uid = $props.id();
let picked = $state<string | null>(null);
let pickedFlow = $state<AuthFlowKind | null>(null);
let apiKey = $state("");
let pastedCode = $state("");
let formError = $state<string | null>(null);

const product = $derived(session.userAgent?.split("/")[0] || "dalgona");
const chosen = $derived(
	session.loginProviders.find((provider) => provider.id === picked) ?? null,
);
const activeMethod = $derived<AuthFlowKind | null>(
	chosen === null || chosen.flows.length === 0
		? null
		: pickedFlow !== null && chosen.flows.includes(pickedFlow)
			? pickedFlow
			: (chosen.flows[0] ?? null),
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
	apiKey = "";
	pastedCode = "";
	formError = null;
	picked = null;
	pickedFlow = null;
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

function selectProvider(id: string): void {
	if (picked !== id) {
		picked = id;
		pickedFlow = null;
		formError = null;
	}
}

function submitKey(event: SubmitEvent): void {
	event.preventDefault();
	if (keyBusy) return;
	const provider = picked;
	if (provider === null) return;
	if (isBlank(apiKey)) {
		formError = "Enter the API key.";
		return;
	}
	const fault = textFault(apiKey);
	if (fault !== null) {
		formError = faultNotices[fault];
		return;
	}
	formError = null;
	void session.startLogin(provider, "apiKey", apiKey);
}

function submitManual(event: SubmitEvent): void {
	event.preventDefault();
	if (manualBusy) return;
	if (isBlank(pastedCode)) {
		formError = "Paste the redirect URL or authorization code.";
		return;
	}
	const fault = textFault(pastedCode);
	if (fault !== null) {
		formError = faultNotices[fault];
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
				<button type="button" class="quiet" id="{uid}-cancel" onclick={() => session.cancelLogin()}>Cancel</button>
			{:else}
				<fieldset>
					<legend>Provider</legend>
					{#each session.loginProviders as provider (provider.id)}
						<label>
							<input
								type="radio"
								name="{uid}-provider"
								value={provider.id}
								checked={picked === provider.id}
								onchange={() => selectProvider(provider.id)}
							/>
							<span>{provider.id}</span>
							<span>{provider.signedIn ? "Signed in" : "Not signed in"}</span>
						</label>
					{/each}
				</fieldset>
				{#if chosen !== null}
					{#if chosen.flows.length > 1}
						<fieldset>
							<legend>Method</legend>
							{#each chosen.flows as method (method)}
								<label>
									<input
										type="radio"
										name="{uid}-method"
										value={method}
										checked={activeMethod === method}
										onchange={() => {
											pickedFlow = method;
											formError = null;
										}}
									/>
									<span>{flowLabels[method]}</span>
								</label>
							{/each}
						</fieldset>
					{/if}
					{#if activeMethod === "apiKey"}
						<form onsubmit={submitKey}>
							<label for="{uid}-key">API key for {chosen.id}</label>
							<input
								id="{uid}-key"
								type="password"
								autocomplete="off"
								spellcheck="false"
								bind:value={apiKey}
								readonly={keyBusy}
								aria-describedby="{uid}-error"
								oninput={() => (formError = null)}
								{@attach oneLine((message) => (formError = message))}
								{@attach clusterDeletion}
							/>
							<button type="submit" class="point" aria-disabled={keyBusy ? "true" : undefined}>Log in</button>
						</form>
					{:else if activeMethod !== null}
						<button type="button" class="point" onclick={() => startSelected(chosen.id, activeMethod)}>Continue</button>
					{:else}
						<p>{chosen.unavailableReason ?? `${product} login ${chosen.id}`}</p>
					{/if}
					{#if chosen.signedIn}
						<button type="button" class="quiet" onclick={() => void session.logoutProvider(chosen.id)}>Sign out</button>
					{/if}
				{/if}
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
	label {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control-height);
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
