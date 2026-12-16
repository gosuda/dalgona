import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, type Mock, test, vi } from "vitest";
import Transcript from "#lib/components/Transcript.svelte";
import { emptyTranscript, itemKey, reduceNotification } from "#lib/reducer.ts";
import type { OutputPage, TranscriptItem, TurnStatus } from "#lib/types.ts";

function props(items: readonly TranscriptItem[]) {
	return {
		threadId: "thread-1",
		items,
		turnStatus: "inProgress" as const,
		error: null,
		plan: null,
		turnReview: null,
		connected: true,
		loading: false,
		awaitingApproval: new Set<string>(),
		childThreadIds: [],
		threads: [],
		userAgent: null,
		starting: false,
		onOpenThread: vi.fn(),
		onStart: vi.fn(),
		readOutput: vi.fn(),
	};
}

function reply(id: string, text: string, complete: boolean): TranscriptItem {
	return { id, kind: "agentMessage", text, complete };
}

interface AnnounceInput {
	turnStatus?: TurnStatus | null;
	error?: string | null;
	retryRemainingMs?: number | null;
	awaitingApproval?: ReadonlySet<string>;
	loading?: boolean;
	reviewNote?: string | null;
}

interface AnnounceCase {
	name: string;
	input: AnnounceInput;
	want: string;
}

function scrolledAwayPage(scrollTop: number): () => void {
	const page = document.scrollingElement;
	if (page === null) throw new Error("no scrolling element");
	Object.defineProperty(page, "scrollHeight", {
		configurable: true,
		value: 5000,
	});
	Object.defineProperty(page, "clientHeight", {
		configurable: true,
		value: 800,
	});
	Object.defineProperty(page, "scrollTop", {
		configurable: true,
		writable: true,
		value: scrollTop,
	});
	return () => {
		Reflect.deleteProperty(page, "scrollHeight");
		Reflect.deleteProperty(page, "clientHeight");
		Reflect.deleteProperty(page, "scrollTop");
	};
}

function recorder() {
	const announced: string[] = [];
	const onAnnounce = (text: string): void => {
		announced.push(text);
	};
	return { announced, onAnnounce };
}

afterEach(cleanup);

test("no open thread offers a choice of existing or new threads", () => {
	render(Transcript, {
		props: { ...props([]), threadId: null, turnStatus: null },
	});
	expect(
		screen.getByRole("heading", {
			name: "Pick a thread or start a new one",
		}),
	).toBeDefined();
});

test("connected empty workspace explains where earlier threads appear", () => {
	render(Transcript, {
		props: { ...props([]), threadId: null, turnStatus: null },
	});
	expect(screen.getByText("Earlier threads appear in the list.")).toBeDefined();
});

async function paintedDeltaReads(length: number): Promise<number> {
	const history = Array.from(
		{ length },
		(_, i): TranscriptItem => ({
			id: `old${i}`,
			kind: "contextCompaction",
		}),
	);
	history.push({ ...reply("live", "start", false), turnId: "turn" });
	let reads = 0;
	const items = new Proxy(history, {
		get(target, key, receiver) {
			if (typeof key === "string" && Number(key) < target.length) reads++;
			return Reflect.get(target, key, receiver);
		},
	});
	const state = {
		...emptyTranscript("thread-1"),
		items,
		itemIndex: new Map([[itemKey("turn", "live"), length]]),
	};
	const view = render(Transcript, { props: props(items) });
	const frames: FrameRequestCallback[] = [];
	vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) =>
		frames.push(callback),
	);
	try {
		reads = 0;
		const next = reduceNotification(state, {
			type: "delta",
			channel: "agent",
			threadId: "thread-1",
			turnId: "turn",
			itemId: "live",
			delta: "ed",
		});
		await view.rerender({ items: next.items });
		for (const callback of frames.slice()) callback(0);
		await tick();
		expect(
			view.container.querySelector(".items > li:last-child")?.textContent,
		).toContain("started");
		return reads;
	} finally {
		vi.unstubAllGlobals();
		view.unmount();
	}
}

test("painting one tail delta never copies or regroups a longer history", async () => {
	const counts = [await paintedDeltaReads(200), await paintedDeltaReads(2000)];
	expect(counts).toEqual([counts[0], counts[0]]);
	expect(counts[0]).toBeLessThan(20);
	expect(counts[0]).toBeGreaterThan(0);
});

test("stream bursts skip intermediate history scans and paint the newest delta", async () => {
	const history = Array.from({ length: 64 }, (_, i) =>
		reply(`old${i}`, `old ${i}`, true),
	);
	const { rerender } = render(Transcript, {
		props: props([...history, reply("live", "start", false)]),
	});
	const frames = new Map<number, FrameRequestCallback>();
	let id = 0;
	vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
		frames.set(++id, callback);
		return id;
	});
	vi.stubGlobal("cancelAnimationFrame", (handle: number) =>
		frames.delete(handle),
	);
	try {
		let reads = 0;
		for (const text of ["middle", "newest"]) {
			const snapshot = new Proxy([...history, reply("live", text, false)], {
				get(target, key, receiver) {
					if (typeof key === "string" && Number(key) < history.length) reads++;
					return Reflect.get(target, key, receiver);
				},
			});
			await rerender(props(snapshot));
		}
		expect(reads).toBeLessThan(history.length);
		for (const callback of [...frames.values()]) callback(0);
		await tick();
		expect(screen.getByText("newest")).toBeTruthy();
	} finally {
		vi.unstubAllGlobals();
	}
});

async function frames(count: number): Promise<void> {
	for (let index = 0; index < count; index += 1) {
		const { promise, resolve } = Promise.withResolvers<void>();
		requestAnimationFrame(() => resolve());
		await promise;
	}
}

