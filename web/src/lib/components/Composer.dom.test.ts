import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { waitFor } from "@testing-library/dom";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import { quoteText, type ShellRun } from "#lib/attachments.ts";
import Composer from "#lib/components/Composer.svelte";
import { Session } from "#lib/session.svelte.ts";
import { isBlank } from "#lib/text/validate.ts";
import type { FileMatch } from "#lib/types.ts";
import { parsePresetListResponse } from "#lib/validation.ts";

function baseProps() {
	return {
		disabled: false,
		fileSearchRoot: "/work",
		running: false,
		followups: [] as readonly string[],
		history: [] as readonly string[],
		onEditFollowup: vi.fn(() => undefined),
		onRemoveFollowup: vi.fn(),
		onSend: vi.fn(),
		onSteer: vi.fn(),
		onFollowup: vi.fn(),
		onInterrupt: vi.fn(),
	};
}

describe("composer focus", () => {
	afterEach(cleanup);

	test("keeps focus on the submit control when a turn starts and switches Send to Interrupt", async () => {
		const view = render(Composer, { props: baseProps() });
		const submit = screen.getByRole("button", { name: "Send" });
		submit.focus();
		await view.rerender({ running: true });
		expect(screen.getByRole("button", { name: "Interrupt" })).toBe(submit);
		expect(document.activeElement).toBe(submit);
	});

	test("returns focus to the message field when the secondary Interrupt disappears", async () => {
		const view = render(Composer, {
			props: { ...baseProps(), running: true },
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "keep going" } });
		const stop = screen.getByRole("button", { name: "Interrupt" });
		stop.focus();
		await view.rerender({ running: false });
		await waitFor(() => {
			expect(document.activeElement).toBe(field);
		});
	});

	test("lists the server's keyword matches for the draft as words", async () => {
		const onMatch = vi.fn(() =>
			Promise.resolve([
				{ word: "ultrathink", byteRange: { start: 0, end: 10 } },
			]),
		);
		render(Composer, { props: { ...baseProps(), onMatch } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "ultrathink" } });
		await waitFor(() => {
			expect(document.querySelector(".keywords")?.textContent).toBe(
				"Keywords: ultrathink",
			);
		});
		expect(onMatch).toHaveBeenCalledWith("ultrathink");
	});
});

describe("running actions", () => {
	afterEach(cleanup);

	test("smart primary switches Send -> Interrupt (empty) -> Steer (draft or attachment)", async () => {
		const onInterrupt = vi.fn();
		const onSteer = vi.fn();
		const view = render(Composer, {
			props: { ...baseProps(), running: false, onInterrupt, onSteer },
		});
		const submit = screen.getByRole("button", { name: "Send" });
		expect(submit.className).toBe("point");

		await view.rerender({ running: true });
		expect(screen.getByRole("button", { name: "Interrupt" })).toBe(submit);
		expect(submit.className).toBe("quiet danger");
		await fireEvent.click(submit);
		expect(onInterrupt).toHaveBeenCalledTimes(1);

		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "change direction" } });
		expect(screen.getByRole("button", { name: "Steer" })).toBe(submit);
		expect(submit.className).toBe("quiet");
		const secondaryStop = screen.getByRole("button", { name: "Interrupt" });
		await fireEvent.click(secondaryStop);
		expect(onInterrupt).toHaveBeenCalledTimes(2);

		await fireEvent.click(submit);
		expect(onSteer).toHaveBeenCalledExactlyOnceWith("change direction", {
			texts: [],
			images: [],
		});
		expect(screen.getByRole("button", { name: "Interrupt" })).toBe(submit);

		const pasted = Array.from({ length: 10 }, (_, i) => `line ${i}`).join("\n");
		await fireEvent.paste(field, { clipboardData: pastedText(pasted) });
		expect(screen.getByRole("button", { name: "Steer" })).toBe(submit);
		await fireEvent.click(submit);
		expect(onSteer).toHaveBeenLastCalledWith("", {
			texts: [pasted],
			images: [],
		});
		expect(screen.queryByText("Pasted text · 10 lines")).toBeNull();
		expect(screen.getByRole("button", { name: "Interrupt" })).toBe(submit);

		const shot = pngFile("steer.png");
		await fireEvent.paste(field, { clipboardData: pastedFiles([shot]) });
		await waitFor(() => {
			expect(screen.getByText("Image · steer.png · 8 B")).toBeTruthy();
		});
		expect(screen.getByRole("button", { name: "Steer" })).toBe(submit);
		await fireEvent.click(submit);
		expect(onSteer).toHaveBeenCalledTimes(3);
		expect(screen.queryByText("Image · steer.png · 8 B")).toBeNull();
	});

	test("offers no Interrupt button while idle", () => {
		render(Composer, { props: baseProps() });
		expect(screen.queryByRole("button", { name: "Interrupt" })).toBeNull();
	});
});

describe("follow-up queue", () => {
	afterEach(cleanup);

	test("Alt+Enter queues and the entry is listed", async () => {
		const onFollowup = vi.fn();
		const view = render(Composer, {
			props: { ...baseProps(), running: true, onFollowup },
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "after the build" } });
		await fireEvent.keyDown(field, { key: "Enter", altKey: true });
		expect(onFollowup).toHaveBeenCalledWith("after the build");
		await view.rerender({ followups: ["after the build"] });
		expect(
			screen.getByRole("list", { name: "Queued follow-ups" }).textContent,
		).toContain("after the build");
	});

	test("Steer now steers the chosen queued follow-up while running", async () => {
		const onSteerFollowup = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				running: true,
				followups: ["first", "second"],
				onSteerFollowup,
			},
		});
		const buttons = screen.getAllByRole("button", { name: "Steer now" });
		expect(buttons).toHaveLength(2);
		await fireEvent.click(buttons[1] as HTMLElement);
		expect(onSteerFollowup).toHaveBeenCalledExactlyOnceWith(1);
	});

	test("Ctrl+ArrowUp and Meta+ArrowUp recall the latest queued follow-up", async () => {
		const onEditFollowup = vi.fn(() => "latest queued");
		render(Composer, {
			props: {
				...baseProps(),
				followups: ["older", "latest queued"],
				onEditFollowup,
			},
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.keyDown(field, { key: "ArrowUp", ctrlKey: true });
		expect(onEditFollowup).toHaveBeenCalledExactlyOnceWith(1);
		expect(field.value).toBe("latest queued");
		await fireEvent.keyDown(field, { key: "ArrowUp", metaKey: true });
		expect(onEditFollowup).toHaveBeenCalledTimes(2);
	});

	test("Edit returns the text to the composer", async () => {
		const onEditFollowup = vi.fn(() => "second follow-up");
		render(Composer, {
			props: {
				...baseProps(),
				followups: ["first", "second follow-up"],
				onEditFollowup,
			},
		});
		await fireEvent.click(
			screen.getAllByRole("button", { name: "Edit" })[1] as HTMLElement,
		);
		expect(onEditFollowup).toHaveBeenCalledWith(1);
		expect(
			(screen.getByRole("textbox", { name: "Message" }) as HTMLTextAreaElement)
				.value,
		).toBe("second follow-up");
	});

	test("Remove drops only that entry", async () => {
		const onRemoveFollowup = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				followups: ["a", "b", "c"],
				onRemoveFollowup,
			},
		});
		await fireEvent.click(
			screen.getAllByRole("button", { name: "Remove" })[1] as HTMLElement,
		);
		expect(onRemoveFollowup).toHaveBeenCalledWith(1);
	});
});

