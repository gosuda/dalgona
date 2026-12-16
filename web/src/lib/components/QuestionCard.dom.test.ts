import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, type Mock, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import QuestionCard from "#lib/components/QuestionCard.svelte";
import { parseQuestionRequest } from "#lib/question.ts";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	AppNotification,
	JsonValue,
	QuestionRequest,
	QuestionSelection,
	RequestId,
	RpcHandlers,
} from "#lib/types.ts";
import { parseNotification } from "#lib/validation.ts";
import batch from "../../../../internal/dal/tool/ask/testdata/transitions/client-batch.json";

afterEach(cleanup);

function shownAlert(): HTMLElement | null {
	const shown = screen
		.queryAllByRole("alert")
		.filter((node) => node.textContent !== "");
	expect(shown.length).toBeLessThanOrEqual(1);
	return shown[0] ?? null;
}

const databaseRequest: QuestionRequest = {
	id: "req-1",
	method: "item/tool/requestUserInput",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "call-q",
	questions: [
		{
			id: "q1",
			header: "Database",
			question: "Which database should the service use?",
			isOther: false,
			multiSelect: false,
			options: [
				{
					label: "SQLite",
					description: "One file, no server to run.",
					preview: null,
				},
				{
					label: "Postgres",
					description: "A server with replication.",
					preview: "services:\n  db:\n    image: postgres:17",
				},
			],
		},
	],
};

const sandboxRequest: QuestionRequest = {
	id: "req-2",
	method: "item/tool/requestUserInput",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "sandbox-1",
	questions: [
		{
			id: "sandbox",
			header: "Sandbox",
			question:
				"The harness sandbox is not available: Landlock is not available on this kernel. How should commands in this thread run?",
			isOther: false,
			multiSelect: false,
			options: [
				{
					label: "Accept",
					description:
						"Run without a sandbox. Every command asks for your approval first.",
					preview: null,
				},
				{
					label: "Dangerously accept",
					description: "Run without a sandbox under approval mode auto.",
					preview: null,
				},
			],
		},
	],
};

function props(
	request: QuestionRequest,
	onSubmit: (
		request: QuestionRequest,
		selections: readonly QuestionSelection[],
	) => void,
	onDismiss: (request: QuestionRequest) => void,
) {
	return {
		request,
		position: 1,
		total: 1,
		subagent: null,
		submission: null,
		onSubmit,
		onDismiss,
	};
}

const otherRequest: QuestionRequest = {
	...databaseRequest,
	questions: databaseRequest.questions.map((question) => ({
		...question,
		isOther: true,
	})),
};

function notice(method: string, params: JsonValue): AppNotification {
	const parsed = parseNotification({ method, params });
	if (parsed === null) throw new Error(`${method} did not parse`);
	return parsed;
}

function correction(field: string, reason: string): AppNotification {
	return notice("warning", {
		threadId: "thread-1",
		requestId: "req-1",
		message: `invalid text: ${field}: ${reason}`,
		reason,
		field,
	});
}

