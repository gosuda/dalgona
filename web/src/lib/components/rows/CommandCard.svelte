<script lang="ts">
import { getAbortSignal } from "svelte";
import { approvalText } from "#lib/text/display.ts";

interface Props {
	command: string;
	inline?: boolean;
	modal?: boolean;
	onAnnounce?: ((text: string) => void) | undefined;
}

let { command, inline = false, modal = false, onAnnounce }: Props = $props();
const raw = $derived(command);
const shown = $derived(approvalText(raw));
const source = $derived({ command: raw, signal: getAbortSignal() });
let receipt = $state.raw<{ signal: AbortSignal; message: string }>();
const notice = $derived(
	receipt?.signal === source.signal ? receipt.message : "",
);

function copySelection(event: ClipboardEvent): void {
	if (!event.clipboardData) return;
	const selected = window.getSelection()?.toString();
	if (selected !== shown && selected !== `$ ${shown}`) return;
	event.clipboardData.setData("text/plain", raw);
	event.preventDefault();
}

async function copyCommand(): Promise<void> {
	const target = source;
	let message: string;
	try {
		await navigator.clipboard.writeText(target.command);
		message = "Command copied";
	} catch {
		message = "Unable to copy. Select the command to copy it manually.";
	}
	if (target.signal.aborted || source !== target) return;
	receipt = { signal: target.signal, message };
	if (!modal) onAnnounce?.(message);
}
</script>

{#if command}
	<span class="command" class:inline oncopy={copySelection}>$ {shown}</span>
	{#if !inline}
		<div class="copy">
			<button type="button" class="quiet" onclick={copyCommand}>Copy command</button>
			<span role={modal ? "status" : undefined}>{notice}</span>
		</div>
	{/if}
{/if}

<style>
	.command {
		display: block;
		min-width: 0;
		font-family: var(--face-mono);
		font-weight: var(--weight-text);
		font-size: var(--size-small);
		line-height: var(--leading-code);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		user-select: text;
		-webkit-user-select: text;
	}

	.inline {
		flex: 1;
		white-space: nowrap;
		text-overflow: ellipsis;
		overflow: hidden;
	}

	.copy {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		color: var(--dim);
		font-size: var(--size-caption);
	}
</style>
