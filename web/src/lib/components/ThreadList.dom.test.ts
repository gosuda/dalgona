import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import ThreadList from "#lib/components/ThreadList.svelte";
import { threadHue } from "#lib/hue.ts";
import type { ThreadSummary, ThreadTurnOutcomes } from "#lib/types.ts";

const thread: ThreadSummary = {
	id: "thread-1",
	title: "Plan",
	preview: "Write the parser for the config files",
	status: "idle",
	updatedAt: 1,
	model: null,
	cwd: "/work",
};

function props(
	threads: readonly ThreadSummary[],
	extra: {
		activeId?: string | null;
		waitingThreadIds?: ReadonlySet<string>;
		threadTurnOutcomes?: ThreadTurnOutcomes;
	} = {},
) {
	return {
		threads,
		activeId: extra.activeId ?? null,
		loading: false,
		hasMore: false,
		connected: true,
		disabled: false,
		starting: false,
		waitingThreadIds: extra.waitingThreadIds ?? new Set<string>(),
		threadTurnOutcomes: extra.threadTurnOutcomes ?? new Map(),
		onNew: vi.fn(),
		onSelect: vi.fn(),
		onLoadMore: vi.fn(),
	};
}

describe("thread list typography", () => {
	afterEach(() => {
		cleanup();
	});

	test("the thread count is a tabular count", () => {
		const { container } = render(ThreadList, {
			props: props([thread, { ...thread, id: "thread-2" }]),
		});
		expect(container.querySelector(".count")?.textContent).toBe("2");
	});
});

describe("thread list selection", () => {
	afterEach(() => {
		cleanup();
	});

	test("the filter describes a refused multiline paste until correction", async () => {
		render(ThreadList, { props: props([thread]) });
		const input = screen.getByRole("searchbox");
		await fireEvent.paste(input, {
			clipboardData: { getData: () => "one\ntwo" },
		});
		const error = screen.getByText(
			"This field takes one line. Nothing was pasted.",
		);
		expect(input.getAttribute("aria-describedby")).toBe(error.id);
		await fireEvent.input(input, { target: { value: "one" } });
		expect(input.hasAttribute("aria-describedby")).toBe(false);
	});

	test("marks only the open thread with aria-current", () => {
		const second = { ...thread, id: "thread-2", title: "Review" };
		const { container } = render(ThreadList, {
			props: props([thread, second], { activeId: "thread-2" }),
		});
		const rows = [...container.querySelectorAll("button.thread")];
		expect(rows).toHaveLength(2);
		expect(rows[0]?.getAttribute("aria-current")).toBeNull();
		expect(rows[1]?.getAttribute("aria-current")).toBe("true");
		expect(container.querySelectorAll('[aria-current="true"]')).toHaveLength(1);
		expect(container.querySelector(".selected")).toBeNull();
	});

	test("gives each row a hue dot that the text does not depend on", () => {
		const { container } = render(ThreadList, { props: props([thread]) });
		const dot = container.querySelector(".hue-dot");
		expect(dot?.getAttribute("aria-hidden")).toBe("true");
		expect(dot?.getAttribute("data-hue")).toBe(String(threadHue("thread-1")));
	});
});

describe("thread list states", () => {
	afterEach(() => {
		cleanup();
	});

	test.each([
		["completed", "Done"],
		["failed", "Failed"],
		["interrupted", "Stopped"],
	] as const)("shows %s as %s for an idle thread", (outcome, word) => {
		const { container } = render(ThreadList, {
			props: props([thread], {
				threadTurnOutcomes: new Map([["thread-1", outcome]]),
			}),
		});
		const row = container.querySelector("button.thread");
		if (!(row instanceof HTMLElement)) throw new Error("missing thread row");
		expect(within(row).getByText(word)).toBeTruthy();
	});

	test("shows Ready for an idle thread without a finished turn", () => {
		const { container } = render(ThreadList, { props: props([thread]) });
		expect(container.querySelector("button.thread .tag")?.textContent).toBe(
			"Ready",
		);
	});

	test("shows Ready instead of the raw notLoaded thread status", () => {
		const { container } = render(ThreadList, {
			props: props([{ ...thread, status: "notLoaded" }]),
		});
		expect(container.querySelector("button.thread .tag")?.textContent).toBe(
			"Ready",
		);
		expect(screen.queryByText("notLoaded")).toBeNull();
	});
});

