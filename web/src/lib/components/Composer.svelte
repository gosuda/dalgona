<script lang="ts">
import { onDestroy, tick, untrack } from "svelte";
import {
	type Attachments,
	attachmentsOf,
	type Chip,
	IMAGE_TYPES,
	MAX_IMAGE_BYTES,
	MAX_IMAGES,
	MAX_MESSAGE_BYTES,
	messageBytes,
	NO_ATTACHMENTS,
	PASTE_CHIP_LINES,
	readDataUrl,
	type ShellRun,
} from "#lib/attachments.ts";
import {
	type PanelKind,
	parseComposerText,
	slashCommands,
} from "#lib/commands.ts";
import AttachmentChips from "#lib/components/AttachmentChips.svelte";
import CompletionList from "#lib/components/CompletionList.svelte";
import FollowupQueue from "#lib/components/FollowupQueue.svelte";
import MatchedText from "#lib/components/MatchedText.svelte";
import SlashMenu, {
	activateSlashCommand,
} from "#lib/components/SlashMenu.svelte";
import {
	buildMentionCandidates,
	clearLocalDraft,
	loadLocalDraft,
	type MentionCandidate,
	modelScopeQuery,
	parseMentionQuery,
	saveLocalDraft,
	searchHistoryReverse,
} from "#lib/composer-power.ts";
import { handoffFocus } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import { errorSentence } from "#lib/session/connection.svelte.ts";
import { effortView } from "#lib/session/effort.ts";
import { isSandboxMode, SANDBOX_MODES } from "#lib/settings.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { checkText, isBlank, newlinesToLF } from "#lib/text/validate.ts";
import type {
	EffortPick,
	FileMatch,
	KeywordMatch,
	ModelOption,
	PresetListResult,
	SandboxCapabilities,
	SandboxMode,
	StatusInfo,
	SymbolMatch,
} from "#lib/types.ts";

const INTERRUPT_GUARD_MS = 2000;
const FILE_SEARCH_DEBOUNCE_MS = 120;
const KEYWORD_MATCH_DEBOUNCE_MS = 120;
const FILE_LIMIT = 20;
const APPROVAL_CHOICES = ["ask", "auto", "yolo"] as const;

type PickerKind = "effort" | "approval" | "sandbox";

interface Mention {
	readonly start: number;
	readonly end: number;
	readonly query: string;
}

function mentionAt(text: string, caret: number): Mention | null {
	const head = text.slice(0, caret).match(/\S*$/)?.[0] ?? "";
	const tail = text.slice(caret).match(/^\S*/)?.[0] ?? "";
	const start = caret - head.length;
	const end = caret + tail.length;
	const token = text.slice(start, end);
	if (!token.startsWith("@")) return null;
	return { start, end, query: token.slice(1) };
}

interface ParsedRunCommand {
	readonly target: string;
	readonly prompt: string;
}

function parseRunCommand(
	query: string,
): ParsedRunCommand | "missingTarget" | null {
	const trimmed = query.replace(/^[ \t]+/, "");
	const match = /^run(?:[ \t]+([\s\S]*))?$/i.exec(trimmed);
	if (match === null) return null;
	const rest = (match[1] ?? "").trim();
	if (rest === "") return "missingTarget";
	const splitAt = rest.search(/[ \t]/);
	if (splitAt === -1) {
		return { target: rest, prompt: "" };
	}
	return {
		target: rest.slice(0, splitAt),
		prompt: rest.slice(splitAt).trim(),
	};
}

function isValidRunTarget(target: string): boolean {
	if (target === "boost" || target === "teamwork" || target === "swarm") {
		return true;
	}
	return (
		target.endsWith(".star") &&
		target.length > ".star".length &&
		!/\s/.test(target)
	);
}

interface Props {
	disabled: boolean;
	running: boolean;
	followups: readonly string[];
	history: readonly string[];
	onEditFollowup: (index: number) => string | undefined;
	onRemoveFollowup: (index: number) => void;
	onSteerFollowup?: (index: number) => void;
	onMatch?: (text: string) => Promise<readonly KeywordMatch[]>;
	fileSearchRoot: string | null;
	onFileSearch?: (query: string) => Promise<readonly FileMatch[]>;
	onSymbolSearch?: (query: string) => Promise<readonly SymbolMatch[]>;
	onSend: (text: string, attachments: Attachments) => void;
	onSteer: (text: string, attachments: Attachments) => void;
	onFollowup: (text: string) => boolean;
	onInterrupt: () => void;
	threadOpen?: boolean;
	retrying?: boolean;
	deciding?: boolean;
	panelOpen?: boolean;
	onOpenPanel?: (kind: PanelKind) => void;
	onBusyCommand?: (name: string) => void;
	onExit?: () => void;
	onRunRecipe?: (target: string, prompt?: string) => Promise<void> | void;
	acceptsImages?: boolean;
	cwd?: string;
	onShell?: (command: string) => Promise<ShellRun | null> | null;
	onLocalShell?: (command: string) => Promise<void> | null;
	onCycleMode?: () => void;
	draftKey?: string | null;
	insertion?: { readonly id: number; readonly text: string } | null;
	status?: StatusInfo;
	effortPick?: EffortPick | null;
	models?: readonly ModelOption[];
	onMentionRoles?: () => Promise<PresetListResult>;
	selectedModel?: string;
	connected?: boolean;
	onPickEffort?: (effort: string) => void;
	onPickApproval?: (value: string) => void;
	onPickSandbox?: (value: SandboxMode) => void;
	requestedSandboxMode?: SandboxMode | null;
	sandboxCapabilities?: SandboxCapabilities | null;
}