describe("composer history", () => {
	afterEach(cleanup);

	test("ArrowUp at the start recalls the last message and ArrowDown restores the draft", async () => {
		render(Composer, {
			props: { ...baseProps(), history: ["first message", "last message"] },
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "dr" } });
		field.setSelectionRange(0, 0);
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("last message");
		field.setSelectionRange(0, 0);
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("first message");
		field.setSelectionRange(field.value.length, field.value.length);
		await fireEvent.keyDown(field, { key: "ArrowDown" });
		expect(field.value).toBe("last message");
		field.setSelectionRange(field.value.length, field.value.length);
		await fireEvent.keyDown(field, { key: "ArrowDown" });
		expect(field.value).toBe("dr");
	});

	test("ArrowUp recalls again after a recall without moving the caret", async () => {
		render(Composer, {
			props: { ...baseProps(), history: ["first message", "last message"] },
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		field.setSelectionRange(0, 0);
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("last message");
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("first message");
	});

	test("typing into a recalled message makes the edited text the draft", async () => {
		render(Composer, {
			props: { ...baseProps(), history: ["old"] },
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		field.setSelectionRange(0, 0);
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("old");
		await fireEvent.input(field, { target: { value: "old edited" } });
		field.setSelectionRange(0, 0);
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("old");
		await fireEvent.keyDown(field, { key: "ArrowDown" });
		expect(field.value).toBe("old edited");
	});
});

describe("interrupt guard", () => {
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	test("one Esc arms and shows the hint; a second Esc within the window interrupts", async () => {
		const onInterrupt = vi.fn();
		render(Composer, { props: { ...baseProps(), running: true, onInterrupt } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.keyDown(field, { key: "Escape" });
		expect(onInterrupt).not.toHaveBeenCalled();
		expect(document.getElementById("composer-help")?.textContent).toBe(
			"Esc again to interrupt",
		);
		await fireEvent.keyDown(field, { key: "Escape" });
		expect(onInterrupt).toHaveBeenCalledTimes(1);
	});

	test("the hint clears after the window", async () => {
		vi.useFakeTimers();
		render(Composer, { props: { ...baseProps(), running: true } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.keyDown(field, { key: "Escape" });
		expect(document.getElementById("composer-help")?.textContent).toBe(
			"Esc again to interrupt",
		);
		await vi.advanceTimersByTimeAsync(2000);
		await tick();
		expect(document.getElementById("composer-help")?.textContent).toContain(
			"Enter to steer",
		);
	});

	test("one Esc interrupts at once during a rate-limit wait", async () => {
		const onInterrupt = vi.fn();
		render(Composer, {
			props: { ...baseProps(), running: true, retrying: true, onInterrupt },
		});
		await fireEvent.keyDown(screen.getByRole("textbox", { name: "Message" }), {
			key: "Escape",
		});
		expect(onInterrupt).toHaveBeenCalledTimes(1);
	});

	test("Esc while idle does nothing", async () => {
		const onInterrupt = vi.fn();
		render(Composer, { props: { ...baseProps(), onInterrupt } });
		const field = screen.getByRole("textbox", { name: "Message" });
		const before = document.getElementById("composer-help")?.textContent;
		await fireEvent.keyDown(field, { key: "Escape" });
		await fireEvent.keyDown(field, { key: "Escape" });
		expect(onInterrupt).not.toHaveBeenCalled();
		expect(document.getElementById("composer-help")?.textContent).toBe(before);
	});
});

describe("inline composer pickers and floating popups", () => {
	afterEach(cleanup);

	const status = {
		model: "gpt-test",
		approval: "auto",
		sandbox: "workspace-write",
		effort: "medium",
	};

	const model = {
		id: "gpt-test",
		label: "GPT Test",
		description: "Model",
		hidden: false,
		efforts: ["low", "medium", "high"],
		defaultEffort: "medium",
		presets: [],
		inputModalities: ["text", "image"],
	};

	test("keeps the selected slash command in view when navigation wraps", async () => {
		render(Composer, { props: baseProps() });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "/" } });
		const last = screen.getAllByRole("option").at(-1);
		if (!last) throw new Error("missing slash commands");
		const reveal = vi.spyOn(last, "scrollIntoView");
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(last.getAttribute("aria-selected")).toBe("true");
		expect(reveal).toHaveBeenCalledWith({ block: "nearest" });
	});

	test("reveals the complete picker values from the compact options control", async () => {
		render(Composer, {
			props: { ...baseProps(), status, models: [model], connected: true },
		});
		const options = screen.getByRole("button", { name: "Options" });
		await fireEvent.click(options);
		expect(options.getAttribute("aria-expanded")).toBe("true");
		expect(
			screen.getByRole("button", { name: "Sandbox · workspace-write" }),
		).toBeTruthy();
	});

	test("opens model panel and updates effort, approval, and sandbox inline", async () => {
		const onOpenPanel = vi.fn();
		const onPickEffort = vi.fn();
		const onPickApproval = vi.fn();
		const onPickSandbox = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				status,
				models: [model],
				selectedModel: "gpt-test",
				connected: true,
				onOpenPanel,
				onPickEffort,
				onPickApproval,
				onPickSandbox,
			},
		});

		await fireEvent.click(
			screen.getByRole("button", { name: "Model · gpt-test" }),
		);
		expect(onOpenPanel).toHaveBeenCalledExactlyOnceWith("model");

		const effortBtn = screen.getByRole("button", { name: "Effort · medium" });
		await fireEvent.click(effortBtn);
		await fireEvent.click(screen.getByRole("menuitemradio", { name: "high" }));
		expect(onPickEffort).toHaveBeenCalledExactlyOnceWith("high");

		await fireEvent.click(
			screen.getByRole("button", { name: "Approval · auto" }),
		);
		await fireEvent.click(screen.getByRole("menuitemradio", { name: "ask" }));
		expect(onPickApproval).toHaveBeenCalledExactlyOnceWith("ask");

		await fireEvent.click(
			screen.getByRole("button", { name: "Sandbox · workspace-write" }),
		);
		await fireEvent.click(screen.getByRole("menuitemradio", { name: "off" }));
		expect(onPickSandbox).toHaveBeenCalledExactlyOnceWith("off");
	});

	test("inline picker moves focus into menu and supports keyboard ArrowDown and Enter selection", async () => {
		const onPickApproval = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				status,
				models: [model],
				selectedModel: "gpt-test",
				connected: true,
				onPickApproval,
			},
		});
		const trigger = screen.getByRole("button", { name: "Approval · auto" });
		trigger.focus();
		await fireEvent.click(trigger);
		const checked = screen.getByRole("menuitemradio", { name: "auto" });
		await waitFor(() => {
			expect(document.activeElement).toBe(checked);
		});
		const menu = screen.getByRole("menu", { name: "Choose approval" });
		await fireEvent.keyDown(menu, { key: "ArrowDown" });
		const yolo = screen.getByRole("menuitemradio", { name: "yolo" });
		expect(document.activeElement).toBe(yolo);
		await fireEvent.click(yolo);
		expect(onPickApproval).toHaveBeenCalledExactlyOnceWith("yolo");
		expect(screen.queryByRole("menu", { name: "Choose approval" })).toBeNull();
		expect(document.activeElement).toBe(trigger);
	});

	test("Escape closes an open inline picker without arming interrupt", async () => {
		const onInterrupt = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				running: true,
				status,
				models: [model],
				selectedModel: "gpt-test",
				onInterrupt,
			},
		});
		const trigger = screen.getByRole("button", { name: "Approval · auto" });
		await fireEvent.click(trigger);
		expect(screen.getByRole("menu", { name: "Choose approval" })).toBeTruthy();
		await fireEvent.keyDown(window, { key: "Escape" });
		expect(screen.queryByRole("menu", { name: "Choose approval" })).toBeNull();
		expect(document.activeElement).toBe(trigger);
		expect(document.getElementById("composer-help")?.textContent).not.toContain(
			"Esc again",
		);
		expect(onInterrupt).not.toHaveBeenCalled();
	});

	test("hides pickers while a decision card is open and omits effort with fewer than two levels", () => {
		const view = render(Composer, {
			props: {
				...baseProps(),
				status,
				models: [{ ...model, efforts: ["high"] }],
				selectedModel: "gpt-test",
			},
		});
		expect(screen.queryByRole("button", { name: /^Effort/ })).toBeNull();
		expect(screen.getByRole("button", { name: /^Approval/ })).toBeTruthy();

		view.rerender({ deciding: true });
		expect(document.querySelector(".composer-pickers")).toBeNull();
	});

	test("pointerDown on a file completion option inserts the path and closes the listbox without sending", async () => {
		const onSend = vi.fn();
		const onFileSearch = vi.fn(() =>
			Promise.resolve([
				{ fileName: "app.css", path: "web/src/app.css", root: "/work" },
			]),
		);
		render(Composer, { props: { ...baseProps(), onSend, onFileSearch } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "@app" } });
		await waitFor(() => {
			expect(screen.getByRole("listbox", { name: "Files" })).toBeTruthy();
		});
		const fileOption = screen.getByRole("option");
		await fireEvent.pointerDown(fileOption);
		await waitFor(() => {
			expect(field.value).toBe("@web/src/app.css ");
		});
		expect(screen.queryByRole("listbox", { name: "Files" })).toBeNull();
		expect(onSend).not.toHaveBeenCalled();
	});
});
describe("command palette", () => {
	afterEach(cleanup);

	test.each(["run", "clear"])(
		"keeps blocked /%s in the running composer",
		async (command) => {
			const onOpenPanel = vi.fn();
			render(Composer, {
				props: {
					...baseProps(),
					running: true,
					connected: true,
					draftKey: "busy",
					onOpenPanel,
				},
			});
			const field = screen.getByRole("textbox", { name: "Message" });
			const value = `/${command}`;
			await fireEvent.input(field, { target: { value } });
			await fireEvent.keyDown(field, { key: "Enter" });
			expect(onOpenPanel).not.toHaveBeenCalled();
			expect(screen.getByDisplayValue(value)).toBe(field);
			expect(screen.getByText("Needs idle thread")).toBeTruthy();
			localStorage.removeItem("dalgona.draft:busy");
		},
	);

	test("only an exact /exit disconnects, never steering, queueing or matching keywords", async () => {
		vi.useFakeTimers();
		try {
			const props = baseProps();
			const onExit = vi.fn();
			const onMatch = vi.fn(() => Promise.resolve([]));
			render(Composer, { props: { ...props, running: true, onExit, onMatch } });
			const field = screen.getByRole("textbox", { name: "Message" });
			for (const value of ["/ex", "/EXIT", "/exit now", "/exit\t", "/exit\n"]) {
				await fireEvent.input(field, { target: { value } });
				await fireEvent.keyDown(field, { key: "Enter" });
				expect(onExit, value).not.toHaveBeenCalled();
			}
			await fireEvent.input(field, { target: { value: "/exit" } });
			await vi.advanceTimersByTimeAsync(200);
			await fireEvent.keyDown(field, { key: "Enter", altKey: true });
			expect(onExit).not.toHaveBeenCalled();
			await fireEvent.keyDown(field, { key: "Enter" });
			expect(onExit).toHaveBeenCalledOnce();
			expect(onMatch).not.toHaveBeenCalled();
			expect(props.onSteer).not.toHaveBeenCalled();
			expect(props.onFollowup).not.toHaveBeenCalled();
			expect(props.onSend).not.toHaveBeenCalled();
			expect(props.onInterrupt).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	test("local-only Alt+Enter and double Escape neither queue nor interrupt", async () => {
		const props = baseProps();
		render(Composer, {
			props: { ...props, disabled: true, running: true, onExit: vi.fn() },
		});
		const field = screen.getByRole("textbox", { name: "Local command" });
		await fireEvent.input(field, { target: { value: "offline draft" } });
		await fireEvent.keyDown(field, { key: "Enter", altKey: true });
		await fireEvent.keyDown(field, { key: "Escape" });
		await fireEvent.keyDown(field, { key: "Escape" });
		expect(props.onFollowup).not.toHaveBeenCalled();
		expect(props.onSend).not.toHaveBeenCalled();
		expect(props.onSteer).not.toHaveBeenCalled();
		expect(props.onInterrupt).not.toHaveBeenCalled();
	});

	test("local-only input cannot send messages or run remote commands", async () => {
		const props = baseProps();
		const onOpenPanel = vi.fn();
		const onExit = vi.fn();
		const onShell = vi.fn();
		const view = render(Composer, {
			props: { ...props, onExit, onOpenPanel, onShell },
		});
		const message = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(message, { target: { value: "unsent draft" } });
		await view.rerender({ disabled: true });
		const field = screen.getByRole("textbox", { name: "Local command" });
		for (const value of ["ordinary draft", "/clear", "!pwd", "/exit now"]) {
			await fireEvent.input(field, { target: { value } });
			await fireEvent.keyDown(field, { key: "Enter" });
		}
		expect(props.onSend).not.toHaveBeenCalled();
		expect(onOpenPanel).not.toHaveBeenCalled();
		expect(onShell).not.toHaveBeenCalled();
		expect(onExit).not.toHaveBeenCalled();
		await fireEvent.input(field, { target: { value: "/exit" } });
		await fireEvent.click(screen.getByRole("button", { name: "Exit" }));
		expect(onExit).toHaveBeenCalledOnce();
		await view.rerender({ disabled: false });
		expect(screen.getByDisplayValue("unsent draft")).toBeTruthy();
	});

	test.each([
		{ running: false, draft: "/model " },
		{ running: true, draft: "/model foo" },
	])(
		"keeps a spaced command quiet and unsent ($draft)",
		async ({ running, draft }) => {
			const props = baseProps();
			const onOpenPanel = vi.fn();
			render(Composer, { props: { ...props, running, onOpenPanel } });
			const field = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(field, { target: { value: "/model" } });
			expect(screen.getByRole("listbox", { name: "Commands" })).toBeTruthy();
			await fireEvent.input(field, { target: { value: draft } });
			expect(screen.queryByRole("listbox", { name: "Commands" })).toBeNull();
			expect(screen.getByRole("textbox", { name: "Message" })).toBe(field);
			expect(field.hasAttribute("aria-activedescendant")).toBe(false);
			await fireEvent.keyDown(field, { key: "Enter" });
			expect(onOpenPanel).not.toHaveBeenCalled();
			expect(props.onSend).not.toHaveBeenCalled();
			expect(props.onSteer).not.toHaveBeenCalled();
			expect(screen.queryByText(/No command named/)).toBeNull();
			expect(field.value).toBe(draft);

			await fireEvent.input(field, { target: { value: "/model" } });
			await fireEvent.keyDown(field, { key: "Enter" });
			expect(onOpenPanel).toHaveBeenCalledWith("model");
			expect(field.value).toBe("");
		},
	);

	test("a command argument does not start file completion", async () => {
		vi.useFakeTimers();
		try {
			const onFileSearch = vi.fn(() => Promise.resolve([]));
			render(Composer, { props: { ...baseProps(), onFileSearch } });
			const field = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(field, { target: { value: "/model @foo" } });
			field.setSelectionRange(field.value.length, field.value.length);
			await fireEvent.keyUp(field);
			await vi.advanceTimersByTimeAsync(200);
			expect(onFileSearch).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	test("Escape closes the command list and keeps the message field", async () => {
		render(Composer, { props: baseProps() });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "/mo" } });
		expect(screen.getByRole("listbox", { name: "Commands" })).toBeTruthy();
		await fireEvent.keyDown(field, { key: "Escape" });
		expect(screen.queryByRole("listbox", { name: "Commands" })).toBeNull();
		expect(field.value).toBe("/mo");
	});

	test("Enter with an unknown command does not send the message", async () => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "/zzz" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).not.toHaveBeenCalled();
		expect(screen.getByRole("alert").textContent).toContain(
			"No command named /zzz. Start with // to send a message that begins with /.",
		);
	});

	test("Tab opens the highlighted command", async () => {
		const onOpenPanel = vi.fn();
		render(Composer, { props: { ...baseProps(), onOpenPanel } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "/mo" } });
		await fireEvent.keyDown(field, { key: "Tab" });
		expect(onOpenPanel).toHaveBeenCalledWith("model");
	});

	test("recalling a command reopens the command list after Escape", async () => {
		render(Composer, { props: { ...baseProps(), history: ["/model"] } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "/mo" } });
		await fireEvent.keyDown(field, { key: "Escape" });
		field.setSelectionRange(0, 0);
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(field.value).toBe("/model");
		expect(screen.getByRole("listbox", { name: "Commands" })).toBeTruthy();
	});

	test("editing a follow-up command reopens the command list after Escape", async () => {
		render(Composer, {
			props: {
				...baseProps(),
				followups: ["/model"],
				onEditFollowup: vi.fn(() => "/model"),
			},
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "/mo" } });
		await fireEvent.keyDown(field, { key: "Escape" });
		await fireEvent.click(screen.getByRole("button", { name: "Edit" }));
		expect(field.value).toBe("/model");
		expect(screen.getByRole("listbox", { name: "Commands" })).toBeTruthy();
	});
});

