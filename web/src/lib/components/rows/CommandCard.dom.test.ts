import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import ToolCard from "#lib/components/rows/ToolCard.svelte";

const output = `${"history\n".repeat(4096)}first\nfinal`;
const item = {
	id: "build",
	kind: "commandExecution",
	command: "build <input>\u202e",
	output,
	status: "completed",
	exitCode: 0,
	durationMs: null,
} as const;
const props = { item, awaiting: new Set<string>(), running: false };

afterEach(() => {
	vi.restoreAllMocks();
	cleanup();
});

test("long output stays out of the DOM while closed and follows equal-length changes when expanded", async () => {
	const split = vi.spyOn(String.prototype, "split");
	const { container, rerender } = render(ToolCard, { props });
	const splitOutput = split.mock.contexts.some((body) => body === output);
	split.mockRestore();
	expect(splitOutput).toBe(false);
	expect(container.textContent).not.toContain("history");
	const toggle = screen.getByRole("button", {
		expanded: false,
		name: /4098 lines/u,
	});
	await fireEvent.click(toggle);
	expect(container.querySelector("pre")?.textContent).toBe(output);
	const revised = output.replace("final", "other");
	await rerender({ item: { ...item, output: revised } });
	expect(container.querySelector("pre")?.textContent).toBe(revised);
	await fireEvent.click(toggle);
	expect(container.querySelector("pre")).toBeNull();
});

test("only explicit copy writes the exact received command, not its control projection", async () => {
	const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
	render(ToolCard, { props });
	expect(screen.queryByRole("button", { name: "Copy command" })).toBeNull();
	await fireEvent.click(screen.getByRole("button", { expanded: false }));
	expect(copy).not.toHaveBeenCalled();
	await fireEvent.click(screen.getByRole("button", { name: "Copy command" }));
	expect(copy.mock.calls).toEqual([[item.command]]);
});

test("a closed command does not announce a late clipboard reply", async () => {
	const pending = Promise.withResolvers<void>();
	const copy = vi
		.spyOn(navigator.clipboard, "writeText")
		.mockReturnValue(pending.promise);
	const onAnnounce = vi.fn();
	render(ToolCard, { props: { ...props, onAnnounce } });
	const toggle = screen.getByRole("button", { expanded: false });
	await fireEvent.click(toggle);
	await fireEvent.click(screen.getByRole("button", { name: "Copy command" }));
	expect(copy.mock.calls).toEqual([[item.command]]);
	await fireEvent.click(toggle);
	expect(screen.queryByRole("button", { name: "Copy command" })).toBeNull();
	pending.resolve();
	await pending.promise;
	await tick();
	expect(onAnnounce).not.toHaveBeenCalled();
});