let {
	disabled,
	running,
	followups,
	history,
	onEditFollowup,
	onRemoveFollowup,
	onSteerFollowup,
	onMatch,
	fileSearchRoot,
	onFileSearch,
	onSymbolSearch,
	onSend,
	onSteer,
	onFollowup,
	onInterrupt,
	threadOpen = true,
	retrying = false,
	deciding = false,
	panelOpen = false,
	onOpenPanel,
	onBusyCommand,
	onExit,
	onRunRecipe,
	acceptsImages = true,
	cwd = "",
	onShell,
	onLocalShell,
	onCycleMode,
	draftKey = null,
	insertion = null,
	status,
	effortPick = null,
	models = [],
	onMentionRoles,
	selectedModel = "",
	connected = true,
	onPickEffort,
	onPickApproval,
	onPickSandbox,
	requestedSandboxMode = null,
	sandboxCapabilities = null,
}: Props = $props();
let text = $state("");
let localCommand = $state("");
const localOnly = $derived(disabled && onExit !== undefined);
const fieldId = $derived(localOnly ? "local-command" : "prompt");
const activeDraft = $derived(localOnly ? localCommand : text);
const exiting = $derived(activeDraft === "/exit");
let error = $state("");
let matches = $state<readonly KeywordMatch[]>([]);
let browsing: number | null = null;
let savedDraft = "";
let matchSeq = 0;
let textarea = $state<HTMLTextAreaElement>();
let region = $state<HTMLElement>();
let optionsOpen = $state(false);
let guardUntil = $state(0);
let guardTimer: ReturnType<typeof setTimeout> | undefined;
let chips = $state<readonly Chip[]>([]);
let nextChipId = 0;
let pendingReads = 0;
let openPicker = $state<PickerKind | null>(null);
let pickerGroup = $state<HTMLElement>();
let effortTrigger = $state<HTMLButtonElement>();
let approvalTrigger = $state<HTMLButtonElement>();
let sandboxTrigger = $state<HTMLButtonElement>();
const interruptArmed = $derived(running && guardUntil > 0);
const hasDraft = $derived(!isBlank(text) || chips.length > 0);
const primaryMode = $derived<"send" | "stop" | "steer">(
	!running ? "send" : hasDraft ? "steer" : "stop",
);
const primaryLabel = $derived(
	primaryMode === "send"
		? "Send"
		: primaryMode === "stop"
			? "Interrupt"
			: "Steer",
);
const activeModel = $derived(
	models.find((entry) => entry.id === status?.model),
);
const effortLevels = $derived(activeModel?.efforts ?? []);
const currentEffort = $derived(
	status?.effort ?? activeModel?.defaultEffort ?? null,
);
const effortShown = $derived(effortView(currentEffort, effortPick));
const showEffortPicker = $derived(
	effortLevels.length >= 2 && currentEffort !== null,
);
const modelLabel = $derived(selectedModel || status?.model || "Choose a model");
const selectedSandbox = $derived(requestedSandboxMode ?? status?.sandbox);
const sandboxLabel = $derived.by(() => {
	if (status === undefined) return "";
	const label = `Sandbox · ${status.sandbox}`;
	return selectedSandbox === status.sandbox
		? label
		: `${label} (requested: ${selectedSandbox})`;
});
const pickerDisabled = $derived(!connected);
const parsed = $derived(parseComposerText(activeDraft));
const runCommand = $derived(
	parsed.kind === "command" ? parseRunCommand(parsed.query) : null,
);
const commandQuery = $derived(
	parsed.kind === "command" && !/[ \t]/.test(parsed.query)
		? parsed.query
		: null,
);
let paletteClosed = $state(false);
let paletteActive = $state(0);
const paletteOpen = $derived(commandQuery !== null && !paletteClosed);
const paletteId = "command-palette";
let caret = $state(0);
let dismissedFileRoot = $state<string | null>(null);
let fileActive = $state(0);
let fileResult = $state<{
	root: string;
	query: string;
	matches: readonly FileMatch[];
	symbols: readonly SymbolMatch[];
} | null>(null);
let fileSeq = 0;
let historySearchOpen = $state(false);
let historySearchQuery = $state("");
let historySearchIndex = $state(0);
let historySearchInput = $state<HTMLInputElement>();
let lastDraftKey = $state<string | null | undefined>(undefined);
let draftEpoch = 0;
let lastInsertionId = 0;
const reverseHistoryMatches = $derived(
	historySearchOpen ? searchHistoryReverse(history, historySearchQuery) : [],
);
const activeReverseMatch = $derived(
	reverseHistoryMatches[historySearchIndex] ?? null,
);
const fileListId = "file-completion";
const mention = $derived(
	parsed.kind === "command"
		? null
		: mentionAt(text, Math.min(caret, text.length)),
);
const mentionQuery = $derived(mention?.query ?? null);
const searchRoot = $derived(
	disabled || !fileSearchRoot ? null : fileSearchRoot,
);
const mentionClosed = $derived(
	dismissedFileRoot !== null && dismissedFileRoot === (fileSearchRoot ?? ""),
);
const currentFileResult = $derived(
	fileResult?.root === searchRoot && fileResult.query === mentionQuery
		? fileResult
		: null,
);
const modelScoped = $derived(
	mentionQuery !== null && modelScopeQuery(mentionQuery) !== null,
);
type RoleLookup =
	| { kind: "loading" }
	| { kind: "loaded"; roles: PresetListResult["roles"] }
	| { kind: "failed"; detail: string };
let mentionRoles = $state.raw<RoleLookup | null>(null);
let roleAttempt = $state(0);
$effect(() => {
	mentionRoles = null;
	if (
		!modelScoped ||
		mentionClosed ||
		disabled ||
		!connected ||
		!draftKey ||
		!onMentionRoles
	)
		return;
	let current = true;
	void roleAttempt;
	fileActive = 0;
	mentionRoles = { kind: "loading" };
	onMentionRoles().then(
		({ roles }) => {
			if (current) mentionRoles = { kind: "loaded", roles };
		},
		(cause: unknown) => {
			if (current)
				mentionRoles = { kind: "failed", detail: errorSentence(cause) };
		},
	);
	return () => {
		current = false;
	};
});
const filePending = $derived(
	!paletteOpen &&
		!mentionClosed &&
		searchRoot !== null &&
		mentionQuery !== null &&
		mentionQuery !== "" &&
		!modelScoped &&
		(onFileSearch !== undefined || onSymbolSearch !== undefined) &&
		currentFileResult === null,
);
const rolesPending = $derived(mentionRoles?.kind === "loading");
const mentionPending = $derived(filePending || rolesPending);
const shownMentionCandidates = $derived(
	disabled || mentionQuery === null || mentionQuery === "" || mentionPending
		? []
		: buildMentionCandidates(
				mentionQuery,
				currentFileResult?.matches ?? [],
				currentFileResult?.symbols ?? [],
				models,
				FILE_LIMIT,
				mentionRoles?.kind === "loaded" ? mentionRoles.roles : undefined,
			),
);
const fileOpen = $derived(
	!paletteOpen && !mentionClosed && shownMentionCandidates.length > 0,
);
const fileListLabel = $derived.by(() => {
	if (!shownMentionCandidates.some((candidate) => candidate.kind === "model")) {
		return "Files";
	}
	return shownMentionCandidates.some((candidate) => candidate.kind !== "model")
		? "Files and models"
		: "Models";
});
const completionId = $derived(
	paletteOpen ? paletteId : fileOpen ? fileListId : undefined,
);
const activeCompletion = $derived(paletteOpen ? paletteActive : fileActive);
$effect(() => {
	if (completionId === undefined) return;
	document
		.getElementById(`${completionId}-${activeCompletion}`)
		?.scrollIntoView({ block: "nearest" });
});