describe("cluster deletion", () => {
	afterEach(cleanup);

	function draft(): HTMLTextAreaElement {
		return screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
	}

	test("Backspace and Delete select the whole conjoining Hangul cluster", async () => {
		render(Composer, { props: baseProps() });
		const field = draft();
		await fireEvent.input(field, { target: { value: "a\u1100\u1161\u11a8" } });
		field.setSelectionRange(4, 4);
		await fireEvent.keyDown(field, { key: "Backspace" });
		expect([field.selectionStart, field.selectionEnd]).toEqual([1, 4]);
		field.setSelectionRange(1, 1);
		await fireEvent.keyDown(field, { key: "Delete" });
		expect([field.selectionStart, field.selectionEnd]).toEqual([1, 4]);
	});

	test("a composing, modified or ranged deletion keeps the native selection", async () => {
		render(Composer, { props: baseProps() });
		const field = draft();
		await fireEvent.input(field, {
			target: { value: "a\u1100\u1161\u11a8" },
		});
		const kept = [
			{ key: "Backspace", isComposing: true },
			{ key: "Backspace", ctrlKey: true },
			{ key: "Backspace", altKey: true },
			{ key: "Backspace", metaKey: true },
			{ key: "Delete", shiftKey: true },
			{ key: "ArrowLeft" },
		];
		for (const init of kept) {
			field.setSelectionRange(3, 3);
			await fireEvent.keyDown(field, init);
			expect([field.selectionStart, field.selectionEnd], init.key).toEqual([
				3, 3,
			]);
			await fireEvent.keyUp(field, init);
		}
		field.setSelectionRange(2, 3);
		await fireEvent.keyDown(field, { key: "Backspace" });
		expect([field.selectionStart, field.selectionEnd]).toEqual([2, 3]);
	});
});

