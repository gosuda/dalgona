import "../../app.css";
import { readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { cleanup, render } from "@testing-library/svelte";
import { createRawSnippet, tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import CommandPalette from "#lib/components/CommandPalette.svelte";
import CompletionList from "#lib/components/CompletionList.svelte";
import Mark from "#lib/components/Mark.svelte";
import KeyListPanel from "#lib/components/panels/KeyListPanel.svelte";
import ModelPanel from "#lib/components/panels/ModelPanel.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import { appliedRule } from "#lib/css-rule.ts";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import { palette } from "#lib/theme/palette.ts";
import { scale } from "#lib/theme/scale.ts";

function idlePort(): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond: (): void => undefined,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
}

function normalizedRule(selector: string): CSSStyleRule {
	const clean = (value: string): string =>
		value
			.replace(/\.svelte-\w+/g, "")
			.replace(/\s+/g, " ")
			.trim();
	const want = clean(selector);
	const walk = (list: CSSRuleList): CSSStyleRule | undefined => {
		for (const rule of Array.from(list)) {
			if (rule instanceof CSSStyleRule && clean(rule.selectorText) === want) {
				return rule;
			}
			if ("cssRules" in rule) {
				const nested = walk((rule as CSSGroupingRule).cssRules);
				if (nested) return nested;
			}
		}
		return undefined;
	};
	for (const sheet of Array.from(document.styleSheets)) {
		const found = walk(sheet.cssRules);
		if (found) return found;
	}
	throw new Error(`no applied rule for ${selector}`);
}

function mediaRuleText(condition: string): string {
	const found: string[] = [];
	const walk = (list: CSSRuleList): void => {
		for (const rule of Array.from(list)) {
			if (
				rule instanceof CSSMediaRule &&
				rule.conditionText.includes(condition)
			) {
				found.push(rule.cssText);
			}
			if ("cssRules" in rule) {
				walk((rule as CSSGroupingRule).cssRules);
			}
		}
	};
	for (const sheet of Array.from(document.styleSheets)) {
		walk(sheet.cssRules);
	}
	return found.join("\n");
}

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

describe("apple and emil visual craft", () => {
	test("applies optical tracking, CJK weight guard, stable wrap, and tabular figures", () => {
		const htmlRule = appliedRule("html");
		expect(htmlRule.style.getPropertyValue("font-optical-sizing")).toBe("auto");
		expect(htmlRule.style.getPropertyValue("font-synthesis-weight")).toBe(
			"none",
		);

		const bodyRule = appliedRule("body");
		expect(bodyRule.style.getPropertyValue("letter-spacing")).toBe(
			"var(--tracking-body)",
		);

		const headingRule = normalizedRule("h1, h2, h3");
		expect(headingRule.style.getPropertyValue("letter-spacing")).toBe(
			"var(--tracking-title)",
		);
		expect(headingRule.style.getPropertyValue("text-wrap-style")).toBe(
			"stable",
		);

		const proseRule = appliedRule(".prose");
		expect(proseRule.style.getPropertyValue("text-wrap-style")).toBe("stable");

		const tabularRule = normalizedRule(
			"time, dd, .count, .counts, .percent, .elapsed, .item-status",
		);
		expect(tabularRule.style.getPropertyValue("font-variant-numeric")).toBe(
			"tabular-nums",
		);
	});

	test("uses frosted translucent chrome with reduced-transparency solid fallback", () => {
		const session = new Session(() => idlePort());
		const { container } = render(App, { props: { session } });
		const header = container.querySelector(".thread-head");
		expect(header?.classList.contains("frosted-chrome")).toBe(true);
		const chromeRule = normalizedRule(".frosted-chrome");
		expect(chromeRule.style.getPropertyValue("backdrop-filter")).toBe(
			"blur(var(--chrome-blur))",
		);
		const reducedTransparency = mediaRuleText(
			"prefers-reduced-transparency: reduce",
		);
		expect(reducedTransparency).toContain("backdrop-filter: none");
		expect(reducedTransparency).toContain("var(--surface)");

		const appCssSource = readFileSync(
			resolve(import.meta.dirname, "../../app.css"),
			"utf8",
		);
		const appSvelteSource = readFileSync(
			resolve(import.meta.dirname, "App.svelte"),
			"utf8",
		);
		for (const [name, source] of [
			["app.css", appCssSource],
			["App.svelte", appSvelteSource],
		] as const) {
			expect(
				source,
				`${name}: -webkit-backdrop-filter must precede backdrop-filter so LightningCSS retains standard backdrop-filter`,
			).not.toMatch(
				/\bbackdrop-filter\s*:[^;]+;\s*-webkit-backdrop-filter\s*:/,
			);
		}
	});

	test("keeps desktop workspace flex-basis at zero, restores auto on mobile, and avoids desktop inline-size containment on StatusBand", () => {
		const session = new Session(() => idlePort());
		render(App, { props: { session } });

		const appSvelteSource = readFileSync(
			resolve(import.meta.dirname, "App.svelte"),
			"utf8",
		);
		expect(appSvelteSource).toMatch(/\.workspace-body\s*\{[^}]*flex:\s*1 1 0;/);
		expect(appSvelteSource).toMatch(/\.thread-head\s*\{[^}]*flex:\s*none;/);
		expect(appSvelteSource).toMatch(
			/@media \(max-width: 52rem\)\s*\{[\s\S]*\.workspace-body\s*\{[^}]*flex:\s*1 1 auto;/,
		);

		const statusBandRule = normalizedRule(".status-band");
		expect(statusBandRule.style.getPropertyValue("container-type")).not.toBe(
			"inline-size",
		);
	});

	test("materializes modal panels with motion-enter and ease-out-curve while keeping keyboard panels instant", () => {
		render(Panel, {
			props: {
				title: "Details",
				open: true,
				onClose: vi.fn(),
				children: createRawSnippet(() => ({ render: () => "<p>Body</p>" })),
			},
		});
		const modal = document.querySelector<HTMLDialogElement>("dialog.panel");
		expect(modal?.classList.contains("instant")).toBe(false);
		const enterRule = normalizedRule("dialog.panel[open]:not(.instant)");
		expect(enterRule.style.getPropertyValue("transition-duration")).toBe(
			"var(--motion-enter)",
		);
		expect(enterRule.style.getPropertyValue("transition-timing-function")).toBe(
			"var(--ease-out-curve)",
		);
		const backdropRule = normalizedRule("dialog.panel::backdrop");
		expect(backdropRule.style.getPropertyValue("opacity")).toBe(
			"var(--scrim-opacity)",
		);

		cleanup();
		render(KeyListPanel, { props: { open: true, onClose: vi.fn() } });
		const keyDialog = document.querySelector<HTMLDialogElement>("dialog.panel");
		expect(keyDialog?.classList.contains("instant")).toBe(true);
	});

	test("every var(--*) referenced in CSS resolves to a defined token", () => {
		const srcRoot = resolve(import.meta.dirname, "../..");
		const toToken = (name: string): string =>
			`--${name.replace(/([A-Z0-9])/g, "-$1").toLowerCase()}`;
		const defined = new Set<string>([
			...Object.keys(scale).map(toToken),
			...Object.keys(palette.night).map(toToken),
			"--point",
			"--on-point",
			"--focus",
			"--hue-0",
			"--hue-1",
			"--hue-2",
			"--hue-3",
		]);
		const files: string[] = [];
		const walk = (dir: string): void => {
			for (const entry of readdirSync(dir, { withFileTypes: true })) {
				const full = join(dir, entry.name);
				if (entry.isDirectory()) walk(full);
				else if (
					entry.name.endsWith(".css") ||
					entry.name.endsWith(".svelte")
				) {
					files.push(full);
				}
			}
		};
		walk(srcRoot);
		const contents = files.map((file) => ({
			file,
			text: readFileSync(file, "utf8"),
		}));
		for (const { text } of contents) {
			for (const match of text.matchAll(/(--[a-z0-9-]+)\s*:/g)) {
				if (match[1]) defined.add(match[1]);
			}
			for (const match of text.matchAll(/style:(--[a-z0-9-]+)/g)) {
				if (match[1]) defined.add(match[1]);
			}
		}
		const missing: string[] = [];
		for (const { file, text } of contents) {
			for (const match of text.matchAll(/var\((--[a-z0-9-]+)/g)) {
				const token = match[1];
				if (token && !defined.has(token)) {
					missing.push(`${file}: ${token}`);
				}
			}
		}
		expect(missing).toEqual([]);
	});

	test("app.html viewport meta includes interactive-widget=resizes-content and viewport-fit=cover without disabling zoom", () => {
		const appHtml = readFileSync(
			resolve(import.meta.dirname, "../../app.html"),
			"utf8",
		);
		expect(appHtml).toContain("viewport-fit=cover");
		expect(appHtml).toContain("interactive-widget=resizes-content");
		expect(appHtml).not.toContain("user-scalable=no");
		expect(appHtml).not.toContain("maximum-scale=1");
	});

	test("uses zero transition: all declarations across web/src", () => {
		const srcRoot = resolve(import.meta.dirname, "../..");
		const offenders: string[] = [];
		const walk = (dir: string): void => {
			for (const entry of readdirSync(dir, { withFileTypes: true })) {
				const full = join(dir, entry.name);
				if (entry.isDirectory()) walk(full);
				else if (
					entry.name.endsWith(".css") ||
					entry.name.endsWith(".svelte")
				) {
					const text = readFileSync(full, "utf8");
					if (/\btransition\s*:\s*all\b/i.test(text)) {
						offenders.push(full);
					}
				}
			}
		};
		walk(srcRoot);
		expect(offenders).toEqual([]);
	});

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

	test("static 3-state candy SVG assets match across assets/candy and web/src/lib/assets/candy with brand colors only and >=24px slots", () => {
		const repoRoot = resolve(import.meta.dirname, "../../../..");
		const allowedColors = new Set(["#DA702C", "#9D4310", "#FFFCF0"]);
		const states = ["intact", "hairline-crack", "stamped-clean"] as const;
		const payloads = new Set<string>();
		for (const state of states) {
			const rootSvg = readFileSync(
				join(repoRoot, "assets/candy", `${state}.svg`),
				"utf8",
			);
			const webSvg = readFileSync(
				join(repoRoot, "web/src/lib/assets/candy", `${state}.svg`),
				"utf8",
			);
			expect(webSvg).toBe(rootSvg);
			payloads.add(rootSvg);
			expect(rootSvg).toContain('viewBox="0 0 120 120"');
			expect(rootSvg.toLowerCase()).not.toContain("<animate");
			expect(rootSvg.toLowerCase()).not.toContain("<style");
			expect(rootSvg.toLowerCase()).not.toContain("<script");
			expect(rootSvg.toLowerCase()).not.toContain("gradient");
			const colors = rootSvg.match(/#[0-9a-fA-F]{6}\b/g) ?? [];
			expect(colors.length).toBeGreaterThan(0);
			for (const hex of colors) {
				expect(allowedColors.has(hex.toUpperCase()), `${state}: ${hex}`).toBe(
					true,
				);
			}
		}
		expect(payloads.size).toBe(3);

		const { container } = render(Mark, {
			props: { size: 16, state: "hairline-crack" },
		});
		const img = container.querySelector("img");
		expect(Number(img?.getAttribute("width"))).toBe(24);
		expect(Number(img?.getAttribute("height"))).toBe(24);
		expect(img?.getAttribute("data-candy-state")).toBe("hairline-crack");
	});

	test("target-size.js and component CSS enforce >=44x44px coarse pointer touch targets", () => {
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
		window.matchMedia = vi.fn((query: string) => ({
			matches: query === "(pointer: coarse)",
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
			'<button id="t-btn">Go</button>' +
			'<details><summary id="t-sum">More</summary></details>' +
			'<div id="t-opt" role="option">Item</div>' +
			'<label id="t-lbl"><input id="t-rad" type="radio" name="g" /> Choice</label>';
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
			setBox("t-btn", 44, 44);
			setBox("t-sum", 120, 44);
			setBox("t-opt", 200, 44);
			setBox("t-rad", 16, 16);
			setBox("t-lbl", 160, 44);
			expect(runTargetCheck()).toEqual({ ok: true, failures: [] });

			setBox("t-btn", 38, 44);
			setBox("t-sum", 120, 32);
			setBox("t-opt", 200, 36);
			setBox("t-lbl", 160, 34);
			const failed = runTargetCheck();
			expect(failed.ok).toBe(false);
			expect(failed.failures.length).toBe(4);
			expect(failed.failures.some((msg) => msg.includes("button"))).toBe(true);
			expect(failed.failures.some((msg) => msg.includes("summary"))).toBe(true);
			expect(failed.failures.some((msg) => msg.includes("div"))).toBe(true);
			expect(failed.failures.some((msg) => msg.includes("input"))).toBe(true);

			render(CompletionList, {
				props: {
					id: "cmp",
					label: "Files",
					items: [{ id: "1", primary: "a.ts", secondary: "src" }],
					active: 0,
				},
			});
			render(CommandPalette, {
				props: {
					open: false,
					connected: true,
					activeThreadId: null,
					running: false,
					threads: [],
					waitingThreadIds: new Set<string>(),
					completedThreadIds: new Set<string>(),
					onClose: vi.fn(),
					onAction: vi.fn(),
					onSelectThread: vi.fn(),
				},
			});
			render(ModelPanel, {
				props: {
					session: new Session(() => idlePort()),
					open: false,
					onClose: vi.fn(),
				},
			});
			const coarseMedia = mediaRuleText("pointer: coarse");
			expect(coarseMedia).toContain("var(--control-height-coarse)");
			expect(coarseMedia).toContain("min-width");
			expect(coarseMedia).toContain("summary");
			expect(coarseMedia).toContain('[role="option"]');
			expect(coarseMedia).toContain(".palette-option");
		} finally {
			window.matchMedia = originalMatchMedia;
			host.remove();
			root.style.removeProperty("--control-height");
			root.style.removeProperty("--control-height-coarse");
			root.style.removeProperty("--target-min");
		}
	});

	test("enforces Apple press-scale token, trigger-anchored dialog origins, three-signal accessibility, and DESIGN.md hard bans", () => {
		const appCss = readFileSync(
			resolve(import.meta.dirname, "../../app.css"),
			"utf8",
		);
		expect(appCss).toContain("scale: var(--press-scale);");
		expect(appCss).not.toMatch(/scale:\s*0\.97/);
		expect(appCss).toContain(
			'button:not(.thread, .thread-choice, [role="option"])',
		);
		expect(appCss).toContain("transform-origin: var(--dialog-origin, center);");
		expect(appCss).toContain("prefers-reduced-motion: reduce");
		expect(appCss).toContain("prefers-reduced-transparency: reduce");
		expect(appCss).toContain("prefers-contrast: more");
		expect(appCss).toContain("forced-colors: active");

		const srcRoot = resolve(import.meta.dirname, "../..");
		const offenders: string[] = [];
		const walk = (dir: string): void => {
			for (const entry of readdirSync(dir, { withFileTypes: true })) {
				const full = join(dir, entry.name);
				if (entry.isDirectory()) walk(full);
				else if (
					entry.name.endsWith(".css") ||
					entry.name.endsWith(".svelte")
				) {
					const text = readFileSync(full, "utf8");
					if (/\bsystem-ui\b/i.test(text)) offenders.push(`${full}: system-ui`);
					if (/\brgba\s*\(/i.test(text)) offenders.push(`${full}: rgba()`);
					if (/\b(?:linear|radial|conic)-gradient\s*\(/i.test(text)) {
						offenders.push(`${full}: gradient`);
					}
				}
			}
		};
		walk(srcRoot);
		expect(offenders).toEqual([]);
	});
});
