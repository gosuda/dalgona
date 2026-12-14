import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import TopologyViewer from "#lib/components/panels/TopologyViewer.svelte";
import * as diagrams from "#lib/diagrams.ts";
import { Session } from "#lib/session.svelte.ts";
import type { TopologyReadResult } from "#lib/types.ts";

function fakeSession(): Session {
	const session = new Session(
		() => ({
			open: () => Promise.resolve(),
			notify: () => undefined,
			call: () => Promise.reject(new Error("unmocked")),
			respond: () => undefined,
			close: () => undefined,
		}),
		() => undefined,
	);
	session.connection = "connected";
	session.activeThreadId = "root-1";
	session.threads = [
		{
			id: "lane-1",
			title: "Web lane",
			preview: "Web lane",
			status: "active",
			updatedAt: 1,
			model: null,
			cwd: "/repo",
		},
	];
	return session;
}

function sampleTopology(): TopologyReadResult {
	return {
		recipe: "teamwork",
		activeCount: 2,
		doneCount: 1,
		failedCount: 1,
		d2Source: '"lane-1" -> "lane-2": "needs"',
		nodes: [
			{ id: "root-1", label: "Root", role: "root", state: "running" },
			{
				id: "lane-1",
				label: "Web lane",
				role: "author",
				model: "gpt-5",
				state: "working",
				writes: ["web/src/**"],
				summary: "Building fixed-slot dock",
				durationMs: 12_000,
			},
			{
				id: "lane-2",
				label: "RPC lane",
				role: "bridge",
				model: "claude-sonnet",
				state: "waiting",
				needs: ["lane-1"],
				durationMs: 450,
			},
			{
				id: "lane-3",
				label: "Audit lane",
				role: "reviewer",
				state: "failed",
				needs: ["lane-2"],
				durationMs: 125_000,
			},
		],
		edges: [
			{ from: "root-1", to: "lane-1", kind: "spawn" },
			{ from: "lane-1", to: "lane-2", kind: "needs" },
			{ from: "lane-2", to: "lane-3", kind: "needs" },
		],
	};
}

function stubViewport(narrow: boolean): void {
	vi.stubGlobal("matchMedia", (query: string) => ({
		matches: query.includes("max-width: 639px") ? narrow : false,
		media: query,
		addEventListener: () => undefined,
		removeEventListener: () => undefined,
	}));
}