describe("file mention", () => {
	afterEach(cleanup);

	test("an accepted completion replaces the bound mention range through one insertText command", async () => {
		const seen: unknown[] = [];
		const execCommand = vi
			.spyOn(document, "execCommand")
			.mockImplementation((...args) => {
				const active = document.activeElement as HTMLTextAreaElement;
				seen.push([
					args,
					active.id,
					active.selectionStart,
					active.selectionEnd,
				]);
				return true;
			});
		try {
			const onFileSearch = vi.fn(() =>
				Promise.resolve([
					{ fileName: "model.go", path: "pkg/model.go", root: "/work" },
				]),
			);
			render(Composer, { props: { ...baseProps(), onFileSearch } });
			const field = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(field, { target: { value: "see @mod now" } });
			field.setSelectionRange(6, 6);
			await fireEvent.keyUp(field, { key: "ArrowLeft" });
			await waitFor(() => {
				expect(screen.getByRole("listbox", { name: "Files" })).toBeTruthy();
			});
			await fireEvent.keyDown(field, { key: "Enter" });
			await tick();
			expect(seen).toEqual([
				[["insertText", false, "@pkg/model.go "], "prompt", 4, 8],
			]);
			expect(field.value).toBe("see @mod now");
		} finally {
			execCommand.mockRestore();
		}
	});

	test("@ opens file completion and Enter inserts the path", async () => {
		const onSend = vi.fn();
		const onFileSearch = vi.fn(() =>
			Promise.resolve([
				{ fileName: "model.go", path: "pkg/model.go", root: "/work" },
			]),
		);
		render(Composer, { props: { ...baseProps(), onSend, onFileSearch } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "@mod" } });
		await waitFor(() => {
			expect(
				screen.getByRole("listbox", { name: "Files" }).textContent,
			).toContain("pkg/model.go");
		});
		expect(onFileSearch).toHaveBeenCalledWith("mod");
		await fireEvent.keyDown(field, { key: "Enter" });
		await waitFor(() => {
			expect(field.value).toBe("@pkg/model.go ");
		});
		expect(onSend).not.toHaveBeenCalled();
	});

	const catalog = ["openai/gpt-5", "openai/gpt-secret", "anthropic/claude"].map(
		(id) => ({
			id,
			label: id.toUpperCase(),
			description: "",
			hidden: id === "openai/gpt-secret",
			efforts: [],
			defaultEffort: null,
			presets: [],
			inputModalities: ["text"],
		}),
	);

	function field(): HTMLTextAreaElement {
		return screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
	}

	function markedText(element: Element | null): string | undefined {
		const copy = element?.cloneNode(true);
		if (!(copy instanceof Element)) return undefined;
		for (const mark of copy.querySelectorAll("mark")) {
			mark.replaceWith(`[${mark.textContent}]`);
		}
		return copy.textContent;
	}

	test("slash matches exclude the slash and subsequence gaps", async () => {
		render(Composer, { props: baseProps() });
		await fireEvent.input(field(), { target: { value: "/mdl" } });
		const row = await screen.findByRole("option");
		expect(markedText(row.querySelector(".primary"))).toBe("/[m]o[d]e[l]");
		expect(row.querySelector(".secondary mark")).toBeNull();
	});

	test("model matches mark only the winning label after a supplementary character", async () => {
		const models = catalog.slice(0, 1).map((model) => ({
			...model,
			label: "𐐀 Fast model",
		}));
		render(Composer, { props: { ...baseProps(), models } });
		await fireEvent.input(field(), { target: { value: "@m:fast" } });
		const row = await screen.findByRole("option");
		expect(markedText(row.querySelector(".primary"))).toBe("openai/gpt-5");
		expect(markedText(row.querySelector(".secondary"))).toBe("𐐀 [Fast] model");
	});

	test("folder matches leave the directory suffix and label plain", async () => {
		render(Composer, {
			props: {
				...baseProps(),
				onFileSearch: async () => [
					{ fileName: "a.ts", path: "src/lib/a.ts", root: "/work" },
				],
			},
		});
		await fireEvent.input(field(), { target: { value: "@src/l" } });
		const row = await screen.findByRole("option", { name: /ib\/ Folder/ });
		expect(markedText(row.querySelector(".primary"))).toBe("[src/l]ib/");
		expect(row.querySelector(".secondary mark")).toBeNull();
	});

	test("file matches exclude line ranges and symbol matches exclude metadata", async () => {
		render(Composer, {
			props: {
				...baseProps(),
				onFileSearch: async () => [
					{ fileName: "diff.ts", path: "src/diff.ts", root: "/work" },
				],
				onSymbolSearch: async () => [
					{
						name: "ParseDiff",
						kind: "func",
						path: "diff.ts",
						line: 3,
						endLine: 5,
					},
				],
			},
		});
		const input = field();
		await fireEvent.input(input, { target: { value: "@src/d:L2" } });
		const file = await screen.findByRole("option", { name: /L2/ });
		expect(markedText(file.querySelector(".secondary"))).toBe(
			"[src/d]iff.ts:L2",
		);
		expect(file.querySelector(".primary mark")).toBeNull();
		await fireEvent.input(input, { target: { value: "@diff" } });
		const symbol = await screen.findByRole("option", { name: /func/ });
		expect(markedText(symbol.querySelector(".primary"))).toBe("Parse[Diff]");
		expect(symbol.querySelector(".secondary mark")).toBeNull();
	});

	test("history matches leave surrounding prompt text plain", async () => {
		render(Composer, {
			props: { ...baseProps(), history: ["second build fix"] },
		});
		await fireEvent.keyDown(field(), { key: "r", ctrlKey: true });
		const search = await screen.findByLabelText("Search prompt history");
		expect(
			screen
				.getByRole("group", { name: "Reverse prompt history search" })
				.contains(search),
		).toBe(true);
		await fireEvent.input(search, { target: { value: "build" } });
		expect(markedText(document.querySelector(".history-preview"))).toBe(
			"second [build] fix",
		);
	});

	test("model suffix offers only delegable efforts", async () => {
		const models = catalog.map((model) => ({
			...model,
			efforts: ["turbo", "high"],
		}));
		render(Composer, {
			props: {
				...baseProps(),
				models,
				onFileSearch: async () => [],
			},
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, {
			target: { value: "@m:openai/gpt-5:" },
		});
		const list = await screen.findByRole("listbox", { name: "Models" });
		expect(
			within(list)
				.getAllByRole("option")
				.map((row) => row.querySelector(".primary")?.textContent),
		).toEqual(["openai/gpt-5:high"]);
		await fireEvent.keyDown(field, { key: "Enter" });
		await waitFor(() => {
			expect(field).toHaveProperty("value", "@openai/gpt-5:high ");
		});
	});

	test.each([
		["Enter", "loaded"],
		["Tab", "loaded"],
		["Enter", "failed"],
		["Tab", "failed"],
	])(
		"%s accepts a catalog or role row only after roles settle (%s)",
		async (key, outcome) => {
			vi.useFakeTimers();
			try {
				const reply = Promise.withResolvers<object>();
				const socket = { call: vi.fn(() => reply.promise) };
				const props = baseProps();
				render(Composer, {
					props: {
						...props,
						draftKey: "thread-1",
						models: catalog,
						onMentionRoles: () => socket.call().then(parsePresetListResponse),
					},
				});
				const progress = screen.getByRole("status");
				expect(progress.textContent).toBe("");
				const field = screen.getByRole("textbox", { name: "Message" });
				await fireEvent.input(field, { target: { value: "@m:" } });
				expect(await fireEvent.keyDown(field, { key: "Tab" })).toBe(true);
				expect(field).toHaveProperty("value", "@m:");
				await fireEvent.keyDown(field, { key: "ArrowDown" });
				expect(await fireEvent.keyDown(field, { key: "Tab" })).toBe(true);
				expect(field).toHaveProperty("value", "@m:");
				expect(screen.queryByRole("listbox")).toBeNull();
				expect(screen.getByRole("status")).toBe(progress);
				expect(progress.textContent).toBe("Loading roles…");
				if (outcome === "failed") {
					reply.reject(new Error("offline"));
					await vi.advanceTimersByTimeAsync(0);
					expect(screen.getByRole("alert").textContent).toContain("offline.");
					await fireEvent.keyDown(field, { key: "ArrowDown" });
					expect(
						screen.getByRole("option", { selected: true }).textContent,
					).toContain("anthropic/claude");
					await fireEvent.keyDown(field, { key });
					expect(field).toHaveProperty("value", "@anthropic/claude ");
					expect(props.onSend).not.toHaveBeenCalled();
					return;
				}
				reply.resolve({
					active: "focus",
					presets: [],
					roles: {
						advisor: {
							role: "advisor",
							model: "vendor/mentor",
							inherited: false,
						},
					},
				});
				await vi.advanceTimersByTimeAsync(0);
				expect(
					screen.getByRole("option", { selected: true }).textContent,
				).toContain("advisor");
				await fireEvent.keyDown(field, { key });
				expect(field).toHaveProperty("value", "@advisor ");
				expect(props.onSend).not.toHaveBeenCalled();
			} finally {
				vi.useRealTimers();
			}
		},
	);

	test.each(["Enter", "Tab"])(
		"%s retains its normal action during a pending role lookup",
		async (key) => {
			vi.useFakeTimers();
			try {
				const pending = Promise.withResolvers<void>();
				const props = baseProps();
				render(Composer, {
					props: {
						...props,
						draftKey: "thread-1",
						onMentionRoles: async () => {
							await pending.promise;
							return {
								active: "focus",
								presets: [],
								roles: {
									smol: {
										role: "smol",
										model: "vendor/small",
										inherited: false,
									},
								},
							};
						},
					},
				});
				const field = screen.getByRole("textbox", { name: "Message" });
				await fireEvent.input(field, { target: { value: "@m:smol" } });
				field.focus();
				if (key === "Enter") {
					await fireEvent.keyDown(field, { key });
					expect(props.onSend.mock.calls[0]?.[0]).toBe("@m:smol");
				} else {
					const user = userEvent.setup({
						advanceTimers: vi.advanceTimersByTimeAsync,
					});
					await user.tab();
					expect(document.activeElement).not.toBe(field);
					expect(field).toHaveProperty("value", "@m:smol");
					expect(props.onSend).not.toHaveBeenCalled();
				}
				pending.resolve();
				await vi.advanceTimersByTimeAsync(0);
			} finally {
				vi.useRealTimers();
			}
		},
	);

	test("a failed role lookup offers one retry that restores role completion", async () => {
		vi.useFakeTimers();
		try {
			const lookup = vi
				.fn(async () => ({
					active: "focus",
					presets: [],
					roles: {
						smol: { role: "smol", model: "vendor/small", inherited: false },
					},
				}))
				.mockRejectedValueOnce(new Error("offline"));
			render(Composer, {
				props: {
					...baseProps(),
					models: catalog,
					draftKey: "thread-1",
					onMentionRoles: lookup,
				},
			});
			const field = screen.getByRole("textbox", { name: "Message" });
			await fireEvent.input(field, { target: { value: "@m:" } });
			await vi.advanceTimersByTimeAsync(0);
			expect(screen.getByRole("alert").textContent).toContain("offline.");
			await fireEvent.keyDown(field, { key: "ArrowDown" });
			expect(
				screen.getByRole("option", { selected: true }).textContent,
			).toContain("anthropic/claude");
			await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
			await vi.advanceTimersByTimeAsync(0);
			expect(screen.getByRole("alert").textContent).toBe("");
			await fireEvent.keyDown(field, { key: "Enter" });
			expect(field).toHaveProperty("value", "@smol ");
		} finally {
			vi.useRealTimers();
		}
	});

	test("a thread role precedes catalog IDs and inserts its name", async () => {
		render(Composer, {
			props: {
				...baseProps(),
				draftKey: "thread-1",
				models: catalog,
				onMentionRoles: async () => ({
					active: "Focus",
					presets: [],
					roles: {
						advisor: {
							role: "advisor",
							model: "vendor/mentor",
							inherited: false,
						},
					},
				}),
			},
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "@m:" } });
		await screen.findByText("vendor/mentor");
		await fireEvent.keyDown(field, { key: "Enter" });
		await waitFor(() =>
			expect((field as HTMLTextAreaElement).value).toBe("@advisor "),
		);
	});

	test("@m: lists visible models only, runs no file search, and Enter inserts the model without the scope prefix", async () => {
		const onSend = vi.fn();
		const onFileSearch = vi.fn(() => Promise.resolve([]));
		render(Composer, {
			props: { ...baseProps(), onSend, onFileSearch, models: catalog },
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "@m:" } });
		const list = await screen.findByRole("listbox", { name: "Models" });
		expect(
			within(list)
				.getAllByRole("option")
				.map((option) => option.querySelector(".primary")?.textContent),
		).toEqual(["openai/gpt-5", "anthropic/claude"]);
		await fireEvent.keyDown(field, { key: "Enter" });
		await waitFor(() => {
			expect(field.value).toBe("@openai/gpt-5 ");
		});
		expect(onFileSearch).not.toHaveBeenCalled();
		expect(onSend).not.toHaveBeenCalled();
	});

	test("a bare @ keeps the completion list closed", async () => {
		vi.useFakeTimers();
		try {
			const onFileSearch = vi.fn(() => Promise.resolve([]));
			render(Composer, {
				props: { ...baseProps(), onFileSearch, models: catalog },
			});
			const field = screen.getByRole("textbox", { name: "Message" });
			await fireEvent.input(field, { target: { value: "@" } });
			await vi.advanceTimersByTimeAsync(200);
			expect(screen.queryByRole("listbox")).toBeNull();
			expect(onFileSearch).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	test("an open query with only model matches labels the list Models", async () => {
		render(Composer, {
			props: { ...baseProps(), onFileSearch: async () => [], models: catalog },
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "@gpt" } });
		const list = await screen.findByRole("listbox");
		expect(within(list).getByRole("option").textContent).toContain(
			"openai/gpt-5",
		);
		expect(screen.getByRole("listbox", { name: "Models" })).toBe(list);
	});

	test("an open query lists files first, then matching visible models under one heading", async () => {
		const onFileSearch = vi.fn(() =>
			Promise.resolve([
				{ fileName: "gpt.go", path: "pkg/gpt.go", root: "/work" },
			]),
		);
		render(Composer, {
			props: { ...baseProps(), onFileSearch, models: catalog },
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "@gpt" } });
		const list = await screen.findByRole("listbox", {
			name: "Files and models",
		});
		await waitFor(() => {
			expect(
				within(list)
					.getAllByRole("option")
					.map((option) => option.querySelector(".primary")?.textContent),
			).toEqual(["gpt.go", "openai/gpt-5"]);
		});
	});

	test("Enter sends the changed query without inserting a stale match", async () => {
		const onSend = vi.fn();
		const onFileSearch = vi.fn((query: string) =>
			query === "mod"
				? Promise.resolve([
						{ fileName: "model.go", path: "pkg/model.go", root: "/work" },
					])
				: new Promise<never>(() => undefined),
		);
		render(Composer, { props: { ...baseProps(), onSend, onFileSearch } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "@mod" } });
		await waitFor(() => {
			expect(
				screen.getByRole("listbox", { name: "Files" }).textContent,
			).toContain("pkg/model.go");
		});
		await fireEvent.input(field, { target: { value: "@modx" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend.mock.calls[0]?.[0]).toBe("@modx");
	});

	test.each([true, false])(
		"uses only the new workspace after switching with an unchanged mention (old result shown: %s)",
		async (oldResultShown) => {
			vi.useFakeTimers();
			try {
				const oldMatch = {
					fileName: "mode.go",
					path: "old/mode.go",
					root: "/old",
				};
				const newMatch = {
					fileName: "mode.go",
					path: "new/mode.go",
					root: "/new",
				};
				const oldReply = Promise.withResolvers<readonly FileMatch[]>();
				const newReply = Promise.withResolvers<readonly FileMatch[]>();
				const onFileSearch = vi
					.fn()
					.mockReturnValueOnce(oldReply.promise)
					.mockReturnValueOnce(newReply.promise);
				const onSend = vi.fn();
				const view = render(Composer, {
					props: {
						...baseProps(),
						fileSearchRoot: "/old",
						onFileSearch,
						onSend,
					},
				});
				const field = screen.getByRole("textbox", {
					name: "Message",
				}) as HTMLTextAreaElement;
				await fireEvent.input(field, { target: { value: "@mod" } });
				await vi.advanceTimersByTimeAsync(120);
				expect(onFileSearch).toHaveBeenCalledExactlyOnceWith("mod");
				if (oldResultShown) {
					oldReply.resolve([oldMatch]);
					await vi.advanceTimersByTimeAsync(0);
					expect(screen.getByRole("option").textContent).toContain(
						oldMatch.path,
					);
				}

				await view.rerender({ fileSearchRoot: "/new" });
				expect(screen.queryByRole("listbox", { name: "Files" })).toBeNull();
				expect(await fireEvent.keyDown(field, { key: "Tab" })).toBe(true);
				expect(field.value).toBe("@mod");
				expect(onSend).not.toHaveBeenCalled();
				await vi.advanceTimersByTimeAsync(120);
				expect(onFileSearch.mock.calls).toEqual([["mod"], ["mod"]]);
				newReply.resolve([newMatch]);
				await vi.advanceTimersByTimeAsync(0);
				if (!oldResultShown) {
					oldReply.resolve([oldMatch]);
					await vi.advanceTimersByTimeAsync(0);
				}
				expect(screen.getByRole("option").textContent).toContain(newMatch.path);
				await fireEvent.keyDown(field, { key: "Tab" });
				expect(field.value).toBe("@new/mode.go ");
				expect(onSend).not.toHaveBeenCalled();
			} finally {
				vi.useRealTimers();
			}
		},
	);

	test("moving the caret inside the same mention does not search again", async () => {
		vi.useFakeTimers();
		try {
			const onFileSearch = vi.fn(() =>
				Promise.resolve([
					{ fileName: "model.go", path: "pkg/model.go", root: "/work" },
				]),
			);
			render(Composer, { props: { ...baseProps(), onFileSearch } });
			const field = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(field, { target: { value: "@mod" } });
			await vi.advanceTimersByTimeAsync(200);
			await tick();
			expect(onFileSearch).toHaveBeenCalledTimes(1);
			field.setSelectionRange(2, 2);
			await fireEvent.keyUp(field);
			await vi.advanceTimersByTimeAsync(200);
			expect(onFileSearch).toHaveBeenCalledTimes(1);
		} finally {
			vi.useRealTimers();
		}
	});

	test("file completion wraps within the shown rows", async () => {
		const twentieth: FileMatch = {
			fileName: "unit19.go",
			path: "pkg/unit19.go",
			root: "/work",
		};
		const matches: readonly FileMatch[] = [
			...Array.from({ length: 19 }, (_, index) => ({
				fileName: `unit${index}.go`,
				path: `pkg/unit${index}.go`,
				root: "/work",
			})),
			twentieth,
			...Array.from({ length: 30 }, (_, index) => ({
				fileName: `unit${index + 20}.go`,
				path: `pkg/unit${index + 20}.go`,
				root: "/work",
			})),
		];
		const onFileSearch = vi.fn(() => Promise.resolve(matches));
		render(Composer, { props: { ...baseProps(), onFileSearch } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "@unit" } });
		await waitFor(() => {
			expect(screen.getAllByRole("option")).toHaveLength(20);
		});
		const activeId = () => field.getAttribute("aria-activedescendant");
		expect(activeId()).toBe("file-completion-0");
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(activeId()).toBe("file-completion-19");
		expect(
			document.getElementById("file-completion-19")?.textContent,
		).toContain(twentieth.path);
		expect(
			document
				.getElementById("file-completion-19")
				?.getAttribute("aria-selected"),
		).toBe("true");
		await fireEvent.keyDown(field, { key: "ArrowDown" });
		expect(activeId()).toBe("file-completion-0");
		for (let index = 1; index < 20; index += 1) {
			await fireEvent.keyDown(field, { key: "ArrowDown" });
			expect(activeId()).toBe(`file-completion-${index}`);
		}
		await fireEvent.keyDown(field, { key: "ArrowDown" });
		expect(activeId()).toBe("file-completion-0");
		await fireEvent.keyDown(field, { key: "ArrowUp" });
		expect(activeId()).toBe("file-completion-19");
		await fireEvent.keyDown(field, { key: "Enter" });
		await waitFor(() => {
			expect(field.value).toBe(`@${twentieth.path} `);
		});
		cleanup();

		render(Composer, { props: { ...baseProps(), onFileSearch } });
		const tabField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(tabField, { target: { value: "@unit" } });
		await waitFor(() => {
			expect(screen.getAllByRole("option")).toHaveLength(20);
		});
		await fireEvent.keyDown(tabField, { key: "ArrowUp" });
		await fireEvent.keyDown(tabField, { key: "Tab" });
		await waitFor(() => {
			expect(tabField.value).toBe(`@${twentieth.path} `);
		});
		cleanup();

		const onThree = vi.fn(() => Promise.resolve(matches.slice(0, 3)));
		render(Composer, { props: { ...baseProps(), onFileSearch: onThree } });
		const threeField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(threeField, { target: { value: "@unit" } });
		await waitFor(() => {
			expect(screen.getAllByRole("option")).toHaveLength(3);
		});
		await fireEvent.keyDown(threeField, { key: "ArrowUp" });
		expect(threeField.getAttribute("aria-activedescendant")).toBe(
			"file-completion-2",
		);
		cleanup();

		vi.useFakeTimers();
		try {
			const onSend = vi.fn();
			const onEmpty = vi.fn(() => Promise.resolve<readonly FileMatch[]>([]));
			render(Composer, {
				props: { ...baseProps(), onSend, onFileSearch: onEmpty },
			});
			const emptyField = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(emptyField, { target: { value: "@none" } });
			await vi.advanceTimersByTimeAsync(200);
			await tick();
			expect(onEmpty).toHaveBeenCalledWith("none");
			expect(screen.queryByRole("listbox", { name: "Files" })).toBeNull();
			await fireEvent.keyDown(emptyField, { key: "ArrowUp" });
			expect(emptyField.value).toBe("@none");
			await fireEvent.keyDown(emptyField, { key: "Enter" });
			expect(onSend).toHaveBeenCalledTimes(1);
			expect(onSend.mock.calls[0]?.[0]).toBe("@none");
		} finally {
			vi.useRealTimers();
		}
	});
});
function pastedText(text: string) {
	return {
		getData: (type: string) => (type === "text/plain" ? text : ""),
		files: [],
	};
}

