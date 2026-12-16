import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import Transcript from "#lib/components/Transcript.svelte";
import type {
	QuestionFact,
	ThreadSummary,
	TranscriptItem,
} from "#lib/types.ts";

function props(
	items: readonly TranscriptItem[],
	extra: {
		readonly childThreadIds?: readonly string[];
		readonly threads?: readonly ThreadSummary[];
		readonly onOpenThread?: (threadId: string) => void;
		readonly questionFacts?: ReadonlyMap<string, QuestionFact>;
	} = {},
) {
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
		questionFacts: extra.questionFacts ?? new Map<string, QuestionFact>(),
		childThreadIds: extra.childThreadIds ?? [],
		threads: extra.threads ?? [],
		userAgent: null,
		starting: false,
		onOpenThread: extra.onOpenThread ?? vi.fn(),
		onStart: vi.fn(),
		readOutput: vi.fn(),
	};
}

afterEach(cleanup);

describe("transcript rows", () => {
	test("renders each item kind with its state word", () => {
		const { container } = render(Transcript, {
			props: props([
				{
					id: "u1",
					kind: "userMessage",
					text: "list files",
					turnId: "turn-1",
					keywords: [],
				},
				{ id: "r1", kind: "reasoning", text: "looking", complete: true },
				{
					id: "c1",
					kind: "commandExecution",
					command: "ls",
					output: "a.txt",
					status: "completed",
					exitCode: 0,
					durationMs: 1500,
				},
				{
					id: "f1",
					kind: "fileChange",
					changes: [
						{
							path: "a.txt",
							diff: "-old\n+new",
							kind: "update",
							diffOmitted: false,
						},
					],
					status: "completed",
					review: null,
				},
				{
					id: "t1",
					kind: "toolCall",
					name: "web_fetch",
					arguments: { url: "https://example.com" },
					output: "",
					status: "failed",
					durationMs: null,
				},
				{ id: "p1", kind: "plan", text: "read the code" },
				{ id: "k1", kind: "contextCompaction" },
			]),
		});
		const text = container.textContent ?? "";
		expect(text).toContain("Thinking");
		expect(text).toContain("$ ls");
		expect(text).toContain("exit 0");
		expect(text).toContain("1s");
		expect(text).toContain("Done");
		expect(text).toContain("Edit");
		expect(text).toContain("web_fetch");
		expect(text).toContain("Failed");
		expect(text).toContain("read the code");
		expect(text).toContain("Context compacted");
		expect(container.querySelector(".failed")?.textContent).toBe("Failed");
		const rows = container.querySelectorAll(".items > li");
		expect(rows).toHaveLength(7);
		expect(rows[0]?.textContent).toContain("list files");
		expect(rows[1]?.textContent).toContain("Thinking");
		expect(rows[2]?.querySelector(".command")?.textContent).toBe("$ ls");
		expect(rows[2]?.textContent).toContain("exit 0");
		expect(rows[2]?.textContent).toContain("1s");
		expect(rows[2]?.textContent).toContain("Done");
		expect(rows[3]?.textContent).toContain("Edit");
		expect(rows[4]?.textContent).toContain("web_fetch");
		expect(rows[4]?.querySelector(".failed")?.textContent).toBe("Failed");
		expect(rows[5]?.textContent).toContain("read the code");
		expect(rows[6]?.querySelector(".compaction")?.textContent).toContain(
			"Context compacted",
		);
	});

	test("keyword matches carry an underline mark and are listed as words", () => {
		const { container } = render(Transcript, {
			props: props([
				{
					id: "u1",
					kind: "userMessage",
					text: "please ultrathink now",
					turnId: "turn-1",
					keywords: [{ word: "ultrathink", byteRange: { start: 7, end: 17 } }],
				},
			]),
		});
		expect(container.querySelector("mark.keyword")?.textContent).toBe(
			"ultrathink",
		);
		expect(container.querySelector(".keywords")?.textContent).toBe(
			"Keywords: ultrathink",
		);
	});

	test("distinguishes missing, unknown and waiting child status", () => {
		const child = {
			title: "",
			preview: "",
			updatedAt: 0,
			model: null,
			cwd: "/work",
		};
		const { container } = render(Transcript, {
			props: props([], {
				childThreadIds: ["missing", "unknown", "answer", "approval"],
				threads: [
					{ ...child, id: "unknown", title: "Index", status: "unknown" },
					{
						...child,
						id: "answer",
						status: "active",
						activeFlags: ["waitingOnUserInput"],
					},
					{
						...child,
						id: "approval",
						status: "active",
						activeFlags: ["waitingOnApproval"],
					},
				],
			}),
		});
		const rows = container.querySelectorAll(".subagents li");
		expect(rows).toHaveLength(4);
		expect(rows[0]?.textContent).toContain("Status unavailable");
		expect(rows[0]?.querySelector(".tag")).toBeNull();
		expect(rows[1]?.textContent).toContain("unknown");
		expect(rows[1]?.querySelector(".tag")).toBeNull();
		expect(rows[2]?.textContent).toContain("Waiting");
		expect(rows[2]?.textContent).toContain("needs an answer");
		expect(rows[3]?.textContent).toContain("Waiting");
		expect(rows[3]?.textContent).toContain("needs approval");
	});

	test("subagent rows open the child thread", async () => {
		const onOpenThread = vi.fn();
		render(Transcript, {
			props: props([], {
				childThreadIds: ["child-1"],
				threads: [
					{
						id: "child-1",
						title: "Count files",
						preview: "",
						status: "idle",
						updatedAt: 0,
						model: null,
						cwd: "/work",
					},
				],
				onOpenThread,
			}),
		});
		expect(screen.getByText("Count files")).toBeTruthy();
		await fireEvent.click(screen.getByRole("button", { name: "Open" }));
		expect(onOpenThread).toHaveBeenCalledWith("child-1");
	});

	test("renders an eval call and each nested call as its own row, in arrival order", () => {
		const { container } = render(Transcript, {
			props: props([
				{
					id: "call-1",
					kind: "toolCall",
					name: "eval",
					arguments: {
						code: "tools.todo(items = [])\ntools.web_fetch(url = 'https://example.com')",
					},
					output: "",
					status: "completed",
					durationMs: null,
				},
				{
					id: "run-1/1",
					kind: "toolCall",
					name: "todo",
					arguments: { items: [] },
					output: "",
					status: "completed",
					durationMs: null,
				},
				{
					id: "run-1/2",
					kind: "commandExecution",
					command: "ls",
					output: "a.txt",
					status: "completed",
					exitCode: 0,
					durationMs: null,
				},
				{
					id: "run-1/3",
					kind: "commandExecution",
					command: "pwd",
					output: "/repo",
					status: "completed",
					exitCode: 0,
					durationMs: null,
				},
				{
					id: "run-1/4",
					kind: "toolCall",
					name: "web_fetch",
					arguments: { url: "https://example.com" },
					output: "ok",
					status: "completed",
					durationMs: null,
				},
			]),
		});
		const rows = Array.from(container.querySelectorAll(".items > li"));
		expect(rows).toHaveLength(5);
		expect(rows[0]?.querySelector(".item-label")?.textContent).toBe("eval");
		expect(rows[1]?.querySelector(".item-label")?.textContent).toBe("todo");
		expect(rows[2]?.querySelector(".command")?.textContent).toBe("$ ls");
		expect(rows[3]?.querySelector(".command")?.textContent).toBe("$ pwd");
		expect(rows[4]?.querySelector(".item-label")?.textContent).toBe(
			"web_fetch",
		);
		expect(rows[2]?.textContent).not.toContain("pwd");
		expect(rows[3]?.textContent).not.toContain("ls");
	});

	test("one disclosure retains both identical changes in a single call", async () => {
		const change = {
			path: "a.txt",
			diff: "-old\n+new",
			kind: "update" as const,
			diffOmitted: false,
		};
		const { container } = render(Transcript, {
			props: props([
				{
					id: "f1",
					kind: "fileChange",
					changes: [change, change],
					status: "completed",
					review: null,
				},
			]),
		});
		expect(screen.getAllByRole("listitem")).toHaveLength(1);
		expect(container.querySelector(".file-change")).toBeNull();
		await fireEvent.click(
			screen.getByRole("button", { expanded: false, name: /Edit.*2 files/u }),
		);
		expect(container.querySelectorAll(".file-change")).toHaveLength(2);
	});

	test("shows a pending request without offering a reply or exposing private status", () => {
		const tool = {
			kind: "toolCall" as const,
			name: "read",
			arguments: null,
			output: "",
			status: "waitingOnRequest",
			durationMs: null,
		};
		const { container } = render(Transcript, {
			props: props([
				{ ...tool, id: "pending" },
				{ ...tool, id: "question", name: "ask" },
				{ ...tool, id: "unknown", name: "ask", status: "unlisted detail" },
			]),
		});
		const rows = container.querySelectorAll(".items > li");
		for (const row of [rows[0], rows[1]]) {
			expect(row?.querySelector(".tag")?.textContent).toBe("Waiting");
			expect(row?.textContent).not.toMatch(/needs approval|needs an answer/u);
		}
		expect(rows[2]?.textContent).toContain("Status unavailable");
		expect(container.textContent).not.toContain("unlisted detail");
		expect(rows[1]?.querySelector("button")).toBeNull();
		expect(rows[2]?.querySelector("button")).toBeNull();
	});

	test("duplicate Ask rows retain their own state without sharing another request’s count or resolution", () => {
		const ask = {
			id: "shared",
			turnId: "one",
			kind: "toolCall" as const,
			name: "ask",
			arguments: null,
			output: "",
			status: "completed",
			durationMs: null,
		};
		const questionFacts = new Map([
			['["one","shared"]', { count: 3, resolution: "answered" }],
			['["two","shared"]', { count: 1, resolution: "timedOut" }],
		]);
		render(Transcript, {
			props: props(
				[{ ...ask, status: "failed" }, ask, { ...ask, turnId: "two" }],
				{ questionFacts },
			),
		});
		const [failed, completed, other] = screen.getAllByRole("listitem");
		expect(failed?.textContent).toContain("Failed");
		expect(completed?.textContent).toContain("Done");
		for (const row of [failed, completed]) {
			expect(row?.textContent).not.toMatch(/question|Answered/iu);
		}
		expect(other?.textContent).toContain("1 question");
		expect(other?.textContent).toContain("Timed out");
	});

	test("shows the Timed out state word only on the timed-out ask row", () => {
		const { container } = render(Transcript, {
			props: props(
				[
					{
						id: "q1",
						turnId: "turn-1",
						kind: "toolCall",
						name: "ask",
						arguments: {},
						output: "",
						status: "inProgress",
						durationMs: null,
					},
					{
						id: "q2",
						turnId: "turn-1",
						kind: "toolCall",
						name: "ask",
						arguments: {},
						output: "",
						status: "inProgress",
						durationMs: null,
					},
					{
						id: "q1",
						turnId: "turn-2",
						kind: "toolCall",
						name: "ask",
						arguments: {},
						output: "",
						status: "inProgress",
						durationMs: null,
					},
				],
				{
					questionFacts: new Map([
						['["turn-2","q1"]', { count: 1, resolution: "timedOut" }],
					]),
				},
			),
		});
		const rows = container.querySelectorAll(".items > li");
		expect(rows).toHaveLength(3);
		expect(rows[0]?.textContent).not.toContain("Timed out");
		expect(rows[1]?.textContent).not.toContain("Timed out");
		expect(rows[2]?.querySelector(".tag")?.textContent).toBe("Timed out");
	});

	test("shows the edit review under a file change and the turn review after the rows", async () => {
		const { container } = render(Transcript, {
			props: {
				...props([
					{
						id: "f3",
						kind: "fileChange",
						changes: [
							{
								path: "a.txt",
								diff: "@@ -1 +1 @@\n-old\n+new\n",
								kind: "update",
								additions: 1,
								deletions: 1,
								diffOmitted: false,
							},
						],
						status: "completed",
						review: { verdict: "flagged", summary: "Flagged: removed code" },
					},
				]),
				turnReview: { verdict: "uncertain", summary: "Uncertain: incomplete" },
			},
		});
		expect(container.querySelector(".edit-review")).toBeNull();
		await fireEvent.click(
			screen.getByRole("button", { expanded: false, name: /Edit.*a.txt/u }),
		);
		const editReview = container.querySelector(".edit-review");
		expect(editReview?.getAttribute("data-verdict")).toBe("flagged");
		expect(editReview?.textContent).toBe("Flagged: removed code");
		const turnReview = container.querySelector(".turn-review");
		expect(turnReview?.getAttribute("data-verdict")).toBe("uncertain");
		expect(turnReview?.textContent).toBe("Uncertain: incomplete");
		const article = container
			.querySelector(".file-change")
			?.closest("article.tool-item");
		expect(article).toBeTruthy();
		expect(article?.contains(editReview)).toBe(true);
		const items = container.querySelector(".items");
		expect(items).toBeTruthy();
		if (items === null || turnReview === null)
			throw new Error("Missing transcript or turn review");
		expect(
			items.compareDocumentPosition(turnReview) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
	});

	test("a failed file change retains every diff line behind its disclosure", async () => {
		const body = Array.from({ length: 25 }, (_, index) => `+line ${index + 1}`);
		const { container } = render(Transcript, {
			props: props([
				{
					id: "f4",
					kind: "fileChange",
					changes: [
						{
							path: "long.txt",
							kind: "add",
							diff: `@@ -0,0 +1,25 @@\n${body.join("\n")}\n`,
							additions: 25,
							deletions: 0,
							diffOmitted: false,
						},
					],
					status: "failed",
					review: null,
				},
			]),
		});
		expect(container.querySelector(".file-change pre.diff")).toBeNull();
		await fireEvent.click(
			screen.getByRole("button", {
				expanded: false,
				name: /Edit.*long.txt.*Failed/u,
			}),
		);
		const rows = Array.from(
			container.querySelectorAll(".file-change pre.diff > .line"),
			(line) => line.textContent ?? "",
		);
		expect(rows).toEqual(["@@ -0,0 +1,25 @@", ...body]);
	});
});