function placePopup(popup: HTMLElement): (() => void) | undefined {
	const composer = popup.closest(".composer");
	const head = document.querySelector(".thread-head");
	const form = popup.closest("form");
	if (!composer || !form || !head) return;
	const viewport = window.visualViewport;
	const position = (): void => {
		const bounds = form.getBoundingClientRect();
		const bottom = composer.getBoundingClientRect().top;
		const top = Math.max(
			viewport?.offsetTop ?? 0,
			head.getBoundingClientRect().bottom,
		);
		popup.style.left = `${bounds.left}px`;
		popup.style.width = `${bounds.width}px`;
		popup.style.bottom = `${window.innerHeight - bottom}px`;
		popup.style.setProperty("--popup-room", `${Math.max(0, bottom - top)}px`);
	};
	position();
	popup.showPopover();
	const observer = new ResizeObserver(position);
	observer.observe(form);
	observer.observe(head);
	viewport?.addEventListener("resize", position);
	window.addEventListener("scroll", position, true);
	return () => {
		observer.disconnect();
		viewport?.removeEventListener("resize", position);
		window.removeEventListener("scroll", position, true);
	};
}

function disarm(): void {
	clearTimeout(guardTimer);
	guardTimer = undefined;
	guardUntil = 0;
}

function chooseCommand(panel: PanelKind | null): void {
	if (panel === null && !exiting) {
		if (localOnly) localCommand = "/exit";
		else {
			text = "/exit";
			saveLocalDraft(draftKey, text);
		}
		error = "";
		return;
	}
	if (localOnly) localCommand = "";
	else clearDraft();
	error = "";
	if (panel === null) onExit?.();
	else onOpenPanel?.(panel);
}

function submitRunCommand(command: ParsedRunCommand | "missingTarget"): void {
	if (running) {
		error =
			"/run is unavailable while a turn is working; wait for it to finish or interrupt it first";
		return;
	}
	if (command === "missingTarget") {
		error = "Usage: /run <boost|teamwork|swarm|path.star> [prompt]";
		return;
	}
	if (!isValidRunTarget(command.target)) {
		error = `Unknown recipe "${command.target}". Usage: /run <boost|teamwork|swarm|path.star> [prompt]`;
		return;
	}
	error = "";
	const prompt = command.prompt === "" ? undefined : command.prompt;
	clearDraft();
	void Promise.resolve(onRunRecipe?.(command.target, prompt)).catch(
		(cause: unknown) => {
			error =
				cause instanceof Error && cause.message.trim() !== ""
					? cause.message
					: `Could not run "${command.target}". Check the recipe and try again.`;
		},
	);
}

function submitCommand(query: string): void {
	const trimmed = query.trim();
	const spaceAt = trimmed.search(/\s/);
	const name = spaceAt === -1 ? trimmed : trimmed.slice(0, spaceAt);
	const arg = spaceAt === -1 ? "" : trimmed.slice(spaceAt).trim();
	if (name === "sandbox" && arg !== "") {
		if (!isSandboxMode(arg)) {
			error = `Unknown sandbox mode "${arg}". Use read-only, workspace-write, or off.`;
			return;
		}
		clearDraft();
		error = "";
		onPickSandbox?.(arg);
		return;
	}
	const command = slashCommands.find((entry) => entry.name === query);
	if (command === undefined) {
		error = `No command named /${query}. Start with // to send a message that begins with /.`;
		return;
	}
	activateSlashCommand(
		command,
		{ connected, running, activeThreadId: draftKey },
		chooseCommand,
		onBusyCommand,
	);
}

$effect(() => {
	if (!running) disarm();
});

$effect(() => {
	if (deciding || !connected) openPicker = null;
});

onDestroy(() => clearTimeout(guardTimer));

function pickerTriggerOf(kind: PickerKind): HTMLButtonElement | undefined {
	if (kind === "effort") return effortTrigger;
	if (kind === "approval") return approvalTrigger;
	return sandboxTrigger;
}

function closePicker(restoreFocus = false): void {
	const current = openPicker;
	openPicker = null;
	if (restoreFocus && current !== null) {
		pickerTriggerOf(current)?.focus();
	}
}

function togglePicker(kind: PickerKind): void {
	const next = openPicker === kind ? null : kind;
	openPicker = next;
	if (next === null) return;
	void tick().then(() => {
		const menu = pickerGroup?.querySelector<HTMLElement>('[role="menu"]');
		const target =
			menu?.querySelector<HTMLButtonElement>(
				'[role="menuitemradio"][aria-checked="true"]',
			) ?? menu?.querySelector<HTMLButtonElement>('[role="menuitemradio"]');
		target?.focus();
	});
}

function chooseEffort(level: string): void {
	closePicker(true);
	onPickEffort?.(level);
}

function chooseApproval(value: string): void {
	closePicker(true);
	onPickApproval?.(value);
}

function chooseSandbox(value: SandboxMode): void {
	closePicker(true);
	onPickSandbox?.(value);
}

function onPickerMenuKeydown(event: KeyboardEvent): void {
	if (isImeKey(event)) return;
	if (event.key === "Escape") {
		event.preventDefault();
		event.stopPropagation();
		closePicker(true);
		return;
	}
	if (event.key === "Tab") {
		openPicker = null;
		return;
	}
	if (
		event.key !== "ArrowDown" &&
		event.key !== "ArrowUp" &&
		event.key !== "Home" &&
		event.key !== "End"
	) {
		return;
	}
	const menu = event.currentTarget as HTMLElement;
	const options = Array.from(
		menu.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]'),
	);
	if (options.length === 0) return;
	event.preventDefault();
	const current = options.indexOf(document.activeElement as HTMLButtonElement);
	let next = 0;
	if (event.key === "Home") next = 0;
	else if (event.key === "End") next = options.length - 1;
	else if (event.key === "ArrowDown") {
		next = current < 0 ? 0 : (current + 1) % options.length;
	} else {
		next =
			current < 0
				? options.length - 1
				: (current - 1 + options.length) % options.length;
	}
	options[next]?.focus();
}

function onWindowPointerdown(event: PointerEvent): void {
	if (openPicker === null) return;
	const target = event.target;
	if (target instanceof Node && pickerGroup?.contains(target)) return;
	openPicker = null;
}

