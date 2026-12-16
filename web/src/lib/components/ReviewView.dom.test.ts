import {
	cleanup,
	fireEvent,
	render,
	waitFor,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import ReviewView from "#lib/components/ReviewView.svelte";
import Transcript from "#lib/components/Transcript.svelte";
import type { OutputPage, TranscriptItem } from "#lib/types.ts";

function props(items: readonly TranscriptItem[]) {
	return {
		threadId: "thread-1",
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

const evalCall: TranscriptItem = {
	id: "call-1",
	kind: "toolCall",
	name: "eval",
	arguments: {
		code: "tools.todo(items = [])\ntools.web_fetch(url = 'https://example.com')",
	},
	output: "",
	status: "completed",
	durationMs: null,
};

const ls: TranscriptItem = {
	id: "run-1/2",
	kind: "commandExecution",
	command: "ls",
	output: "a.txt",
	status: "completed",
	exitCode: 0,
	durationMs: null,
};

function dialog(): HTMLDialogElement {
	const found = document.querySelector("dialog");
	if (found === null) throw new Error("no dialog in the document");
	return found;
}

function spilled(id: string): TranscriptItem {
	return {
		id,
		kind: "commandExecution",
		command: `cat ${id}`,
		output: "",
		status: "completed",
		exitCode: 0,
		durationMs: null,
		spill: { path: `blobs/${id}`, bytes: 8, sha256: "0".repeat(64) },
	};
}

async function openRow(index: number): Promise<void> {
	const row = document.querySelectorAll<HTMLElement>(".items > li")[index];
	if (row === undefined) throw new Error(`no transcript row ${index}`);
	await fireEvent.click(
		within(row).getByRole("button", { name: "Open full text" }),
	);
}

afterEach(cleanup);

describe("review view", () => {
	test("Ctrl+O opens the full output of the latest command", async () => {
		const output = Array.from(
			{ length: 30 },
			(_, index) => `line ${index + 1}`,
		);
		render(Transcript, {
			props: props([
				{
					id: "c1",
					kind: "commandExecution",
					command: "seq 30",
					output: output.join("\n"),
					status: "completed",
					exitCode: 0,
					durationMs: null,
				},
			]),
		});
		document.getElementById("transcript")?.focus();
		await fireEvent.keyDown(document.activeElement ?? document.body, {
			key: "o",
			ctrlKey: true,
		});
		expect(dialog().open).toBe(true);
		expect(dialog().textContent).toContain("line 30");
		expect(dialog().textContent).toContain("line 1\n");
	});

	test("shows a hidden direction control of a command in its escaped form", async () => {
		render(Transcript, {
			props: props([
				{
					id: "c1",
					kind: "commandExecution",
					command: "printf 'safe\u202eabc'",
					output: "x",
					status: "completed",
					exitCode: 0,
					durationMs: null,
				},
			]),
		});
		document.getElementById("transcript")?.focus();
		await fireEvent.keyDown(document.activeElement ?? document.body, {
			key: "o",
			ctrlKey: true,
		});
		expect(dialog().querySelector(".command")?.textContent).toBe(
			"$ printf 'safe<U+202E>abc'",
		);
	});

	test("Full text announces a successful copy in its existing command status", async () => {
		const command = "printf 'safe\u202eabc'";
		const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
		const onAnnounce = vi.fn();
		try {
			const { getByRole, rerender } = render(ReviewView, {
				props: {
					target: { ...ls, command },
					readOutput: vi.fn(),
					onClose: vi.fn(),
					onAnnounce,
				},
			});
			const review = within(getByRole("dialog", { name: "Full text" }));
			const status = review.getByRole("status");
			expect(status.textContent).toBe("");
			const button = review.getByRole("button", { name: "Copy command" });
			button.focus();
			await fireEvent.click(button);
			expect(copy.mock.calls).toEqual([[command]]);
			expect(review.getByRole("status")).toBe(status);
			expect(status.textContent).toBe("Command copied");
			await rerender({ target: { ...ls, command, output: "more output" } });
			expect(review.getByText("more output")).toBeTruthy();
			expect(review.getByRole("status")).toBe(status);
			expect(status.textContent).toBe("Command copied");
			await rerender({
				target: { ...ls, command: "printf 'safe<U+202E>abc'" },
			});
			expect(document.activeElement).toBe(button);
			expect(review.getByRole("status").textContent).toBe("");
			expect(onAnnounce).not.toHaveBeenCalled();
		} finally {
			copy.mockRestore();
		}
	});

	test.each(["success", "failure"])(
		"Full text ignores a late copy %s after the command changes",
		async (result) => {
			const pending = Promise.withResolvers<void>();
			const copy = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockReturnValue(pending.promise);
			const onAnnounce = vi.fn();
			try {
				const { getByRole, rerender } = render(ReviewView, {
					props: {
						target: ls,
						readOutput: vi.fn(),
						onClose: vi.fn(),
						onAnnounce,
					},
				});
				const review = within(getByRole("dialog", { name: "Full text" }));
				await fireEvent.click(
					review.getByRole("button", { name: "Copy command" }),
				);
				expect(copy.mock.calls).toEqual([["ls"]]);
				await rerender({ target: { ...ls, command: "pwd" } });
				expect(review.getByText("$ pwd")).toBeTruthy();
				if (result === "success") pending.resolve();
				else pending.reject(new Error("Clipboard unavailable"));
				await Promise.allSettled([pending.promise]);
				await tick();
				expect(review.getByRole("status").textContent).toBe("");
				await rerender({ target: ls });
				expect(review.getByRole("status").textContent).toBe("");
				expect(onAnnounce).not.toHaveBeenCalled();
			} finally {
				copy.mockRestore();
			}
		},
	);

	test("opens the full code and output of an eval row", async () => {
		render(Transcript, { props: props([evalCall, ls]) });
		const rows = Array.from(document.querySelectorAll(".items > li"));
		const evalRow = rows[0];
		const commandRow = rows[1];
		if (evalRow === undefined || commandRow === undefined) {
			throw new Error("expected an eval row and a command row");
		}

		await fireEvent.click(
			within(evalRow as HTMLElement).getByRole("button", {
				name: "Open full text",
			}),
		);
		expect(dialog().open).toBe(true);
		expect(dialog().textContent).toContain("tools.todo(items = [])");
		expect(dialog().textContent).toContain(
			"tools.web_fetch(url = 'https://example.com')",
		);
		await fireEvent.keyDown(dialog(), { key: "Escape" });
		expect(dialog().open).toBe(false);

		await fireEvent.click(
			within(commandRow as HTMLElement).getByRole("button", {
				name: "Open full text",
			}),
		);
		expect(dialog().textContent).toContain("$ ls");
		expect(dialog().textContent).toContain("a.txt");
	});

	test("Escape closes the review and returns focus to the control that opened it", async () => {
		render(Transcript, { props: props([ls]) });
		const button = within(
			document.querySelector(".items > li") as HTMLElement,
		).getByRole("button", { name: "Open full text" });
		button.focus();
		await fireEvent.click(button);
		expect(dialog().open).toBe(true);
		await fireEvent.keyDown(dialog(), { key: "Escape" });
		expect(dialog().open).toBe(false);
		expect(document.activeElement).toBe(button);
	});

	test("a collapsed command counts output and exposes the complete text only on request", async () => {
		const output = Array.from(
			{ length: 30 },
			(_, index) => `line ${index + 1}`,
		);
		const { container } = render(Transcript, {
			props: {
				...props([
					{
						id: "c2",
						kind: "commandExecution",
						command: "seq 30",
						output: output.join("\n"),
						status: "completed",
						exitCode: 0,
						durationMs: null,
					},
				]),
				verbosity: "medium",
			},
		});
		expect(container.querySelector("pre.output")).toBeNull();
		const disclosure = within(container).getByRole("button", {
			name: /seq 30.*30 lines/u,
			expanded: false,
		});
		await fireEvent.click(disclosure);
		expect(container.querySelector("pre.output")?.textContent).toBe(
			output.join("\n"),
		);
	});

	test("a failed output load shows its error for that item only", async () => {
		const pending = Promise.withResolvers<OutputPage>();
		const readOutput = vi.fn((itemId: string) => {
			if (itemId === "a") return Promise.reject(new Error("disk gone"));
			return pending.promise;
		});
		render(Transcript, {
			props: { ...props([spilled("a"), spilled("b")]), readOutput },
		});
		await openRow(0);
		await waitFor(() =>
			expect(dialog().textContent).toContain(
				"Could not load the full output: disk gone. Reopen this row to try again.",
			),
		);
		expect(dialog().textContent).not.toContain("Loading the full output");
		await fireEvent.keyDown(dialog(), { key: "Escape" });
		await openRow(1);
		await waitFor(() =>
			expect(dialog().textContent).toContain("Loading the full output"),
		);
		expect(dialog().textContent).not.toContain("disk gone");
		expect(dialog().textContent).not.toContain("Could not load");
		await waitFor(() => expect(readOutput).toHaveBeenCalledWith("b", 0));
		pending.resolve({ text: "b output", offset: 0, next: 8, total: 8 });
		await waitFor(() => expect(dialog().textContent).toContain("b output"));
		expect(dialog().textContent).not.toContain("Could not load");
	});

	test("Ctrl+O inside the open review keeps the review on its item", async () => {
		render(Transcript, {
			props: props([
				ls,
				{ ...ls, id: "run-1/3", command: "pwd", output: "/repo" },
			]),
		});
		await openRow(0);
		expect(dialog().textContent).toContain("$ ls");
		dialog().focus();
		await fireEvent.keyDown(dialog(), { key: "o", ctrlKey: true });
		expect(dialog().textContent).toContain("$ ls");
		expect(dialog().textContent).not.toContain("$ pwd");
	});

	test("full text filters anchors split across spill pages only for dynamic tools", async () => {
		const head = "before\n[a.txt#A68";
		const tail = "57783]\n[notes#draft]\nafter";
		const total = head.length + tail.length;
		const spill = { path: "blobs/out", bytes: total, sha256: "0".repeat(64) };
		const readOutput = (_id: string, offset: number): Promise<OutputPage> =>
			Promise.resolve({
				offset,
				next: offset === 0 ? head.length : total,
				total,
				text: offset === 0 ? head : tail,
			});
		render(Transcript, {
			props: {
				...props([
					{ ...evalCall, arguments: null, spill },
					{ ...ls, spill },
				]),
				readOutput,
			},
		});
		await openRow(0);
		await waitFor(() =>
			expect(dialog().querySelector("pre")?.textContent).toBe(
				"before\n[notes#draft]\nafter",
			),
		);
		await fireEvent.keyDown(dialog(), { key: "Escape" });
		await openRow(1);
		await waitFor(() =>
			expect(dialog().querySelector("pre")?.textContent).toBe(head + tail),
		);
	});

	test("the full text joins every page the output reader returns", async () => {
		const readOutput = vi.fn((_itemId: string, offset: number) =>
			Promise.resolve(
				offset === 0
					? { text: "page one\n", offset: 0, next: 9, total: 17 }
					: { text: "page two", offset: 9, next: 17, total: 17 },
			),
		);
		render(Transcript, { props: { ...props([spilled("a")]), readOutput } });
		await openRow(0);
		await waitFor(() =>
			expect(dialog().textContent).toContain("page one\npage two"),
		);
		expect(readOutput).toHaveBeenCalledTimes(2);
		expect(readOutput).toHaveBeenNthCalledWith(2, "a", 9);
	});

	test.each([
		{ offset: 0, next: 0, total: 9 },
		{ offset: 4, next: 9, total: 9 },
		{ offset: 0, next: 10, total: 9 },
	])(
		"does not present a broken page as a complete output: %o",
		async (page) => {
			const readOutput = vi.fn().mockResolvedValue({
				...page,
				text: "wrong range",
			});
			render(Transcript, {
				props: { ...props([spilled("a")]), readOutput },
			});
			await openRow(0);
			await waitFor(() =>
				expect(dialog().textContent).toMatch(/unavailable/iu),
			);
			expect(dialog().textContent).not.toContain("wrong range");
			expect(readOutput).toHaveBeenCalledTimes(1);
		},
	);

	test("Ctrl+O with focus on the page body opens nothing", async () => {
		render(Transcript, { props: props([ls]) });
		(document.activeElement as HTMLElement | null)?.blur();
		expect(document.activeElement).toBe(document.body);
		await fireEvent.keyDown(document.body, { key: "o", ctrlKey: true });
		expect(document.querySelector("dialog")?.open ?? false).toBe(false);
	});

	test("quote is frozen after the diff changes", async () => {
		const target = (diff: string): TranscriptItem => ({
			id: "fc-quote",
			kind: "fileChange",
			changes: [{ path: "a.ts", kind: "update", diff, diffOmitted: false }],
			status: "completed",
			review: null,
		});
		const onQuote = vi.fn();
		const original = "@@ -0,0 +2,4 @@\n+two\n+three\n+four\n+five";
		const { rerender } = render(ReviewView, {
			props: {
				target: target(original),
				onQuote,
				readOutput: vi.fn(),
				onClose: vi.fn(),
			},
		});
		const controls = within(dialog());
		await fireEvent.click(
			controls.getByRole("button", { name: "Quote line 3" }),
		);
		await fireEvent.click(
			controls.getByRole("button", { name: "Quote line 5" }),
			{ shiftKey: true },
		);
		await fireEvent.click(
			controls.getByRole("button", { name: "Quote lines" }),
		);
		await rerender({ target: target(original.replace("four", "changed")) });
		expect(onQuote.mock.calls).toEqual([
			['File ```"a.ts"```:3-5 (new)\n```diff\n+three\n+four\n+five\n```'],
		]);
	});

	test("toggles between unified and split diff layout when reviewing a file change", async () => {
		const edit: TranscriptItem = {
			id: "fc-1",
			kind: "fileChange",
			changes: [
				{
					path: "src/a.ts",
					kind: "update",
					diff: "@@ -1 +1 @@\n-old\n+new\n",
					additions: 1,
					deletions: 1,
					diffOmitted: false,
				},
			],
			status: "completed",
			review: null,
		};
		render(Transcript, { props: props([edit]) });
		await openRow(0);
		expect(dialog().querySelector("pre.diff.split")).toBeNull();
		await fireEvent.click(
			within(dialog()).getByRole("button", { name: "Split" }),
		);
		expect(dialog().querySelector("pre.diff.split")).not.toBeNull();
		await fireEvent.click(
			within(dialog()).getByRole("button", { name: "Unified" }),
		);
		expect(dialog().querySelector("pre.diff.split")).toBeNull();
	});
});
