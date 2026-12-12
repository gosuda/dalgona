import { cleanup, render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import UsagePanel from "#lib/components/panels/UsagePanel.svelte";
import { Session } from "#lib/session.svelte.ts";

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
	session.activeThreadId = "t-1";
	return session;
}

describe("UsagePanel degraded quota rendering", () => {
	afterEach(() => {
		cleanup();
	});

	test("keeps quota bars and paired status words visible on warning and exhausted states", async () => {
		const session = fakeSession();
		vi.spyOn(session, "readUsage").mockResolvedValue({
			reservePct: 72,
			totalCostUsd: "2.40",
			threadCostUsd: "0.40",
			models: [],
			quotas: [
				{
					provider: "anthropic",
					status: "ok",
					usedPct: 45,
					remaining: "55% left",
				},
				{
					provider: "openai",
					status: "warning",
					usedPct: 82,
					remaining: "18% left",
				},
				{
					provider: "gemini",
					status: "exhausted",
					usedPct: 100,
					resetsAt: "14:00 UTC",
				},
				{
					provider: "xai",
					status: "unavailable",
					usedPct: 0,
				},
			],
		});

		const { container } = render(UsagePanel, {
			props: { session, open: true },
		});
		expect(await screen.findByText("anthropic")).toBeTruthy();

		const rows = Array.from(
			container.querySelectorAll<HTMLLIElement>(".quota-row"),
		);
		expect(rows).toHaveLength(4);

		const [okRow, warnRow, exhaustedRow, unavailableRow] = rows;

		expect(okRow?.getAttribute("data-tone")).toBe("ok");
		expect(okRow?.textContent).toContain("45% used");
		expect(okRow?.querySelector(".quota-track")).not.toBeNull();
		expect(okRow?.querySelector<HTMLElement>(".quota-fill")?.style.width).toBe(
			"45%",
		);

		expect(warnRow?.getAttribute("data-tone")).toBe("warn");
		expect(warnRow?.textContent).toContain("Warning");
		expect(warnRow?.textContent).toContain("82% used");
		expect(warnRow?.querySelector(".quota-track")).not.toBeNull();
		expect(
			warnRow?.querySelector<HTMLElement>(".quota-fill")?.style.width,
		).toBe("82%");

		expect(exhaustedRow?.getAttribute("data-tone")).toBe("high");
		expect(exhaustedRow?.textContent).toContain("Exhausted");
		expect(exhaustedRow?.textContent).toContain("100% used");
		expect(exhaustedRow?.querySelector(".quota-track")).not.toBeNull();
		expect(
			exhaustedRow?.querySelector<HTMLElement>(".quota-fill")?.style.width,
		).toBe("100%");

		expect(unavailableRow?.getAttribute("data-tone")).toBe("off");
		expect(unavailableRow?.textContent).toContain("unavailable");
		expect(unavailableRow?.querySelector(".quota-track")).toBeNull();
	});

	test("renders four quota kinds honestly with multi-window bars, relative resets, balance, and zero raw token counts", async () => {
		const session = fakeSession();
		const fiveHoursFromNow = new Date(
			Date.now() + 2 * 3600 * 1000 + 15 * 60 * 1000,
		).toISOString();
		const sevenDaysFromNow = new Date(
			Date.now() + 3 * 24 * 3600 * 1000,
		).toISOString();
		vi.spyOn(session, "readUsage").mockResolvedValue({
			reservePct: 68,
			totalCostUsd: "4.10",
			threadCostUsd: "0.90",
			models: [
				{
					provider: "anthropic",
					model: "claude-sonnet-4-6",
					inputTokens: 999999,
					outputTokens: 888888,
					cachedTokens: 777777,
					costUsd: "0.90",
				},
			],
			quotas: [
				{
					provider: "anthropic",
					kind: "windows",
					status: "ok",
					plan: "Max",
					usedPct: 54,
					windows: [
						{
							id: "5h",
							label: "5h",
							usedPct: 54,
							hasUsedPct: true,
							resetsAt: fiveHoursFromNow,
						},
						{
							id: "7d",
							label: "7d",
							usedPct: 22,
							hasUsedPct: true,
							resetsAt: sevenDaysFromNow,
						},
					],
				},
				{
					provider: "openrouter",
					kind: "balance",
					status: "ok",
					usedPct: 0,
					balance: {
						amount: 14.5,
						currency: "USD",
						formatted: "$14.50",
						hasLimit: false,
					},
				},
				{
					provider: "ollama",
					kind: "localOnly",
					status: "local",
					usedPct: 0,
				},
				{
					provider: "openai",
					kind: "unavailable",
					status: "auth_required",
					usedPct: 0,
				},
			],
		});

		const { container } = render(UsagePanel, {
			props: { session, open: true },
		});
		expect(await screen.findByText("Max")).toBeTruthy();

		const rows = Array.from(
			container.querySelectorAll<HTMLLIElement>(".quota-row"),
		);
		expect(rows).toHaveLength(4);

		const [windowsRow, balanceRow, localRow, unavailRow] = rows;

		expect(windowsRow?.getAttribute("data-kind")).toBe("windows");
		expect(windowsRow?.textContent).toContain("5h");
		expect(windowsRow?.textContent).toContain("54% used");
		expect(windowsRow?.textContent).toContain("7d");
		expect(windowsRow?.textContent).toContain("22% used");
		expect(windowsRow?.textContent).toContain("Resets in");
		expect(windowsRow?.querySelectorAll(".quota-track")).toHaveLength(2);

		expect(balanceRow?.getAttribute("data-kind")).toBe("balance");
		expect(balanceRow?.textContent).toContain("$14.50");
		expect(balanceRow?.textContent).not.toContain("0% used");
		expect(balanceRow?.querySelector(".quota-track")).toBeNull();

		expect(localRow?.getAttribute("data-kind")).toBe("localOnly");
		expect(localRow?.textContent).toContain("Local only");
		expect(localRow?.textContent).not.toContain("0% used");
		expect(localRow?.querySelector(".quota-track")).toBeNull();

		expect(unavailRow?.getAttribute("data-kind")).toBe("unavailable");
		expect(unavailRow?.textContent).toContain("Sign in required");
		expect(unavailRow?.textContent).not.toContain("0% used");
		expect(unavailRow?.querySelector(".quota-track")).toBeNull();

		expect(container.textContent).not.toContain("999999");
		expect(container.textContent).not.toContain("888888");
		expect(container.textContent).not.toContain("777777");
	});
});