function pressEscape(): void {
	if (!running) return;
	if (retrying || Date.now() < guardUntil) {
		disarm();
		onInterrupt();
		return;
	}
	guardUntil = Date.now() + INTERRUPT_GUARD_MS;
	guardTimer = setTimeout(disarm, INTERRUPT_GUARD_MS);
}

function onWindowKeydown(event: KeyboardEvent): void {
	if (event.key !== "Escape" || event.defaultPrevented || isImeKey(event))
		return;
	if (openPicker !== null) {
		event.preventDefault();
		closePicker(true);
		return;
	}
	const focused = document.activeElement;
	if (focused && focused !== document.body && !region?.contains(focused))
		return;
	if (!disabled) pressEscape();
}

$effect(() => {
	const key = draftKey;
	if (key === lastDraftKey) return;
	lastDraftKey = key;
	draftEpoch += 1;
	const restored = loadLocalDraft(key);
	text = restored;
	caret = restored.length;
	chips = [];
	error = "";
	browsing = null;
	savedDraft = "";
	openPicker = null;
	historySearchOpen = false;
	historySearchQuery = "";
	historySearchIndex = 0;
	paletteClosed = false;
	paletteActive = 0;
	fileActive = 0;
	fileResult = null;
	pendingReads = 0;
});

$effect(() => {
	const next = insertion;
	if (next === null || next.id === lastInsertionId) return;
	lastInsertionId = next.id;
	if (localOnly || parsed.kind !== "message" || mention !== null) {
		error =
			"Cannot insert text here. Finish the command or mention, then try again.";
		return;
	}
	error = "";
	const input = parseComposerText(next.text);
	if (
		input.kind !== "message" ||
		input.text !== next.text ||
		mentionAt(next.text, next.text.length) !== null
	) {
		addPaste(next.text, next.text.split("\n").length);
		textarea?.focus();
		return;
	}
	const prefix = text.length > 0 && !/\s$/.test(text) ? `${text} ` : text;
	text = `${prefix}${next.text}`;
	caret = text.length;
	saveLocalDraft(draftKey, text);
	void tick().then(() => {
		textarea?.focus();
		textarea?.setSelectionRange(text.length, text.length);
	});
});

$effect(() => {
	void draftKey;
	const draft = text;
	const seq = ++matchSeq;
	const match = untrack(() => onMatch);
	if (
		!match ||
		isBlank(draft) ||
		disabled ||
		parsed.kind !== "message" ||
		checkText(draft) !== undefined
	) {
		matches = [];
		return;
	}
	const timer = setTimeout(() => {
		if (seq !== matchSeq) return;
		match(draft).then(
			(found) => {
				if (seq === matchSeq) matches = found;
			},
			() => {
				if (seq === matchSeq) matches = [];
			},
		);
	}, KEYWORD_MATCH_DEBOUNCE_MS);
	return () => clearTimeout(timer);
});

$effect(() => {
	if (dismissedFileRoot !== (fileSearchRoot ?? "")) {
		dismissedFileRoot = null;
	}
});

$effect(() => {
	const root = searchRoot;
	const query = mentionQuery;
	const seq = ++fileSeq;
	fileResult = null;
	fileActive = 0;
	const search = untrack(() => onFileSearch);
	const symbolSearch = untrack(() => onSymbolSearch);
	if (!root || (!search && !symbolSearch) || !query) return;
	if (modelScopeQuery(query) !== null) return;
	if (checkText(query) !== undefined) {
		fileResult = { root, query, matches: [], symbols: [] };
		return;
	}
	const parsedMention = parseMentionQuery(query);
	const isCurrent = () =>
		seq === fileSeq && root === searchRoot && query === mentionQuery;
	const receive = (
		matches: readonly FileMatch[],
		symbols: readonly SymbolMatch[],
	): void => {
		if (!isCurrent()) return;
		fileResult = { root, query, matches, symbols };
	};
	const timer = setTimeout(() => {
		if (!isCurrent()) return;
		const fileTask =
			search && parsedMention.fileQuery !== ""
				? search(parsedMention.fileQuery).catch(
						() => [] as readonly FileMatch[],
					)
				: Promise.resolve([] as readonly FileMatch[]);
		const symbolTask =
			symbolSearch && parsedMention.symbolQuery !== null
				? symbolSearch(parsedMention.symbolQuery).catch(
						() => [] as readonly SymbolMatch[],
					)
				: Promise.resolve([] as readonly SymbolMatch[]);
		void Promise.all([fileTask, symbolTask]).then(([files, symbols]) =>
			receive(files, symbols),
		);
	}, FILE_SEARCH_DEBOUNCE_MS);
	return () => clearTimeout(timer);
});

function syncCaret(field: HTMLTextAreaElement): void {
	caret = field.selectionStart;
}

function onFileKey(event: KeyboardEvent): boolean {
	const count = shownMentionCandidates.length;
	if (event.key === "ArrowDown" || event.key === "ArrowUp") {
		const step = event.key === "ArrowDown" ? 1 : -1;
		fileActive = (fileActive + step + count) % count;
		return true;
	}
	if (event.key === "Escape") {
		dismissedFileRoot = fileSearchRoot ?? "";
		return true;
	}
	const accepts =
		(event.key === "Enter" || event.key === "Tab") &&
		!event.shiftKey &&
		!event.altKey;
	if (!accepts) return false;
	insertCandidate(shownMentionCandidates[fileActive]);
	return true;
}

function insertCandidate(candidate: MentionCandidate | undefined): void {
	const current = mention;
	const field = textarea;
	if (candidate === undefined || current === null || field === undefined)
		return;
	const insert = candidate.insertText;
	field.focus();
	field.setSelectionRange(current.start, current.end);
	if (document.execCommand("insertText", false, insert)) return;
	field.setRangeText(insert, current.start, current.end, "end");
	field.dispatchEvent(
		new InputEvent("input", {
			bubbles: true,
			inputType: "insertReplacementText",
			data: insert,
		}),
	);
}

function messageText(): string | null {
	return parsed.kind === "message" ? parsed.text : null;
}

function validText(): string | null {
	const value = messageText();
	if (value === null) return null;
	if (isBlank(value)) {
		error = "Enter a message before sending.";
		textarea?.focus();
		return null;
	}
	if (refused([value])) return null;
	if (oversized(value, NO_ATTACHMENTS)) return null;
	error = "";
	return value;
}

function oversized(typed: string, attachments: Attachments): boolean {
	if (messageBytes(typed, attachments) <= MAX_MESSAGE_BYTES) return false;
	error =
		attachments.images.length > 0
			? "The message and images are too large to send together. Remove an image."
			: "The message is too large to send. Shorten it.";
	textarea?.focus();
	return true;
}

