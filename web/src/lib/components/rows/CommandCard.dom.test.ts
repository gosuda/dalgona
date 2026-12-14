import { cleanup, render } from "@testing-library/svelte";
import { afterEach, expect, test, vi } from "vitest";
import CommandCard from "#lib/components/rows/CommandCard.svelte";
import * as verbosity from "#lib/verbosity.ts";

const output = `${"history\n".repeat(4096)}first\nfinal`;
const item = {
	id: "build",
	kind: "commandExecution",
	command: "build",
	output,
	status: "completed",
	exitCode: 0,
	durationMs: null,
} as const;
const props = {
	item,
	awaiting: new Set<string>(),
	running: false,
	presentation: { mode: "tail", tailLines: 2 } as const,
};

afterEach(() => {
	vi.restoreAllMocks();
	cleanup();
});

test("the command tail does not split the entire output into lines", () => {
	const split = vi.spyOn(String.prototype, "split");
	const { container } = render(CommandCard, { props });
	const splitOutput = split.mock.contexts.some((body) => body === output);
	split.mockRestore();
	expect(container.querySelector("pre")?.textContent).toBe("first\nfinal");
	expect(container.textContent).toContain("last 2 of 4098 lines");
	expect(splitOutput).toBe(false);
});

test("metadata changes reuse the command tail but equal-length edits and new limits refresh it", async () => {
	const tail = vi.spyOn(verbosity, "lastLines");
	const { container, rerender } = render(CommandCard, { props });
	await rerender({
		item: { ...item, durationMs: 10 },
		presentation: { ...props.presentation },
	});
	expect(tail).toHaveBeenCalledTimes(1);
	await rerender({
		item: { ...item, output: output.replace("final", "other") },
	});
	expect(container.querySelector("pre")?.textContent).toBe("first\nother");
	await rerender({ presentation: { mode: "tail", tailLines: 1 } });
	expect(container.querySelector("pre")?.textContent).toBe("other");
});
