import "../../app.css";
import { readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { cleanup, render } from "@testing-library/svelte";
import { createRawSnippet } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import KeyListPanel from "#lib/components/panels/KeyListPanel.svelte";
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
});
