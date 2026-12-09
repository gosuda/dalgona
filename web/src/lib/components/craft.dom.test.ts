import "../../app.css";
import { cleanup, render } from "@testing-library/svelte";
import { createRawSnippet } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import KeyListPanel from "#lib/components/panels/KeyListPanel.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import { appliedRule } from "#lib/css-rule.ts";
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
});