function pastedFiles(files: readonly File[]) {
	return { getData: () => "", files };
}

describe("paste chips and image paste", () => {
	afterEach(cleanup);

	test("a pasted image is sent as an image input", async () => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const shot = new File(
			[new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])],
			"shot.png",
			{
				type: "image/png",
			},
		);
		await fireEvent.paste(field, { clipboardData: pastedFiles([shot]) });
		await waitFor(() => {
			expect(screen.getByText("Image · shot.png · 8 B")).toBeTruthy();
		});
		await fireEvent.input(field, { target: { value: "what is this" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenCalledTimes(1);
		const [text, attachments] = onSend.mock.calls[0] as [
			string,
			{ images: { name: string; dataUrl: string }[] },
		];
		expect(text).toBe("what is this");
		expect(
			attachments.images.map((image) => [image.name, image.dataUrl]),
		).toEqual([["shot.png", "data:image/png;base64,iVBORw0KGgo="]]);
	});

	test.each([
		{ key: "Enter", altKey: false },
		{ key: "Enter", altKey: true },
	])(
		"an oversized text is kept with an error on a running turn (altKey $altKey)",
		async ({ key, altKey }) => {
			const onSteer = vi.fn();
			const onFollowup = vi.fn();
			render(Composer, {
				props: { ...baseProps(), running: true, onSteer, onFollowup },
			});
			const field = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			const huge = "a".repeat(15 * 1024 * 1024);
			await fireEvent.input(field, { target: { value: huge } });
			await fireEvent.keyDown(field, { key, altKey });
			expect(onSteer).not.toHaveBeenCalled();
			expect(onFollowup).not.toHaveBeenCalled();
			expect(field.value).toBe(huge);
			expect(document.getElementById("composer-error")?.textContent).toBe(
				"The message is too large to send. Shorten it.",
			);
			const fits = "a".repeat(15 * 1024 * 1024 - 64);
			await fireEvent.input(field, { target: { value: fits } });
			await fireEvent.keyDown(field, { key, altKey });
			expect(onSteer.mock.calls.length + onFollowup.mock.calls.length).toBe(1);
		},
		60000,
	);

	test("an unreadable pasted image reports the cause and how to retry", async () => {
		const reads = vi
			.spyOn(FileReader.prototype, "readAsDataURL")
			.mockImplementationOnce(function (this: FileReader) {
				this.dispatchEvent(new ProgressEvent("error"));
			});
		try {
			render(Composer, { props: baseProps() });
			await fireEvent.paste(screen.getByRole("textbox", { name: "Message" }), {
				clipboardData: pastedFiles([pngFile("shot.png")]),
			});
			await screen.findByText(
				"Unable to read the image: cannot read the file. Attach it again or choose another file.",
			);
		} finally {
			reads.mockRestore();
		}
	});

	test("pasting eleven images at once keeps ten chips and the limit notice", async () => {
		const reads = vi.spyOn(FileReader.prototype, "readAsDataURL");
		render(Composer, { props: baseProps() });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const files = Array.from({ length: 11 }, (_, index) =>
			pngFile(`shot${index + 1}.png`),
		);
		await fireEvent.paste(field, { clipboardData: pastedFiles(files) });
		await Promise.all((reads.mock.contexts as FileReader[]).map(waitForRead));
		expect(reads.mock.calls).toHaveLength(10);
		await waitFor(() => {
			expect(screen.getAllByText(/^Image · shot/)).toHaveLength(10);
		});
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"This message has 10 images. Remove one to add another.",
		);
		reads.mockRestore();
	});

	test.each([
		[
			"a text-only model",
			false,
			"shot.png",
			"image/png",
			8,
			"This model does not accept images. Choose an image model with /model.",
		],
		[
			"a BMP file",
			true,
			"shot.bmp",
			"image/bmp",
			8,
			"Unsupported image type: image/bmp. Use PNG, JPEG, WebP or GIF.",
		],
		[
			"a file one byte over 5 MiB",
			true,
			"big.png",
			"image/png",
			5242881,
			"Image too large. Choose an image of 5 MiB or less.",
		],
	])(
		"refuses a pasted image for %s",
		async (_name, acceptsImages, name, type, size, message) => {
			const reads = vi.spyOn(FileReader.prototype, "readAsDataURL");
			try {
				const onSend = vi.fn();
				render(Composer, { props: { ...baseProps(), onSend, acceptsImages } });
				const field = screen.getByRole("textbox", {
					name: "Message",
				}) as HTMLTextAreaElement;
				const refused = new File([new Uint8Array(size)], name, { type });
				await fireEvent.paste(field, { clipboardData: pastedFiles([refused]) });
				await tick();
				expect(document.getElementById("composer-error")?.textContent).toBe(
					message,
				);
				expect(reads).not.toHaveBeenCalled();
				expect(screen.queryByText(/^Image · /)).toBeNull();
				await fireEvent.keyDown(field, { key: "Enter" });
				expect(onSend).not.toHaveBeenCalled();
			} finally {
				reads.mockRestore();
			}
		},
	);

	test.each([
		["shot.jpg", "image/jpeg"],
		["shot.gif", "image/gif"],
	])("keeps a pasted %s", async (name, type) => {
		render(Composer, { props: baseProps() });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const kept = new File([new Uint8Array(8)], name, { type });
		await fireEvent.paste(field, { clipboardData: pastedFiles([kept]) });
		await waitFor(() => {
			expect(screen.getByText(`Image · ${name} · 8 B`)).toBeTruthy();
		});
		expect(document.getElementById("composer-error")?.textContent).toBe("");
	});

	test("nine lines with a trailing newline stay in the message field", async () => {
		render(Composer, { props: baseProps() });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const nine = `${Array.from({ length: 9 }, (_, index) => `line ${index + 1}`).join("\n")}\n`;
		await fireEvent.paste(field, { clipboardData: pastedText(nine) });
		expect(screen.queryByText(/^Pasted text/)).toBeNull();
	});

	test("steer sends and clears chips while follow-up keeps chips for the next send", async () => {
		const onSend = vi.fn();
		const onSteer = vi.fn();
		const onFollowup = vi.fn();
		const view = render(Composer, {
			props: { ...baseProps(), running: true, onSend, onSteer, onFollowup },
		});
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const ten = `${Array.from({ length: 10 }, (_, index) => `line ${index + 1}`).join("\n")}\n`;
		await fireEvent.paste(field, { clipboardData: pastedText(ten) });
		await fireEvent.input(field, { target: { value: "after that" } });
		await fireEvent.keyDown(field, { key: "Enter", altKey: true });
		expect(onFollowup).toHaveBeenCalledExactlyOnceWith("after that");
		expect(screen.getByText("Pasted text · 10 lines")).toBeTruthy();

		await fireEvent.input(field, { target: { value: "steer now" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSteer).toHaveBeenCalledExactlyOnceWith("steer now", {
			texts: [ten],
			images: [],
		});
		expect(screen.queryByText("Pasted text · 10 lines")).toBeNull();

		await fireEvent.paste(field, { clipboardData: pastedText(ten) });
		await view.rerender({ running: false });
		await fireEvent.input(field, { target: { value: "now send" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenCalledExactlyOnceWith("now send", {
			texts: [ten],
			images: [],
		});
		expect(screen.queryByText("Pasted text · 10 lines")).toBeNull();
	});
});

function pngFile(name: string): File {
	return new File([new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])], name, {
		type: "image/png",
	});
}

function waitForRead(reader: FileReader): Promise<void> {
	if (reader.readyState === FileReader.DONE) return Promise.resolve();
	const { promise, resolve } = Promise.withResolvers<void>();
	reader.addEventListener("loadend", () => resolve());
	return promise;
}

describe("shell mode", () => {
	afterEach(cleanup);

	test("a leading ! labels the field and shows the shell help line", async () => {
		render(Composer, { props: { ...baseProps(), cwd: "/work" } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "!ls" } });
		expect(screen.getByRole("textbox", { name: "Shell command" })).toBe(field);
		expect(document.getElementById("composer-help")?.textContent?.trim()).toBe(
			"Enter runs the command in /work. It is not sent to the agent.",
		);
	});

	test("Enter runs the command and shows its output as a chip", async () => {
		const onShell = vi.fn(() =>
			Promise.resolve({
				n: 1,
				exitCode: 0,
				lines: 1,
				text: "Output of `ls` (exit 0):\n```\na.txt\n```",
			}),
		);
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onShell, onSend } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "!ls" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onShell).toHaveBeenCalledWith("ls");
		expect(onSend).not.toHaveBeenCalled();
		await waitFor(() => {
			expect(screen.getByText("[Shell #1 exit 0, 1 line]")).toBeTruthy();
		});
	});

	test("a shell line the session cannot run keeps the draft", async () => {
		const onShell = vi.fn(() => null);
		render(Composer, { props: { ...baseProps(), onShell } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "!ls" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onShell).toHaveBeenCalledWith("ls");
		expect((field as HTMLTextAreaElement).value).toBe("!ls");
	});

	test("Alt+Enter on a shell line queues nothing and says shell commands run with Enter", async () => {
		const onFollowup = vi.fn();
		render(Composer, { props: { ...baseProps(), running: true, onFollowup } });
		const field = screen.getByRole("textbox");
		await fireEvent.input(field, { target: { value: "!ls" } });
		await fireEvent.keyDown(field, { key: "Enter", altKey: true });
		expect(onFollowup).not.toHaveBeenCalled();
		expect(document.querySelector(".error")?.textContent).toBe(
			"Shell commands run with Enter",
		);
		expect((field as HTMLTextAreaElement).value).toBe("!ls");
	});

	test("a blank shell line is refused and runs nothing", async () => {
		for (const value of ["!", "! \u3000\t"]) {
			cleanup();
			const onShell = vi.fn();
			render(Composer, { props: { ...baseProps(), onShell } });
			const field = screen.getByRole("textbox", { name: "Message" });
			await fireEvent.input(field, { target: { value } });
			await fireEvent.keyDown(field, { key: "Enter" });
			expect(onShell).not.toHaveBeenCalled();
			expect(document.querySelector(".error")?.textContent).toBe(
				"Shell command missing. Enter a command after the prefix.",
			);
		}
	});

	test("Enter runs the shell command with its exact spaces", async () => {
		const onShell = vi.fn(() => null);
		render(Composer, { props: { ...baseProps(), onShell } });
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "!  echo hi  " } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onShell).toHaveBeenCalledWith("  echo hi  ");
	});
});

