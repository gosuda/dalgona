import {
	type PanelKind,
	panelsRefusedWhileRunning,
	slashCommands,
} from "./commands";
import type { Span } from "./completion";
import { stateKey, threadTitle } from "./labels";
import { stateWords } from "./language.generated";
import { type Ranked, rankItems } from "./rank-items";
import { isThreadWaiting, projectKey, projectLabels } from "./sidebar";
import type { ThreadSummary } from "./types";

export interface TextSegment {
	readonly text: string;
	readonly matched: boolean;
}

export type PaletteAction =
	| { readonly kind: "panel"; readonly panel: PanelKind }
	| { readonly kind: "exit" }
	| { readonly kind: "toggleSidebar" }
	| { readonly kind: "searchTranscript" }
	| { readonly kind: "toggleFilesDrawer" };

export interface PaletteCommandSpec {
	readonly id: string;
	readonly title: string;
	readonly summary: string;
	readonly shortcut: string | null;
	readonly keywords: string;
	readonly action: PaletteAction;
	readonly requiresConnected?: boolean;
	readonly requiresThread?: boolean;
	readonly requiresIdle?: boolean;
}

export interface PaletteContext {
	readonly connected: boolean;
	readonly activeThreadId: string | null;
	readonly running: boolean;
	readonly threads: readonly ThreadSummary[];
	readonly waitingThreadIds: ReadonlySet<string>;
	readonly completedThreadIds: ReadonlySet<string>;
}

export type PaletteEntry =
	| {
			readonly kind: "command";
			readonly id: string;
			readonly title: string;
			readonly summary: string;
			readonly shortcut: string | null;
			readonly precondition: string | null;
			readonly spans: readonly Span[];
			readonly action: PaletteAction;
	  }
	| {
			readonly kind: "thread";
			readonly id: string;
			readonly threadId: string;
			readonly title: string;
			readonly project: string;
			readonly stateWord: string;
			readonly open: boolean;
			readonly waiting: boolean;
			readonly spans: readonly Span[];
	  };

export interface PaletteGroup {
	readonly id: "commands" | "threads";
	readonly label: string;
	readonly entries: readonly PaletteEntry[];
}

const threadRequiredPanels: ReadonlySet<PanelKind> = new Set([
	"clear",
	"compact",
	"fork",
	"tree",
	"rewind",
	"advisor",
	"mail",
	"review",
	"flow",
	"agents",
	"btw",
	"undo-files",
	"handoff",
	"copy",
]);

const connectionRequiredPanels: ReadonlySet<PanelKind> = new Set([
	"model",
	"settings",
	"login",
	"resume",
	"new",
	"clear",
	"compact",
	"fork",
	"tree",
	"rewind",
	"advisor",
	"mail",
	"review",
	"preset",
	"usage",
	"flow",
	"agents",
	"btw",
	"undo-files",
	"bug",
	"handoff",
	"copy",
	"mcp",
	"keywords",
]);

const panelTitles: Readonly<Partial<Record<PanelKind, string>>> = {
	model: "Switch model",
	settings: "Open settings",
	login: "Manage provider login",
	resume: "Open an earlier thread",
	new: "Start a new thread",
	clear: "Clear model context",
	compact: "Compact thread",
	fork: "Fork thread at a turn",
	tree: "Switch thread branch",
	rewind: "Rewind to a turn",
	advisor: "Advisor controls",
	mail: "Mail status",
	review: "Review changes",
	keys: "Show keyboard shortcuts",
	usage: "Usage and quotas",
	flow: "Inspect symbol callers",
	agents: "Subagent topology",
	btw: "Ask a side question",
	"undo-files": "Undo file edits",
	bug: "Report a bug",
	handoff: "Hand off thread",
	copy: "Copy or export thread",
	mcp: "MCP servers",
	keywords: "Prompt keywords",
	sandbox: "Sandbox",
};

export const paletteCommands: readonly PaletteCommandSpec[] = [
	...slashCommands.flatMap((command): PaletteCommandSpec[] => {
		if (command.panel === null) return [];
		const shortcut = command.panel === "keys" ? "?" : `/${command.name}`;
		return [
			{
				id: `cmd:${command.name}`,
				title:
					command.name === "run"
						? "Run recipe"
						: (panelTitles[command.panel] ?? command.summary),
				summary: command.summary,
				shortcut,
				keywords: `/${command.name} ${command.name} ${command.summary}`,
				action: { kind: "panel", panel: command.panel },
				requiresConnected: connectionRequiredPanels.has(command.panel),
				requiresThread:
					command.name === "run"
						? false
						: threadRequiredPanels.has(command.panel),
				requiresIdle:
					command.name === "run"
						? true
						: panelsRefusedWhileRunning[command.panel] === true,
			},
		];
	}),
	{
		id: "cmd:exit",
		title: "Exit the web client",
		summary: "Disconnect this client and stop automatic reconnects",
		shortcut: "/exit",
		keywords: "/exit exit",
		action: { kind: "exit" },
	},
	{
		id: "cmd:toggle-sidebar",
		title: "Toggle sidebar",
		summary: "Collapse or expand thread navigation",
		shortcut: "Ctrl+B",
		keywords: "sidebar navigation drawer threads collapse hide show",
		action: { kind: "toggleSidebar" },
	},
	{
		id: "cmd:search-transcript",
		title: "Search transcript",
		summary: "Find text inside the open thread",
		shortcut: "Ctrl+F",
		keywords: "find search transcript grep",
		action: { kind: "searchTranscript" },
		requiresThread: true,
	},
	{
		id: "cmd:changed-files",
		title: "Toggle changed files",
		summary: "Inspect diffs from the open thread",
		shortcut: "Ctrl+Shift+D",
		keywords: "diff files changes drawer review",
		action: { kind: "toggleFilesDrawer" },
		requiresThread: true,
	},
];

