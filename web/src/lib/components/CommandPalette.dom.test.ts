import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import CommandPalette from "#lib/components/CommandPalette.svelte";
import type { ThreadSummary } from "#lib/types.ts";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

const sampleThreads: readonly ThreadSummary[] = [
	{
		id: "t-1",
		title: "Parser cleanup",
		preview: "Refactor tokenizer",
		status: "idle",
		updatedAt: 2,
		model: "gpt-test",
		cwd: "/work/dalgona",
	},
	{
		id: "t-2",
		title: "Release notes",
		preview: "Draft changelog",
		status: "active",
		activeFlags: ["waitingOnApproval"],
		updatedAt: 3,
		model: "gpt-test",
		cwd: "/work/docs",
	},
];

function baseProps(
	overrides: Partial<Parameters<typeof CommandPalette>[1]> = {},
) {
	return {
		open: true,
		connected: true,
		activeThreadId: "t-1",
		running: false,
		threads: sampleThreads,
		waitingThreadIds: new Set(["t-2"]),
		threadTurnOutcomes: new Map([["t-1", "completed" as const]]),
		onClose: vi.fn(),
		onAction: vi.fn(),
		onSelectThread: vi.fn(),
		...overrides,
	};
}

describe("global command palette", () => {
	test("the palette describes a refused multiline paste until correction", async () => {
		render(CommandPalette, { props: baseProps() });
		await tick();
		const input = screen.getByRole("combobox");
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

	test("renders instant modal with grouped Commands and Threads, keycaps, and matched-character highlights", async () => {
		const { container } = render(CommandPalette, { props: baseProps() });
		await tick();

		const dialog = container.querySelector<HTMLDialogElement>("dialog.panel");
		expect(dialog?.open).toBe(true);
		expect(dialog?.classList.contains("instant")).toBe(true);
		expect(screen.getByText("Commands")).toBeTruthy();
		expect(screen.getByText("Threads")).toBeTruthy();
		expect(screen.getByText("Ctrl+B")).toBeTruthy();
		expect(screen.getByText("Open")).toBeTruthy();

		const input = screen.getByRole("combobox", { name: "Command palette" });
		expect(input.getAttribute("placeholder")).toBe("Commands or threads");
		await fireEvent.input(input, { target: { value: "swmo" } });
		await tick();

		const marks = [...container.querySelectorAll("mark.palette-match")].map(
			(node) => node.textContent,
		);
		expect(marks.join("").toLowerCase()).toBe("swmo");
	});

	test("surfaces precondition labels and blocks execution when a thread or idle state is required", async () => {
		const onAction = vi.fn();
		const onClose = vi.fn();
		const view = render(CommandPalette, {
			props: baseProps({
				activeThreadId: null,
				running: false,
				onAction,
				onClose,
			}),
		});
		await tick();

		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "fork" } });
		await tick();

		const option = screen.getByRole("option", { selected: true });
		expect(option.textContent).toContain("Needs active thread");
		expect(option.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.keyDown(input, { key: "Enter" });
		expect(onAction).not.toHaveBeenCalled();
		expect(onClose).not.toHaveBeenCalled();

		await view.rerender({ activeThreadId: "t-1", running: true });
		await tick();
		expect(
			screen.getByRole("option", { selected: true }).textContent,
		).toContain("Needs idle thread");
	});

	test("switches threads and invokes runnable commands from the keyboard", async () => {
		const onSelectThread = vi.fn();
		const onAction = vi.fn();
		const onClose = vi.fn();
		render(CommandPalette, {
			props: baseProps({ onSelectThread, onAction, onClose }),
		});
		await tick();

		const input = screen.getByRole("combobox", { name: "Command palette" });
		await fireEvent.input(input, { target: { value: "release notes" } });
		await tick();
		await fireEvent.keyDown(input, { key: "Enter" });

		expect(onClose).toHaveBeenCalledTimes(1);
		expect(onSelectThread).toHaveBeenCalledWith("t-2");
		expect(onAction).not.toHaveBeenCalled();
	});

	test("Escape closes the palette and returns focus to its opener", async () => {
		const opener = document.createElement("button");
		opener.textContent = "Opener";
		document.body.append(opener);
		opener.focus();

		const onClose = vi.fn();
		const view = render(CommandPalette, {
			props: baseProps({ open: true, onClose }),
		});
		await tick();

		const dialog = document.querySelector<HTMLDialogElement>("dialog[open]");
		expect(dialog).not.toBeNull();
		await fireEvent.keyDown(dialog as HTMLElement, { key: "Escape" });
		expect(onClose).toHaveBeenCalledOnce();

		await view.rerender({ open: false });
		await tick();
		expect(document.activeElement).toBe(opener);
	});
});