function refused(parts: readonly string[]): boolean {
	const reason = parts
		.map((part) => checkText(part))
		.find((found) => found !== undefined);
	if (reason === undefined) return false;
	error =
		reason === "disallowed_control"
			? "The message holds a NUL character. Remove it before sending."
			: "The message holds an incomplete character. Retype it before sending.";
	textarea?.focus();
	return true;
}

function clearDraft(): void {
	text = "";
	browsing = null;
	clearLocalDraft(draftKey);
}

function imageCount(): number {
	return chips.filter((chip) => chip.kind === "image").length;
}

function removeChip(id: number): void {
	chips = chips.filter((chip) => chip.id !== id);
}

async function attachImage(file: File): Promise<void> {
	if (!acceptsImages) {
		error =
			"This model does not accept images. Choose an image model with /model.";
		return;
	}
	if (!IMAGE_TYPES.includes(file.type)) {
		error = `Unsupported image type: ${file.type}. Use PNG, JPEG, WebP or GIF.`;
		return;
	}
	if (file.size > MAX_IMAGE_BYTES) {
		error = "Image too large. Choose an image of 5 MiB or less.";
		return;
	}
	if (imageCount() + pendingReads >= MAX_IMAGES) {
		error = "This message has 10 images. Remove one to add another.";
		return;
	}
	const targetKey = draftKey;
	const targetEpoch = draftEpoch;
	error = "";
	pendingReads += 1;
	try {
		const dataUrl = await readDataUrl(file);
		if (draftKey !== targetKey || draftEpoch !== targetEpoch) return;
		chips = [
			...chips,
			{
				kind: "image",
				id: ++nextChipId,
				name: file.name,
				mime: file.type,
				size: file.size,
				dataUrl,
			},
		];
	} catch (failure) {
		if (draftKey !== targetKey || draftEpoch !== targetEpoch) return;
		error = `Unable to read the image: ${failure instanceof Error ? failure.message : String(failure)}. Attach it again or choose another file.`;
	} finally {
		if (draftKey === targetKey && draftEpoch === targetEpoch) {
			pendingReads = Math.max(0, pendingReads - 1);
		}
	}
}

function onPaste(event: ClipboardEvent): void {
	const data = event.clipboardData;
	if (!data) return;
	const images = Array.from(data.files).filter((file) =>
		file.type.startsWith("image/"),
	);
	if (images.length > 0) {
		event.preventDefault();
		for (const file of images) void attachImage(file);
		return;
	}
	const pasted = newlinesToLF(data.getData("text/plain"));
	const body = pasted.endsWith("\n") ? pasted.slice(0, -1) : pasted;
	const lines = body.split("\n").length;
	if (lines < PASTE_CHIP_LINES) return;
	event.preventDefault();
	addPaste(pasted, lines);
}

function addPaste(pasted: string, lines: number): void {
	chips = [...chips, { kind: "paste", id: ++nextChipId, text: pasted, lines }];
}

function sendDraft(): void {
	const typed = messageText();
	if (typed === null) return;
	const attachments = attachmentsOf(chips);
	if (
		isBlank(typed) &&
		attachments.texts.length === 0 &&
		attachments.images.length === 0
	) {
		validText();
		return;
	}
	if (refused([typed, ...attachments.texts])) return;
	if (oversized(typed, attachments)) return;
	error = "";
	onSend(typed, attachments);
	clearDraft();
	chips = [];
}

function steerDraft(): void {
	const typed = messageText();
	if (typed === null) return;
	const attachments = attachmentsOf(chips);
	if (
		isBlank(typed) &&
		attachments.texts.length === 0 &&
		attachments.images.length === 0
	) {
		validText();
		return;
	}
	if (refused([typed, ...attachments.texts])) return;
	if (oversized(typed, attachments)) return;
	error = "";
	onSteer(typed, attachments);
	clearDraft();
	chips = [];
}

function runShell(command: string): void {
	if (isBlank(command)) {
		error = "Shell command missing. Enter a command after the prefix.";
		return;
	}
	error = "";
	const run = onShell?.(command);
	if (run === undefined || run === null) return;
	const targetKey = draftKey;
	const targetEpoch = draftEpoch;
	clearDraft();
	void run.then((finished) => {
		if (draftKey !== targetKey || draftEpoch !== targetEpoch) return;
		if (finished !== null) {
			chips = [...chips, { kind: "shell", id: ++nextChipId, ...finished }];
		}
	});
}

function runLocalShell(command: string): void {
	if (isBlank(command)) {
		error = "Shell command missing. Enter a command after the prefix.";
		return;
	}
	error = "";
	const run = onLocalShell?.(command);
	if (run === undefined || run === null) return;
	clearDraft();
}

function submitPrimary(): void {
	if (disabled && !exiting) return;
	if (parsed.kind === "localShell") {
		runLocalShell(parsed.command);
		return;
	}
	if (parsed.kind === "shell") {
		void runShell(parsed.command);
		return;
	}
	if (parsed.kind === "command") {
		if (runCommand !== null) {
			submitRunCommand(runCommand);
			return;
		}
		if (commandQuery !== null) submitCommand(commandQuery);
		else if (parsed.query.startsWith("sandbox ")) submitCommand(parsed.query);
		else error = "";
		return;
	}
	if (running) {
		steerDraft();
		return;
	}
	sendDraft();
}

function queueFollowup(): void {
	if (disabled) return;
	if (parsed.kind === "shell" || parsed.kind === "localShell") {
		error = "Shell commands run with Enter";
		return;
	}
	if (parsed.kind === "command") return;
	const value = validText();
	if (value === null) return;
	if (onFollowup(value)) clearDraft();
}

function editFollowup(index: number): void {
	const restored = onEditFollowup(index);
	if (restored !== undefined) {
		text = restored;
		paletteClosed = false;
	}
	textarea?.focus();
}

function showRecall(value: string): void {
	text = value;
	paletteClosed = false;
	void tick().then(() => textarea?.setSelectionRange(0, 0));
}

function recallOlder(field: HTMLTextAreaElement): boolean {
	const older = browsing === null ? history.length - 1 : browsing - 1;
	if (older < 0) return false;
	if (browsing === null) savedDraft = field.value;
	browsing = older;
	showRecall(history[older] ?? "");
	return true;
}

function recallNewer(): boolean {
	if (browsing === null) return false;
	const newer = browsing + 1;
	browsing = newer < history.length ? newer : null;
	showRecall(browsing === null ? savedDraft : (history[newer] ?? ""));
	return true;
}