const liveCall = {
	id: "shared",
	turnId: "turn",
	status: "inProgress",
	output: "first chunk",
	durationMs: null,
};
const liveCommand = {
	...liveCall,
	kind: "commandExecution" as const,
	command: "pwd",
	exitCode: null,
};
const liveTool = {
	...liveCall,
	kind: "toolCall" as const,
	name: "read",
	arguments: { path: "first.ts" },
};
const delivery = { threadId: "thread-1", turnId: liveCall.turnId };

async function openCall(target: RegExp | HTMLElement) {
	const toggle =
		target instanceof RegExp
			? screen.getByRole("button", { name: target, expanded: false })
			: target;
	await fireEvent.click(toggle);
	const row = toggle.closest("li");
	if (!row) throw new Error("Missing live call");
	await fireEvent.click(
		within(row).getByRole("button", { name: "Open full text" }),
	);
	const dialog = screen.getByRole("dialog");
	return (text: string) => {
		expect(screen.getByRole("button", { expanded: true })).toBe(toggle);
		expect(within(row).getByText(text)).toBeTruthy();
		expect(screen.getByRole("dialog")).toBe(dialog);
		expect(dialog.textContent).toContain(text);
		expect(dialog.textContent).not.toContain("sibling result");
	};
}

const collidingCalls = [
	{
		live: liveCommand,
		name: /pwd/u,
		sibling: { ...liveCommand, command: "date" },
		siblingName: /date/u,
	},
	{
		live: liveTool,
		name: /first\.ts/u,
		sibling: { ...liveTool, arguments: { path: "other.ts" } },
		siblingName: /other\.ts/u,
	},
];

test.each(collidingCalls)(
	"$live.kind keeps disclosure and full text when a collision arrives with completion",
	async ({ live, name, sibling }) => {
		const started = reduceNotification(emptyTranscript(delivery.threadId), {
			...delivery,
			type: "itemStarted",
			item: live,
		});
		const { rerender } = render(Transcript, {
			props: props(started.items),
		});
		const check = await openCall(name);
		check(live.output);
		const completed = { ...live, status: "completed", output: "final result" };
		const done = reduceNotification(started, {
			...delivery,
			type: "itemCompleted",
			item: completed,
		});
		const other = { ...sibling, status: "completed", output: "sibling result" };
		await rerender({ items: [other, ...done.items], turnStatus: "completed" });
		check(completed.output);
		await rerender({ items: [...done.items, other] });
		check(completed.output);
		await rerender({ items: [other] });
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(screen.queryByRole("button", { expanded: true })).toBeNull();
	},
);

test.each(collidingCalls)(
	"$live.kind closes disclosure and full text when a replay changes the invocation after a collision",
	async ({ live, name, sibling, siblingName }) => {
		const first = { ...live, status: "completed" };
		const other = { ...sibling, status: "completed" };
		const { rerender } = render(Transcript, {
			props: { ...props([first, other]), turnStatus: "completed" },
		});
		await rerender({ items: [structuredClone(first)] });
		const check = await openCall(name);
		check(first.output);

		await rerender({ items: [structuredClone(other)] });
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(screen.queryByRole("button", { expanded: true })).toBeNull();
		expect(screen.queryByText(other.output)).toBeNull();

		const checkOther = await openCall(siblingName);
		const replay = { ...structuredClone(other), output: "updated result" };
		await rerender({ items: [replay] });
		checkOther(replay.output);
	},
);

test.each(collidingCalls)(
	"$live.kind never transfers disclosure or full text to a returning sibling with the same invocation",
	async ({ live, name }) => {
		const first = { ...live, status: "completed" };
		const other = { ...first, output: "sibling result" };
		const { rerender } = render(Transcript, {
			props: { ...props([first, other]), turnStatus: "completed" },
		});
		const [toggle] = screen.getAllByRole("button", { name, expanded: false });
		if (!toggle) throw new Error("Missing first call");
		const check = await openCall(toggle);
		check(first.output);

		await rerender({ items: [first] });
		check(first.output);
		await rerender({ items: [other] });
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(screen.queryByRole("button", { expanded: true })).toBeNull();
		expect(screen.queryByText(other.output)).toBeNull();

		const collapsed = screen.getByRole("button", { name, expanded: false });
		await fireEvent.click(collapsed);
		expect(screen.getByText(other.output)).toBeTruthy();
		expect(screen.queryByText(first.output)).toBeNull();
	},
);

test.each(collidingCalls)(
	"$live.kind keeps focus and disclosure on the second copy when both copies receive one completion",
	async ({ live, name }) => {
		const started = reduceNotification(emptyTranscript(delivery.threadId), {
			...delivery,
			type: "itemStarted",
			item: live,
		});
		const { rerender } = render(Transcript, {
			props: props([...started.items, ...started.items]),
		});
		const [first, second] = screen.getAllByRole("button", { name });
		if (!second) throw new Error("Missing second call");
		second.focus();
		await fireEvent.click(second);
		expect(screen.getByText(live.output)).toBeTruthy();

		const completed = { ...live, status: "completed", output: "final result" };
		const done = reduceNotification(started, {
			...delivery,
			type: "itemCompleted",
			item: completed,
		});
		await rerender({
			items: [...done.items, ...done.items],
			turnStatus: "completed",
		});
		expect(document.activeElement).toBe(second);
		expect(screen.getAllByRole("button", { name })[1]).toBe(second);
		expect(screen.getByRole("button", { expanded: true })).toBe(second);
		expect(screen.getByRole("button", { expanded: false })).toBe(first);
		expect(screen.getByText(completed.output)).toBeTruthy();
		expect(screen.queryByText(live.output)).toBeNull();
	},
);

