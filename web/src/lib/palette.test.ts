import { describe, expect, test } from "vitest";
import {
	buildPaletteGroups,
	commandPrecondition,
	highlightSegments,
	type PaletteContext,
	paletteCommands,
} from "#lib/palette.ts";
import type { ThreadSummary } from "#lib/types.ts";

function thread(
	id: string,
	overrides: Partial<ThreadSummary> = {},
): ThreadSummary {
	return {
		id,
		title: `Thread ${id}`,
		preview: "",
		status: "idle",
		updatedAt: 1,
		model: null,
		cwd: "/work/app",
		...overrides,
	};
}

const idle: PaletteContext = {
	connected: true,
	activeThreadId: null,
	running: false,
	threads: [],
	waitingThreadIds: new Set(),
	threadTurnOutcomes: new Map(),
};

function threadIds(query: string, titles: readonly string[]): string[] {
	const groups = buildPaletteGroups(query, {
		...idle,
		threads: titles.map((title, index) => thread(`t${index}`, { title })),
	});
	return (
		groups
			.find((group) => group.id === "threads")
			?.entries.map((entry) => (entry.kind === "thread" ? entry.title : "")) ??
		[]
	);
}

describe("palette ranking and highlight segments", () => {
	test("orders thread hits by prefix, then substring, then subsequence", () => {
		expect(
			threadIds("mod", ["my old draft", "a model", "model notes"]),
		).toEqual(["model notes", "a model", "my old draft"]);
	});

	test("finds an in-order abbreviation but not a one-letter typo", () => {
		expect(threadIds("abc", ["a_b_c", "unrelated"])).toEqual(["a_b_c"]);
		expect(threadIds("mdoel", ["model"])).toEqual([]);
	});

	test("an unavailable prefix match ranks above an available subsequence", () => {
		const groups = buildPaletteGroups("sw", { ...idle, connected: false });
		const ids =
			groups
				.find((group) => group.id === "commands")
				?.entries.map((entry) => entry.id) ?? [];
		expect(ids).toContain("cmd:model");
		expect(ids.indexOf("cmd:model")).toBeLessThan(ids.indexOf("cmd:help"));
	});

	test("an unavailable command never outranks an available one with an equal score", () => {
		const groups = buildPaletteGroups("thread", { ...idle, connected: false });
		const entries =
			groups.find((group) => group.id === "commands")?.entries ?? [];
		const unavailable = entries.map((entry) =>
			entry.kind === "command" && entry.precondition !== null ? 1 : 0,
		);
		expect(unavailable).toContain(1);
		expect(unavailable).toContain(0);
		expect(unavailable).toEqual([...unavailable].sort());
	});

	test("marks title matches only and counts an astral character as one scalar", () => {
		const groups = buildPaletteGroups("mod", {
			...idle,
			threads: [thread("t1", { title: "\u{1F600} model" })],
		});
		const entry = groups.find((group) => group.id === "threads")?.entries[0];
		expect(entry?.kind === "thread" ? entry.spans : null).toEqual([
			{ start: 2, end: 5 },
		]);
		const keywordOnly = buildPaletteGroups("navigation", idle)
			.find((group) => group.id === "commands")
			?.entries.find((candidate) => candidate.id === "cmd:toggle-sidebar");
		expect(keywordOnly?.kind === "command" ? keywordOnly.spans : null).toEqual(
			[],
		);
	});

	test("splits highlighted segments around matched scalar spans", () => {
		expect(
			highlightSegments("Switch model", [
				{ start: 0, end: 1 },
				{ start: 7, end: 10 },
			]),
		).toEqual([
			{ text: "S", matched: true },
			{ text: "witch ", matched: false },
			{ text: "mod", matched: true },
			{ text: "el", matched: false },
		]);
	});

	test("converts scalar spans to UTF-16 offsets after an astral character", () => {
		expect(
			highlightSegments("\u{1F600} model", [{ start: 2, end: 5 }]),
		).toEqual([
			{ text: "\u{1F600} ", matched: false },
			{ text: "mod", matched: true },
			{ text: "el", matched: false },
		]);
	});
});