describe("thread list start", () => {
	afterEach(() => {
		cleanup();
	});

	test("keeps focus on Start thread while a thread starts", async () => {
		const base = props([thread]);
		const view = render(ThreadList, { props: base });
		const start = screen.getByRole("button", { name: "Start thread" });
		start.focus();
		await view.rerender({ starting: true });
		expect(screen.getByRole("button", { name: "Start thread" })).toBe(start);
		expect(document.activeElement).toBe(start);
		expect(start.getAttribute("aria-disabled")).toBe("true");
		expect(start.hasAttribute("disabled")).toBe(false);
		await fireEvent.click(start);
		expect(base.onNew).not.toHaveBeenCalled();
	});

	test("does not select a thread while a thread starts", async () => {
		const base = props([thread]);
		render(ThreadList, { props: { ...base, starting: true } });
		const row = document.querySelector("button.thread");
		await fireEvent.click(row as Element);
		expect(base.onSelect).not.toHaveBeenCalled();
	});
});

describe("thread list loading", () => {
	afterEach(() => {
		cleanup();
	});

	test("shows the loading line and renders no status region", () => {
		const { container } = render(ThreadList, {
			props: { ...props([]), loading: true },
		});
		expect(container.textContent).toContain("Loading threads…");
		expect(container.querySelectorAll('[role="status"]')).toHaveLength(0);
	});
});

describe("sidebar project grouping and triage", () => {
	afterEach(() => {
		cleanup();
	});

	test("groups threads by project cwd and filters inline while never hiding waiting threads", async () => {
		const alpha: ThreadSummary = {
			...thread,
			id: "t-alpha",
			title: "Alpha refactor",
			cwd: "/work/alpha",
		};
		const beta: ThreadSummary = {
			...thread,
			id: "t-beta",
			title: "Beta deploy",
			cwd: "/work/beta",
		};
		const waiting: ThreadSummary = {
			...thread,
			id: "t-wait",
			title: "Gamma migration",
			cwd: "/work/gamma",
		};
		const { container } = render(ThreadList, {
			props: props([alpha, beta, waiting], {
				waitingThreadIds: new Set(["t-wait"]),
			}),
		});

		const groupNames = [
			...container.querySelectorAll(".project-group .project-name"),
		].map((el) => el.textContent);
		expect(groupNames).toEqual(["alpha", "beta", "gamma"]);

		const search = screen.getByRole("searchbox", {
			name: "Filter sidebar threads",
		});
		await fireEvent.input(search, { target: { value: "alpha" } });

		const titles = [...container.querySelectorAll("button.thread .title")].map(
			(el) => el.textContent,
		);
		expect(titles).toEqual(["Alpha refactor", "Gamma migration"]);
		const waitingRow = container.querySelector(
			'button.thread[data-attention="true"]',
		);
		expect(waitingRow?.textContent).toContain("Waiting");
		expect(waitingRow?.textContent).toContain("Needs attention");
	});

	test.each([
		["waitingOnApproval", "needs approval"],
		["waitingOnUserInput", "needs an answer"],
	] as const)("shows Waiting reason for %s", (flag, reason) => {
		const flagged: ThreadSummary = {
			...thread,
			status: "active",
			activeFlags: [flag],
		};
		const { container } = render(ThreadList, {
			props: props([flagged]),
		});
		const row = container.querySelector("button.thread");
		expect(row?.textContent).toContain("Waiting");
		expect(row?.textContent).toContain(reason);
	});

	test("toggles Waiting triage filter and shows bubbled subagent cue", async () => {
		const idle: ThreadSummary = {
			...thread,
			id: "t-idle",
			title: "Idle work",
		};
		const root: ThreadSummary = {
			...thread,
			id: "t-root",
			title: "Root task",
		};
		const { container } = render(ThreadList, {
			props: {
				...props([idle, root], { waitingThreadIds: new Set(["t-root"]) }),
				bubbledWaitingIds: new Set(["t-root"]),
			},
		});

		const toggle = screen.getByRole("button", { name: /^Waiting/ });
		expect(toggle.getAttribute("aria-pressed")).toBe("false");
		await fireEvent.click(toggle);
		expect(toggle.getAttribute("aria-pressed")).toBe("true");

		const titles = [...container.querySelectorAll("button.thread .title")].map(
			(el) => el.textContent,
		);
		expect(titles).toEqual(["Root task"]);
		expect(container.textContent).toContain("Subagent waiting");
	});
});