function scalarOffsets(text: string): readonly number[] {
	const offsets: number[] = [];
	let offset = 0;
	for (const scalar of text) {
		offsets.push(offset);
		offset += scalar.length;
	}
	offsets.push(offset);
	return offsets;
}

export function highlightSegments(
	text: string,
	spans: readonly Span[],
): readonly TextSegment[] {
	const segments: TextSegment[] = [];
	const offsets = scalarOffsets(text);
	let cursor = 0;
	const advance = (end: number, matched: boolean): void => {
		if (end <= cursor) return;
		segments.push({ text: text.slice(cursor, end), matched });
		cursor = end;
	};
	for (const span of spans) {
		advance(offsets[span.start] ?? text.length, false);
		advance(offsets[span.end] ?? text.length, true);
	}
	advance(text.length, false);
	return segments;
}

export function commandPrecondition(
	command: PaletteCommandSpec,
	ctx: Pick<PaletteContext, "connected" | "activeThreadId" | "running">,
): string | null {
	if (command.requiresConnected && !ctx.connected) {
		return "Needs connection";
	}
	if (command.requiresThread && ctx.activeThreadId === null) {
		return "Needs active thread";
	}
	if (command.requiresIdle && ctx.running) {
		return "Needs idle thread";
	}
	return null;
}

function threadStateWord(
	thread: ThreadSummary,
	waiting: boolean,
	completedThreadIds: ReadonlySet<string>,
): string {
	if (waiting) return stateWords.awaitingApproval;
	const key = stateKey(thread.status, thread.activeFlags);
	if (key === null) return thread.status;
	if (key === "idle" && completedThreadIds.has(thread.id)) {
		return stateWords.completed;
	}
	return stateWords[key];
}

function titleSpans<T>(ranked: Ranked<T>): readonly Span[] {
	return ranked.match.field === 0 ? ranked.match.spans : [];
}

function commandEntries(
	trimmed: string,
	ctx: PaletteContext,
): readonly PaletteEntry[] {
	const slashQuery = trimmed.startsWith("/");
	const eligible = paletteCommands.filter(
		(command) =>
			!slashQuery || (command.action.kind === "exit" && trimmed === "/exit"),
	);
	const hits = rankItems(trimmed, eligible, (command) => [
		command.title,
		command.keywords,
	]).map((ranked) => ({
		ranked,
		precondition: commandPrecondition(ranked.item, ctx),
	}));
	if (trimmed !== "") {
		hits.sort(
			(a, b) =>
				b.ranked.match.score - a.ranked.match.score ||
				Number(a.precondition !== null) - Number(b.precondition !== null) ||
				a.ranked.match.field - b.ranked.match.field ||
				a.ranked.match.index - b.ranked.match.index,
		);
	}
	return hits.map(({ ranked, precondition }) => ({
		kind: "command",
		id: ranked.item.id,
		title: ranked.item.title,
		summary: ranked.item.summary,
		shortcut: ranked.item.shortcut,
		precondition,
		spans: titleSpans(ranked),
		action: ranked.item.action,
	}));
}

function threadEntries(
	trimmed: string,
	ctx: PaletteContext,
): readonly PaletteEntry[] {
	const labels = projectLabels(
		ctx.threads.map((thread) => projectKey(thread.cwd)),
	);
	const hits = rankItems(trimmed, ctx.threads, (thread) => [
		threadTitle(thread),
		labels.get(projectKey(thread.cwd)) ?? "Workspace",
		thread.preview,
		thread.id,
	]).map((ranked) => {
		const open = ranked.item.id === ctx.activeThreadId;
		const waiting = isThreadWaiting(ranked.item, ctx.waitingThreadIds);
		return { ranked, open, waiting, priority: open ? 2 : waiting ? 1 : 0 };
	});
	hits.sort(
		(a, b) =>
			(trimmed === "" ? 0 : b.ranked.match.score - a.ranked.match.score) ||
			b.priority - a.priority ||
			a.ranked.match.field - b.ranked.match.field ||
			a.ranked.match.index - b.ranked.match.index,
	);
	return hits.map(({ ranked, open, waiting }) => ({
		kind: "thread",
		id: `thread:${ranked.item.id}`,
		threadId: ranked.item.id,
		title: threadTitle(ranked.item),
		project: labels.get(projectKey(ranked.item.cwd)) ?? "Workspace",
		stateWord: threadStateWord(ranked.item, waiting, ctx.completedThreadIds),
		open,
		waiting,
		spans: titleSpans(ranked),
	}));
}

export function buildPaletteGroups(
	query: string,
	ctx: PaletteContext,
): readonly PaletteGroup[] {
	const trimmed = query.trim();
	const commands = commandEntries(trimmed, ctx);
	const threads = threadEntries(trimmed, ctx);
	const groups: PaletteGroup[] = [];
	if (commands.length > 0) {
		groups.push({ id: "commands", label: "Commands", entries: commands });
	}
	if (threads.length > 0) {
		groups.push({ id: "threads", label: "Threads", entries: threads });
	}
	return groups;
}
