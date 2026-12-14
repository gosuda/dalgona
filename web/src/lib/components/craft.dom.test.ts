import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, render } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import Mark from "#lib/components/Mark.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";

function idlePort(): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond: (): void => undefined,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
}

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

describe("apple and emil visual craft", () => {
	test("App syncs --vvh and --vv-offset from window.visualViewport resize and scroll events", async () => {
		const listeners = new Map<string, Set<EventListener>>();
		const stubViewport = {
			height: 480,
			offsetTop: 0,
			addEventListener: (type: string, fn: EventListener) => {
				const set = listeners.get(type) ?? new Set<EventListener>();
				set.add(fn);
				listeners.set(type, set);
			},
			removeEventListener: (type: string, fn: EventListener) => {
				listeners.get(type)?.delete(fn);
			},
		};
		const originalInnerHeight = window.innerHeight;
		const originalVisualViewport = window.visualViewport;
		Object.defineProperty(window, "innerHeight", {
			configurable: true,
			value: 812,
		});
		Object.defineProperty(window, "visualViewport", {
			configurable: true,
			value: stubViewport,
		});
		try {
			const session = new Session(() => idlePort());
			const { container } = render(App, { props: { session } });
			await tick();
			const shell = container.querySelector<HTMLElement>(".shell");
			expect(shell?.style.getPropertyValue("--vvh")).toBe("480px");
			expect(shell?.style.getPropertyValue("--vv-offset")).toBe("332px");

			stubViewport.height = 812;
			for (const fn of listeners.get("resize") ?? []) {
				fn(new Event("resize"));
			}
			await tick();
			expect(shell?.style.getPropertyValue("--vvh")).toBe("812px");
			expect(shell?.style.getPropertyValue("--vv-offset")).toBe("0px");
		} finally {
			Object.defineProperty(window, "innerHeight", {
				configurable: true,
				value: originalInnerHeight,
			});
			Object.defineProperty(window, "visualViewport", {
				configurable: true,
				value: originalVisualViewport,
			});
		}
	});

	test("Mark clamps sizes below 24px, preserves >=24px sizes, and renders distinct embedded SVGs per state", () => {
		for (const small of [0, 16, 23]) {
			cleanup();
			const { container } = render(Mark, {
				props: { size: small, state: "hairline-crack" },
			});
			const img = container.querySelector("img");
			expect(Number(img?.getAttribute("width")), String(small)).toBe(24);
			expect(Number(img?.getAttribute("height")), String(small)).toBe(24);
		}
		for (const large of [24, 48]) {
			cleanup();
			const { container } = render(Mark, {
				props: { size: large, state: "intact" },
			});
			const img = container.querySelector("img");
			expect(Number(img?.getAttribute("width")), String(large)).toBe(large);
			expect(Number(img?.getAttribute("height")), String(large)).toBe(large);
		}
		const states = ["intact", "hairline-crack", "stamped-clean"] as const;
		const sources = new Set<string>();
		const alts = new Set<string>();
		for (const state of states) {
			cleanup();
			const { container } = render(Mark, { props: { state } });
			const img = container.querySelector("img");
			const src = img?.getAttribute("src") ?? "";
			const alt = img?.getAttribute("alt") ?? "";
			expect(img?.getAttribute("data-candy-state"), state).toBe(state);
			expect(["", "transparent", "rgba(0, 0, 0, 0)"], state).toContain(
				img && getComputedStyle(img).backgroundColor,
			);
			expect(src, state).toMatch(/^data:image\/svg\+xml/);
			expect(alt.length, state).toBeGreaterThan(0);
			sources.add(src);
			alts.add(alt);
		}
		expect(sources.size).toBe(3);
		expect(alts.size).toBe(3);
	});

	test("target-size.js enforces coarse 44x44 and fine 24x24 / 36px control minimums, delegates radio/checkbox measurement to labels, and skips unfocused skip-links", () => {
		const checkSource = readFileSync(
			resolve(import.meta.dirname, "../../../checks/target-size.js"),
			"utf8",
		);
		const runTargetCheck = new Function(`return ${checkSource}`) as () => {
			ok: boolean;
			failures: string[];
		};
		const root = document.documentElement;
		root.style.setProperty("--control-height", "36px");
		root.style.setProperty("--control-height-coarse", "44px");
		root.style.setProperty("--target-min", "24px");
		const originalMatchMedia = window.matchMedia;
		let coarse = true;
		window.matchMedia = vi.fn((query: string) => ({
			matches: query === "(pointer: coarse)" ? coarse : false,
			media: query,
			onchange: null,
			addEventListener: vi.fn(),
			removeEventListener: vi.fn(),
			addListener: vi.fn(),
			removeListener: vi.fn(),
			dispatchEvent: vi.fn(),
		})) as unknown as typeof window.matchMedia;

		const host = document.createElement("div");
		host.innerHTML =
			'<a id="t-skip" class="skip-link" href="#main">Skip</a>' +
			'<button id="t-btn">Go</button>' +
			'<select id="t-sel"><option>A</option></select>' +
			'<details><summary id="t-sum">More</summary></details>' +
			'<div id="t-opt" role="option">Item</div>' +
			'<label id="t-lbl-rad"><input id="t-rad" type="radio" name="g" /> Choice</label>' +
			'<label id="t-lbl-chk"><input id="t-chk" type="checkbox" /> Flag</label>';
		document.body.append(host);

		const box = (w: number, h: number): DOMRect =>
			({
				width: w,
				height: h,
				top: 0,
				left: 0,
				right: w,
				bottom: h,
				x: 0,
				y: 0,
				toJSON: () => ({}),
			}) as DOMRect;
		const setBox = (id: string, w: number, h: number): void => {
			const el = document.getElementById(id);
			if (el === null) throw new Error(`missing ${id}`);
			Object.defineProperty(el, "getBoundingClientRect", {
				configurable: true,
				value: () => box(w, h),
			});
		};

		try {
			coarse = true;
			setBox("t-skip", 10, 10);
			setBox("t-btn", 44, 44);
			setBox("t-sel", 80, 44);
			setBox("t-sum", 120, 44);
			setBox("t-opt", 200, 44);
			setBox("t-rad", 16, 16);
			setBox("t-lbl-rad", 160, 44);
			setBox("t-chk", 16, 16);
			setBox("t-lbl-chk", 160, 44);
			expect(runTargetCheck()).toEqual({ ok: true, failures: [] });

			setBox("t-btn", 38, 44);
			setBox("t-sum", 120, 32);
			setBox("t-opt", 200, 36);
			setBox("t-lbl-rad", 160, 34);
			setBox("t-lbl-chk", 160, 34);
			const coarseFailed = runTargetCheck();
			expect(coarseFailed.ok).toBe(false);
			expect(coarseFailed.failures).toHaveLength(5);
			expect(coarseFailed.failures.some((msg) => msg.includes("button"))).toBe(
				true,
			);
			expect(coarseFailed.failures.some((msg) => msg.includes("summary"))).toBe(
				true,
			);
			expect(coarseFailed.failures.some((msg) => msg.includes("div"))).toBe(
				true,
			);
			expect(
				coarseFailed.failures.filter((msg) => msg.includes("input")),
			).toHaveLength(2);

			coarse = false;
			setBox("t-btn", 40, 36);
			setBox("t-sel", 60, 36);
			setBox("t-sum", 80, 24);
			setBox("t-opt", 80, 24);
			setBox("t-lbl-rad", 80, 24);
			setBox("t-lbl-chk", 80, 24);
			expect(runTargetCheck()).toEqual({ ok: true, failures: [] });

			setBox("t-btn", 40, 30);
			setBox("t-sel", 60, 30);
			setBox("t-sum", 80, 20);
			const fineFailed = runTargetCheck();
			expect(fineFailed.ok).toBe(false);
			expect(fineFailed.failures).toHaveLength(3);
			expect(fineFailed.failures.some((msg) => msg.includes("button"))).toBe(
				true,
			);
			expect(fineFailed.failures.some((msg) => msg.includes("select"))).toBe(
				true,
			);
			expect(fineFailed.failures.some((msg) => msg.includes("summary"))).toBe(
				true,
			);

			setBox("t-btn", 40, 36);
			setBox("t-sel", 60, 36);
			setBox("t-sum", 80, 24);
			const skip = document.getElementById("t-skip");
			skip?.focus();
			const focusedSkip = runTargetCheck();
			expect(focusedSkip.ok).toBe(false);
			expect(focusedSkip.failures).toHaveLength(1);
			expect(focusedSkip.failures[0]).toContain("a ");
		} finally {
			window.matchMedia = originalMatchMedia;
			host.remove();
			root.style.removeProperty("--control-height");
			root.style.removeProperty("--control-height-coarse");
			root.style.removeProperty("--target-min");
		}
	});

	test("scoped controls preserve 44px coarse pointer minimum height", () => {
		const files = [
			"ThreadList.svelte",
			"Transcript.svelte",
			"ChangedFilesDrawer.svelte",
			"panels/ResumePanel.svelte",
		];
		for (const rel of files) {
			const source = readFileSync(resolve(import.meta.dirname, rel), "utf8");
			expect(source, rel).toContain("@media (pointer: coarse)");
			expect(source, rel).toContain(
				"min-height: var(--control-height-coarse);",
			);
		}
	});
});