function recallFromKey(event: KeyboardEvent): boolean {
	if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) {
		return false;
	}
	const field = event.currentTarget as HTMLTextAreaElement;
	if (field.selectionStart !== field.selectionEnd) return false;
	if (event.key === "ArrowUp" && field.selectionStart === 0)
		return recallOlder(field);
	if (
		event.key === "ArrowDown" &&
		(browsing !== null || field.selectionStart === text.length)
	)
		return recallNewer();
	return false;
}

function openHistorySearch(): void {
	if (historySearchOpen) {
		if (reverseHistoryMatches.length > 0) {
			historySearchIndex =
				(historySearchIndex + 1) % reverseHistoryMatches.length;
		}
		return;
	}
	historySearchOpen = true;
	historySearchQuery = "";
	historySearchIndex = 0;
	void tick().then(() => historySearchInput?.focus());
}

function closeHistorySearch(apply: boolean): void {
	const chosen = apply ? (activeReverseMatch?.item ?? null) : null;
	if (apply && chosen === null) return;
	historySearchOpen = false;
	historySearchQuery = "";
	historySearchIndex = 0;
	if (chosen !== null) {
		text = chosen;
		caret = chosen.length;
		paletteClosed = false;
		saveLocalDraft(draftKey, chosen);
	}
	void tick().then(() => textarea?.focus());
}

function onHistorySearchKeydown(event: KeyboardEvent): void {
	if (isImeKey(event)) return;
	if (
		event.ctrlKey &&
		!event.metaKey &&
		!event.altKey &&
		event.key.toLowerCase() === "r"
	) {
		event.preventDefault();
		if (reverseHistoryMatches.length > 0) {
			historySearchIndex =
				(historySearchIndex + 1) % reverseHistoryMatches.length;
		}
		return;
	}
	if (event.key === "Escape") {
		event.preventDefault();
		event.stopPropagation();
		closeHistorySearch(false);
		return;
	}
	if (event.key === "Enter") {
		event.preventDefault();
		closeHistorySearch(true);
	}
}

function onKeydown(event: KeyboardEvent): void {
	if (event.defaultPrevented) return;
	if (isImeKey(event)) return;
	if (disabled && event.key !== "Enter") return;
	if (
		event.ctrlKey &&
		!event.metaKey &&
		!event.altKey &&
		!event.shiftKey &&
		event.key.toLowerCase() === "r"
	) {
		event.preventDefault();
		openHistorySearch();
		return;
	}
	if (
		event.key === "Tab" &&
		event.shiftKey &&
		!event.ctrlKey &&
		!event.metaKey &&
		!event.altKey &&
		onCycleMode !== undefined
	) {
		event.preventDefault();
		onCycleMode();
		return;
	}
	if (
		(event.metaKey || event.ctrlKey) &&
		!event.altKey &&
		!event.shiftKey &&
		event.key === "ArrowUp" &&
		followups.length > 0
	) {
		event.preventDefault();
		editFollowup(followups.length - 1);
		return;
	}
	if (fileOpen && onFileKey(event)) {
		event.preventDefault();
		return;
	}
	if (recallFromKey(event)) {
		event.preventDefault();
		return;
	}
	if (event.key !== "Enter") return;
	if (event.altKey && running) {
		event.preventDefault();
		queueFollowup();
	} else if (!event.shiftKey) {
		event.preventDefault();
		submitPrimary();
	}
}
</script>

<svelte:window onkeydown={onWindowKeydown} onpointerdown={onWindowPointerdown} />

