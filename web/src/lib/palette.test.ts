import { describe, expect, test } from "vitest";
import {
	buildPaletteGroups,
	commandPrecondition,
	fuzzyMatch,
	highlightSegments,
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

describe("fuzzy matcher and highlight segments", () => {
	test("matches subsequences and ranks prefix and boundary hits higher", () => {
		const prefix = fuzzyMatch("mod", "model");
		const scattered = fuzzyMatch("mod", "my old draft");
		expect(prefix).not.toBeNull();
		expect(scattered).not.toBeNull();
		expect(prefix?.indices).toEqual([0, 1, 2]);
		expect((prefix?.score ?? 0) > (scattered?.score ?? 0)).toBe(true);
		expect(fuzzyMatch("zzz", "model")).toBeNull();
	});

	test("splits highlighted segments around matched character indices", () => {
		expect(highlightSegments("Switch model", [0, 7, 8, 9])).toEqual([
			{ text: "S", matched: true },
			{ text: "witch ", matched: false },
			{ text: "mod", matched: true },
			{ text: "el", matched: false },
		]);
	});
});

describe("palette command preconditions and grouping", () => {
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
			completedThreadIds: new Set(),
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
			completedThreadIds: new Set<string>(),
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
			completedThreadIds: new Set(["t1"]),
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
