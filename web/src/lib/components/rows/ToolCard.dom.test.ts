import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import ReviewView from "#lib/components/ReviewView.svelte";
import Transcript from "#lib/components/Transcript.svelte";
import { emptyTranscript, itemKey, reduceNotification } from "#lib/reducer.ts";
import type { TranscriptItem, TranscriptState } from "#lib/types.ts";
import { parseNotification } from "#lib/validation.ts";

const ids = { threadId: "test-thread", turnId: "test-turn" };
const start = emptyTranscript(ids.threadId);
const command = {
	id: "shared",
	type: "commandExecution",
	command: "check <project>",
	status: "inProgress",
};
const spill = { path: "blobs/synthetic", bytes: 32, sha256: "0".repeat(64) };

function deliver(
	state: TranscriptState,
	method: string,
	fields: object,
): TranscriptState {
	const event = parseNotification({ method, params: { ...ids, ...fields } });
	if (!event) throw new Error(`Invalid ${method} fixture`);
	return reduceNotification(state, event);
}

function complete(item: object): TranscriptState {
	return deliver(start, "item/completed", { completedAtMs: 2, item });
}

function props(items: readonly TranscriptItem[]) {
	return {
		threadId: ids.threadId,
		items,
		turnStatus: "completed" as const,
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

afterEach(cleanup);

test.each(["low", "medium", "high"] as const)(
	"%s: keyboard disclosure keeps focus and selected call through deltas, insertion, completion and a reused ID",
	async (verbosity) => {
		const user = userEvent.setup();
		let state = deliver(start, "item/started", {
			startedAtMs: 1,
			item: command,
		});
		const { rerender, container } = render(Transcript, {
			props: { ...props(state.items), verbosity },
		});
		const toggle = screen.getByRole("button", {
			name: /Shell.*check <project>.*Working/u,
			expanded: false,
		});
		toggle.focus();
		await user.keyboard("{Enter}");
		expect(toggle.getAttribute("aria-expanded")).toBe("true");
		for (const delta of [
			"\u001b",
			"[31m첫 줄\r",
			"\n**literal** <img src=x>",
		]) {
			state = deliver(state, "item/commandExecution/outputDelta", {
				itemId: command.id,
				delta,
			});
			await rerender({ items: state.items });
		}
		expect(container.textContent).toContain(
			"<U+001B>[31m첫 줄<U+000D>\n**literal** <img src=x>",
		);
		expect(container.querySelector("img")).toBeNull();
		const other = {
			...command,
			status: "completed",
			aggregatedOutput: "other invocation",
		};
		const earlier = deliver(start, "item/completed", {
			turnId: "previous",
			completedAtMs: 1,
			item: other,
		});
		const done = complete({
			...command,
			status: "failed",
			aggregatedOutput: "\n  first failure\nsecond failure",
			durationMs: 0,
			exitCode: 7,
		});
		await rerender({ items: [...earlier.items, ...done.items] });
		expect(document.activeElement).toBe(toggle);
		expect(screen.getByRole("button", { expanded: true })).toBe(toggle);
		expect(container.textContent).not.toContain("other invocation");
		expect(container.textContent).toContain("second failure");
		await user.keyboard(" ");
		expect(toggle.getAttribute("aria-expanded")).toBe("false");
		expect(toggle.textContent).toContain("Failed");
		expect(toggle.textContent).toContain("exit 7");
		expect(toggle.textContent).toContain("0 ms");
		expect(toggle.textContent).toContain("first failure");
		expect(container.textContent).not.toContain("second failure");
		await user.click(toggle);
		await rerender({ threadId: "different", items: done.items });
		expect(screen.getByRole("button", { expanded: false })).toBeDefined();
		expect(container.textContent).not.toContain("second failure");
	},
);

const privateCall = {
	id: "ask-id",
	type: "dynamicToolCall",
	tool: "ask",
	arguments: { questions: [{ question: "private prompt" }] },
	contentItems: [
		{ type: "inputText", text: "private result https://example.invalid" },
	],
	status: "failed",
	durationMs: 33,
	outputSpill: spill,
};

function rawAsk(): TranscriptItem {
	const notice = parseNotification({
		method: "item/completed",
		params: { ...ids, completedAtMs: 2, item: privateCall },
	});
	if (notice?.type !== "itemCompleted")
		throw new Error("Missing question completion");
	return { ...notice.item, turnId: ids.turnId };
}

test("Ask excludes old candidate arguments, results, links, search hits and spill reads even in full review", async () => {
	const item = rawAsk();
	const input = props([item]);
	const { container, unmount } = render(Transcript, {
		props: { ...input, verbosity: "high" },
	});
	const row = screen.getByRole("listitem");
	expect(row.textContent).toContain("Failed");
	expect(row.textContent).not.toMatch(/private|https:|question|33 ms/iu);
	expect(row.querySelector("button, details, a, pre")).toBeNull();
	const transcript = screen.getByRole("region", { name: "Transcript" });
	transcript.focus();
	await fireEvent.keyDown(transcript, { ctrlKey: true, key: "o" });
	expect(screen.queryByRole("dialog")).toBeNull();
	await fireEvent.keyDown(transcript, { ctrlKey: true, key: "f" });
	await fireEvent.input(screen.getByRole("searchbox"), {
		target: { value: "private result" },
	});
	expect(container.textContent).toContain("0/0");
	expect(row.hasAttribute("data-search-match")).toBe(false);
	unmount();
	const review = render(ReviewView, {
		props: { target: item, readOutput: input.readOutput, onClose: vi.fn() },
	});
	await tick();
	expect(review.container.textContent).not.toMatch(/private|https:/iu);
	expect(input.readOutput).not.toHaveBeenCalled();
});

test.each([
	["answered", "Answered"],
	["cancelled", "Dismissed"],
	["timedOut", "Timed out"],
	["interrupted", "Stopped"],
	["declined", "Declined"],
])(
	"Ask shows only the observed count and %s resolution for its turn",
	(resolution, label) => {
		const ask = { ...rawAsk(), status: "completed" };
		const questionFacts = new Map([
			[itemKey(ids.turnId, ask.id), { count: 2, resolution }],
		]);
		render(Transcript, {
			props: { ...props([{ ...ask, turnId: "old" }, ask]), questionFacts },
		});
		const [old, current] = screen.getAllByRole("listitem");
		expect(old?.textContent).toContain("Done");
		expect(old?.textContent).not.toMatch(/questions|private/iu);
		expect(current?.textContent).toContain("2 questions");
		expect(current?.textContent).toContain(label);
		expect(current?.textContent).not.toMatch(/Done|private|https:/iu);
	},
);

test("a reused spill ID cannot fetch another invocation or promote a tail fragment to first failure", async () => {
	const first = complete({
		...command,
		status: "failed",
		aggregatedOutput: "fragment",
		outputSpill: spill,
	});
	const second = deliver(start, "item/completed", {
		turnId: "other",
		completedAtMs: 5,
		item: { ...command, status: "completed", outputSpill: spill },
	});
	const input = props([...first.items, ...second.items]);
	render(Transcript, { props: input });
	const row = screen.getAllByRole("listitem")[0];
	if (!row) throw new Error("Missing first call");
	expect(row.textContent).not.toContain("fragment");
	await fireEvent.click(
		within(row).getByRole("button", { name: "Open full text" }),
	);
	const review = screen.getByRole("dialog");
	expect(review.textContent).toMatch(/unavailable/iu);
	expect(review.textContent).toContain("fragment");
	expect(input.readOutput).not.toHaveBeenCalled();
});

test("at 320px a long unknown target stays private until disclosure and renders as literal text", async () => {
	const candidate = "x".repeat(5000);
	const state = complete({
		type: "dynamicToolCall",
		id: "unknown",
		tool: "external",
		arguments: { path: candidate },
		status: "completed",
		contentItems: [
			{ type: "inputText", text: "[open](https://example.invalid) <a>\u202e" },
		],
	});
	const { container } = render(Transcript, { props: props(state.items) });
	container.style.width = "320px";
	const toggle = screen.getByRole("button", { name: /external.*Done/u });
	expect(container.textContent).not.toContain(candidate);
	await fireEvent.click(toggle);
	expect(container.textContent).toContain(candidate);
	expect(container.textContent).toContain("<a><U+202E>");
	expect(container.querySelector("a")).toBeNull();
});
test("opening a live call preserves the detached reader and follows only its own completion", async () => {
	const live = deliver(start, "item/started", {
		startedAtMs: 1,
		item: command,
	});
	const view = render(Transcript, { props: props(live.items) });
	const scroller = screen.getByRole("region", { name: "Transcript" });
	scroller.style.overflowY = "auto";
	Object.defineProperties(scroller, {
		scrollHeight: { configurable: true, value: 4800 },
		clientHeight: { configurable: true, value: 320 },
		scrollTop: { configurable: true, writable: true, value: 720 },
	});
	await fireEvent.scroll(scroller);
	const toggle = screen.getByRole("button", { expanded: false });
	toggle.focus();
	await fireEvent.click(toggle);
	const streamed = deliver(live, "item/commandExecution/outputDelta", {
		itemId: command.id,
		delta: "live evidence",
	});
	await view.rerender({ items: streamed.items });
	expect(document.activeElement).toBe(toggle);
	expect(scroller.scrollTop).toBe(720);
	expect(screen.getByRole("button", { name: /Jump to latest/u })).toBeDefined();
	const opener = screen.getByRole("button", { name: "Open full text" });
	opener.focus();
	await fireEvent.click(opener);
	const dialog = screen.getByRole("dialog");
	expect(dialog.textContent).toContain("live evidence");
	const other = deliver(start, "item/completed", {
		turnId: "other",
		completedAtMs: 8,
		item: { ...command, status: "completed", aggregatedOutput: "other body" },
	});
	const done = complete({
		...command,
		status: "completed",
		aggregatedOutput: "final evidence",
	});
	await view.rerender({ items: [...other.items, ...done.items] });
	expect(dialog.textContent).toContain("final evidence");
	expect(dialog.textContent).not.toContain("other body");
	await fireEvent.keyDown(dialog, { key: "Escape" });
	expect(document.activeElement).toBe(opener);
	expect(scroller.scrollTop).toBe(720);
	expect(toggle.getAttribute("aria-expanded")).toBe("true");
});
test("an unknown resolution cannot supply an Ask label or generic result", () => {
	const item = rawAsk();
	const questionFacts = new Map([
		[itemKey(ids.turnId, item.id), { count: 1, resolution: "private answer" }],
	]);
	render(Transcript, { props: { ...props([item]), questionFacts } });
	const row = screen.getByRole("listitem");
	expect(row.textContent).toContain("1 question");
	expect(row.textContent).toContain("Failed");
	expect(row.textContent).not.toContain("private");
});