<section class="composer" class:deciding aria-label="Message composer" bind:this={region}>
	<form
		onsubmit={(event) => {
			event.preventDefault();
			if (!disabled && primaryMode === "stop") {
				onInterrupt();
				return;
			}
			submitPrimary();
		}}
	>
		<label for={fieldId}>
			{localOnly
				? "Local command"
				: parsed.kind === "localShell"
					? "Local shell command"
					: parsed.kind === "shell"
						? "Shell command"
						: "Message"}
		</label>
		{#if historySearchOpen}
			<div class="history-search" role="group" aria-label="Reverse prompt history search">
				<input
					bind:this={historySearchInput}
					type="search"
					class="history-search-input"
					aria-label="Search prompt history"
					placeholder="Fix the failing test"
					bind:value={historySearchQuery}
					oninput={() => (historySearchIndex = 0)}
					onkeydown={onHistorySearchKeydown}
				/>
				<span class="history-preview">
					{#if activeReverseMatch}<MatchedText text={activeReverseMatch.item} spans={activeReverseMatch.match.spans} />{:else if historySearchQuery.trim()}No prompt matches “{historySearchQuery}”. Try another search.{:else}Send a prompt to add it to history.{/if}
				</span>
				<button
					type="button"
					class="quiet"
					aria-disabled={activeReverseMatch === null ? "true" : undefined}
					onclick={() => closeHistorySearch(true)}
				>Use</button>
				<button
					type="button"
					class="quiet"
					onclick={() => closeHistorySearch(false)}
				>Close</button>
			</div>
		{/if}
		<div class="composer-card-wrap">
			{#if paletteOpen || fileOpen || rolesPending}
				<div class="composer-popup" popover="manual" {@attach placePopup}>
					{#if paletteOpen}
						<SlashMenu
							id={paletteId}
							field={textarea}
							{localOnly}
							{running}
							{connected}
							activeThreadId={draftKey}
							query={commandQuery ?? ""}
							bind:active={paletteActive}
							onOpen={chooseCommand}
							{onBusyCommand}
							onClose={() => (paletteClosed = true)}
						/>
					{/if}
					{#if rolesPending}
						<span aria-hidden="true">Loading roles…</span>
					{:else if fileOpen}
						<CompletionList
							id={fileListId}
							label={fileListLabel}
							items={shownMentionCandidates}
							active={fileActive}
							onSelect={(index) => insertCandidate(shownMentionCandidates[index])}
						/>
					{/if}
				</div>
			{/if}
			<FollowupQueue
				items={followups}
				{running}
				onSteerNow={onSteerFollowup}
				onEdit={editFollowup}
				onRemove={onRemoveFollowup}
			/>
			<div
				class="composer-card"
				class:has-queue={followups.length > 0}
				data-invalid={error ? "true" : undefined}
			>
				<textarea
					bind:this={textarea}
					id={fieldId}
					name={fieldId}
					rows={deciding ? 1 : 3}
					bind:value={() => activeDraft, (value: string) => {
						if (localOnly) localCommand = value;
						else text = value;
					}}
					disabled={disabled && !localOnly}
					placeholder={localOnly ? "/exit" : "Fix the failing test and verify the change"}
					aria-invalid={error ? "true" : "false"}
					aria-describedby="composer-help composer-error"
					role={completionId === undefined ? undefined : "combobox"}
					aria-expanded={completionId === undefined ? undefined : "true"}
					aria-controls={completionId}
					aria-activedescendant={completionId === undefined ? undefined : `${completionId}-${activeCompletion}`}
					onkeydown={onKeydown}
					onpaste={localOnly ? undefined : onPaste}
					{@attach clusterDeletion}
					oninput={(event) => {
						syncCaret(event.currentTarget);
						browsing = null;
						paletteClosed = false;
						dismissedFileRoot = null;
						if (!localOnly) saveLocalDraft(draftKey, event.currentTarget.value);
					}}
					onkeyup={(event) => syncCaret(event.currentTarget)}
					onclick={(event) => syncCaret(event.currentTarget)}
				></textarea>
				<AttachmentChips {chips} onRemove={removeChip} />
				{#if matches.length > 0}
					<p class="keywords">Keywords: {matches.map((match) => match.word).join(", ")}</p>
				{/if}
				<div class="composer-bar">
					{#if status !== undefined && !deciding}
						<button type="button" class="quiet options" aria-expanded={optionsOpen} onclick={() => (optionsOpen = !optionsOpen)}>Options</button>
						<div class="composer-pickers" class:expanded={optionsOpen} bind:this={pickerGroup}>
							<button
								type="button"
								class="quiet"
								disabled={pickerDisabled}
								onclick={() => onOpenPanel?.("model")}
							><span class="picker-text">Model · {modelLabel}</span></button>
							{#if showEffortPicker}
								<div class="picker-slot">
									<button
										bind:this={effortTrigger}
										type="button"
										class="quiet"
										disabled={pickerDisabled}
										aria-haspopup="menu"
										aria-expanded={openPicker === "effort"}
										onclick={() => togglePicker("effort")}
									><span class="picker-text">Effort · {effortShown?.label ?? currentEffort}</span></button>
									{#if openPicker === "effort"}
										<div
											class="picker-menu"
											role="menu"
											tabindex={-1}
											aria-label="Choose effort"
											onkeydown={onPickerMenuKeydown}
										>
											{#each effortLevels as level (level)}
												<button
													type="button"
													class="quiet"
													role="menuitemradio"
													aria-checked={currentEffort === level}
													onclick={() => chooseEffort(level)}
												>
													<span>{level}</span>
													{#if currentEffort === level}
														<span class="picker-mark" aria-hidden="true">✓</span>
													{/if}
												</button>
											{/each}
										</div>
									{/if}
								</div>
							{/if}
							<div class="picker-slot">
								<button
									bind:this={approvalTrigger}
									type="button"
									class="quiet"
									disabled={pickerDisabled}
									aria-haspopup="menu"
									aria-expanded={openPicker === "approval"}
									onclick={() => togglePicker("approval")}
								><span class="picker-text">Approval · {status.approval}</span></button>
								{#if openPicker === "approval"}
									<div
										class="picker-menu"
										role="menu"
										tabindex={-1}
										aria-label="Choose approval"
										onkeydown={onPickerMenuKeydown}
									>
										{#each APPROVAL_CHOICES as choice (choice)}
											<button
												type="button"
												class="quiet"
												role="menuitemradio"
												aria-checked={status.approval === choice}
												onclick={() => chooseApproval(choice)}
											>
												<span>{choice}</span>
												{#if status.approval === choice}
													<span class="picker-mark" aria-hidden="true">✓</span>
												{/if}
											</button>
										{/each}
									</div>
								{/if}
							</div>
							<div class="picker-slot">
								<button
									bind:this={sandboxTrigger}
									type="button"
									class="quiet"
									disabled={pickerDisabled}
									aria-haspopup="menu"
									title={sandboxLabel}
									aria-expanded={openPicker === "sandbox"}
									onclick={() => togglePicker("sandbox")}
								><span class="picker-text">{sandboxLabel}</span></button>
								{#if openPicker === "sandbox"}
									<div
										class="picker-menu"
										role="menu"
										tabindex={-1}
										aria-label="Choose sandbox"
										onkeydown={onPickerMenuKeydown}
									>
										{#each SANDBOX_MODES as choice (choice)}
											<button
												type="button"
												class="quiet"
												role="menuitemradio"
												aria-checked={selectedSandbox === choice}
												onclick={() => chooseSandbox(choice)}
											>
												<span>{choice}</span>
												{#if selectedSandbox === choice}
													<span class="picker-mark" aria-hidden="true">✓</span>
												{/if}
											</button>
										{/each}
									</div>
								{/if}
							</div>
							{#if sandboxCapabilities?.outerSandbox}
								<span
									class="outer-sandbox-indicator"
									data-outer-sandbox="true"
									title={sandboxCapabilities.outerSandboxReason || "Running inside an outer sandbox"}
								>Outer sandbox</span>
							{/if}
						</div>
					{/if}
					<div class="actions">
						{#if running}
							<button
								class="quiet"
								type="button"
								disabled={disabled}
								onclick={queueFollowup}
								{@attach handoffFocus(() => textarea)}
							>Queue follow-up</button>
							{#if primaryMode === "steer"}
								<button
									class="quiet danger"
									type="button"
									disabled={disabled}
									onclick={onInterrupt}
									{@attach handoffFocus(() => textarea)}
								>Interrupt</button>
							{/if}
						{/if}
						<button
							class={primaryMode === "stop"
								? "quiet danger"
								: primaryMode === "steer" || deciding || panelOpen || !threadOpen
									? "quiet"
									: "point"}
							type="submit"
							disabled={disabled && !exiting}
						>{exiting ? "Exit" : primaryLabel}</button>
					</div>
				</div>
			</div>
		</div>
		<div class="composer-meta">
			<p id="composer-help">
				{#if exiting}
					Press Enter to disconnect this client.
				{:else if localOnly}
					Type /exit to disconnect this client.
				{:else if interruptArmed}
					Esc again to interrupt
				{:else if parsed.kind === "localShell"}
					Enter runs locally in {cwd}. Output stays out of agent context.
				{:else if parsed.kind === "shell"}
					Enter runs the command in {cwd}. It is not sent to the agent.
				{:else if runCommand !== null}
					{running
						? "Wait for the current turn to finish before running a recipe."
						: "Enter runs recipe · /run <boost|teamwork|swarm|path.star> [prompt]"}
				{:else}
					Enter to {running ? "steer" : "send"} · Shift+Enter for a new line{running ? " · Alt+Enter to queue" : ""}
				{/if}
			</p>
		</div>
		<p id="composer-error" class="error" role="alert">{error}{#if mentionRoles?.kind === "failed"}
				Unable to load roles: {mentionRoles.detail}
				<button type="button" onclick={() => roleAttempt++}>Try again</button>
			{/if}</p>
	</form>
	<span class="sr-only" role="status">{rolesPending ? "Loading roles…" : ""}</span>
</section>

<style>
	.composer {
		border-block-start: var(--border-width) solid var(--line);
		background: var(--surface);
		padding: var(--space-3) var(--space-6) var(--space-4);
	}

	form {
		width: min(100%, 52rem);
		margin-inline: auto;
	}

	label {
		display: block;
		margin-block-end: var(--space-2);
		font-size: var(--size-small);
		font-weight: var(--weight-strong);
	}

	.composer-card-wrap {
		position: relative;
	}

	.history-search {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-block-end: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-tag);
		background: var(--canvas);
	}

	.history-search-input {
		flex: 1 1 10rem;
		min-width: 0;
		min-height: var(--control-height);
		padding: 0 var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--surface);
		color: var(--text);
	}

	.history-preview {
		flex: 2 1 12rem;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.composer-popup {
		position: fixed;
		inset: auto;
		max-height: var(--popup-room);
		margin: 0;
		padding: 0;
		border: 0;
		background: var(--surface);
		color: var(--text);
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	form:has(.error:not(:empty)) .composer-popup:has(:global(.no-match)) {
		display: none;
	}

	.composer-popup :global(.completion) {
		max-height: min(16rem, var(--popup-room));
	}

	.options {
		display: none;
	}

	.composer-card {
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-card);
		background: var(--canvas);
		transition: border-color var(--motion-quick) var(--ease);
	}

	.composer-card.has-queue {
		border-radius: 0 0 var(--radius-card) var(--radius-card);
	}

	.composer-card:focus-within {
		border-color: var(--accent-text);
	}

	.composer-card[data-invalid="true"] {
		border-color: var(--failed-text);
	}

	textarea {
		display: block;
		width: 100%;
		min-height: 5rem;
		max-height: 16rem;
		resize: vertical;
		border: 0;
		border-radius: var(--radius-card) var(--radius-card) 0 0;
		background: transparent;
		color: var(--text);
		caret-color: var(--accent-text);
		padding: var(--space-3) var(--space-3) var(--space-2);
		line-height: var(--leading-body);
	}

	.composer-card :global(.chips) {
		padding-inline: var(--space-3);
	}

	.keywords {
		margin: var(--space-2) var(--space-3) 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.composer-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		border-block-start: var(--border-width) solid var(--line);
		padding: var(--space-2) var(--space-3);
	}

	.composer-pickers {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
		min-width: 0;
	}

	.picker-slot {
		position: relative;
	}

	.picker-text {
		white-space: normal;
		overflow-wrap: anywhere;
	}

	.picker-slot,
	.composer-pickers button {
		max-width: 100%;
		min-width: 0;
	}

	.picker-menu {
		position: absolute;
		inset-inline-start: 0;
		inset-block-end: calc(100% + var(--space-1));
		z-index: 14;
		display: grid;
		justify-items: stretch;
		gap: var(--space-1);
		min-width: 10rem;
		border: var(--border-width) solid var(--strong);
		border-radius: calc(var(--radius-control) + var(--space-1) + var(--border-width));
		background: var(--surface);
		padding: var(--space-1);
	}

	.picker-mark {
		margin-inline-start: var(--space-2);
		color: var(--accent-text);
	}

	.outer-sandbox-indicator {
		display: inline-flex;
		align-items: center;
		min-height: var(--tag-height);
		padding: 0 var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
		color: var(--dim);
		font-family: var(--face-text);
		font-size: var(--size-caption);
		letter-spacing: var(--tracking-caption);
		line-height: var(--leading-tight);
		white-space: nowrap;
	}

	.composer-meta {
		display: flex;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.composer-meta p,
	.error {
		margin: var(--space-2) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.error {
		min-height: 1.5em;
		color: var(--failed-text);
	}

	.actions {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-inline-start: auto;
	}

	.composer.deciding {
		flex: 0 1 auto;
		min-height: calc(var(--control-height) * 2 + var(--space-2));
		max-height: 40dvh;
		overflow-y: auto;
		padding: var(--space-2) var(--space-4);
	}

	.deciding textarea {
		height: var(--control-height);
		min-height: var(--control-height);
		max-height: var(--control-height-coarse);
		resize: none;
		padding: var(--space-1) var(--space-2);
	}

	@media (pointer: coarse) {
		.deciding textarea {
			height: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}
	}

	.deciding label {
		margin-block-end: var(--space-1);
	}

	.deciding .composer-bar {
		padding: var(--space-1) var(--space-2);
	}

	@media (max-width: 48rem), (max-height: 30rem) {
		.composer {
			padding: var(--space-2) var(--space-4);
		}

		label {
			margin-block-end: var(--space-1);
		}

		textarea {
			height: 4rem;
			min-height: 4rem;
			padding: var(--space-2) var(--space-3);
		}

		.composer-bar {
			padding: var(--space-1) var(--space-2);
			gap: var(--space-1);
		}

		.options {
			display: inline-flex;
		}

		.composer-pickers:not(.expanded) {
			display: none;
		}

		.composer-pickers.expanded {
			flex-basis: 100%;
		}

		.composer-meta p {
			margin-block-start: var(--space-1);
		}

		.error:empty {
			min-height: 0;
			margin: 0;
		}

		.actions {
			gap: var(--space-2);
		}
	}

	@media (max-height: 30rem) {
		.composer:not(.deciding) {
			padding-block: var(--space-1);
		}

		.composer:not(.deciding) form {
			display: grid;
			grid-template-columns: auto minmax(0, 1fr);
			column-gap: var(--space-3);
		}

		.composer:not(.deciding) .composer-meta {
			grid-area: 1 / 2;
			justify-content: end;
		}

		.composer:not(.deciding) .composer-meta p {
			margin: 0;
		}

		.composer:not(.deciding) :is(.history-search, .composer-card-wrap, .error) {
			grid-column: 1 / -1;
		}

		.composer:not(.deciding) .composer-card {
			display: flex;
			align-items: center;
			flex-wrap: wrap;
		}

		.composer:not(.deciding) textarea {
			flex: 1 1 12rem;
			min-width: 0;
			height: var(--control-height-coarse);
			min-height: var(--control-height-coarse);
		}

		.composer:not(.deciding) .composer-bar {
			padding-block: 0;
			border: 0;
		}

		.composer-popup :global(li) {
			padding-block: var(--space-1);
		}
	}
</style>
