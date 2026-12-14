<script module lang="ts">
import {
	type PanelKind,
	type SlashCommand,
	slashCommands,
} from "#lib/commands.ts";
import {
	commandPrecondition,
	type PaletteContext,
	paletteCommands,
} from "#lib/palette.ts";

const commandsById = new Map(
	paletteCommands.map((command) => [command.id, command]),
);

type CommandState = Pick<
	PaletteContext,
	"connected" | "activeThreadId" | "running"
>;

function commandReason(
	command: SlashCommand,
	state: CommandState,
): string | null {
	const spec = commandsById.get(`cmd:${command.name}`);
	if (spec === undefined) throw new Error(`missing command: ${command.name}`);
	return commandPrecondition(spec, state);
}

export function activateSlashCommand(
	command: SlashCommand,
	state: CommandState,
	onOpen: (kind: PanelKind | null) => void,
	onBusyCommand?: (name: string) => void,
): void {
	const reason = commandReason(command, state);
	if (reason === null) onOpen(command.panel);
	else if (reason === "Needs idle thread") onBusyCommand?.(command.name);
}
</script>

<script lang="ts">
import CompletionList from "#lib/components/CompletionList.svelte";
import { isImeKey } from "#lib/ime.ts";
import { rankItems } from "#lib/rank-items.ts";

interface Props {
	readonly id: string;
	readonly field: HTMLTextAreaElement | undefined;
	readonly localOnly?: boolean;
	readonly query: string;
	readonly running?: boolean;
	readonly connected?: boolean;
	readonly activeThreadId?: string | null;
	active: number;
	readonly onOpen: (kind: PanelKind | null) => void;
	readonly onBusyCommand?: ((name: string) => void) | undefined;
	readonly onClose: () => void;
}

let {
	id,
	field,
	localOnly = false,
	query,
	running = false,
	connected = true,
	activeThreadId = null,
	active = $bindable(0),
	onOpen,
	onBusyCommand,
	onClose,
}: Props = $props();

const matches = $derived(
	rankItems(query, slashCommands, (command) => [command.name]),
);
const highlighted = $derived(
	matches.length === 0 ? 0 : Math.min(active, matches.length - 1),
);
const state = $derived({
	connected,
	activeThreadId: localOnly ? null : activeThreadId,
	running,
});
const items = $derived(
	matches.map(({ item: command, match }) => {
		const reason = commandReason(command, state);
		return {
			id: command.name,
			match: {
				field: match.field,
				spans: match.spans.map(({ start, end }) => ({
					start: start + 1,
					end: end + 1,
				})),
			},
			primary: `/${command.name}`,
			secondary: reason ?? command.summary,
		};
	}),
);

function select(index: number): void {
	const command = matches[index]?.item;
	if (command !== undefined) activateSlashCommand(command, state, onOpen, onBusyCommand);
}

$effect(() => {
	void query;
	active = 0;
});

function move(step: number): void {
	const count = matches.length;
	if (count === 0) return;
	active = (highlighted + step + count) % count;
}

function onKey(event: KeyboardEvent): void {
	if (isImeKey(event)) return;
	if (event.key === "Escape") {
		event.preventDefault();
		onClose();
		return;
	}
	if (event.key === "ArrowDown" || event.key === "ArrowUp") {
		event.preventDefault();
		move(event.key === "ArrowDown" ? 1 : -1);
		return;
	}
	const opens =
		(event.key === "Enter" || event.key === "Tab") &&
		!event.shiftKey &&
		!event.altKey;
	const command: SlashCommand | undefined = matches[highlighted]?.item;
	if (!opens || command === undefined) return;
	if (
		command.panel === null &&
		(event.key !== "Enter" || query !== command.name)
	)
		return;
	event.preventDefault();
	select(highlighted);
}

$effect(() => {
	const node = field;
	if (node === undefined) return;
	node.addEventListener("keydown", onKey);
	return () => node.removeEventListener("keydown", onKey);
});
</script>

<CompletionList
	{id}
	label="Commands"
	{items}
	active={highlighted}
	onSelect={select}
/>
{#if matches.length === 0}
	<p class="no-match">
		No command named {query}. Start with // to send a message that begins with /.
	</p>
{/if}

<style>
	.no-match {
		margin: var(--space-2) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}
</style>