describe("escaped slash", () => {
	afterEach(cleanup);

	test("a double slash sends one slash", async () => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		const field = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(field, { target: { value: "//help" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenCalledWith("/help", { texts: [], images: [] });
		await fireEvent.input(field, { target: { value: "hello" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onSend).toHaveBeenLastCalledWith("hello", {
			texts: [],
			images: [],
		});
		cleanup();

		const onSteer = vi.fn();
		const onFollowup = vi.fn();
		render(Composer, {
			props: { ...baseProps(), running: true, onSteer, onFollowup },
		});
		const runningField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(runningField, { target: { value: "//help" } });
		await fireEvent.keyDown(runningField, { key: "Enter" });
		expect(onSteer).toHaveBeenCalledWith("/help", { texts: [], images: [] });
		await fireEvent.input(runningField, { target: { value: "hello" } });
		await fireEvent.keyDown(runningField, { key: "Enter" });
		expect(onSteer).toHaveBeenLastCalledWith("hello", {
			texts: [],
			images: [],
		});
		await fireEvent.input(runningField, { target: { value: "//help" } });
		await fireEvent.keyDown(runningField, { key: "Enter", altKey: true });
		expect(onFollowup).toHaveBeenCalledWith("/help");
		await fireEvent.input(runningField, { target: { value: "hello" } });
		await fireEvent.keyDown(runningField, { key: "Enter", altKey: true });
		expect(onFollowup).toHaveBeenLastCalledWith("hello");
		cleanup();

		const onOpenPanel = vi.fn();
		const idleSend = vi.fn();
		render(Composer, {
			props: { ...baseProps(), onOpenPanel, onSend: idleSend },
		});
		const commandField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(commandField, { target: { value: "/help" } });
		await fireEvent.keyDown(commandField, { key: "Enter" });
		expect(onOpenPanel).toHaveBeenCalledWith("keys");
		expect(idleSend).not.toHaveBeenCalled();
		cleanup();

		const runningOpenPanel = vi.fn();
		const runningSteer = vi.fn();
		const runningFollowup = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				running: true,
				onOpenPanel: runningOpenPanel,
				onSteer: runningSteer,
				onFollowup: runningFollowup,
			},
		});
		const paletteField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(paletteField, { target: { value: "/help" } });
		await fireEvent.keyDown(paletteField, { key: "Enter" });
		expect(runningOpenPanel).toHaveBeenCalledWith("keys");
		expect(runningSteer).not.toHaveBeenCalled();
		await fireEvent.input(paletteField, { target: { value: "/help" } });
		await fireEvent.keyDown(paletteField, { key: "Enter", altKey: true });
		expect(runningFollowup).not.toHaveBeenCalled();
		expect(paletteField.value).toBe("/help");
		cleanup();

		const onShell = vi.fn(() => null);
		const shellSend = vi.fn();
		const shellSteer = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				running: true,
				onShell,
				onSend: shellSend,
				onSteer: shellSteer,
			},
		});
		const shellField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(shellField, { target: { value: "!ls" } });
		await fireEvent.keyDown(shellField, { key: "Enter" });
		expect(onShell).toHaveBeenCalledWith("ls");
		expect(shellSend).not.toHaveBeenCalled();
		expect(shellSteer).not.toHaveBeenCalled();
		cleanup();

		const emptySend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend: emptySend } });
		const emptyField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(emptyField, { target: { value: "   " } });
		await fireEvent.keyDown(emptyField, { key: "Enter" });
		expect(emptySend).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"Enter a message before sending.",
		);
		expect(document.activeElement).toBe(emptyField);
		cleanup();

		const attachmentSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend: attachmentSend } });
		const attachmentField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const pasted = Array.from(
			{ length: 10 },
			(_, index) => `line ${index + 1}`,
		).join("\n");
		await fireEvent.paste(attachmentField, {
			clipboardData: pastedText(pasted),
		});
		expect(screen.getByText("Pasted text · 10 lines")).toBeTruthy();
		await fireEvent.keyDown(attachmentField, { key: "Enter" });
		expect(attachmentSend).toHaveBeenCalledWith("", {
			texts: [pasted],
			images: [],
		});
		expect(screen.queryByText("Pasted text · 10 lines")).toBeNull();
		cleanup();

		const limitSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend: limitSend } });
		const limitField = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		const large = () =>
			new File([new Uint8Array(5 * 1024 * 1024)], "big.png", {
				type: "image/png",
			});
		await fireEvent.paste(limitField, {
			clipboardData: pastedFiles([large(), large(), large()]),
		});
		await waitFor(() => {
			expect(screen.getAllByText(/Image · big\.png/)).toHaveLength(3);
		});
		await fireEvent.input(limitField, { target: { value: "//help" } });
		await fireEvent.keyDown(limitField, { key: "Enter" });
		expect(limitSend).not.toHaveBeenCalled();
		expect(limitField.value).toBe("//help");
		expect(screen.getAllByText(/Image · big\.png/)).toHaveLength(3);
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"The message and images are too large to send together. Remove an image.",
		);
	}, 60000);
});

const corpus = JSON.parse(
	readFileSync(
		resolve(
			import.meta.dirname,
			"../../../../docs/dal/spec/input-text-cases.json",
		),
		"utf8",
	),
) as { vectors: { id: string; text: string; policy: string }[] };

