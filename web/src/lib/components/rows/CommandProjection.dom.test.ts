import { cleanup, render } from "@testing-library/svelte";
import { afterEach, expect, test, vi } from "vitest";
import CommandCard from "#lib/components/rows/CommandCard.svelte";

afterEach(cleanup);

test("the command exposes overrides but a copied command retains its source", () => {
	const command = "printf 'safe\u202eabc'";
	const { container } = render(CommandCard, {
		props: {
			item: {
				kind: "commandExecution",
				id: "cmd",
				command,
				status: "completed",
				output: "output",
				exitCode: 0,
				durationMs: null,
			},
			awaiting: new Set<string>(),
			running: false,
		},
	});
	const label = container.querySelector(".command");
	if (!label) throw new Error("missing command");
	expect(label.textContent).toBe("$ printf 'safe<U+202E>abc'");
	const selection = window.getSelection();
	if (!selection) throw new Error("missing selection");
	selection.selectAllChildren(label);
	const setData = vi.fn();
	const event = new Event("copy", { bubbles: true, cancelable: true });
	Object.defineProperty(event, "clipboardData", { value: { setData } });
	label.dispatchEvent(event);
	expect(event.defaultPrevented).toBe(true);
	expect(setData).toHaveBeenCalledWith("text/plain", command);
	const text = label.firstChild;
	if (!text) throw new Error("missing command text");
	selection.setBaseAndExtent(text, 2, text, 8);
	const partial = new Event("copy", { bubbles: true, cancelable: true });
	Object.defineProperty(partial, "clipboardData", { value: { setData } });
	label.dispatchEvent(partial);
	expect(partial.defaultPrevented).toBe(false);
	expect(setData).toHaveBeenCalledTimes(1);
});