test("a duplicate live command keeps its open result through delta, replay and reorder but not a clone", async () => {
	const past = {
		...liveCommand,
		command: "date",
		status: "completed",
		output: "sibling result",
	};
	const state = {
		...emptyTranscript(delivery.threadId),
		items: [past, liveCommand, reply("later", "later", true)],
	};
	const { rerender } = render(Transcript, { props: props(state.items) });
	const check = await openCall(/pwd/u);
	const streamed = reduceNotification(state, {
		...delivery,
		type: "delta",
		channel: "command",
		itemId: liveCommand.id,
		delta: " and more",
	});
	await rerender({ items: streamed.items });
	await frames(1);
	await tick();
	check("first chunk and more");
	const replayed = reduceNotification(streamed, {
		...delivery,
		type: "itemStarted",
		item: { ...liveCommand },
	});
	await rerender({ items: replayed.items });
	await frames(1);
	await tick();
	check("first chunk and more");
	const completed = { ...liveCommand, status: "completed", output: "final" };
	const done = reduceNotification(replayed, {
		...delivery,
		type: "itemCompleted",
		item: completed,
	});
	await rerender({
		items: [...done.items.slice(1), past],
		turnStatus: "completed",
	});
	check(completed.output);
	await rerender({ items: [{ ...completed }, past] });
	expect(screen.queryByRole("dialog")).toBeNull();
	expect(screen.queryByRole("button", { expanded: true })).toBeNull();
});

test.each([
	{ insertion: "before", survivor: "incumbent" },
	{ insertion: "after", survivor: "incumbent" },
	{ insertion: "before", survivor: "newcomer" },
	{ insertion: "after", survivor: "newcomer" },
])(
	"after insertion $insertion, only the surviving $survivor keeps disclosure and full text",
	async ({ insertion, survivor }) => {
		const a = { ...liveCommand, status: "completed" };
		const b = { ...a, command: "date", output: "second chunk" };
		const { rerender } = render(Transcript, {
			props: { ...props([a]), turnStatus: "completed" },
		});
		await rerender({ items: insertion === "before" ? [b, a] : [a, b] });
		const chosen = survivor === "incumbent" ? a : b;
		const other = chosen === a ? b : a;
		const check = await openCall(chosen === a ? /pwd/u : /date/u);
		await rerender({ items: [chosen] });
		check(chosen.output);
		await rerender({ items: [{ ...other }] });
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(screen.queryByRole("button", { expanded: true })).toBeNull();
		const collapsed = screen.getByRole("button", { expanded: false });
		expect(collapsed.textContent).toContain(other.command);
		expect(screen.queryByText(other.output)).toBeNull();
	},
);

test("completion and reorder keep disclosure and full text on the second copy of a live command", async () => {
	const command = { ...liveCommand };
	const state = {
		...emptyTranscript(delivery.threadId),
		items: [command, command],
	};
	const { rerender } = render(Transcript, { props: props(state.items) });
	const [first, second] = screen.getAllByRole("button", {
		name: /pwd/u,
		expanded: false,
	});
	if (!second) throw new Error("Missing second command");
	const check = await openCall(second);
	check(command.output);

	const completed = { ...command, status: "completed", output: "final result" };
	const done = reduceNotification(state, {
		...delivery,
		type: "itemCompleted",
		item: completed,
	});
	for (const { items, openIndex } of [
		{ items: done.items, openIndex: 1 },
		{ items: done.items.toReversed(), openIndex: 0 },
	]) {
		await rerender({ items });
		await frames(1);
		await tick();
		check(completed.output);
		const toggles = screen.getAllByRole("button", { name: /pwd/u });
		expect(toggles[openIndex]).toBe(second);
		expect(screen.getByRole("button", { expanded: false })).toBe(first);
		expect(screen.queryByText(command.output)).toBeNull();
	}
	const survivor = done.items[1];
	if (!survivor) throw new Error("Missing completed command");
	await rerender({ items: [survivor] });
	await frames(1);
	await tick();
	check(completed.output);
	expect(screen.getByRole("button", { name: /pwd/u })).toBe(second);

	await rerender({ items: [command] });
	await frames(1);
	await tick();
	expect(screen.queryByRole("dialog")).toBeNull();
	expect(screen.queryByRole("button", { expanded: true })).toBeNull();
	expect(screen.queryByText(command.output)).toBeNull();
	await fireEvent.click(
		screen.getByRole("button", { name: /pwd/u, expanded: false }),
	);
	expect(screen.getByText(command.output)).toBeTruthy();
	expect(screen.queryByText(completed.output)).toBeNull();
});

test("appending after the same command twice preserves the chosen control and focus", async () => {
	const a = { ...liveCommand, status: "completed" };
	const c = { ...a, command: "date", output: "other result" };
	const { rerender } = render(Transcript, {
		props: { ...props([a, a]), turnStatus: "completed" },
	});
	const [first, second] = screen.getAllByRole("button", { name: /pwd/u });
	if (!second) throw new Error("Missing second command");
	second.focus();
	await fireEvent.click(second);
	await rerender({ items: [a, a, c] });
	expect(document.activeElement).toBe(second);
	expect(screen.getByRole("button", { expanded: true })).toBe(second);
	expect(screen.getByRole("button", { name: /pwd/u, expanded: false })).toBe(
		first,
	);
	expect(screen.getByText(a.output)).toBeTruthy();
	expect(screen.queryByText(c.output)).toBeNull();
});

test("Ask facts disappear while a previously unique call is ambiguous", async () => {
	const ask = { ...liveTool, name: "ask", status: "completed" };
	const questionFacts = new Map([
		[itemKey(ask.turnId, ask.id), { count: 2, resolution: "answered" }],
	]);
	const { rerender } = render(Transcript, {
		props: { ...props([ask]), questionFacts, turnStatus: "completed" },
	});
	expect(screen.getByText("2 questions")).toBeTruthy();
	await rerender({ items: [ask, { ...ask }] });
	expect(screen.queryByText("2 questions")).toBeNull();
	expect(screen.queryByText("Answered")).toBeNull();
	await rerender({ items: [ask] });
	expect(screen.getByText("2 questions")).toBeTruthy();
	await rerender({ items: [liveTool] });
	const check = await openCall(/first\.ts/u);
	await rerender({ items: [ask, liveTool] });
	check(liveTool.output);
	expect(screen.queryByText("2 questions")).toBeNull();
	await rerender({ items: [ask] });
	await rerender({ items: [{ ...liveTool }] });
	expect(screen.queryByRole("dialog")).toBeNull();
	expect(screen.queryByRole("button", { expanded: true })).toBeNull();
});

