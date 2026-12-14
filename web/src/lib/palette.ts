import {
	type PanelKind,
	panelsRefusedWhileRunning,
	slashCommands,
} from "./commands";
import { stateKey, stateWords, threadTitle } from "./labels";
import { isThreadWaiting, projectKey, projectLabels } from "./sidebar";
import type { ThreadSummary } from "./types";

export interface FuzzyMatch {
	readonly score: number;
	readonly indices: readonly number[];
}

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
			readonly indices: readonly number[];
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
			readonly indices: readonly number[];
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

const panelTitles: Readonly<Record<PanelKind, string>> = {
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
	preset: "Choose preset",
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
					command.name === "run" ? "Run recipe" : panelTitles[command.panel],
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

function isBoundary(text: string, index: number): boolean {
	if (index === 0) return true;
	const prev = text[index - 1] ?? "";
	const curr = text[index] ?? "";
	if (" /-_.:".includes(prev)) return true;
	return prev >= "a" && prev <= "z" && curr >= "A" && curr <= "Z";
}

export function fuzzyMatch(query: string, target: string): FuzzyMatch | null {
	const needle = query.trim().toLowerCase().replace(/\s+/g, "");
	if (needle === "") return { score: 0, indices: [] };
	const lower = target.toLowerCase();
	const indices: number[] = [];
	let score = 0;
	let cursor = 0;
	let streak = 0;

	for (let q = 0; q < needle.length; q += 1) {
		const ch = needle[q] as string;
		const found = lower.indexOf(ch, cursor);
		if (found === -1) return null;
		indices.push(found);
		if (found === cursor && q > 0) {
			streak += 1;
			score += 12 + streak * 4;
		} else {
			streak = 0;
			score += 2;
		}
		if (isBoundary(target, found)) score += 10;
		if (found === 0) score += 8;
		cursor = found + 1;
	}

	if (lower.startsWith(needle)) score += 25;
	score -= Math.min(target.length - needle.length, 30) * 0.25;
	return { score, indices };
}

export function highlightSegments(
	text: string,
	indices: readonly number[],
): readonly TextSegment[] {
	if (text === "") return [];
	if (indices.length === 0) return [{ text, matched: false }];
	const matchedSet = new Set(indices);
	const segments: TextSegment[] = [];
	let currentText = "";
	let currentMatched = matchedSet.has(0);

	for (let index = 0; index < text.length; index += 1) {
		const isMatched = matchedSet.has(index);
		const char = text[index] ?? "";
		if (isMatched === currentMatched) {
			currentText += char;
		} else {
			if (currentText !== "") {
				segments.push({ text: currentText, matched: currentMatched });
			}
			currentText = char;
			currentMatched = isMatched;
		}
	}
	if (currentText !== "") {
		segments.push({ text: currentText, matched: currentMatched });
	}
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

export function buildPaletteGroups(
	query: string,
	ctx: PaletteContext,
): readonly PaletteGroup[] {
	const trimmed = query.trim();
	const matchedCommands: {
		entry: PaletteEntry;
		score: number;
		order: number;
	}[] = [];

	paletteCommands.forEach((command, order) => {
		if (
			trimmed.startsWith("/") &&
			!(command.action.kind === "exit" && trimmed === "/exit")
		)
			return;
		const titleHit = fuzzyMatch(trimmed, command.title);
		const keywordHit =
			titleHit === null ? fuzzyMatch(trimmed, command.keywords) : null;
		const hit = titleHit ?? keywordHit;
		if (hit === null) return;
		const precondition = commandPrecondition(command, ctx);
		const penalty = precondition === null ? 0 : -4;
		matchedCommands.push({
			order,
			score: (titleHit !== null ? hit.score + 10 : hit.score) + penalty,
			entry: {
				kind: "command",
				id: command.id,
				title: command.title,
				summary: command.summary,
				shortcut: command.shortcut,
				precondition,
				indices: titleHit !== null ? titleHit.indices : [],
				action: command.action,
			},
		});
	});

	if (trimmed !== "") {
		matchedCommands.sort((a, b) => b.score - a.score || a.order - b.order);
	}

	const keys = ctx.threads.map((thread) => projectKey(thread.cwd));
	const labels = projectLabels(keys);
	const matchedThreads: {
		entry: PaletteEntry;
		score: number;
		priority: number;
		order: number;
	}[] = [];

	ctx.threads.forEach((thread, order) => {
		const title = threadTitle(thread);
		const project = labels.get(projectKey(thread.cwd)) ?? "Workspace";
		const titleHit = fuzzyMatch(trimmed, title);
		const metaHit =
			titleHit === null
				? fuzzyMatch(trimmed, `${project} ${thread.preview} ${thread.id}`)
				: null;
		const hit = titleHit ?? metaHit;
		if (hit === null) return;
		const open = thread.id === ctx.activeThreadId;
		const waiting = isThreadWaiting(thread, ctx.waitingThreadIds);
		const priority = open ? 2 : waiting ? 1 : 0;
		matchedThreads.push({
			order,
			priority,
			score: (titleHit !== null ? hit.score + 10 : hit.score) + priority * 2,
			entry: {
				kind: "thread",
				id: `thread:${thread.id}`,
				threadId: thread.id,
				title,
				project,
				stateWord: threadStateWord(thread, waiting, ctx.completedThreadIds),
				open,
				waiting,
				indices: titleHit !== null ? titleHit.indices : [],
			},
		});
	});

	if (trimmed === "") {
		matchedThreads.sort((a, b) => b.priority - a.priority || a.order - b.order);
	} else {
		matchedThreads.sort((a, b) => b.score - a.score || a.order - b.order);
	}

	const groups: PaletteGroup[] = [];
	if (matchedCommands.length > 0) {
		groups.push({
			id: "commands",
			label: "Commands",
			entries: matchedCommands.map((item) => item.entry),
		});
	}
	if (matchedThreads.length > 0) {
		groups.push({
			id: "threads",
			label: "Threads",
			entries: matchedThreads.map((item) => item.entry),
		});
	}
	return groups;
}