function openApp(respond: (id: RequestId, result: JsonValue) => void): {
	handlers: RpcHandlers;
	session: Session;
} {
	let handlers: RpcHandlers | undefined;
	const session = new Session((_url, incoming) => {
		handlers = incoming;
		return { ...port(respond), call: () => new Promise<never>(() => {}) };
	});
	session.start({
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	if (handlers === undefined) throw new Error("the session did not dial");
	session.activeThreadId = "thread-1";
	return { handlers, session };
}

function pasted(text: string) {
	return { getData: (type: string) => (type === "text/plain" ? text : "") };
}

function otherField(): HTMLInputElement {
	return screen.getByRole("textbox", {
		name: "Other answer for Database",
	}) as HTMLInputElement;
}

function port(respond: (id: RequestId, result: JsonValue) => void): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
}

function mockScrolling(details: HTMLElement) {
	const scrollBy = vi.fn();
	const scrollTo = vi.fn();
	const metrics = { scrollBy, scrollTo, scrollHeight: 1000, clientHeight: 200 };
	for (const [name, value] of Object.entries(metrics)) {
		Object.defineProperty(details, name, { value, configurable: true });
	}
	return { scrollBy, scrollTo };
}

function lastTop(scroll: Mock): number {
	const options = scroll.mock.lastCall?.[0] as { top: number } | undefined;
	if (options === undefined) throw new Error("the details did not scroll");
	return options.top;
}

function offer(params: unknown = batch, id = "req-1"): QuestionRequest {
	const request = parseQuestionRequest(id, params);
	if (request === null) throw new Error("invalid offer");
	return request;
}

function mountOffer(request: QuestionRequest) {
	const respond = vi.fn();
	const { handlers, session } = openApp(respond);
	session.activeThreadId = request.threadId;
	handlers.onQuestion(request);
	render(App, { props: { session } });
	return { handlers, session, respond };
}

function action(name: string) {
	return fireEvent.click(screen.getByRole("button", { name }));
}

function field(name: string) {
	return screen.getByRole("textbox", { name });
}

async function rejectAnswer(
	handlers: RpcHandlers,
	path: string,
	message: string,
) {
	handlers.onNotification(
		notice("warning", {
			threadId: batch.threadId,
			requestId: "req-1",
			field: path,
			message,
			reason: "invalid_answer",
		}),
	);
	await tick();
	await tick();
}

function editorOffer(input: string, extra: object = {}) {
	return offer({
		...batch,
		questions: [
			{
				...batch.questions[1],
				id: "q1",
				input,
				min: undefined,
				max: undefined,
				default: {},
				...extra,
			},
		],
	});
}

describe("structured question pages", () => {
	afterEach(() => {
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	test("scrolls questions and Review from the title and actions without taking editor, modifier or IME keys", async () => {
		const request = offer({ ...batch, questions: batch.questions.slice(0, 2) });
		const submit = vi.fn();
		render(QuestionCard, { props: props(request, submit, vi.fn()) });
		const details = () =>
			screen.getByRole("region", { name: "Question details" });
		const page = details();
		const { scrollBy, scrollTo } = mockScrolling(page);
		const title = screen.getByRole("heading", { name: "Storage" });
		const note = field("Note for Disk");
		expect(await fireEvent.keyDown(note, { key: "Home" })).toBe(true);
		expect(await fireEvent.keyDown(note, { key: "PageDown" })).toBe(true);
		expect(await fireEvent.keyDown(title, { key: "End", ctrlKey: true })).toBe(
			true,
		);
		expect(
			await fireEvent.keyDown(title, { key: "PageUp", isComposing: true }),
		).toBe(true);
		await fireEvent.keyUp(title, { key: "PageUp" });
		expect(scrollBy).not.toHaveBeenCalled();
		expect(scrollTo).not.toHaveBeenCalled();

		expect(await fireEvent.keyDown(title, { key: "ArrowDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(48);
		page.scrollTop = 320;
		await action("Next");
		expect(details().scrollTop).toBe(0);
		details().scrollTop = 120;
		await action("Review");
		const review = details();
		expect(review.scrollTop).toBe(0);
		const scrolling = mockScrolling(review);
		const heading = screen.getByRole("heading", { name: "Review" });
		expect(document.activeElement).toBe(heading);
		expect(await fireEvent.keyDown(heading, { key: "PageDown" })).toBe(false);
		expect(lastTop(scrolling.scrollBy)).toBe(152);
		const send = screen.getByRole("button", { name: "Submit" });
		send.focus();
		expect(await fireEvent.keyDown(send, { key: "End" })).toBe(false);
		expect(lastTop(scrolling.scrollTo)).toBe(1000);
		expect(submit).not.toHaveBeenCalled();
	});

	test("retains picks, Other and notes through Review, matching correction and final resolution with one deadline", async () => {
		vi.useFakeTimers({
			toFake: [
				"performance",
				"setTimeout",
				"clearTimeout",
				"setInterval",
				"clearInterval",
			],
		});
		const { handlers, respond, session } = mountOffer(offer());
		await tick();
		expect(screen.getByText("4:12 left")).toBeTruthy();
		expect(screen.getByText("Choose where to keep this draft.")).toBeTruthy();
		expect(screen.queryByText("Retention")).toBeNull();
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		const disk = screen.getByRole("radio", { name: /Disk/ });
		const memory = screen.getByRole("radio", { name: /Memory/ });
		expect(disk.matches(":checked")).toBe(true);
		disk.focus();
		await tick();
		expect(screen.getByText("drafts/current.txt")).toBeTruthy();
		await fireEvent.keyDown(disk, { key: "ArrowUp" });
		expect(document.activeElement).toBe(memory);
		expect(disk.matches(":checked")).toBe(true);
		expect(screen.queryByText("drafts/current.txt")).toBeNull();
		await fireEvent.input(field("Note for Disk"), {
			target: { value: "keep private" },
		});
		await action("Next");
		expect((field("Retention") as HTMLInputElement).value).toBe("7");
		await fireEvent.input(field("Retention"), { target: { value: "31" } });
		await action("Next");
		expect(field("Retention").getAttribute("aria-invalid")).toBe("true");
		await fireEvent.input(field("Retention"), { target: { value: "7.50" } });
		await action("Next");
		await action("Review");
		expect(screen.getByRole("heading", { name: "Copies" })).toBeTruthy();
		await fireEvent.click(screen.getByRole("checkbox", { name: /Archive/ }));
		await fireEvent.input(field("Other answer for Copies"), {
			target: { value: "Local" },
		});
		await fireEvent.input(field("Note for Copies"), {
			target: { value: "also private" },
		});
		await action("Review");
		expect(screen.getByRole("heading", { name: "Review" })).toBeTruthy();
		expect(screen.getByText("keep private")).toBeTruthy();
		expect(screen.getByText("7.50")).toBeTruthy();
		expect(screen.getByText("also private")).toBeTruthy();
		expect(screen.getByText("Recommendations apply at timeout")).toBeTruthy();
		expect(respond).not.toHaveBeenCalled();
		await action("Edit Retention");
		await fireEvent.input(field("Retention"), { target: { value: "8.00" } });
		await action("Review");
		await action("Submit");
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: {
				q1: { picks: ["o2"], optionNotes: { o2: "keep private" } },
				q2: { text: "8.00" },
				q3: { picks: ["o2"], other: "Local", note: "also private" },
			},
		});
		expect(screen.getByRole("heading", { name: "Answer sent" })).toBeTruthy();
		expect(screen.getByText("Recommendations apply at timeout")).toBeTruthy();
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		vi.advanceTimersByTime(8000);
		handlers.onNotification(
			notice("warning", {
				threadId: "t1",
				requestId: "req-1",
				reason: "invalid_answer",
				message: "Change this note.",
				field: "answers.q1.optionNotes.o2",
			}),
		);
		await tick();
		await tick();
		const note = field("Note for Disk");
		expect(document.activeElement).toBe(note);
		expect(note.getAttribute("aria-invalid")).toBe("true");
		expect((note as HTMLTextAreaElement).value).toBe("keep private");
		expect(screen.getByText("4:04 left")).toBeTruthy();
		expect(screen.getByText("Recommendations apply at timeout")).toBeTruthy();
		await fireEvent.input(note, { target: { value: "revised" } });
		await action("Review");
		await action("Submit");
		expect(respond).toHaveBeenLastCalledWith("req-1", {
			answers: {
				q1: { picks: ["o2"], optionNotes: { o2: "revised" } },
				q2: { text: "8.00" },
				q3: { picks: ["o2"], other: "Local", note: "also private" },
			},
		});
		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "t1",
				requestId: "req-1",
				resolution: "answered",
			}),
		);
		await tick();
		expect(session.questionFacts.get('["turn-1","ask-batch"]')).toStrictEqual({
			count: 3,
			resolution: "answered",
		});
		expect(document.body.textContent).not.toMatch(
			/private|revised|another window|Answer sent/,
		);
	});

	test("sends an edited answer one millisecond before zero and waits through a late correction", async () => {
		vi.useFakeTimers({ toFake: ["performance", "setTimeout", "clearTimeout"] });
		const user = userEvent.setup({
			advanceTimers: (ms) => {
				vi.advanceTimersByTime(ms);
			},
		});
		vi.advanceTimersByTime(3000);
		const { handlers, respond, session } = mountOffer(
			offer({
				...batch,
				serverTime: batch.expiresAt - 1000,
				questions: batch.questions.slice(0, 1),
			}),
		);
		await fireEvent.input(field("Note for Disk"), {
			target: { value: "local copy" },
		});
		await action("Review");
		vi.advanceTimersByTime(999);
		await user.click(screen.getByRole("button", { name: "Submit" }));
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: {
				q1: { picks: ["o2"], optionNotes: { o2: "local copy" } },
			},
		});

		vi.advanceTimersByTime(1);
		handlers.onNotification(
			notice("warning", {
				threadId: "t1",
				requestId: "req-1",
				reason: "invalid_answer",
				message: "Change this note.",
				field: "answers.q1.optionNotes.o2",
			}),
		);
		await tick();
		expect(screen.getByRole("timer").textContent).toBe("0:00 left");
		expect(screen.getByRole("heading", { name: /waiting for the host/i })).toBe(
			document.activeElement,
		);
		expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		expect(session.questionSubmissions.get("req-1")?.correction?.field).toBe(
			"answers.q1.optionNotes.o2",
		);
		expect(respond).toHaveBeenCalledTimes(1);
	});

	test.each(["Submit", "Confirm dismissal"])(
		"blocks %s when the countdown callback is suspended",
		async (name) => {
			vi.useFakeTimers({
				toFake: ["performance", "setTimeout", "clearTimeout"],
			});
			const request = offer({
				...batch,
				serverTime: batch.expiresAt - 1000,
				questions: batch.questions.slice(0, 1),
			});
			const submit = vi.fn();
			const dismiss = vi.fn();
			render(QuestionCard, { props: props(request, submit, dismiss) });
			await fireEvent.input(field("Note for Disk"), {
				target: { value: "unsent" },
			});
			await action(name === "Submit" ? "Review" : "Dismiss");
			vi.clearAllTimers();
			vi.advanceTimersByTime(name === "Submit" ? 1000 : 1001);
			await action(name);
			expect(submit).not.toHaveBeenCalled();
			expect(dismiss).not.toHaveBeenCalled();
			expect(screen.getByRole("timer").textContent).toBe("0:00 left");
			expect(screen.queryByRole("button", { name })).toBeNull();
			const heading = screen.getByRole("heading", {
				name: /waiting for the host/i,
			});
			await fireEvent.keyDown(heading, { key: "Escape" });
			expect(dismiss).not.toHaveBeenCalled();
		},
	);

	test("accounts for queued time, never sends at zero and retains edits while switching threads", async () => {
		vi.useFakeTimers({
			toFake: [
				"performance",
				"setTimeout",
				"clearTimeout",
				"setInterval",
				"clearInterval",
			],
		});
		const { handlers, respond, session } = mountOffer(offer());
		handlers.onQuestion(
			offer(
				{ ...batch, itemId: "later", serverTime: batch.expiresAt - 5000 },
				"req-2",
			),
		);
		await tick();
		expect(document.body.textContent).toContain("0:05 left");
		await fireEvent.input(field("Other answer for Storage"), {
			target: { value: "non-default" },
		});
		session.activeThreadId = "elsewhere";
		await tick();
		expect(screen.queryByText("Storage")).toBeNull();
		session.activeThreadId = "t1";
		await tick();
		expect((field("Other answer for Storage") as HTMLInputElement).value).toBe(
			"non-default",
		);
		vi.advanceTimersByTime(3000);
		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "t1",
				requestId: "req-1",
				resolution: "answered",
			}),
		);
		await tick();
		expect(screen.getByText("0:02 left")).toBeTruthy();
		expect((field("Other answer for Storage") as HTMLInputElement).value).toBe(
			"",
		);
		expect(document.body.textContent).not.toContain("another window");
		vi.advanceTimersByTime(2000);
		await tick();
		expect(screen.getByText("0:00 left")).toBeTruthy();
		expect(respond).not.toHaveBeenCalled();
		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "t1",
				requestId: "req-2",
				resolution: "timedOut",
			}),
		);
		await tick();
		expect(screen.queryByText("0:00 left")).toBeNull();
		expect(respond).not.toHaveBeenCalled();
	});

	test("distinguishes an unmarked boolean, explicit false, question skip and dirty batch dismissal", async () => {
		const request = offer({
			...batch,
			questions: [
				{
					...batch.questions[0],
					isOther: false,
					input: "boolean",
					default: {},
				},
			],
		});
		const { respond } = mountOffer(request);
		await tick();
		expect(
			screen.getAllByRole("radio").some((node) => node.matches(":checked")),
		).toBe(false);
		await action("Review");
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		await fireEvent.click(screen.getByRole("radio", { name: /Disk/ }));
		await action("Review");
		expect(screen.getByText(/false/i)).toBeTruthy();
		await action("Edit Storage");
		await fireEvent.input(field("Note for Storage"), {
			target: { value: "skipped by choice" },
		});
		await action("Skip");
		expect(screen.getByText("Skipped")).toBeTruthy();
		await action("Dismiss");
		expect(respond).not.toHaveBeenCalled();
		await action("Keep editing");
		await action("Submit");
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: { q1: { note: "skipped by choice" } },
		});
	});

	test("keyboard focus, digits and Review do not choose a verdict or submit it, and resolution restores the composer", async () => {
		const respond = vi.fn();
		const { session, handlers } = openApp(respond);
		const user = userEvent.setup();
		session.activeThreadId = "t1";
		session.connection = "connected";
		render(App, { props: { session } });
		const composer = document.getElementById("prompt");
		if (!(composer instanceof HTMLTextAreaElement))
			throw new Error("no composer");
		composer.focus();
		await fireEvent.input(composer, { target: { value: "keep my message" } });
		await fireEvent.compositionStart(composer);
		const request = offer({
			...batch,
			questions: [
				{
					...batch.questions[0],
					isOther: false,
					input: "boolean",
					default: {},
				},
			],
		});
		handlers.onQuestion(request);
		await tick();
		expect(document.activeElement).toBe(composer);
		await fireEvent.compositionEnd(composer);
		const memory = screen.getByRole("radio", { name: /Memory/ });
		const disk = screen.getByRole("radio", { name: /Disk/ });
		memory.focus();
		await user.keyboard("1{ArrowDown}");
		expect(document.activeElement).toBe(disk);
		expect(memory.matches(":checked") || disk.matches(":checked")).toBe(false);
		await user.keyboard(" ");
		expect(disk.matches(":checked")).toBe(true);
		await action("Review");
		await user.keyboard("{Enter}");
		expect(session.questionSubmissions.has(request.id)).toBe(false);
		screen.getByRole("button", { name: "Submit" }).focus();
		await user.keyboard("{Enter}");
		expect(
			session.questionSubmissions.get(request.id)?.selections[0]?.picked,
		).toEqual(["o2"]);
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: { q1: { picks: ["o2"] } },
		});
		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "t1",
				requestId: "req-1",
				resolution: "answered",
			}),
		);
		await tick();
		await tick();
		expect(document.activeElement).toBe(composer);
		expect(composer.value).toBe("keep my message");
		await fireEvent.input(composer, { target: { value: "" } });
	});

	test("range and date controls require an answer, while ranges preserve exact spelling and reject nonfinite data", async () => {
		const { respond, handlers } = mountOffer(
			editorOffer("range", { min: -4, max: 4 }),
		);
		const slider = screen.getByRole("slider");
		await action("Review");
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		await fireEvent.input(slider, { target: { value: "2" } });
		const entry = field("Retention") as HTMLInputElement;
		expect(entry.value).toBe("2");
		for (const invalid of ["-4.01", "4.1", "1e999", "+1", "NaN", "0x2"]) {
			await fireEvent.input(entry, { target: { value: invalid } });
			expect(entry.getAttribute("aria-invalid")).toBe("true");
		}
		await fireEvent.input(entry, { target: { value: "-4.00e0" } });
		await action("Review");
		await action("Submit");
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: { q1: { text: "-4.00e0" } },
		});
		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "t1",
				requestId: "req-1",
				resolution: "answered",
			}),
		);
		handlers.onQuestion({ ...editorOffer("date"), id: "date" });
		await tick();
		const date = screen.getByLabelText("Retention", { selector: "input" });
		expect(date.getAttribute("type")).toBe("date");
		await fireEvent.input(date, { target: { value: "2028-02-29" } });
		await action("Review");
		await action("Submit");
		expect(respond).toHaveBeenLastCalledWith("date", {
			answers: { q1: { text: "2028-02-29" } },
		});
	});

	test("a batch correction stays actionable without revealing text in the generic notice or resending an unchanged reply", async () => {
		const { respond, handlers } = mountOffer(
			editorOffer("text", { default: { text: "sensitive" } }),
		);
		await action("Review");
		expect(screen.getByText("Recommendation")).toBeTruthy();
		await action("Submit");
		await rejectAnswer(handlers, "answers", "Reduce the total.");
		expect(screen.getByText("Reduce the total.")).toBeTruthy();
		await action("Submit");
		expect(respond).toHaveBeenCalledTimes(1);
		await action("Edit Retention");
		await fireEvent.input(field("Retention"), { target: { value: "changed" } });
		expect(screen.queryByText("Reduce the total.")).toBeNull();
		await fireEvent.input(field("Retention"), {
			target: { value: "sensitive" },
		});
		await action("Back");
		expect(shownAlert()?.textContent).toBe("Reduce the total.");
		expect(
			screen.getByRole("button", { name: "Submit" }).matches(":disabled"),
		).toBe(true);
		await action("Submit");
		expect(respond).toHaveBeenCalledTimes(1);
		await action("Edit Retention");
		await fireEvent.input(field("Retention"), { target: { value: "short" } });
		await action("Review");
		await action("Submit");
		expect(respond).toHaveBeenLastCalledWith("req-1", {
			answers: { q1: { text: "short" } },
		});
		expect(document.body.textContent).not.toMatch(/sensitive|Reduce the total/);
	});

	test("Next can return to a later rejected field without clearing it or resending", async () => {
		const { handlers, respond } = mountOffer(
			offer({ ...batch, questions: batch.questions.slice(0, 2) }),
		);
		await action("Next");
		await action("Review");
		await action("Submit");
		await rejectAnswer(handlers, "answers.q2.text", "Choose fewer days.");
		expect(document.activeElement).toBe(field("Retention"));
		await action("Back");
		expect(
			screen.getByRole("button", { name: "Submit" }).matches(":disabled"),
		).toBe(true);
		await action("Submit");
		await action("Back");
		await action("Back");
		await tick();
		expect(document.activeElement).toBe(
			screen.getByRole("heading", { name: "Storage" }),
		);
		expect(shownAlert()).toBeNull();
		expect(
			screen.getByRole("button", { name: "Next" }).matches(":disabled"),
		).toBe(false);
		await fireEvent.input(field("Note for Disk"), {
			target: { value: "keep local" },
		});
		await action("Next");
		await tick();
		const answer = field("Retention");
		expect(document.activeElement).toBe(answer);
		const note = field("Note for Retention");
		note.focus();
		await fireEvent.input(note, { target: { value: "days" } });
		expect(document.activeElement).toBe(note);
		expect(answer.getAttribute("aria-invalid")).toBe("true");
		expect(
			screen.getByRole("button", { name: "Review" }).matches(":disabled"),
		).toBe(true);
		answer.focus();
		await fireEvent.input(answer, { target: { value: "3" } });
		expect(document.activeElement).toBe(answer);
		await action("Review");
		expect(shownAlert()).toBeNull();
		expect(respond).toHaveBeenCalledTimes(1);
		await action("Submit");
		expect(respond).toHaveBeenLastCalledWith("req-1", {
			answers: {
				q1: { picks: ["o2"], optionNotes: { o2: "keep local" } },
				q2: { text: "3", note: "days" },
			},
		});
	});

	test("Review identifies the outstanding field and returns focus to it for correction", async () => {
		const { handlers, respond } = mountOffer(
			offer({ ...batch, questions: batch.questions.slice(0, 2) }),
		);
		await action("Next");
		await action("Review");
		await action("Submit");
		const message = "Choose fewer days.";
		await rejectAnswer(handlers, "answers.q2.text", message);
		expect(document.activeElement).toBe(field("Retention"));
		await action("Back");
		await tick();
		expect(document.activeElement).toBe(
			screen.getByRole("heading", { name: "Review" }),
		);
		const edit = screen.getByRole("button", {
			name: "Edit Retention",
			description: message,
		});
		expect(shownAlert()?.closest("li")?.contains(edit)).toBe(true);
		await action("Submit");
		expect(respond).toHaveBeenCalledTimes(1);
		await fireEvent.click(edit);
		await tick();
		const answer = field("Retention");
		expect(document.activeElement).toBe(answer);
		await fireEvent.input(answer, { target: { value: "3" } });
		expect(document.activeElement).toBe(answer);
		await action("Review");
		expect(shownAlert()).toBeNull();
		await action("Submit");
		expect(respond).toHaveBeenLastCalledWith("req-1", {
			answers: { q1: { picks: ["o2"] }, q2: { text: "3" } },
		});
	});

	test.each(["answers.q1", "answers.q1.picks", "answers.q1.optionNotes"])(
		"restores %s when toggling a pick only reorders the reply",
		async (path) => {
			const { handlers, respond } = mountOffer(
				offer({
					...batch,
					questions: [
						{
							...batch.questions[2],
							id: "q1",
							default: { picks: ["o1", "o2"] },
						},
					],
				}),
			);
			await fireEvent.input(field("Note for Local"), {
				target: { value: "keep" },
			});
			await action("Review");
			await action("Submit");
			const message = "Revise the selection.";
			await rejectAnswer(handlers, path, message);
			const local = screen.getByRole("checkbox", { name: /Local/ });
			await fireEvent.click(local);
			expect(shownAlert()).toBeNull();
			await fireEvent.click(local);
			expect(shownAlert()?.textContent).toBe(message);
			const note = field("Note for Archive");
			await fireEvent.input(note, { target: { value: "new" } });
			expect(shownAlert()?.textContent).toBe(
				path === "answers.q1.picks" ? message : undefined,
			);
			await fireEvent.input(note, { target: { value: "" } });
			expect(shownAlert()?.textContent).toBe(message);
			expect(
				screen.getByRole("button", { name: "Review" }).matches(":disabled"),
			).toBe(true);
			await fireEvent.click(local);
			await action("Review");
			await action("Submit");
			expect(respond).toHaveBeenLastCalledWith("req-1", {
				answers: { q1: { picks: ["o2"] } },
			});
		},
	);

	test.each([
		["answers.q1.note", "Note for Storage"],
		["answers.q1.optionNotes.o2", "Note for Disk"],
	])("clearing %s restores the rejected omitted note", async (path, label) => {
		const { handlers } = mountOffer(
			offer({ ...batch, questions: batch.questions.slice(0, 1) }),
		);
		await action("Review");
		await action("Submit");
		await rejectAnswer(handlers, path, "Add a note.");
		const note = field(label);
		expect(document.activeElement).toBe(note);
		await fireEvent.input(note, { target: { value: "draft" } });
		expect(shownAlert()).toBeNull();
		await fireEvent.input(note, { target: { value: "" } });
		expect(shownAlert()?.textContent).toBe("Add a note.");
		expect(note.getAttribute("aria-invalid")).toBe("true");
		expect(
			screen.getByRole("button", { name: "Skip" }).matches(":disabled"),
		).toBe(path === "answers.q1.note");
	});

	const limit = "\u{1D400}".repeat(2000);
	const overLimit = `${limit}\u0301`;

	test.each([
		{ label: "Retention", reply: { text: limit } },
		{ label: "Other answer for Storage", reply: { other: limit } },
		{
			label: "Note for Disk",
			reply: { picks: ["o2"], optionNotes: { o2: limit } },
		},
		{ label: "Note for Storage", reply: { picks: ["o2"], note: limit } },
	])("Skip protects $label over 2000 scalars", async ({ label, reply }) => {
		const { respond } = mountOffer(
			label === "Retention"
				? editorOffer("text")
				: offer({ ...batch, questions: batch.questions.slice(0, 1) }),
		);
		const entry = field(label);
		const skip = screen.getByRole("button", { name: "Skip" });
		const review = screen.getByRole("button", { name: "Review" });
		await fireEvent.input(entry, { target: { value: overLimit } });
		expect(entry.getAttribute("aria-invalid")).toBe("true");
		expect(entry.getAttribute("aria-describedby")).toBe(shownAlert()?.id);
		expect(review.matches(":disabled")).toBe(true);
		expect(skip.matches(":disabled")).toBe(true);
		await fireEvent.click(skip);
		expect(field(label)).toHaveProperty("value", overLimit);
		await fireEvent.input(entry, { target: { value: limit } });
		expect(shownAlert()).toBeNull();
		expect(skip.matches(":disabled")).toBe(false);
		await fireEvent.click(review);
		expect(respond).not.toHaveBeenCalled();
		await action("Submit");
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: { q1: reply },
		});
	});

	test("only selected option notes block Skip and an empty answer can be skipped", async () => {
		const { respond } = mountOffer(
			offer({ ...batch, questions: [{ ...batch.questions[2], id: "q1" }] }),
		);
		const local = screen.getByRole("checkbox", { name: /Local/ });
		const archive = screen.getByRole("checkbox", { name: /Archive/ });
		const skip = screen.getByRole("button", { name: "Skip" });
		const review = screen.getByRole("button", { name: "Review" });
		await fireEvent.click(local);
		await fireEvent.click(archive);
		await fireEvent.input(field("Note for Archive"), {
			target: { value: overLimit },
		});
		expect(skip.matches(":disabled")).toBe(true);
		await fireEvent.click(archive);
		expect(shownAlert()).toBeNull();
		expect(skip.matches(":disabled")).toBe(false);
		expect(review.matches(":disabled")).toBe(false);
		await fireEvent.click(archive);
		expect(field("Note for Archive")).toHaveProperty("value", overLimit);
		expect(skip.matches(":disabled")).toBe(true);
		await fireEvent.click(archive);
		await fireEvent.click(local);
		expect(review.matches(":disabled")).toBe(true);
		const note = field("Note for Copies");
		await fireEvent.input(note, { target: { value: overLimit } });
		expect(skip.matches(":disabled")).toBe(true);
		await fireEvent.input(note, { target: { value: "" } });
		await fireEvent.click(skip);
		expect(screen.getByText("Skipped")).toBeTruthy();
		expect(respond).not.toHaveBeenCalled();
		await action("Submit");
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
			answers: { q1: {} },
		});
	});

	test("keeps multiline IME input, Escape leaves the editor and dismissal requires confirmation", async () => {
		const { respond } = mountOffer(editorOffer("textarea"));
		await tick();
		const answer = field("Retention") as HTMLTextAreaElement;
		answer.focus();
		await fireEvent.compositionStart(answer);
		await fireEvent.input(answer, {
			target: { value: "日本語\n각" },
			isComposing: true,
		});
		await fireEvent.keyDown(answer, { key: "Escape" });
		await fireEvent.keyDown(answer, { key: "Enter" });
		await fireEvent.compositionEnd(answer, { data: "日本語\n각" });
		await fireEvent.keyUp(answer, { key: "Escape" });
		await fireEvent.keyUp(answer, { key: "Enter" });
		expect(document.activeElement).toBe(answer);
		answer.setSelectionRange(7, 7);
		await fireEvent.keyDown(answer, { key: "Backspace" });
		expect([answer.selectionStart, answer.selectionEnd]).toEqual([4, 7]);
		await fireEvent.keyDown(answer, { key: "Escape" });
		expect(document.activeElement).not.toBe(answer);
		expect(answer.value).toBe("日本語\n각");
		await action("Dismiss");
		expect(respond).not.toHaveBeenCalled();
		await action("Confirm dismissal");
		expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", { answers: {} });
	});

	test.each(["email", "url", "text", "textarea"])(
		"preserves literal %s input and avoids a direct editor submission",
		async (input) => {
			const { respond } = mountOffer(editorOffer(input));
			const value =
				input === "textarea" ? "  \nsecond line\n" : "  not a URL or email  ";
			const answer = field("Retention");
			await fireEvent.input(answer, { target: { value } });
			await fireEvent.keyDown(answer, { key: "Enter" });
			expect(respond).not.toHaveBeenCalled();
			await action("Review");
			await action("Submit");
			expect(respond).toHaveBeenCalledExactlyOnceWith("req-1", {
				answers: { q1: { text: value } },
			});
		},
	);
});