describe("TopologyViewer wave-grouped cards and opt-in D2 graph", () => {
	afterEach(() => {
		cleanup();
		document.documentElement.removeAttribute("data-theme");
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
	});

	test("defaults to instant 0-FPS Wave-grouped 4-line cards without invoking D2", async () => {
		stubViewport(false);
		const renderSpy = vi.spyOn(diagrams, "renderDiagram");
		const session = fakeSession();
		vi.spyOn(session, "readTopology").mockResolvedValue(sampleTopology());
		const selectSpy = vi
			.spyOn(session, "selectThread")
			.mockResolvedValue(undefined);

		const { container } = render(TopologyViewer, {
			props: { session, open: true },
		});

		expect(await screen.findByText("Wave 1")).toBeTruthy();
		expect(screen.getByText("Wave 2")).toBeTruthy();
		expect(screen.getByText("Wave 3")).toBeTruthy();
		expect(screen.queryByText("Root")).toBeNull();
		expect(screen.getByText("Working")).toBeTruthy();
		expect(screen.getByText("Waiting")).toBeTruthy();
		expect(screen.getByText("Failed")).toBeTruthy();
		expect(screen.getByText("12s")).toBeTruthy();
		expect(screen.getByText("450 ms")).toBeTruthy();
		expect(screen.getByText("2m 05s")).toBeTruthy();
		expect(container.querySelector(".state-failed")?.textContent).toBe(
			"Failed",
		);
		expect(
			screen.getByRole("tab", { name: "Cards" }).getAttribute("aria-selected"),
		).toBe("true");
		expect(renderSpy).not.toHaveBeenCalled();

		await fireEvent.click(screen.getByRole("button", { name: "Open" }));
		expect(selectSpy).toHaveBeenCalledExactlyOnceWith("lane-1");
	});

	test("keyboard activation of Refresh while loading cannot replace the pending read", async () => {
		stubViewport(false);
		const session = fakeSession();
		const read = Promise.withResolvers<TopologyReadResult>();
		const load = vi
			.spyOn(session, "readTopology")
			.mockReturnValue(read.promise);
		render(TopologyViewer, { props: { session, open: true } });
		const refresh = await screen.findByRole("button", { name: "Refreshing…" });
		expect(refresh.getAttribute("aria-disabled")).toBe("true");
		const user = userEvent.setup();
		refresh.focus();
		await user.keyboard("{Enter} ");
		expect(load).toHaveBeenCalledOnce();
		read.resolve(sampleTopology());
		await screen.findByText("Wave 1");
		expect(screen.getByRole("button", { name: "Refresh" })).toBe(refresh);
		expect(document.activeElement).toBe(refresh);
	});

	test("only the selected tab is tabbable and arrow, Home and End keys focus its panel selector", async () => {
		stubViewport(false);
		vi.spyOn(diagrams, "renderDiagram").mockResolvedValue("<svg></svg>");
		const session = fakeSession();
		vi.spyOn(session, "readTopology").mockResolvedValue(sampleTopology());
		render(TopologyViewer, { props: { session, open: true } });
		const cards = await screen.findByRole("tab", { name: "Cards" });
		const graph = screen.getByRole("tab", { name: "Graph" });
		cards.focus();

		for (const [key, selected, other] of [
			["ArrowRight", graph, cards],
			["ArrowLeft", cards, graph],
			["ArrowLeft", graph, cards],
			["ArrowRight", cards, graph],
			["End", graph, cards],
			["Home", cards, graph],
		] as const) {
			await fireEvent.keyDown(other, { key });
			expect(document.activeElement).toBe(selected);
			expect(screen.getByRole("tab", { selected: true })).toBe(selected);
			expect(selected.tabIndex).toBe(0);
			expect(other.tabIndex).toBe(-1);
			const panel = screen.getByRole("tabpanel", {
				name: selected === graph ? "Graph" : "Cards",
			});
			expect(panel.tabIndex).toBe(0);
			expect(selected.getAttribute("aria-controls")).toBe(panel.id);
			expect(panel.getAttribute("aria-labelledby")).toBe(selected.id);
			const inactive = document.getElementById(
				other.getAttribute("aria-controls") ?? "",
			);
			expect(inactive?.hidden).toBe(true);
			expect(inactive?.tabIndex).toBe(-1);
			if (selected === graph) await screen.findByRole("application");
		}
		const user = userEvent.setup();
		await user.keyboard("{End}");
		await screen.findByRole("application");
		await user.tab();
		expect(document.activeElement).toBe(
			screen.getByRole("tabpanel", { name: "Graph" }),
		);
		await user.keyboard("+");
		expect(screen.getByText("125%")).toBeTruthy();
	});

	test("renders opt-in Graph tab >=640px with active 4-palette theme and supports keyboard pan/zoom", async () => {
		stubViewport(false);
		document.documentElement.setAttribute("data-theme", "soft-night");
		const renderSpy = vi
			.spyOn(diagrams, "renderDiagram")
			.mockResolvedValue('<svg data-theme-mock="soft-night"><rect/></svg>');
		const session = fakeSession();
		vi.spyOn(session, "readTopology").mockResolvedValue(sampleTopology());

		const { container } = render(TopologyViewer, {
			props: { session, open: true },
		});
		expect(await screen.findByText("Wave 1")).toBeTruthy();
		expect(renderSpy).not.toHaveBeenCalled();

		await fireEvent.click(screen.getByRole("tab", { name: "Graph" }));
		await waitFor(() => {
			expect(renderSpy).toHaveBeenCalledWith(
				"d2",
				'"lane-1" -> "lane-2": "needs"',
				"soft-night",
			);
		});

		const stage = await screen.findByRole("application", {
			name: "Subagent graph canvas",
		});
		const canvas = container.querySelector<HTMLElement>(".topo-canvas");
		expect(canvas?.style.transform).toContain("translate3d(0px, 0px, 0)");

		await fireEvent.keyDown(stage, { key: "ArrowLeft" });
		await tick();
		expect(canvas?.style.transform).toContain("translate3d(48px, 0px, 0)");

		await fireEvent.keyDown(stage, { key: "+" });
		await tick();
		expect(screen.getByText("125%")).toBeTruthy();

		await fireEvent.keyDown(stage, { key: "-" });
		await tick();
		expect(screen.getByText("100%")).toBeTruthy();

		await fireEvent.keyDown(stage, { key: "0" });
		await tick();
		expect(canvas?.style.transform).toContain("translate3d(0px, 0px, 0)");

		document.documentElement.setAttribute("data-theme", "day");
		await waitFor(() => {
			expect(renderSpy).toHaveBeenCalledWith(
				"d2",
				'"lane-1" -> "lane-2": "needs"',
				"day",
			);
		});
	});

	test("falls back automatically to Wave-grouped Unicode lane tree below 640px without calling D2", async () => {
		stubViewport(true);
		const renderSpy = vi.spyOn(diagrams, "renderDiagram");
		const session = fakeSession();
		vi.spyOn(session, "readTopology").mockResolvedValue(sampleTopology());

		render(TopologyViewer, { props: { session, open: true } });
		expect(await screen.findByText("Wave 1")).toBeTruthy();

		await fireEvent.click(screen.getByRole("tab", { name: "Graph" }));
		const tree = await screen.findByLabelText("Wave-grouped lane tree");
		expect(tree.textContent).toContain("Wave 1");
		expect(tree.textContent).toContain("└─ Web lane · Working · 12s");
		expect(tree.textContent).toContain("Wave 2");
		expect(tree.textContent).toContain("RPC lane · Waiting · 450 ms");
		expect(
			screen.queryByRole("application", { name: "Subagent graph canvas" }),
		).toBeNull();
		expect(renderSpy).not.toHaveBeenCalled();
	});

	test("uses DESIGN.md tokens only without hardcoded border widths or 4-color node borders", () => {
		const source = readFileSync(
			resolve(import.meta.dirname, "TopologyViewer.svelte"),
			"utf8",
		);
		expect(source).not.toContain("warning-text");
		expect(source).not.toContain("accent-text");
		expect(source).not.toContain("added-text");
		expect(source).not.toContain("transition: all");
		expect(source).not.toMatch(/border[^:]*:\s*\d+px/);
	});
});