describe("exact message text", () => {
	afterEach(cleanup);

	function field(): HTMLTextAreaElement {
		return screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
	}

	test.each(
		corpus.vectors.filter((v) => v.policy === "accept" && !isBlank(v.text)),
	)("$id is sent unchanged", async (v) => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		await fireEvent.input(field(), { target: { value: v.text } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(onSend).toHaveBeenCalledWith(v.text, { texts: [], images: [] });
	});

	test("sends padding and trailing lines as typed", async () => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		await fireEvent.input(field(), { target: { value: "  fix it\u3000\n\n" } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(onSend).toHaveBeenCalledWith("  fix it\u3000\n\n", {
			texts: [],
			images: [],
		});
	});

	test("keeps a whitespace-only draft unsent with an error", async () => {
		const props = baseProps();
		render(Composer, { props });
		await fireEvent.input(field(), { target: { value: " \u00a0\u3000\t" } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(props.onSend).not.toHaveBeenCalled();
		expect(field().value).toBe(" \u00a0\u3000\t");
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"Enter a message before sending.",
		);
	});

	test("steers and queues the exact text while a turn runs", async () => {
		const props = { ...baseProps(), running: true };
		render(Composer, { props });
		await fireEvent.input(field(), { target: { value: "  steer this  " } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(props.onSteer).toHaveBeenCalledWith("  steer this  ", {
			texts: [],
			images: [],
		});
		await fireEvent.input(field(), { target: { value: "\tqueue this\n" } });
		await fireEvent.keyDown(field(), { key: "Enter", altKey: true });
		expect(props.onFollowup).toHaveBeenCalledWith("\tqueue this\n");
		for (const value of ["\u3000", "nul\u0000"]) {
			await fireEvent.input(field(), { target: { value } });
			await fireEvent.keyDown(field(), { key: "Enter" });
			await fireEvent.keyDown(field(), { key: "Enter", altKey: true });
			expect(field().value).toBe(value);
		}
		expect(props.onSteer).toHaveBeenCalledTimes(1);
		expect(props.onFollowup).toHaveBeenCalledTimes(1);
	});

	test("keeps a NUL or a lone surrogate unsent with an error", async () => {
		const props = { ...baseProps() };
		render(Composer, { props });
		await fireEvent.input(field(), { target: { value: "keep\u0000this" } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(field().value).toBe("keep\u0000this");
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"The message holds a NUL character. Remove it before sending.",
		);
		await fireEvent.input(field(), { target: { value: "bad\ud800" } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"The message holds an incomplete character. Retype it before sending.",
		);
		expect(props.onSend).not.toHaveBeenCalled();
	});

	test("a NUL or lone-surrogate draft reaches no keyword or file-search call", async () => {
		const onMatch = vi.fn(() => Promise.resolve([]));
		const onFileSearch = vi.fn(() => Promise.resolve([] as FileMatch[]));
		const props = { ...baseProps(), onMatch, onFileSearch };
		render(Composer, { props });
		const type = async (value: string): Promise<void> => {
			await fireEvent.input(field(), { target: { value } });
			field().setSelectionRange(value.length, value.length);
			await fireEvent.keyUp(field(), { key: "ArrowRight" });
		};
		for (const value of [
			"bad\ud800",
			"bad\u0000",
			"@bad\ud800",
			"@nul\u0000",
		]) {
			await type(value);
			await new Promise((resolve) => setTimeout(resolve, 200));
			expect(onMatch, JSON.stringify(value)).not.toHaveBeenCalled();
			expect(onFileSearch, JSON.stringify(value)).not.toHaveBeenCalled();
		}
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(document.getElementById("composer-error")?.textContent).toBe(
			"The message holds a NUL character. Remove it before sending.",
		);
		expect(props.onSend).not.toHaveBeenCalled();
		await type("@mod");
		await waitFor(() => {
			expect(onFileSearch).toHaveBeenCalledExactlyOnceWith("mod");
		});
		expect(onMatch).toHaveBeenCalledExactlyOnceWith("@mod");
	});

	test("sends whitespace typed with a chip as typed", async () => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		const pasted = Array.from({ length: 12 }, (_, index) => `${index}`).join(
			"\n",
		);
		await fireEvent.paste(field(), { clipboardData: pastedText(pasted) });
		await fireEvent.input(field(), { target: { value: " \u3000" } });
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(onSend).toHaveBeenCalledWith(" \u3000", {
			texts: [pasted],
			images: [],
		});
	});

	test("folds pasted CRLF and CR to LF once", async () => {
		const onSend = vi.fn();
		render(Composer, { props: { ...baseProps(), onSend } });
		const pasted = Array.from(
			{ length: 12 },
			(_, index) => `line ${index + 1}`,
		).join("\r\n");
		await fireEvent.paste(field(), {
			clipboardData: pastedText(`${pasted}\rtail\r\n`),
		});
		await fireEvent.keyDown(field(), { key: "Enter" });
		expect(onSend).toHaveBeenCalledWith("", {
			texts: [`${pasted.replaceAll("\r\n", "\n")}\ntail\n`],
			images: [],
		});
	});

	test("accepts pasted WebP images", async () => {
		const onSend = vi.fn();
		render(Composer, {
			props: { ...baseProps(), onSend, acceptsImages: true },
		});
		const webp = new File([new Uint8Array([1, 2, 3, 4])], "diagram.webp", {
			type: "image/webp",
		});
		await fireEvent.paste(field(), { clipboardData: pastedFiles([webp]) });
		expect(await screen.findByText(/Image · diagram\.webp/)).toBeTruthy();
		expect(document.getElementById("composer-error")?.textContent).toBe("");
	});

	test("runs !!cmd via onLocalShell without adding a chip or calling onMatch", async () => {
		const onLocalShell = vi.fn(() => Promise.resolve());
		const onShell = vi.fn();
		const onMatch = vi.fn(() => Promise.resolve([]));
		render(Composer, {
			props: {
				...baseProps(),
				onLocalShell,
				onShell,
				onMatch,
				cwd: "/repo",
			},
		});
		const el = field();
		await fireEvent.input(el, { target: { value: "!!git status" } });
		expect(screen.getByRole("textbox", { name: "Local shell command" })).toBe(
			el,
		);
		expect(onMatch).not.toHaveBeenCalled();
		await fireEvent.keyDown(el, { key: "Enter" });
		expect(onLocalShell).toHaveBeenCalledExactlyOnceWith("git status");
		expect(onShell).not.toHaveBeenCalled();
		expect(el.value).toBe("");
	});

	test("Enter and Use preserve a reverse search with no matching prompt", async () => {
		render(Composer, { props: { ...baseProps(), history: ["build"] } });
		await fireEvent.input(field(), { target: { value: "draft" } });
		await fireEvent.keyDown(field(), { key: "r", ctrlKey: true });
		const search = await screen.findByLabelText("Search prompt history");
		await fireEvent.input(search, { target: { value: "absent" } });
		const use = screen.getByRole("button", { name: "Use" });
		expect(use.getAttribute("aria-disabled")).toBe("true");

		await fireEvent.keyDown(search, { key: "Enter" });
		expect(document.activeElement).toBe(search);
		await fireEvent.click(use);
		expect(screen.getByDisplayValue("absent")).toBe(search);
		expect(field().value).toBe("draft");

		await fireEvent.keyDown(search, { key: "Escape" });
		expect(screen.queryByLabelText("Search prompt history")).toBeNull();
		expect(document.activeElement).toBe(field());
		expect(field().value).toBe("draft");
	});

	test("Shift+Tab invokes onCycleMode and Ctrl+R searches prompt history in reverse", async () => {
		const onCycleMode = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				history: ["first task", "second build fix", "third test"],
				onCycleMode,
			},
		});
		await fireEvent.keyDown(field(), { key: "Tab", shiftKey: true });
		expect(onCycleMode).toHaveBeenCalledTimes(1);

		await fireEvent.keyDown(field(), { key: "r", ctrlKey: true });
		const search = await screen.findByLabelText("Search prompt history");
		await fireEvent.input(search, { target: { value: "build" } });
		await fireEvent.keyDown(search, { key: "Enter" });
		expect(field().value).toBe("second build fix");
	});

	test("answer and keyword insertions preserve message classification and payload", async () => {
		vi.useFakeTimers();
		try {
			const session = new Session(() => {
				throw new Error("Unexpected connection");
			});
			const props = baseProps();
			const onFileSearch = vi.fn(async () => []);
			const { rerender } = render(Composer, {
				props: { ...props, onFileSearch },
			});
			for (const start of ["!", "!!", "/", "//", "@", "answer\n@"]) {
				for (const end of ["word", "reply\nmore @file"]) {
					const value = start + end;
					session.insertIntoComposer(value);
					await rerender({ insertion: session.composerInsertion });
					await vi.runOnlyPendingTimersAsync();
					expect(onFileSearch).not.toHaveBeenCalled();
					expect(field().value).toBe("");
					await fireEvent.keyDown(field(), { key: "Enter" });
					expect(props.onSend).toHaveBeenLastCalledWith("", {
						texts: [value],
						images: [],
					});
				}
			}
		} finally {
			vi.useRealTimers();
		}
	});

	test("insertions never extend a pending command, shell line or mention", async () => {
		const { rerender } = render(Composer, { props: baseProps() });
		const el = field();
		let id = 0;
		for (const value of ["!cmd", "!!cmd", "/model", "ask @file"]) {
			await fireEvent.input(el, { target: { value } });
			await rerender({ insertion: { id: ++id, text: "answer" } });
			expect(el.value).toBe(value);
			expect(screen.getByRole("alert").textContent).toContain("insert");
		}
	});

	test("generated review paths submit as messages with intact diff lines", async () => {
		const props = baseProps();
		const onFileSearch = vi.fn(async () => []);
		const { rerender } = render(Composer, {
			props: { ...props, onFileSearch },
		});
		const lines = ["+@name", "-```", "+!text"];
		const session = new Session(() => {
			throw new Error("Unexpected connection");
		});
		for (const prefix of ["!", "!!", "/", "//", "@", "  !", " /", "`"]) {
			for (const suffix of [
				"x.ts",
				"a\nb\r\t\u001b\u0085\u2028\u2029\u202e\u2066",
				"`".repeat((session.composerInsertion?.id ?? 0) + 1),
			]) {
				const path = prefix + suffix;
				const text = quoteText(path, "new", 3, 5, lines);
				session.insertIntoComposer(text);
				await rerender({ insertion: session.composerInsertion });
				const el = field();
				await fireEvent.keyDown(el, { key: "Enter" });
				expect(props.onSend.mock.calls.at(-1)?.[0]).toBe(text);
				expect(onFileSearch).not.toHaveBeenCalled();
				const [header, open, ...body] = text.split("\n");
				const match = /^File (`+)(".*")\1:3-5 \(new\)$/u.exec(header ?? "");
				expect(match?.[2]).not.toMatch(/[\p{Cc}\p{Bidi_Control}\p{Zl}\p{Zp}]/u);
				expect(JSON.parse(match?.[2] ?? "null")).toBe(path);
				expect(path).not.toContain(match?.[1] ?? "");
				expect(open).toBe(`${body.pop()}diff`);
				expect(body).toEqual(lines);
			}
		}
	});

	test("quoted lines survive a thread switch", async () => {
		const props = baseProps();
		const quote = quoteText("a.ts", "old", 4, 4, ["-old"]);
		const { rerender } = render(Composer, {
			props: { ...props, draftKey: "quote-a" },
		});
		await rerender({ insertion: { id: 1, text: quote } });
		const el = field();
		await fireEvent.input(el, {
			target: { value: `Explain this:\n${el.value}` },
		});
		await rerender({ draftKey: "quote-b" });
		expect(el.value).toBe("");
		await rerender({ draftKey: "quote-a" });
		await fireEvent.click(screen.getByRole("button", { name: "Send" }));
		expect(props.onSend.mock.calls[0]?.[0]).toBe(
			'Explain this:\nFile ```"a.ts"```:4-4 (old)\n```diff\n-old\n```',
		);
	});

	test("persists and restores local drafts per thread key and completes @folder/, @path:L1-L2, and @Symbol", async () => {
		const store = new Map<string, string>();
		vi.stubGlobal("localStorage", {
			getItem: (k: string) => store.get(k) ?? null,
			setItem: (k: string, v: string) => {
				store.set(k, v);
			},
			removeItem: (k: string) => {
				store.delete(k);
			},
		});
		try {
			store.set("dalgona.draft:t-restore", "saved work");
			const onFileSearch = vi.fn((query: string) =>
				Promise.resolve(
					query.includes("diff")
						? [{ fileName: "diff.ts", path: "src/lib/diff.ts", root: "/work" }]
						: [],
				),
			);
			const onSymbolSearch = vi.fn(() =>
				Promise.resolve([
					{
						name: "ParseDiff",
						kind: "function",
						path: "src/lib/diff.ts",
						line: 10,
						endLine: 30,
					},
				]),
			);
			render(Composer, {
				props: {
					...baseProps(),
					draftKey: "t-restore",
					onFileSearch,
					onSymbolSearch,
				},
			});
			expect(field().value).toBe("saved work");

			const el = field();
			await fireEvent.input(el, { target: { value: "@ParseDiff" } });
			el.setSelectionRange(el.value.length, el.value.length);
			await fireEvent.keyUp(el);
			await waitFor(() => {
				expect(
					screen.getByRole("listbox", { name: "Files" }).textContent,
				).toContain("ParseDiff");
			});
			await fireEvent.keyDown(el, { key: "Enter" });
			await waitFor(() => {
				expect(el.value).toBe("@src/lib/diff.ts:L10-L30 ");
			});

			await fireEvent.input(el, {
				target: { value: "@src/lib/diff.ts:L1-L9" },
			});
			el.setSelectionRange(el.value.length, el.value.length);
			await fireEvent.keyUp(el);
			await waitFor(() => {
				expect(
					screen.getByRole("listbox", { name: "Files" }).textContent,
				).toContain("src/lib/diff.ts:L1-L9");
			});
			await fireEvent.keyDown(el, { key: "Enter" });
			await waitFor(() => {
				expect(el.value).toBe("@src/lib/diff.ts:L1-L9 ");
			});
		} finally {
			vi.unstubAllGlobals();
		}
	});

	test("resets draft text, chips, error, recall state, pickers, and history search when draftKey changes", async () => {
		const store = new Map<string, string>();
		vi.stubGlobal("localStorage", {
			getItem: (k: string) => store.get(k) ?? null,
			setItem: (k: string, v: string) => {
				store.set(k, v);
			},
			removeItem: (k: string) => {
				store.delete(k);
			},
		});
		try {
			const props = {
				...baseProps(),
				draftKey: "thread-a",
				history: ["prior prompt"],
				status: {
					model: "gpt-5",
					approval: "auto",
					sandbox: "workspace-write",
					effort: "medium",
				},
			};
			const { rerender } = render(Composer, { props });
			await fireEvent.input(field(), { target: { value: "unsent draft" } });
			const pasted = Array.from(
				{ length: 12 },
				(_, index) => `line ${index}`,
			).join("\n");
			await fireEvent.paste(field(), { clipboardData: pastedText(pasted) });
			expect(screen.getByText(/Pasted text · 12 lines/)).toBeTruthy();

			field().setSelectionRange(0, 0);
			await fireEvent.keyDown(field(), { key: "ArrowUp" });
			expect(field().value).toBe("prior prompt");

			await fireEvent.keyDown(field(), { key: "r", ctrlKey: true });
			expect(screen.getByLabelText("Search prompt history")).toBeTruthy();

			await fireEvent.click(screen.getByRole("button", { name: /^Approval/ }));
			expect(screen.getByRole("menu")).toBeTruthy();

			await rerender({ ...props, draftKey: "thread-b" });
			await tick();
			expect(field().value).toBe("");
			expect(screen.queryByText(/Pasted text · 12 lines/)).toBeNull();
			expect(screen.queryByLabelText("Search prompt history")).toBeNull();
			expect(screen.queryByRole("menu")).toBeNull();
			expect(document.getElementById("composer-error")?.textContent).toBe("");

			await fireEvent.keyDown(field(), { key: "ArrowDown" });
			expect(field().value).toBe("");
		} finally {
			vi.unstubAllGlobals();
		}
	});

	test("ignores stale attachImage and runShell completions after draftKey changes", async () => {
		const shellGate = Promise.withResolvers<ShellRun | null>();
		const onShell = vi.fn(() => shellGate.promise);
		const readers: Array<{
			result: string | null;
			listeners: Map<string, () => void>;
		}> = [];
		class DeferredReader {
			result: string | null = null;
			error: Error | null = null;
			listeners = new Map<string, () => void>();
			constructor() {
				readers.push(this);
			}
			addEventListener(type: string, cb: () => void): void {
				this.listeners.set(type, cb);
			}
			readAsDataURL(): void {}
		}
		vi.stubGlobal("FileReader", DeferredReader);
		try {
			const props = {
				...baseProps(),
				draftKey: "thread-a",
				acceptsImages: true,
				onShell,
			};
			const { rerender } = render(Composer, { props });

			const input = field();
			const png = new File([new Uint8Array([1, 2, 3])], "stale.png", {
				type: "image/png",
			});
			await fireEvent.paste(input, { clipboardData: pastedFiles([png]) });

			await fireEvent.input(input, { target: { value: "!echo hi" } });
			await fireEvent.keyDown(input, { key: "Enter" });
			expect(onShell).toHaveBeenCalledWith("echo hi");

			await rerender({ ...props, draftKey: "thread-b" });
			await tick();

			shellGate.resolve({
				n: 1,
				exitCode: 0,
				lines: 1,
				text: "Output of `echo hi` (exit 0):\n```\nhi\n```",
			});
			const reader = readers[0];
			if (!reader) throw new Error("expected FileReader instance");
			reader.result = "data:image/png;base64,AA==";
			reader.listeners.get("load")?.();
			await tick();
			await Promise.resolve();

			expect(screen.queryByText(/stale\.png/)).toBeNull();
			expect(screen.queryByText(/Shell ·/)).toBeNull();
		} finally {
			vi.unstubAllGlobals();
		}
	});

	test("debounces onMatch by 120ms across rapid keystrokes", async () => {
		vi.useFakeTimers();
		try {
			const onMatch = vi.fn(() =>
				Promise.resolve([
					{ word: "ultrathink", byteRange: { start: 0, end: 10 } },
				]),
			);
			render(Composer, { props: { ...baseProps(), onMatch } });
			await fireEvent.input(field(), { target: { value: "u" } });
			await vi.advanceTimersByTimeAsync(60);
			await fireEvent.input(field(), { target: { value: "ultra" } });
			await vi.advanceTimersByTimeAsync(60);
			await fireEvent.input(field(), { target: { value: "ultrathink" } });
			expect(onMatch).not.toHaveBeenCalled();

			await vi.advanceTimersByTimeAsync(119);
			expect(onMatch).not.toHaveBeenCalled();

			await vi.advanceTimersByTimeAsync(1);
			expect(onMatch).toHaveBeenCalledExactlyOnceWith("ultrathink");
		} finally {
			vi.useRealTimers();
		}
	});

	test("sandbox switcher exposes read-only, workspace-write, and off and shows outer-sandbox indicator only when active", async () => {
		const onPickSandbox = vi.fn();
		const status = {
			model: "gpt-test",
			approval: "auto",
			sandbox: "workspace-write",
			effort: null,
		};
		const { unmount } = render(Composer, {
			props: {
				...baseProps(),
				status,
				selectedModel: "gpt-test",
				connected: true,
				onPickSandbox,
				sandboxCapabilities: {
					backend: "landlock",
					available: true,
					networkEnforcement: "best-effort",
					outerSandbox: true,
					outerSandboxReason: "running inside container",
				},
			},
		});

		const indicator = screen.getByText("Outer sandbox");
		expect(indicator.getAttribute("data-outer-sandbox")).toBe("true");
		expect(indicator.getAttribute("title")).toBe("running inside container");

		await fireEvent.click(
			screen.getByRole("button", { name: "Sandbox · workspace-write" }),
		);
		expect(
			screen.getByRole("menuitemradio", { name: "read-only" }),
		).toBeTruthy();
		expect(
			screen.getByRole("menuitemradio", { name: "workspace-write" }),
		).toBeTruthy();
		expect(screen.getByRole("menuitemradio", { name: "off" })).toBeTruthy();
		await fireEvent.click(
			screen.getByRole("menuitemradio", { name: "read-only" }),
		);
		expect(onPickSandbox).toHaveBeenCalledExactlyOnceWith("read-only");
		unmount();

		render(Composer, {
			props: {
				...baseProps(),
				status,
				selectedModel: "gpt-test",
				connected: true,
				sandboxCapabilities: {
					backend: "landlock",
					available: true,
					networkEnforcement: "best-effort",
					outerSandbox: false,
				},
			},
		});
		expect(screen.queryByText("Outer sandbox")).toBeNull();
	});

	test("handles /sandbox with mode argument and /sandbox inspect command", async () => {
		const onPickSandbox = vi.fn();
		const onOpenPanel = vi.fn();
		render(Composer, {
			props: {
				...baseProps(),
				onPickSandbox,
				onOpenPanel,
			},
		});
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "/sandbox read-only" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onPickSandbox).toHaveBeenCalledExactlyOnceWith("read-only");
		expect(onOpenPanel).not.toHaveBeenCalled();

		await fireEvent.input(field, { target: { value: "/sandbox" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		expect(onOpenPanel).toHaveBeenCalledExactlyOnceWith("sandbox");
	});
});

describe("/run inline slash space-argument parsing and busy refusal", () => {
	afterEach(cleanup);

	test.each([
		{ draft: "/run boost", target: "boost", prompt: undefined },
		{
			draft: "/run teamwork fix the flaky test",
			target: "teamwork",
			prompt: "fix the flaky test",
		},
		{ draft: "/run swarm", target: "swarm", prompt: undefined },
		{
			draft: "/run recipes/audit.star check all invariants",
			target: "recipes/audit.star",
			prompt: "check all invariants",
		},
	])(
		"submits $draft with parsed target and prompt when idle",
		async ({ draft, target, prompt }) => {
			const props = baseProps();
			const onOpenPanel = vi.fn();
			const onRunRecipe = vi.fn();
			render(Composer, {
				props: { ...props, onOpenPanel, onRunRecipe },
			});
			const input = screen.getByRole("textbox", {
				name: "Message",
			}) as HTMLTextAreaElement;
			await fireEvent.input(input, { target: { value: draft } });
			await fireEvent.keyDown(input, { key: "Enter" });

			expect(onRunRecipe).toHaveBeenCalledExactlyOnceWith(target, prompt);
			expect(props.onSend).not.toHaveBeenCalled();
			expect(props.onSteer).not.toHaveBeenCalled();
			expect(onOpenPanel).not.toHaveBeenCalled();
			expect(input.value).toBe("");
			expect(document.getElementById("composer-error")?.textContent).toBe("");
		},
	);

	test("shows usage error for /run without a target", async () => {
		const props = baseProps();
		const onRunRecipe = vi.fn();
		render(Composer, { props: { ...props, onRunRecipe } });
		const input = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(input, { target: { value: "/run   " } });
		await fireEvent.keyDown(input, { key: "Enter" });

		expect(onRunRecipe).not.toHaveBeenCalled();
		expect(props.onSend).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toContain(
			"/run <boost|teamwork|swarm|path.star> [prompt]",
		);
		expect(input.value).toBe("/run   ");
	});

	test("refuses /run when the thread is busy and preserves the draft", async () => {
		const props = baseProps();
		const onRunRecipe = vi.fn();
		render(Composer, { props: { ...props, running: true, onRunRecipe } });
		const input = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(input, {
			target: { value: "/run boost tighten checks" },
		});
		await fireEvent.keyDown(input, { key: "Enter" });

		expect(onRunRecipe).not.toHaveBeenCalled();
		expect(props.onSteer).not.toHaveBeenCalled();
		expect(props.onSend).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toContain(
			"/run is unavailable while a turn is working; wait for it to finish or interrupt it first",
		);
		expect(input.value).toBe("/run boost tighten checks");
	});

	test("rejects unknown recipe targets before clearing draft and skips onRunRecipe", async () => {
		const props = baseProps();
		const onRunRecipe = vi.fn();
		render(Composer, { props: { ...props, onRunRecipe } });
		const input = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;
		await fireEvent.input(input, {
			target: { value: "/run unknown-recipe audit" },
		});
		await fireEvent.keyDown(input, { key: "Enter" });

		expect(onRunRecipe).not.toHaveBeenCalled();
		expect(props.onSend).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe(
			'Unknown recipe "unknown-recipe". Usage: /run <boost|teamwork|swarm|path.star> [prompt]',
		);
		expect(input.value).toBe("/run unknown-recipe audit");
	});

	test("rejects bare .star target and accepts valid .star path with prompt", async () => {
		const props = baseProps();
		const onRunRecipe = vi.fn();
		render(Composer, { props: { ...props, onRunRecipe } });
		const input = screen.getByRole("textbox", {
			name: "Message",
		}) as HTMLTextAreaElement;

		await fireEvent.input(input, { target: { value: "/run .star" } });
		await fireEvent.keyDown(input, { key: "Enter" });
		expect(onRunRecipe).not.toHaveBeenCalled();
		expect(document.getElementById("composer-error")?.textContent).toBe(
			'Unknown recipe ".star". Usage: /run <boost|teamwork|swarm|path.star> [prompt]',
		);
		expect(input.value).toBe("/run .star");

		await fireEvent.input(input, {
			target: { value: "/run workflows/check.star audit" },
		});
		await fireEvent.keyDown(input, { key: "Enter" });
		expect(onRunRecipe).toHaveBeenCalledExactlyOnceWith(
			"workflows/check.star",
			"audit",
		);
		expect(input.value).toBe("");
		expect(document.getElementById("composer-error")?.textContent).toBe("");
	});
});