describe("question card", () => {
	test("keeps the actions outside the scrolling details", () => {
		render(QuestionCard, {
			props: props(databaseRequest, vi.fn(), vi.fn()),
		});
		const details = screen.getByRole("region", { name: "Question details" });
		const submit = screen.getByRole("button", { name: "Submit" });
		expect(details.contains(submit)).toBe(false);
	});

	test("scrolls the details from the title and the actions with the keyboard", async () => {
		render(QuestionCard, {
			props: props(databaseRequest, vi.fn(), vi.fn()),
		});
		const { scrollBy, scrollTo } = mockScrolling(
			screen.getByRole("region", { name: "Question details" }),
		);
		const title = screen.getByRole("heading", { name: "Answer this question" });
		const submit = screen.getByRole("button", { name: "Submit" });
		const dismiss = screen.getByRole("button", { name: "Dismiss" });

		expect(await fireEvent.keyDown(title, { key: "ArrowDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(48);
		expect(await fireEvent.keyDown(title, { key: "ArrowUp" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(-48);

		expect(await fireEvent.keyDown(submit, { key: "PageDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(152);
		expect(await fireEvent.keyDown(dismiss, { key: "PageUp" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(-152);

		expect(await fireEvent.keyDown(title, { key: "Home" })).toBe(false);
		expect(lastTop(scrollTo)).toBe(0);
		expect(await fireEvent.keyDown(dismiss, { key: "End" })).toBe(false);
		expect(lastTop(scrollTo)).toBe(1000);
	});

	test("names the question as the group description", () => {
		render(QuestionCard, {
			props: props(databaseRequest, vi.fn(), vi.fn()),
		});
		const group = screen.getByRole("group", {
			name: "Database",
			description: "Which database should the service use?",
		});
		const prompt = group.querySelector<HTMLElement>("p.prompt");
		expect(prompt?.id).toBe(group.getAttribute("aria-describedby"));
	});

	test("leaves scrolling keys to a radio and a text field in the details", async () => {
		const [first] = databaseRequest.questions;
		if (first === undefined) throw new Error("no question in the fixture");
		render(QuestionCard, {
			props: props(
				{ ...databaseRequest, questions: [{ ...first, isOther: true }] },
				vi.fn(),
				vi.fn(),
			),
		});
		const { scrollBy, scrollTo } = mockScrolling(
			screen.getByRole("region", { name: "Question details" }),
		);
		const radio = screen.getByRole("radio", { name: /SQLite/ });
		const field = screen.getByRole("textbox", {
			name: "Other answer for Database",
		});
		const title = screen.getByRole("heading", { name: "Answer this question" });

		expect(await fireEvent.keyDown(radio, { key: "ArrowDown" })).toBe(true);
		expect(await fireEvent.keyDown(field, { key: "Home" })).toBe(true);
		expect(await fireEvent.keyDown(field, { key: "PageDown" })).toBe(true);
		expect(
			await fireEvent.keyDown(title, { key: "PageDown", metaKey: true }),
		).toBe(true);
		expect(scrollBy).not.toHaveBeenCalled();
		expect(scrollTo).not.toHaveBeenCalled();
	});

	test("Escape dismisses with the cancel shape", async () => {
		const respond = vi.fn();
		let handlers: RpcHandlers | undefined;
		const session = new Session((_url, incoming) => {
			handlers = incoming;
			return port(respond);
		});
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		if (handlers === undefined) throw new Error("the session did not dial");
		session.activeThreadId = "thread-1";
		handlers.onQuestion(databaseRequest);
		render(App, { props: { session } });
		await tick();
		const details = screen.getByRole("region", { name: "Question details" });
		await fireEvent.keyDown(details, { key: "Escape" });
		expect(respond).toHaveBeenCalledWith("req-1", { answers: {} });
	});

	test("Cancel on the sandbox choice sends {answers: {}}", async () => {
		const respond = vi.fn();
		let handlers: RpcHandlers | undefined;
		const session = new Session((_url, incoming) => {
			handlers = incoming;
			return port(respond);
		});
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		if (handlers === undefined) throw new Error("the session did not dial");
		session.activeThreadId = "thread-1";
		handlers.onQuestion(sandboxRequest);
		render(App, { props: { session } });
		await tick();
		await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
		expect(respond).toHaveBeenCalledWith("req-2", { answers: {} });
	});

	test("answers a question by keyboard alone", async () => {
		const onSubmit = vi.fn();
		const user = userEvent.setup();
		render(QuestionCard, {
			props: props(databaseRequest, onSubmit, vi.fn()),
		});
		await tick();
		await user.tab();
		expect(document.activeElement).toBe(
			screen.getByRole("radio", { name: /SQLite/ }),
		);
		await user.keyboard("{ArrowDown}");
		const submit = screen.getByRole("button", { name: "Submit" });
		for (let step = 0; step < 10 && document.activeElement !== submit; step++) {
			await user.tab();
		}
		await user.keyboard("{Enter}");
		expect(onSubmit).toHaveBeenCalledWith(databaseRequest, [
			{ picked: ["Postgres"], other: "" },
		]);
	});
});

describe("question display", () => {
	test("shows look-alike labels apart and submits the offered label", async () => {
		const onSubmit = vi.fn();
		const request: QuestionRequest = {
			...databaseRequest,
			questions: [
				{
					id: "q1",
					header: "Pick\u202e",
					question: "Which\none?",
					isOther: false,
					multiSelect: false,
					options: [
						{ label: "Yes", description: "a\tb", preview: null },
						{ label: "Yes\u200b", description: "", preview: "\n\tcode\u0000" },
					],
				},
			],
		};
		render(QuestionCard, { props: props(request, onSubmit, vi.fn()) });
		const legend = document.querySelector("legend");
		expect(legend?.textContent).toBe("Pick\u202e");
		expect(legend?.querySelector(".escape")?.getAttribute("data-escape")).toBe(
			"U+202E",
		);
		expect(screen.getByText("Which one?")).toBeTruthy();
		expect(screen.getByText("a b")).toBeTruthy();
		expect(screen.getByText("Yes")).toBeTruthy();
		await fireEvent.click(screen.getByRole("radio", { name: /Yes<U\+200B>/ }));
		const preview = document.querySelector(".preview");
		expect(preview?.textContent).toBe("    code\u0000");
		expect(preview?.querySelector(".escape")?.getAttribute("data-escape")).toBe(
			"U+0000",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(request, [
			{ picked: ["Yes\u200b"], other: "" },
		]);
	});
});

describe("question answer text", () => {
	test("keeps the answer alert mounted and announces the sent status once through onAnnounce", async () => {
		const onAnnounce = vi.fn();
		const { rerender } = render(QuestionCard, {
			props: { ...props(otherRequest, vi.fn(), vi.fn()), onAnnounce },
		});
		const fieldAlert = document.querySelector(".field-error");
		expect(fieldAlert?.getAttribute("role")).toBe("alert");
		expect(fieldAlert?.textContent).toBe("");
		expect(screen.queryByRole("status")).toBeNull();
		await fireEvent.input(otherField(), { target: { value: "a\u0000b" } });
		expect(shownAlert()).toBe(fieldAlert);
		expect(onAnnounce).not.toHaveBeenCalled();
		await rerender({
			submission: {
				selections: [{ picked: [], other: "sent" }],
				correction: null,
			},
		});
		expect(document.querySelector(".sent")?.textContent).toBe(
			"Answer sent. Waiting for the question to close.",
		);
		expect(screen.queryByRole("status")).toBeNull();
		expect(onAnnounce).toHaveBeenCalledExactlyOnceWith(
			"Answer sent. Waiting for the question to close.",
		);
	});

	test("keeps an over-limit answer in the field with an error and does not submit it", async () => {
		const onSubmit = vi.fn();
		render(QuestionCard, { props: props(otherRequest, onSubmit, vi.fn()) });
		expect(otherField().hasAttribute("maxlength")).toBe(false);
		const full = "\u{1F600}".repeat(2000);
		await fireEvent.input(otherField(), { target: { value: `${full}x` } });
		expect(otherField().value).toBe(`${full}x`);
		const alert = shownAlert();
		expect(alert?.textContent).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
		expect(otherField().getAttribute("aria-describedby")).toBe(alert?.id);
		expect(otherField().getAttribute("aria-invalid")).toBe("true");
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).not.toHaveBeenCalled();
		await fireEvent.input(otherField(), { target: { value: full } });
		expect(shownAlert()).toBeNull();
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(otherRequest, [
			{ picked: [], other: full },
		]);
	});

	test("refuses a multiline paste whole and keeps the answer", async () => {
		render(QuestionCard, { props: props(otherRequest, vi.fn(), vi.fn()) });
		await fireEvent.input(otherField(), { target: { value: "keep" } });
		expect(
			await fireEvent.drop(otherField(), { dataTransfer: pasted("a\nb") }),
		).toBe(false);
		expect(otherField().value).toBe("keep");
		expect(shownAlert()?.textContent).toBe(
			"This field takes one line. Nothing was pasted.",
		);
		await fireEvent.input(otherField(), { target: { value: "keep" } });
		expect(shownAlert()).toBeNull();
		expect(
			await fireEvent.paste(otherField(), {
				clipboardData: pasted("a\u2028b"),
			}),
		).toBe(false);
		expect(otherField().value).toBe("keep");
		expect(shownAlert()?.textContent).toBe(
			"This field takes one line. Nothing was pasted.",
		);
		expect(
			await fireEvent.paste(otherField(), {
				clipboardData: pasted("one line"),
			}),
		).toBe(true);
		await fireEvent.input(otherField(), { target: { value: "keep it" } });
		expect(shownAlert()).toBeNull();
	});

	test("Backspace in the Other answer selects the whole conjoining Hangul cluster", async () => {
		render(QuestionCard, { props: props(otherRequest, vi.fn(), vi.fn()) });
		const field = otherField();
		await fireEvent.input(field, { target: { value: "a\u1100\u1161\u11a8" } });
		field.setSelectionRange(4, 4);
		await fireEvent.keyDown(field, { key: "Backspace" });
		expect([field.selectionStart, field.selectionEnd]).toEqual([1, 4]);
	});

	test("refuses a NUL answer and submits whitespace as typed", async () => {
		const onSubmit = vi.fn();
		render(QuestionCard, { props: props(otherRequest, onSubmit, vi.fn()) });
		await fireEvent.input(otherField(), { target: { value: "a\u0000b" } });
		expect(shownAlert()?.textContent).toBe(
			"Remove the NUL character from this answer.",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).not.toHaveBeenCalled();
		await fireEvent.input(otherField(), { target: { value: " \u3000 " } });
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(otherRequest, [
			{ picked: [], other: " \u3000 " },
		]);
	});

	test("sends nothing while a submitted answer waits", async () => {
		const onSubmit = vi.fn();
		const onDismiss = vi.fn();
		render(QuestionCard, {
			props: {
				...props(otherRequest, onSubmit, onDismiss),
				submission: {
					selections: [{ picked: [], other: "sent" }],
					correction: null,
				},
			},
		});
		expect(otherField().value).toBe("sent");
		for (const name of ["Submit", "Skip", "Dismiss"]) {
			const button = screen.getByRole("button", { name });
			expect(button.getAttribute("aria-disabled")).toBe("true");
			await fireEvent.click(button);
		}
		await fireEvent.keyDown(screen.getByRole("heading"), { key: "Escape" });
		expect(onSubmit).not.toHaveBeenCalled();
		expect(onDismiss).not.toHaveBeenCalled();
		expect(document.querySelector(".sent")?.textContent).toBe(
			"Answer sent. Waiting for the question to close.",
		);
	});

	test("restores submitted answers and holds a correction it cannot place until an answer changes", async () => {
		const onSubmit = vi.fn();
		render(QuestionCard, {
			props: {
				...props(databaseRequest, onSubmit, vi.fn()),
				submission: {
					selections: [{ picked: ["Postgres"], other: "" }],
					correction: {
						field: "answers.gone.answers[0]",
						reason: "text_too_large",
						message: "invalid text",
					},
				},
			},
		});
		expect(
			(screen.getByRole("radio", { name: /Postgres/ }) as HTMLInputElement)
				.checked,
		).toBe(true);
		expect(shownAlert()?.textContent).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).not.toHaveBeenCalled();
		await fireEvent.click(screen.getByRole("radio", { name: /SQLite/ }));
		expect(shownAlert()).toBeNull();
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(databaseRequest, [
			{ picked: ["SQLite"], other: "" },
		]);
	});

	test("keeps the card after Submit until the request resolves and resubmits after a warning", async () => {
		const respond = vi.fn();
		const { handlers, session } = openApp(respond);
		handlers.onQuestion(otherRequest);
		render(App, { props: { session } });
		await tick();
		await fireEvent.input(otherField(), { target: { value: " two words " } });
		const card = within(
			screen.getByRole("region", { name: "Answer this question" }),
		);
		const submit = card.getByRole("button", { name: "Submit" });
		submit.focus();
		await fireEvent.click(submit);
		expect(respond).toHaveBeenCalledWith("req-1", {
			answers: { q1: { answers: [" two words "] } },
		});
		expect(
			card.getByText("Answer sent. Waiting for the question to close."),
		).toBeTruthy();
		expect(submit.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(submit);
		await fireEvent.click(card.getByRole("button", { name: "Skip" }));
		await fireEvent.click(card.getByRole("button", { name: "Dismiss" }));
		await fireEvent.keyDown(submit, { key: "Escape" });
		expect(respond).toHaveBeenCalledTimes(1);

		handlers.onNotification(
			correction("answers.q1.answers[0]", "disallowed_control"),
		);
		await tick();
		expect(otherField().value).toBe(" two words ");
		const error = screen.getByText(
			"Remove the NUL character from this answer.",
		);
		expect(otherField().getAttribute("aria-describedby")).toBe(error.id);
		expect(submit.getAttribute("aria-disabled")).toBeNull();
		expect(document.activeElement).toBe(submit);
		await fireEvent.click(submit);
		expect(respond).toHaveBeenCalledTimes(1);

		await fireEvent.input(otherField(), {
			target: { value: " two words, fixed " },
		});
		expect(
			screen.queryByText("Remove the NUL character from this answer."),
		).toBeNull();
		await fireEvent.click(submit);
		expect(respond).toHaveBeenCalledTimes(2);
		expect(respond).toHaveBeenLastCalledWith("req-1", {
			answers: { q1: { answers: [" two words, fixed "] } },
		});

		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "thread-1",
				requestId: "req-1",
				resolution: "answered",
			}),
		);
		await tick();
		expect(
			screen.queryByRole("region", { name: "Question details" }),
		).toBeNull();
		expect(screen.getByText("Question answered")).toBeTruthy();
		handlers.onNotification(
			correction("answers.q1.answers[0]", "disallowed_control"),
		);
		await tick();
		expect(
			screen.queryByRole("region", { name: "Question details" }),
		).toBeNull();
		expect(respond).toHaveBeenCalledTimes(2);
	});

	test("defines narrow-viewport reflow rules for 320px viewports matching ApprovalCard", () => {
		const source = readFileSync(
			resolve(import.meta.dirname, "QuestionCard.svelte"),
			"utf8",
		);
		expect(source).toContain("@media (max-width: 52rem)");
		expect(source).toContain("@media (max-width: 28rem)");
		expect(source).toContain("grid-template-columns: minmax(0, 1fr)");
	});

	test("renders typed sandbox_choice and sandbox_root_grant questions using kind/id without English label matching", async () => {
		const onSubmit = vi.fn();
		const typedChoice: QuestionRequest = {
			id: "req-typed-choice",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-choice-1",
			questions: [
				{
					id: "sandbox",
					kind: "sandbox_choice",
					header: "샌드박스",
					question: "샌드박스 없이 실행할까요?",
					isOther: false,
					multiSelect: false,
					options: [
						{
							id: "dangerously_accept",
							label: "자동 계속",
							description: "자동 승인",
							preview: null,
						},
						{
							id: "accept",
							label: "확인 후 계속",
							description: "매번 확인",
							preview: null,
						},
					],
				},
			],
		};
		const { container, unmount } = render(QuestionCard, {
			props: props(typedChoice, onSubmit, vi.fn()),
		});
		expect(screen.getByText("Sandbox unavailable")).toBeTruthy();
		expect(
			container.querySelector('[data-question-kind="sandbox_choice"]'),
		).toBeTruthy();
		const dangerousOption = container.querySelector(
			'[data-sandbox-option="dangerously_accept"]',
		);
		const acceptOption = container.querySelector(
			'[data-sandbox-option="accept"]',
		);
		expect(dangerousOption?.classList.contains("caution")).toBe(true);
		expect(acceptOption?.textContent).toContain("Recommended");
		expect(dangerousOption?.textContent).not.toContain("Recommended");

		await fireEvent.click(screen.getByRole("radio", { name: /확인 후 계속/ }));
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(typedChoice, [
			{ picked: ["accept"], other: "" },
		]);
		unmount();

		const onSubmitGrant = vi.fn();
		const typedGrant: QuestionRequest = {
			id: "req-typed-grant",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-grant-1",
			questions: [
				{
					id: "root_grant",
					kind: "sandbox_root_grant",
					header: "Root access",
					question: "Allow writing to /tmp/build?",
					isOther: false,
					multiSelect: false,
					options: [
						{
							id: "grant_once",
							label: "Once",
							description: "Allow this command.",
							preview: null,
						},
						{
							id: "grant_thread",
							label: "This thread",
							description: "Allow for this thread.",
							preview: null,
						},
						{
							id: "deny",
							label: "No",
							description: "Keep blocked.",
							preview: null,
						},
					],
				},
			],
		};
		const grantView = render(QuestionCard, {
			props: props(typedGrant, onSubmitGrant, vi.fn()),
		});
		expect(screen.getByText("Sandbox write access")).toBeTruthy();
		expect(
			grantView.container.querySelector(
				'[data-question-kind="sandbox_root_grant"]',
			),
		).toBeTruthy();
		expect(
			grantView.container.querySelector('[data-sandbox-option="grant_once"]')
				?.textContent,
		).toContain("Recommended");
		expect(
			grantView.container.querySelector('[data-sandbox-option="grant_thread"]'),
		).toBeTruthy();
		expect(
			grantView.container.querySelector('[data-sandbox-option="deny"]'),
		).toBeTruthy();
		await fireEvent.click(screen.getByRole("radio", { name: /This thread/ }));
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmitGrant).toHaveBeenCalledWith(typedGrant, [
			{ picked: ["grant_thread"], other: "" },
		]);
	});
});
