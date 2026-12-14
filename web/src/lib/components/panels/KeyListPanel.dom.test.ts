import { cleanup, render } from "@testing-library/svelte";
import { afterEach, expect, test, vi } from "vitest";
import { slashCommands } from "#lib/commands.ts";
import KeyListPanel from "#lib/components/panels/KeyListPanel.svelte";
import { paletteCommands } from "#lib/palette.ts";

afterEach(cleanup);

test("keys includes every slash command with its own summary, even local exit", () => {
	const { getByText } = render(KeyListPanel, {
		props: { open: true, onClose: vi.fn() },
	});
	for (const command of slashCommands) {
		const term = getByText(`/${command.name}`, { selector: "kbd" });
		expect(term.closest("dt")?.nextElementSibling?.textContent).toBe(
			command.summary,
		);
	}
});

test.each([
	["@", /paths, symbols, and models.*@m:.*preset roles first, then models/],
	["Ctrl+O", /composer or transcript.*latest finished row/i],
	["Shift+Tab", /auto on supported models/],
	["/preset", /Choose a model preset or configure the Decider/],
])("keys explains the scope of %s", (key, scope) => {
	const { getByText } = render(KeyListPanel, {
		props: { open: true, onClose: vi.fn() },
	});
	const term = getByText(key, { selector: "kbd" });
	expect(term.closest("dt")?.nextElementSibling?.textContent).toMatch(scope);
});

test("palette and slash preset summaries agree on configuring the Decider", () => {
	const preset = slashCommands.find((command) => command.name === "preset");
	expect(
		paletteCommands.find((entry) => entry.shortcut === "/preset")?.summary,
	).toBe(preset?.summary);
	expect(
		paletteCommands.find((entry) => entry.shortcut === "/preset")?.title,
	).toBe(preset?.summary);
});
