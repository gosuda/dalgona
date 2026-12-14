import { cleanup, render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import SlashMenu from "#lib/components/SlashMenu.svelte";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

function field(): HTMLTextAreaElement {
	const node = document.createElement("textarea");
	document.body.append(node);
	return node;
}

describe("slash menu", () => {
	test.each([
		["model", "model"],
		["preset", "preset"],
		["settings", "settings"],
		["help", "keys"],
	] as const)("opens /%s before the first thread", (query, panel) => {
		const node = field();
		const onOpen = vi.fn();
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: node,
				localOnly: true,
				query,
				active: 0,
				onOpen,
				onClose: vi.fn(),
			},
		});
		node.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
		expect(onOpen).toHaveBeenCalledWith(panel);
	});
	test.each([
		["run", true, true, true, "Needs idle thread"],
		["fork", false, false, true, "Needs active thread"],
		["new", false, true, false, "Needs connection"],
	] as const)(
		"blocks /%s by keyboard and pointer and labels the reason",
		(query, running, threadOpen, connected, label) => {
			const node = field();
			const onOpen = vi.fn();
			render(SlashMenu, {
				props: {
					id: "command-list",
					field: node,
					query,
					active: 0,
					running,
					localOnly: !threadOpen,
					activeThreadId: threadOpen ? "t1" : null,
					connected,
					onOpen,
					onClose: vi.fn(),
				},
			});
			const option = screen.getByRole("option", {
				name: new RegExp(`^/${query} `),
			});
			for (const key of ["Enter", "Tab"]) {
				node.dispatchEvent(
					new KeyboardEvent("keydown", { key, bubbles: true }),
				);
			}
			option.dispatchEvent(new Event("pointerdown", { bubbles: true }));
			expect(onOpen).not.toHaveBeenCalled();
			expect(option.textContent).toContain(label);
		},
	);

	test("arrow keys move the active option and Enter opens its panel", () => {
		const node = field();
		const onOpen = vi.fn();
		const onClose = vi.fn();
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: node,
				query: "",
				active: 0,
				onOpen,
				onClose,
			},
		});
		node.dispatchEvent(
			new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
		);
		node.dispatchEvent(
			new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
		);
		expect(onOpen).toHaveBeenCalledWith("settings");
		expect(onClose).not.toHaveBeenCalled();
	});

	test("Tab opens the panel of the highlighted command", () => {
		const node = field();
		const onOpen = vi.fn();
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: node,
				query: "re",
				active: 0,
				onOpen,
				onClose: vi.fn(),
			},
		});
		node.dispatchEvent(
			new KeyboardEvent("keydown", { key: "Tab", bubbles: true }),
		);
		expect(onOpen).toHaveBeenCalledWith("resume");
	});

	test("arrow keys wrap around the matching commands", () => {
		const node = field();
		const onOpen = vi.fn();
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: node,
				query: "re",
				active: 0,
				onOpen,
				onClose: vi.fn(),
			},
		});
		node.dispatchEvent(
			new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true }),
		);
		node.dispatchEvent(
			new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
		);
		expect(onOpen).toHaveBeenCalledWith("preset");
	});

	function listedNames(): string[] {
		return screen
			.getAllByRole("option")
			.map((option) => option.querySelector(".primary")?.textContent ?? "");
	}

	test("prefix matches precede substring matches, each in declaration order", () => {
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: field(),
				query: "re",
				active: 0,
				onOpen: vi.fn(),
				onClose: vi.fn(),
			},
		});
		expect(listedNames()).toEqual([
			"/resume",
			"/revert",
			"/review",
			"/tree",
			"/preset",
		]);
	});

	test("an in-order abbreviation finds a command that shares no trigram with it", () => {
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: field(),
				query: "rsm",
				active: 0,
				onOpen: vi.fn(),
				onClose: vi.fn(),
			},
		});
		expect(listedNames()).toEqual(["/resume"]);
	});

	test("a transposed typo shares no trigram and no order with the command", () => {
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: field(),
				query: "mdoel",
				active: 0,
				onOpen: vi.fn(),
				onClose: vi.fn(),
			},
		});
		expect(screen.queryAllByRole("option")).toEqual([]);
	});

	test("Escape closes the list and keeps the draft", () => {
		const node = field();
		node.value = "draft";
		const onClose = vi.fn();
		const onOpen = vi.fn();
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: node,
				query: "",
				active: 0,
				onOpen,
				onClose,
			},
		});
		const event = new KeyboardEvent("keydown", {
			key: "Escape",
			bubbles: true,
			cancelable: true,
		});
		node.dispatchEvent(event);
		expect(event.defaultPrevented).toBe(true);
		expect(node.value).toBe("draft");
		expect(onClose).toHaveBeenCalledOnce();
		expect(onOpen).not.toHaveBeenCalled();
	});

	test("a query that matches no command says so and opens nothing", () => {
		const node = field();
		const onOpen = vi.fn();
		render(SlashMenu, {
			props: {
				id: "command-list",
				field: node,
				query: "zz",
				active: 0,
				onOpen,
				onClose: vi.fn(),
			},
		});
		expect(
			screen.getByText(
				"No command named zz. Start with // to send a message that begins with /.",
			),
		).toBeTruthy();
		node.dispatchEvent(
			new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
		);
		expect(onOpen).not.toHaveBeenCalled();
	});
});