describe("palette command preconditions and grouping", () => {
	test.each([
		{ connected: false, activeThreadId: "t1", label: "Needs connection" },
		{ connected: true, activeThreadId: null, label: "Needs active thread" },
	])(
		"blocks Clear model context: $label",
		({ connected, activeThreadId, label }) => {
			const clear = paletteCommands.find((cmd) => cmd.id === "cmd:clear");
			if (clear === undefined) {
				throw new Error("missing Clear model context");
			}
			expect(
				commandPrecondition(clear, {
					connected,
					activeThreadId,
					running: false,
				}),
			).toBe(label);
		},
	);
	test("labels commands needing active or idle threads", () => {
		const fork = paletteCommands.find((cmd) => cmd.id === "cmd:fork");
		const start = paletteCommands.find((cmd) => cmd.id === "cmd:new");
		if (fork === undefined || start === undefined) {
			throw new Error("missing expected palette commands");
		}

		expect(
			commandPrecondition(fork, {
				connected: true,
				activeThreadId: null,
				running: false,
			}),
		).toBe("Needs active thread");
		expect(
			commandPrecondition(fork, {
				connected: true,
				activeThreadId: "t1",
				running: true,
			}),
		).toBe("Needs idle thread");
		expect(
			commandPrecondition(fork, {
				connected: true,
				activeThreadId: "t1",
				running: false,
			}),
		).toBeNull();
		expect(
			commandPrecondition(start, {
				connected: false,
				activeThreadId: null,
				running: false,
			}),
		).toBe("Needs connection");
	});

	test("offers the exit action offline with no thread and no precondition", () => {
		const exit = paletteCommands.find((cmd) => cmd.id === "cmd:exit");
		expect(exit?.action).toEqual({ kind: "exit" });
		expect(exit?.shortcut).toBe("/exit");
		expect(
			commandPrecondition(exit as NonNullable<typeof exit>, {
				connected: false,
				activeThreadId: null,
				running: true,
			}),
		).toBeNull();

		const groups = buildPaletteGroups("/exit", {
			connected: false,
			activeThreadId: null,
			running: true,
			threads: [],
			waitingThreadIds: new Set(),
			threadTurnOutcomes: new Map(),
		});
		const commands = groups.find((group) => group.id === "commands");
		expect(commands?.entries).toHaveLength(1);
		expect(commands?.entries[0]?.kind).toBe("command");
		if (commands?.entries[0]?.kind === "command") {
			expect(commands.entries[0].id).toBe("cmd:exit");
			expect(commands.entries[0].action).toEqual({ kind: "exit" });
		}
	});

	test("hides panel commands behind a slash query but keeps the exit action reachable only by exact /exit", () => {
		const ctx = {
			connected: true,
			activeThreadId: "t1",
			running: false,
			threads: [],
			waitingThreadIds: new Set<string>(),
			threadTurnOutcomes: new Map(),
		};
		const commandIds = (query: string) =>
			buildPaletteGroups(query, ctx)
				.find((group) => group.id === "commands")
				?.entries.map((entry) => (entry.kind === "command" ? entry.id : "")) ??
			[];

		expect(commandIds("/mod")).toEqual([]);
		expect(commandIds("/ex")).toEqual([]);
		expect(commandIds("/exit")).toEqual(["cmd:exit"]);
		expect(commandIds("/exit e")).toEqual([]);
		expect(commandIds("/run")).toEqual([]);
		expect(commandIds("exit")).toContain("cmd:exit");
	});

	test("groups Commands and Threads with open and waiting threads surfaced first", () => {
		const groups = buildPaletteGroups("", {
			connected: true,
			activeThreadId: "t2",
			running: false,
			threads: [
				thread("t1", { title: "Older work" }),
				thread("t2", { title: "Active work" }),
				thread("t3", { title: "Waiting task" }),
			],
			waitingThreadIds: new Set(["t3"]),
			threadTurnOutcomes: new Map([["t1", "completed" as const]]),
		});
		expect(groups.map((group) => group.label)).toEqual(["Commands", "Threads"]);
		const threadEntries = groups[1]?.entries ?? [];
		expect(
			threadEntries.map((entry) =>
				entry.kind === "thread"
					? [entry.threadId, entry.open, entry.stateWord]
					: null,
			),
		).toEqual([
			["t2", true, "Ready"],
			["t3", false, "Waiting"],
			["t1", false, "Done"],
		]);
	});
});
