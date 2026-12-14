import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import SubagentDock from "#lib/components/SubagentDock.svelte";
import {
	buildSubagentDockSnapshot,
	formatDockCapsule,
	groupTopologyWaves,
	renderUnicodeWaveTree,
	resolveParentThread,
} from "#lib/subagent-dock.ts";
import type { ThreadSummary, TopologyReadResult } from "#lib/types.ts";

function makeThread(
	id: string,
	title: string,
	status: ThreadSummary["status"] = "active",
): ThreadSummary {
	return {
		id,
		title,
		preview: title,
		status,
		updatedAt: 1,
		model: null,
		cwd: "/repo",
	};
}

describe("SubagentDock fixed-slot capsule", () => {
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	test("renders the Agents capsule as a non-destructive quiet button", () => {
		render(SubagentDock, {
			props: {
				childIds: [],
				threads: [],
				waitingThreadIds: new Set<string>(),
				onOpenTopology: vi.fn(),
			},
		});
		const button = screen.getByRole("button", {
			name: /Agents.*0 waiting.*0 working/,
		});
		expect(button.matches("button.quiet:not(.danger)")).toBe(true);
	});

	test("keeps one fixed-slot Agents · N waiting · M working capsule across 0, 1, and 5 agents with bold failed-text and zero 4-color dots", async () => {
		vi.useFakeTimers();
		const onOpenTopology = vi.fn();
		const threads: ThreadSummary[] = [
			makeThread("c1", "Worker 1", "active"),
			makeThread("c2", "Worker 2", "active"),
			makeThread("c3", "Worker 3", "systemError"),
			makeThread("c4", "Worker 4", "idle"),
			makeThread("c5", "Worker 5", "active"),
		];
		const { container, rerender } = render(SubagentDock, {
			props: {
				childIds: [],
				threads,
				waitingThreadIds: new Set<string>(),
				onOpenTopology,
			},
		});
		await tick();

		const section = container.querySelector<HTMLElement>(".subagent-dock");
		expect(section).not.toBeNull();
		expect(section?.getAttribute("data-empty")).toBe("true");
		expect(container.querySelector(".dock-mark")).toBeNull();
		expect(container.querySelector(".dock-pill")).toBeNull();
		expect(screen.getByText("0 waiting")).toBeTruthy();
		expect(screen.getByText("0 working")).toBeTruthy();
		expect(vi.getTimerCount()).toBe(0);

		await rerender({
			childIds: ["c1"],
			threads,
			waitingThreadIds: new Set<string>(),
			onOpenTopology,
		});
		await vi.advanceTimersByTimeAsync(200);
		await tick();
		expect(section?.getAttribute("data-empty")).toBeNull();
		expect(screen.getByText("0 waiting")).toBeTruthy();
		expect(screen.getByText("1 working")).toBeTruthy();
		expect(container.querySelector(".dock-failed")).toBeNull();

		await rerender({
			childIds: ["c1", "c2", "c3", "c4", "c5"],
			threads,
			waitingThreadIds: new Set<string>(["c1", "c2"]),
			onOpenTopology,
		});
		await tick();
		expect(screen.getByText("2 waiting")).toBeTruthy();
		expect(screen.getByText("1 working")).toBeTruthy();
		const failed = container.querySelector(".dock-failed");
		expect(failed?.textContent).toBe("1 failed");
		expect(container.querySelector(".dock-mark")).toBeNull();
		expect(container.querySelector(".dock-pill")).toBeNull();
		expect(vi.getTimerCount()).toBe(0);

		const capsule = screen.getByRole("button", {
			name: /Agents.*2 waiting.*1 working.*1 failed/,
		});
		await fireEvent.click(capsule);
		expect(onOpenTopology).toHaveBeenCalledTimes(1);
	});

	test("excludes root node from topology counts and formats fixed-slot capsule text", () => {
		const topology: TopologyReadResult = {
			recipe: "teamwork",
			activeCount: 1,
			doneCount: 1,
			failedCount: 0,
			d2Source: "",
			nodes: [
				{ id: "root-1", label: "Root", role: "root", state: "running" },
				{ id: "w1", label: "Builder", role: "worker", state: "running" },
				{ id: "w2", label: "Tester", role: "worker", state: "done" },
			],
			edges: [{ from: "root-1", to: "w1", kind: "spawn" }],
		};
		const snap = buildSubagentDockSnapshot([], [], new Set(), topology);
		expect(snap.working).toBe(1);
		expect(snap.done).toBe(1);
		expect(snap.entries.map((entry) => entry.id)).toEqual(["w1", "w2"]);
		expect(formatDockCapsule(snap)).toBe("Agents · 0 waiting · 1 working");
	});

	test("enforces DESIGN.md token sizing (>=36px fine, >=44x44px coarse), zero 4-color dots, and zero animations", () => {
		const source = readFileSync(
			resolve(import.meta.dirname, "SubagentDock.svelte"),
			"utf8",
		);
		expect(source).toContain("height: var(--control-height);");
		expect(source).toContain("min-height: var(--control-height);");
		expect(source).toContain("@media (pointer: coarse)");
		expect(source).toContain("min-height: var(--control-height-coarse);");
		expect(source).toContain("min-width: var(--control-height-coarse);");
		expect(source).toContain("color: var(--failed-text);");
		expect(source).toContain("font-weight: var(--weight-strong);");
		expect(source).not.toContain("warning-text");
		expect(source).not.toContain("accent-text");
		expect(source).not.toContain("added-text");
		expect(source).not.toContain("transition: all");
		expect(source).not.toContain("@keyframes");
		expect(source).not.toMatch(/border[^:]*:\s*\d+px/);
	});

	test("resolves parent threads and groups waves with cycle safety and Unicode tree formatting", () => {
		const parent = resolveParentThread("child-1", { "parent-1": ["child-1"] }, [
			makeThread("parent-1", "Main thread"),
		]);
		expect(parent).toEqual({ id: "parent-1", title: "Main thread" });
		expect(
			resolveParentThread("parent-1", { "parent-1": ["child-1"] }, []),
		).toBeNull();

		const waves = groupTopologyWaves(
			[
				{ id: "root", label: "Root", role: "root", state: "running" },
				{
					id: "a",
					label: "Schema",
					role: "author",
					model: "gpt-5",
					state: "done",
					durationMs: 450,
				},
				{
					id: "b",
					label: "Client",
					role: "author",
					state: "working",
					needs: ["a"],
					durationMs: 125_000,
				},
				{
					id: "c",
					label: "Verifier",
					role: "reviewer",
					state: "failed",
					needs: ["b"],
					durationMs: 3_900_000,
				},
			],
			[
				{ from: "root", to: "a", kind: "spawn" },
				{ from: "a", to: "b", kind: "needs" },
				{ from: "b", to: "c", kind: "needs" },
			],
		);
		expect(waves.map((group) => group.wave)).toEqual([1, 2, 3]);
		expect(waves[0]?.nodes[0]?.formattedDuration).toBe("450 ms");
		expect(waves[1]?.nodes[0]?.formattedDuration).toBe("2m 05s");
		expect(waves[2]?.nodes[0]?.formattedDuration).toBe("1h 05m");
		expect(waves[2]?.nodes[0]?.canonical).toMatchObject({
			word: "Failed",
			tone: "failed",
		});

		const tree = renderUnicodeWaveTree(waves);
		expect(tree).toContain(
			"Wave 1\n└─ Schema · Done · 450 ms (author · gpt-5)",
		);
		expect(tree).toContain(
			"Wave 2\n└─ Client · Working · 2m 05s (author) <- a",
		);
		expect(tree).toContain(
			"Wave 3\n└─ Verifier · Failed · 1h 05m (reviewer) <- b",
		);
	});
});
