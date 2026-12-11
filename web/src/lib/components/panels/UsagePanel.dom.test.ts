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
});