test("disclosure and review cannot transfer to a reordered replacement with duplicate IDs", async () => {
	const first = {
		kind: "commandExecution" as const,
		turnId: "turn",
		id: "same",
		command: "pwd",
		status: "completed",
		output: "first result",
		exitCode: 0,
		durationMs: null,
	};
	const second = { ...first, command: "date", output: "other result" };
	const { rerender } = render(Transcript, {
		props: { ...props([first, second]), turnStatus: "completed" },
	});
	const toggle = screen.getByRole("button", { name: /pwd/u });
	await fireEvent.click(toggle);
	const row = toggle.closest("li");
	if (!row) throw new Error("Missing command row");
	await fireEvent.click(
		within(row).getByRole("button", { name: "Open full text" }),
	);
	const dialog = screen.getByRole("dialog");
	expect(dialog.textContent).toContain(first.output);
	await rerender({ items: [second, first] });
	expect(screen.getByRole("button", { expanded: true })).toBe(toggle);
	expect(within(row).getByText(first.output)).toBeTruthy();
	expect(dialog.textContent).toContain(first.output);
	expect(dialog.textContent).not.toContain(second.output);
	await rerender({ items: [{ ...first }, { ...second }] });
	expect(screen.queryByRole("dialog")).toBeNull();
	expect(screen.queryByRole("button", { expanded: true })).toBeNull();
	expect(screen.queryByText(second.output)).toBeNull();
	await rerender({ items: [first, second] });
	expect(screen.queryByRole("dialog")).toBeNull();
});

test("a stale spill cannot request the next page or replace a reopened command", async () => {
	const command: TranscriptItem = {
		id: "same",
		kind: "commandExecution",
		command: "ls",
		output: "preview",
		status: "completed",
		exitCode: 0,
		durationMs: null,
		spill: { path: "blobs/same", bytes: 8, sha256: "0".repeat(64) },
	};
	const first = Promise.withResolvers<OutputPage>();
	const next = Promise.withResolvers<OutputPage>();
	const readOutput = vi
		.fn()
		.mockReturnValueOnce(first.promise)
		.mockResolvedValueOnce({ text: "new ", offset: 0, next: 4, total: 8 })
		.mockReturnValueOnce(next.promise)
		.mockResolvedValue({ text: "leak", offset: 4, next: 8, total: 8 });
	const { rerender } = render(Transcript, {
		props: { ...props([command]), readOutput },
	});
	await fireEvent.click(screen.getByRole("button", { name: "Open full text" }));
	expect(readOutput.mock.calls).toEqual([["same", 0]]);
	await rerender({ ...props([command]), threadId: "other", readOutput });
	await fireEvent.click(screen.getByRole("button", { name: "Open full text" }));
	next.resolve({ text: "data", offset: 4, next: 8, total: 8 });
	await screen.findByText("new data");
	first.resolve({ text: "old ", offset: 0, next: 4, total: 8 });
	await tick();
	expect(readOutput.mock.calls).toEqual([
		["same", 0],
		["same", 0],
		["same", 4],
	]);
	expect(document.querySelector("dialog")?.textContent).toContain("new data");
});

describe("transcript live regions", () => {
	test("streamed text is outside every live region", () => {
		const { container } = render(Transcript, {
			props: props([reply("m1", "partial answer", false)]),
		});
		const message = container.querySelector(".agent-message .prose");
		expect(message).not.toBeNull();
		expect(
			message?.closest("[role=log],[role=status],[role=alert],[aria-live]"),
		).toBeNull();
	});

	test("mounts no live region while it shows a failed turn and a waiting request", () => {
		const { container } = render(Transcript, {
			props: {
				...props([reply("m1", "partial answer", false)]),
				turnStatus: "failed",
				error: "upstream reset",
				awaitingApproval: new Set(["m1"]),
			},
		});
		const live = "[role=log],[role=status],[role=alert],[aria-live]";
		expect(container.querySelector(live)).toBeNull();
		container.insertAdjacentHTML("beforeend", '<p role="status"></p>');
		expect(container.querySelector(live)).not.toBeNull();
	});
});

describe("turn announcement", () => {
	test("announces a turn change once", async () => {
		const { announced, onAnnounce } = recorder();
		const view = render(Transcript, {
			props: { ...props([reply("m1", "one", false)]), onAnnounce },
		});
		await tick();
		for (const text of [
			"one two",
			"one two three",
			"one two three four",
			"one two three four five",
			"one two three four five six",
		]) {
			await view.rerender({
				...props([reply("m1", text, false)]),
				onAnnounce,
			});
		}
		expect(announced).toEqual(["Working"]);

		await view.rerender({
			...props([reply("m1", "one two three four five six", true)]),
			turnStatus: "completed",
			onAnnounce,
		});
		expect(announced).toEqual(["Working", "Done"]);
	});

	test("a retry countdown is announced once", async () => {
		const { announced, onAnnounce } = recorder();
		const view = render(Transcript, {
			props: { ...props([]), retryRemainingMs: 90000, onAnnounce },
		});
		await tick();
		for (const ms of [89000, 88000, 60000]) {
			await view.rerender({
				...props([]),
				retryRemainingMs: ms,
				onAnnounce,
			});
		}
		expect(announced).toEqual(["Rate limited, retrying"]);

		await view.rerender({ ...props([]), retryRemainingMs: 0, onAnnounce });
		expect(announced).toEqual(["Rate limited, retrying", "Working"]);
	});

	const cases: readonly AnnounceCase[] = [
		{
			name: "an interrupted turn",
			input: { turnStatus: "interrupted" },
			want: "Stopped",
		},
		{
			name: "a loading transcript",
			input: { turnStatus: null, loading: true },
			want: "Loading transcript…",
		},
		{ name: "no turn", input: { turnStatus: null }, want: "" },
	];

	test.each(cases)("announces $name", async ({ input, want }) => {
		const { announced, onAnnounce } = recorder();
		render(Transcript, {
			props: { ...props([]), ...input, onAnnounce },
		});
		await tick();
		expect(announced).toEqual([want]);
	});

	test("a waiting request outranks the review note", async () => {
		const { announced, onAnnounce } = recorder();
		render(Transcript, {
			props: {
				...props([]),
				turnStatus: "inProgress",
				awaitingApproval: new Set(["m1"]),
				reviewNote: "Failed: judge unreachable",
				onAnnounce,
			},
		});
		await tick();
		expect(announced).toEqual(["Waiting for your reply"]);
	});

	test("a failed turn outranks the review note", async () => {
		const { announced, onAnnounce } = recorder();
		render(Transcript, {
			props: {
				...props([]),
				turnStatus: "failed",
				error: "upstream reset",
				reviewNote: "Flagged: removed code",
				onAnnounce,
			},
		});
		await tick();
		expect(announced).toEqual(["Failed: upstream reset"]);
	});
});

