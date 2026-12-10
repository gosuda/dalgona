<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import type { Session } from "#lib/session.svelte.ts";
import type { McpConfigInventory, McpServerRuntime } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let runtimes = $state<readonly McpServerRuntime[]>([]);
let inventory = $state<McpConfigInventory | null>(null);
let loading = $state(false);
let busy = $state(false);
let error = $state("");

function message(failure: unknown): string {
	return failure instanceof Error ? failure.message : String(failure);
}

async function refresh(): Promise<void> {
	loading = true;
	error = "";
	try {
		const [statusResult, configResult] = await Promise.all([
			session.listMcpStatus(),
			session.readMcpConfig().catch(() => null),
		]);
		runtimes = statusResult.data;
		inventory = configResult;
	} catch (failure) {
		runtimes = [];
		inventory = null;
		error = message(failure);
	} finally {
		loading = false;
	}
}

$effect(() => {
	if (!open) return;
	let cancelled = false;
	loading = true;
	error = "";
	Promise.all([
		session.listMcpStatus(),
		session.readMcpConfig().catch(() => null),
	])
		.then(([statusResult, configResult]) => {
			if (cancelled) return;
			runtimes = statusResult.data;
			inventory = configResult;
		})
		.catch((failure: unknown) => {
			if (cancelled) return;
			runtimes = [];
			inventory = null;
			error = message(failure);
		})
		.finally(() => {
			if (!cancelled) loading = false;
		});
	return () => {
		cancelled = true;
	};
});

async function reconnectAll(): Promise<void> {
	if (busy) return;
	busy = true;
	error = "";
	try {
		await session.reloadMcpServers();
		session.notify("info", "MCP servers reconnected");
		await refresh();
	} catch (failure) {
		error = message(failure);
	} finally {
		busy = false;
	}
}

async function removeServer(name: string): Promise<void> {
	if (busy || inventory === null) return;
	busy = true;
	error = "";
	try {
		await session.writeMcpConfig(inventory.version, [
			{ name, action: "remove" },
		]);
		session.notify("info", `Removed MCP server ${name}`);
		await refresh();
	} catch (failure) {
		error = message(failure);
	} finally {
		busy = false;
	}
}

const mergedNames = $derived.by(() => {
	const names = new Set<string>();
	for (const runtime of runtimes) names.add(runtime.name);
	for (const entry of inventory?.servers ?? []) names.add(entry.name);
	return [...names].sort((a, b) => a.localeCompare(b));
});
</script>

<Panel title="MCP servers" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if loading && mergedNames.length === 0}
			<p class="dim">Loading MCP servers…</p>
		{:else if mergedNames.length === 0 && error === ""}
			<p class="dim">No MCP servers configured for this workspace.</p>
		{:else if mergedNames.length > 0}
			<ul class="mcp-list">
				{#each mergedNames as name (name)}
					{@const runtime = runtimes.find((entry) => entry.name === name)}
					{@const cfg = inventory?.servers.find((entry) => entry.name === name)}
					<li class="mcp-card">
						<div class="mcp-head">
							<span class="mcp-name">{name}</span>
							<span class="mcp-badges">
								{#if runtime}
									<span class="tag">{runtime.runtimeStatus}</span>
									<span class="tag">{runtime.tools.length} tools</span>
								{/if}
								{#if cfg?.source || runtime?.source}
									<span class="tag">{cfg?.source || runtime?.source}</span>
								{/if}
							</span>
						</div>
						{#if cfg?.target}
							<p class="mcp-target"><code>{cfg.kind}: {cfg.target}</code></p>
						{/if}
						{#if runtime?.toolsError}
							<p class="mcp-err">{runtime.toolsError}</p>
						{/if}
						{#if cfg?.editable}
							<div class="mcp-actions">
								<button
									type="button"
									class="quiet danger"
									aria-disabled={busy ? "true" : undefined}
									onclick={() => void removeServer(name)}
								>
									Remove
								</button>
							</div>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
		<p class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		<button
			type="button"
			class="quiet"
			aria-disabled={busy || loading ? "true" : undefined}
			onclick={() => void reconnectAll()}
		>
			{busy ? "Reconnecting…" : "Reconnect servers"}
		</button>
		<button type="button" class="point" onclick={() => session.closePanel()}>
			Done
		</button>
	{/snippet}
</Panel>

<style>
	.mcp-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.mcp-card {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-2);
	}

	.mcp-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.mcp-name {
		font-weight: var(--weight-strong);
	}

	.mcp-badges {
		display: inline-flex;
		flex-wrap: wrap;
		gap: var(--space-1);
	}

	.tag {
		padding: 0 var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.mcp-target {
		margin: 0;
		font-size: var(--size-caption);
		color: var(--dim);
		overflow-wrap: anywhere;
	}

	.mcp-err {
		margin: 0;
		font-size: var(--size-caption);
		color: var(--failed-text);
	}

	.mcp-actions {
		display: flex;
		justify-content: flex-end;
	}

	.dim {
		color: var(--dim);
		margin: 0;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