describe("welcome start button", () => {
	test("is shown offline and does not start a thread when clicked", async () => {
		const onStart = vi.fn();
		render(Transcript, {
			props: { ...props([]), threadId: null, connected: false, onStart },
		});
		const button = screen.getByRole("button", { name: "Start thread" });
		expect(button.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(button);
		expect(onStart).not.toHaveBeenCalled();
	});

	test("keeps focus while a start is in flight", async () => {
		const onStart = vi.fn();
		render(Transcript, {
			props: { ...props([]), threadId: null, starting: true, onStart },
		});
		const button = screen.getByRole("button", { name: "Start thread" });
		button.focus();
		expect(button.hasAttribute("disabled")).toBe(false);
		expect(button.getAttribute("aria-disabled")).toBe("true");
		expect(document.activeElement).toBe(button);
		await fireEvent.click(button);
		expect(onStart).not.toHaveBeenCalled();
	});
});

describe("jump to latest", () => {
	interface StubbedScroller {
		readonly element: HTMLElement;
		readonly scrollTo: Mock<(options: ScrollToOptions) => void>;
	}

	function stubScroller(
		target?: HTMLElement,
		clientHeight = 500,
	): StubbedScroller {
		const transcript = target ?? document.getElementById("transcript");
		if (transcript === null) throw new Error("transcript section missing");
		transcript.style.overflowY = "auto";
		Object.defineProperty(transcript, "scrollHeight", {
			configurable: true,
			value: 2000,
		});
		Object.defineProperty(transcript, "clientHeight", {
			configurable: true,
			value: clientHeight,
		});
		Object.defineProperty(transcript, "scrollTop", {
			configurable: true,
			writable: true,
			value: 0,
		});
		const scrollTo = vi.fn(({ top }: ScrollToOptions) => {
			transcript.scrollTop = Math.min(Number(top), 2000 - clientHeight);
		});
		Object.defineProperty(transcript, "scrollTo", {
			configurable: true,
			value: scrollTo,
		});
		return { element: transcript, scrollTo };
	}

	test("click scrolls to the end and focuses the last row without moving the scroll", async () => {
		const { container } = render(Transcript, {
			props: props([
				reply("m1", "partial answer", false),
				reply("m2", "final answer", true),
			]),
		});
		const { element: transcript, scrollTo } = stubScroller();
		await fireEvent.scroll(transcript);
		const rows = container.querySelectorAll<HTMLElement>(".items > li");
		const row = rows[rows.length - 1];
		if (row === undefined) throw new Error("last row missing");
		const focus = vi.spyOn(row, "focus");
		const jump = screen.getByRole("button", { name: /Jump to latest/ });
		expect(transcript.contains(jump)).toBe(false);
		await fireEvent.click(jump);
		expect(scrollTo).toHaveBeenCalledWith({ top: 2000, behavior: "auto" });
		expect(document.activeElement).toBe(row);
		expect(focus).toHaveBeenCalledWith({ preventScroll: true });
	});

	test("observes an ancestor scroll box and preserves the reader's place across streaming", async () => {
		const target = document.createElement("div");
		document.body.append(target);
		const { element: ancestor } = stubScroller(target, 400);
		try {
			const { rerender, unmount } = render(Transcript, {
				target,
				props: props([reply("m1", "partial", false)]),
			});
			ancestor.scrollTop = 1100;
			await fireEvent.scroll(ancestor);
			expect(
				screen.getByRole("button", { name: "Jump to latest" }),
			).not.toBeNull();
			await rerender({
				...props([
					reply("m1", "finished", true),
					reply("m2", "second", true),
					reply("m3", "third", true),
				]),
			});
			expect(ancestor.scrollTop).toBe(1100);
			expect(
				screen.getByRole("button", { name: "Jump to latest · 2 new" }),
			).not.toBeNull();
			ancestor.scrollTop = 1590;
			await fireEvent.scroll(ancestor);
			expect(
				screen.queryByRole("button", { name: /Jump to latest/ }),
			).toBeNull();
			await rerender({
				...props([
					reply("m1", "finished", true),
					reply("m2", "second", true),
					reply("m3", "third", true),
					reply("m4", "fourth", true),
				]),
			});
			const { promise: frame, resolve: nextFrame } = Promise.withResolvers();
			requestAnimationFrame(nextFrame);
			await frame;
			expect(ancestor.scrollTop).toBe(1600);
			expect(
				screen.queryByRole("button", { name: /Jump to latest/ }),
			).toBeNull();
			unmount();
		} finally {
			target.remove();
		}
	});

	async function checkAwayAfterTurnFinished(
		stubOwner: (host: HTMLElement) => StubbedScroller,
	): Promise<void> {
		const target = document.createElement("div");
		const outside = document.createElement("button");
		document.body.append(target, outside);
		const jump = () => screen.queryByRole("button", { name: /Jump to latest/ });
		try {
			const { container, unmount } = render(Transcript, {
				target,
				props: {
					...props([reply("m1", "all of the answer", true)]),
					turnStatus: "completed",
				},
			});
			const { element: scroller } = stubOwner(target);
			outside.focus();
			scroller.scrollTop = 548;
			await fireEvent.scroll(scroller);
			expect(jump()?.textContent).toBe("Jump to latest");
			expect(document.activeElement).toBe(outside);
			await fireEvent.click(jump() as HTMLElement);
			expect(scroller.scrollTop).toBe(1500);
			expect(document.activeElement).toBe(
				container.querySelector(".items > li:last-child"),
			);
			expect(jump()).toBeNull();
			scroller.scrollTop = 300;
			await fireEvent.scroll(scroller);
			expect(jump()).not.toBeNull();
			unmount();
		} finally {
			target.remove();
			outside.remove();
		}
	}

	test("offers the button after the turn finished when the transcript itself scrolls", async () => {
		await checkAwayAfterTurnFinished(() => stubScroller());
	});

	test("offers the button after the turn finished when a scrolling ancestor owns the scroll", async () => {
		await checkAwayAfterTurnFinished((host) => stubScroller(host));
	});
});

describe("following the end", () => {
	interface GrowingScroller {
		readonly element: HTMLElement;
		readonly scrollTo: Mock<(options: ScrollToOptions) => void>;
		grow(by: number): void;
	}

	function growingScroller(clientHeight = 500): GrowingScroller {
		const transcript = document.getElementById("transcript");
		if (transcript === null) throw new Error("transcript section missing");
		let height = 1000;
		let top = 0;
		transcript.style.overflowY = "auto";
		Object.defineProperty(transcript, "scrollHeight", {
			configurable: true,
			get: () => height,
		});
		Object.defineProperty(transcript, "clientHeight", {
			configurable: true,
			value: clientHeight,
		});
		Object.defineProperty(transcript, "scrollTop", {
			configurable: true,
			get: () => top,
			set: (value: number) => {
				top = value;
			},
		});
		const scrollTo = vi.fn(({ top: to }: ScrollToOptions) => {
			top = Math.min(Number(to), height - clientHeight);
		});
		Object.defineProperty(transcript, "scrollTo", {
			configurable: true,
			value: scrollTo,
		});
		return {
			element: transcript,
			scrollTo,
			grow(by) {
				height += by;
			},
		};
	}

	const jump = () => screen.queryByRole("button", { name: /Jump to latest/ });

	test("output that arrives before the scroll event of the follow scroll keeps following", async () => {
		const first = reply("m1", "first", true);
		const { rerender } = render(Transcript, { props: props([first]) });
		const scroller = growingScroller();
		await frames(2);
		expect(scroller.scrollTo).toHaveBeenCalledWith({
			top: 1000,
			behavior: "auto",
		});
		scroller.grow(100);
		await fireEvent.scroll(scroller.element);
		expect(jump()).toBeNull();
		await rerender({ ...props([first, reply("m2", "second", true)]) });
		await frames(2);
		expect(scroller.scrollTo).toHaveBeenLastCalledWith({
			top: 1100,
			behavior: "auto",
		});
	});

	test("a reader who scrolls up from the end leaves it", async () => {
		render(Transcript, { props: props([reply("m1", "first", true)]) });
		const scroller = growingScroller();
		await frames(2);
		scroller.grow(100);
		scroller.element.scrollTop = 300;
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
	});

	test("output that arrived before the last scroll event no longer counts after it", async () => {
		render(Transcript, { props: props([reply("m1", "first", true)]) });
		const scroller = growingScroller();
		await frames(2);
		scroller.grow(400);
		await fireEvent.scroll(scroller.element);
		expect(jump()).toBeNull();
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
	});

	test("a reader who scrolls up after Jump to latest leaves the end it reached", async () => {
		render(Transcript, { props: props([reply("m1", "first", true)]) });
		const scroller = growingScroller();
		await frames(2);
		scroller.element.scrollTop = 100;
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
		scroller.grow(500);
		await fireEvent.click(jump() as HTMLElement);
		expect(scroller.element.scrollTop).toBe(1000);
		scroller.element.scrollTop = 700;
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
	});

	test("a reader who is away stays away while output grew and the scroll lands near the old end", async () => {
		render(Transcript, { props: props([reply("m1", "first", true)]) });
		const scroller = growingScroller();
		await frames(2);
		scroller.element.scrollTop = 100;
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
		scroller.grow(500);
		scroller.element.scrollTop = 480;
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
	});

	test("the end is within 32 px and no further", async () => {
		render(Transcript, { props: props([reply("m1", "first", true)]) });
		const scroller = growingScroller();
		await frames(2);
		scroller.element.scrollTop = 469;
		await fireEvent.scroll(scroller.element);
		expect(jump()).toBeNull();
		scroller.element.scrollTop = 467;
		await fireEvent.scroll(scroller.element);
		expect(jump()).not.toBeNull();
	});

	test("the height remembered from one scroll container does not count in another", async () => {
		render(Transcript, { props: props([reply("m1", "first", true)]) });
		const scroller = growingScroller();
		await frames(2);
		scroller.element.style.overflowY = "visible";
		const restore = scrolledAwayPage(200);
		try {
			await fireEvent.scroll(document);
			expect(jump()).not.toBeNull();
		} finally {
			restore();
		}
	});

	test("scrolls nothing while no thread is open", async () => {
		const scrollTo = vi.fn();
		const page = document.createElement("div");
		Object.defineProperty(page, "scrollTo", { value: scrollTo });
		const spy = vi
			.spyOn(document, "scrollingElement", "get")
			.mockReturnValue(page);
		try {
			render(Transcript, {
				props: { ...props([]), threadId: null, turnStatus: null },
			});
			await frames(2);
			expect(scrollTo).not.toHaveBeenCalled();
		} finally {
			spy.mockRestore();
		}
	});

	test("shows no Jump to latest while no thread is open", async () => {
		render(Transcript, {
			props: { ...props([]), threadId: null, turnStatus: null },
		});
		await frames(2);
		const restore = scrolledAwayPage(0);
		try {
			await fireEvent.scroll(document);
			await fireEvent.scroll(document);
			expect(jump()).toBeNull();
		} finally {
			restore();
		}
	});

	test("reopening a thread after none was open follows its end", async () => {
		const items = [reply("m1", "first", true)];
		const { rerender } = render(Transcript, { props: props(items) });
		await frames(2);
		await rerender({ ...props([]), threadId: null, turnStatus: null });
		await frames(2);
		const restore = scrolledAwayPage(0);
		try {
			await fireEvent.scroll(document);
			await fireEvent.scroll(document);
		} finally {
			restore();
		}
		await rerender({ ...props(items) });
		const scroller = growingScroller();
		await frames(2);
		expect(scroller.scrollTo).toHaveBeenCalledWith({
			top: 1000,
			behavior: "auto",
		});
		expect(jump()).toBeNull();
	});

	test("follows streaming deltas into the same item via ResizeObserver", async () => {
		const resizeHooks: Array<() => void> = [];
		const OriginalResizeObserver = globalThis.ResizeObserver;
		class StubResizeObserver {
			private readonly callback: ResizeObserverCallback;
			constructor(callback: ResizeObserverCallback) {
				this.callback = callback;
			}
			observe(target: Element): void {
				resizeHooks.push(() => {
					this.callback(
						[{ target } as ResizeObserverEntry],
						this as unknown as ResizeObserver,
					);
				});
			}
			unobserve(): void {}
			disconnect(): void {}
		}
		vi.stubGlobal("ResizeObserver", StubResizeObserver);
		try {
			const { rerender } = render(Transcript, {
				props: props([reply("m1", "hello", false)]),
			});
			const scroller = growingScroller();
			await frames(2);
			expect(scroller.scrollTo).toHaveBeenLastCalledWith({
				top: 1000,
				behavior: "auto",
			});

			scroller.grow(180);
			await rerender({
				...props([reply("m1", "hello world streaming more lines", false)]),
			});
			for (const hook of resizeHooks) hook();
			await frames(2);
			expect(scroller.scrollTo).toHaveBeenLastCalledWith({
				top: 1180,
				behavior: "auto",
			});
			expect(jump()).toBeNull();
		} finally {
			vi.stubGlobal("ResizeObserver", OriginalResizeObserver);
		}
	});

	test("disengages immediately on upward wheel from pixel zero and never fights the user during ResizeObserver growth", async () => {
		const resizeHooks: Array<() => void> = [];
		const OriginalResizeObserver = globalThis.ResizeObserver;
		class StubResizeObserver {
			private readonly callback: ResizeObserverCallback;
			constructor(callback: ResizeObserverCallback) {
				this.callback = callback;
			}
			observe(target: Element): void {
				resizeHooks.push(() => {
					this.callback(
						[{ target } as ResizeObserverEntry],
						this as unknown as ResizeObserver,
					);
				});
			}
			unobserve(): void {}
			disconnect(): void {}
		}
		vi.stubGlobal("ResizeObserver", StubResizeObserver);
		try {
			const { rerender } = render(Transcript, {
				props: props([reply("m1", "first chunk", false)]),
			});
			const scroller = growingScroller();
			await frames(2);
			const initialCalls = scroller.scrollTo.mock.calls.length;

			await fireEvent.wheel(scroller.element, { deltaY: -8 });
			expect(jump()).not.toBeNull();

			scroller.element.scrollTop = 492;
			await fireEvent.scroll(scroller.element);
			expect(jump()).not.toBeNull();

			scroller.grow(240);
			await rerender({
				...props([reply("m1", "first chunk plus streamed output", false)]),
			});
			for (const hook of resizeHooks) hook();
			await frames(2);
			expect(scroller.scrollTo.mock.calls.length).toBe(initialCalls);
			expect(scroller.element.scrollTop).toBe(492);
		} finally {
			vi.stubGlobal("ResizeObserver", OriginalResizeObserver);
		}
	});

	test("disengages immediately on downward touch drag (scrolling content upward)", async () => {
		render(Transcript, {
			props: props([reply("m1", "streaming text", false)]),
		});
		const scroller = growingScroller();
		await frames(2);

		await fireEvent.touchStart(scroller.element, {
			touches: [{ clientY: 200 }],
		});
		await fireEvent.touchMove(scroller.element, {
			touches: [{ clientY: 212 }],
		});
		expect(jump()).not.toBeNull();
	});
});

describe("transcript scannability, thinking blocks, turn actions, and search", () => {
	test.each(["low", "medium", "high"] as const)(
		"%s keeps consecutive reads separate and expands only the selected result",
		async (verbosity) => {
			const calls = ["first", "second"].map((id) => ({
				id,
				kind: "toolCall" as const,
				name: "read",
				arguments: { path: `${id}.txt` },
				output: `${id} body`,
				status: "completed",
				durationMs: 15,
			}));
			const { container, rerender } = render(Transcript, {
				props: { ...props(calls), verbosity, turnStatus: "completed" },
			});
			expect(screen.getAllByRole("listitem")).toHaveLength(2);
			expect(container.textContent).not.toContain("body");
			const first = screen.getByRole("button", {
				expanded: false,
				name: /read.*first.txt.*Done/u,
			});
			const second = screen.getByRole("button", {
				expanded: false,
				name: /read.*second.txt.*Done/u,
			});
			await fireEvent.click(second);
			await rerender({ verbosity: verbosity === "high" ? "low" : "high" });
			expect(screen.getByRole("button", { expanded: true })).toBe(second);
			expect(first.getAttribute("aria-expanded")).toBe("false");
			expect(container.textContent).toContain("second body");
			expect(container.textContent).not.toContain("first body");
		},
	);

	test("renders inline collapsible Thinking block with line count and duration in default verbosity", () => {
		const { container } = render(Transcript, {
			props: {
				...props([
					{
						id: "r1",
						kind: "reasoning",
						text: "step one\nstep two\nstep three",
						complete: true,
						durationMs: 2400,
					},
				]),
				turnStatus: "completed",
			},
		});
		const details = container.querySelector("details.reasoning");
		expect(details).not.toBeNull();
		expect(details?.querySelector("summary")?.textContent).toContain(
			"Thinking",
		);
		expect(details?.querySelector("summary")?.textContent).toContain("3 lines");
		expect(details?.querySelector("summary")?.textContent).toContain("2s");
		expect(details?.querySelector(".thinking-body")?.textContent).toContain(
			"step two",
		);
	});

	test("exposes Copy, Fork, and Rewind turn actions on messages", async () => {
		const writeText = vi.fn(() => Promise.resolve());
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText },
		});
		const onFork = vi.fn();
		const onRewind = vi.fn();
		render(Transcript, {
			props: {
				...props([
					{
						id: "u1",
						kind: "userMessage",
						text: "Ship the change",
						turnId: "turn-1",
						keywords: [],
					},
					{
						id: "a1",
						kind: "agentMessage",
						text: "Done.",
						turnId: "turn-1",
						complete: true,
					},
				]),
				turnStatus: "completed",
				onFork,
				onRewind,
			},
		});
		const copyButtons = screen.getAllByRole("button", { name: "Copy" });
		expect(copyButtons).toHaveLength(2);
		await fireEvent.click(copyButtons[0] as HTMLElement);
		expect(writeText).toHaveBeenCalledExactlyOnceWith("Ship the change");
		await tick();
		expect(screen.getByRole("button", { name: "Copied" })).toBeTruthy();

		const forkButtons = screen.getAllByRole("button", { name: "Fork" });
		expect(forkButtons).toHaveLength(2);
		await fireEvent.click(forkButtons[1] as HTMLElement);
		expect(onFork).toHaveBeenCalledExactlyOnceWith("turn-1");

		await fireEvent.click(
			screen.getByRole("button", { name: "Rewind to here" }),
		);
		expect(onRewind).toHaveBeenCalledExactlyOnceWith("turn-1");
	});

	test("does not claim Copied when navigator.clipboard is unavailable", async () => {
		const original = navigator.clipboard;
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: undefined,
		});
		try {
			render(Transcript, {
				props: {
					...props([reply("a1", "Plain text", true)]),
					turnStatus: "completed",
				},
			});
			await fireEvent.click(screen.getByRole("button", { name: "Copy" }));
			await tick();
			expect(screen.queryByRole("button", { name: "Copied" })).toBeNull();
			expect(screen.getByRole("button", { name: "Copy" })).toBeTruthy();
		} finally {
			Object.defineProperty(navigator, "clipboard", {
				configurable: true,
				value: original,
			});
		}
	});

	test("Cmd/Ctrl+F opens incremental search with Prev/Next navigation, i/n count, and zero live regions", async () => {
		const { container } = render(Transcript, {
			props: {
				...props([
					{
						id: "u1",
						kind: "userMessage",
						text: "Inspect alpha file",
						turnId: "turn-1",
						keywords: [],
					},
					reply("a1", "Nothing here", true),
					reply("a2", "Fixed alpha cleanly", true),
				]),
				turnStatus: "completed",
			},
		});
		await fireEvent.keyDown(window, { key: "f", ctrlKey: true });
		const input = screen.getByRole("searchbox", { name: "Search transcript" });
		expect(
			container.querySelector(
				"[role=log],[role=status],[role=alert],[aria-live],output",
			),
		).toBeNull();

		await fireEvent.input(input, { target: { value: "alpha" } });
		expect(container.querySelector(".search-count")?.textContent).toBe("1/2");
		expect(
			container.querySelectorAll('.items > li[data-search-match="true"]'),
		).toHaveLength(2);
		const firstRow = container.querySelectorAll(".items > li")[0];
		const thirdRow = container.querySelectorAll(".items > li")[2];
		expect(firstRow?.getAttribute("data-search-current")).toBe("true");

		await fireEvent.click(screen.getByRole("button", { name: "Next" }));
		expect(container.querySelector(".search-count")?.textContent).toBe("2/2");
		expect(thirdRow?.getAttribute("data-search-current")).toBe("true");

		await fireEvent.click(screen.getByRole("button", { name: "Previous" }));
		expect(container.querySelector(".search-count")?.textContent).toBe("1/2");
		expect(firstRow?.getAttribute("data-search-current")).toBe("true");

		await fireEvent.keyDown(window, { key: "f", ctrlKey: true });
		expect(
			screen.queryByRole("searchbox", { name: "Search transcript" }),
		).toBeNull();

		await fireEvent.keyDown(window, { key: "f", ctrlKey: true });
		const reopened = screen.getByRole("searchbox", {
			name: "Search transcript",
		});
		await fireEvent.keyDown(reopened, { key: "Escape" });
		expect(
			screen.queryByRole("searchbox", { name: "Search transcript" }),
		).toBeNull();
	});
});

describe("review across threads", () => {
	test("the open review closes when another thread is shown", async () => {
		const command: TranscriptItem = {
			id: "c1",
			kind: "commandExecution",
			command: "ls",
			output: "a.txt",
			status: "completed",
			exitCode: 0,
			durationMs: null,
		};
		const { rerender } = render(Transcript, { props: props([command]) });
		const row = document.querySelector<HTMLElement>(".items > li");
		if (row === null) throw new Error("no transcript row");
		await fireEvent.click(
			within(row).getByRole("button", { name: "Open full text" }),
		);
		const dialog = document.querySelector("dialog");
		expect(dialog?.open).toBe(true);

		await rerender({ ...props([command]), threadId: "thread-2" });
		await tick();
		expect(document.querySelector("dialog")?.open).toBe(false);
	});
});
