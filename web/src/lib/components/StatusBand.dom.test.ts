import { cleanup, render } from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import StatusBand from "#lib/components/StatusBand.svelte";
import type { CandyStatus } from "#lib/reducer.ts";
import type { ModelOption, StatusInfo, TokenUsage } from "#lib/types.ts";

const status: StatusInfo = {
	model: "gpt-test",
	approval: "auto",
	sandbox: "workspace-write",
	effort: "high",
};

const model: ModelOption = {
	id: "gpt-test",
	label: "GPT",
	description: "A model",
	hidden: false,
	efforts: ["low", "medium", "high"],
	defaultEffort: "medium",
	presets: [],
	inputModalities: ["text", "image"],
};

const usage: TokenUsage = {
	last: {
		totalTokens: 50_000,
		inputTokens: 50_000,
		cachedInputTokens: 0,
		cacheWriteInputTokens: 0,
		outputTokens: 0,
		reasoningOutputTokens: 0,
	},
	total: {
		totalTokens: 50_000,
		inputTokens: 50_000,
		cachedInputTokens: 0,
		cacheWriteInputTokens: 0,
		outputTokens: 0,
		reasoningOutputTokens: 0,
	},
	contextWindow: 200_000,
	estimatedContextTokens: null,
};

function props(
	overrides: Partial<{
		status: StatusInfo;
		models: readonly ModelOption[];
		usage: TokenUsage | null;
		statusHide: readonly string[];
		folder: string;
		queued: number;
		candy: CandyStatus;
	}> = {},
) {
	return {
		status,
		models: [model],
		selectedModel: "gpt-test",
		modelDisabled: false,
		usage,
		statusHide: [],
		folder: "app",
		queued: 0,
		onOpenModel: vi.fn(),
		...overrides,
	};
}

function rowItems(container: HTMLElement): string[][] {
	return [...container.querySelectorAll(".band > dl.row")].map((row) =>
		[...row.querySelectorAll("[data-item]")].map(
			(item) => item.getAttribute("data-item") ?? "",
		),
	);
}

function expectGlyph(text: string | undefined, codePoint: number): void {
	const glyphs = [...(text ?? "")];
	expect(glyphs).toHaveLength(1);
	expect(glyphs[0]?.codePointAt(0)).toBe(codePoint);
}

describe("StatusBand", () => {
	afterEach(() => {
		cleanup();
	});

	test("keeps the model touch target at least 44px wide", () => {
		const touch = vi
			.spyOn(navigator, "maxTouchPoints", "get")
			.mockReturnValue(1);
		try {
			const { container, getByRole } = render(StatusBand, { props: props() });
			container.style.setProperty("--control-height-coarse", "44px");
			const button = getByRole("button", { name: "gpt-test" });
			expect(
				Number.parseFloat(getComputedStyle(button).minWidth),
			).toBeGreaterThanOrEqual(44);
		} finally {
			touch.mockRestore();
		}
	});

	test("puts the items in three rows", () => {
		const { container } = render(StatusBand, {
			props: props({ queued: 1 }),
		});
		expect(rowItems(container)).toEqual([
			["model"],
			["effort", "approval", "sandbox", "folder", "queue"],
			["context", "mark"],
		]);
	});

	test("renders no row without an item", () => {
		const second = ["effort", "approval", "sandbox", "folder", "queue"];
		const markOnly = render(StatusBand, {
			props: props({ statusHide: second, usage: null }),
		});
		expect(rowItems(markOnly.container)).toEqual([["model"], ["mark"]]);
		const modelOnly = render(StatusBand, {
			props: props({ statusHide: [...second, "mark"], usage: null }),
		});
		expect(rowItems(modelOnly.container)).toEqual([["model"]]);
	});

	test("shows effort as a labelled glyph and context as a percent", () => {
		const { container } = render(StatusBand, { props: props() });
		expect(
			container.querySelector('[aria-label="Effort high"]'),
		).not.toBeNull();
		const high =
			container.querySelector('[aria-label="Effort high"]')?.textContent ?? "";
		expect([...high]).toHaveLength(1);
		const low =
			render(StatusBand, {
				props: props({ status: { ...status, effort: "low" } }),
			}).container.querySelector('[aria-label="Effort low"]')?.textContent ??
			"";
		expect([...low]).toHaveLength(1);
		expect(high).not.toBe(low);
		expect(container.querySelector(".percent")?.textContent).toBe("25%");
	});

	test("Status reveals the full selected model when its button is clipped", () => {
		const selectedModel = "local/long-selected-model-name";
		const { container } = render(StatusBand, {
			props: { ...props(), selectedModel },
		});
		expect(
			container.querySelector("details.band-more ul")?.textContent,
		).toContain(selectedModel);
	});

	test("scrolling the expanded status list stops at its edges", () => {
		const { container } = render(StatusBand, {
			props: props(),
		});
		const list = container.querySelector("details.band-more ul");
		expect(
			list && getComputedStyle(list).getPropertyValue("overscroll-behavior"),
		).toBe("contain");
	});

	test("lists every shown segment under Status details", () => {
		const { container } = render(StatusBand, {
			props: props({ queued: 2 }),
		});
		const details = container.querySelector("details.band-more")?.textContent;
		expect(details).toContain("model gpt-test");
		expect(details).toContain("effort high");
		expect(details).toContain("approval auto");
		expect(details).toContain("folder app");
		expect(details).toContain("2 follow-ups queued");
		expect(details).toContain("context 25% used");
	});

	test("shows the none glyph when the sandbox is off", () => {
		const { container } = render(StatusBand, {
			props: props({ status: { ...status, sandbox: "off" } }),
		});
		const sandbox = container.querySelector('[data-item="sandbox"] .glyph');
		expect(sandbox?.getAttribute("aria-label")).toBe("Sandbox off");
		expectGlyph(sandbox?.textContent ?? undefined, 0xf002a);
	});

	test("hides the items named in statusHide, and never model", () => {
		const { container } = render(StatusBand, {
			props: props({ statusHide: ["folder", "model", "effort"] }),
		});
		expect(container.querySelector('[data-item="folder"]')).toBeNull();
		expect(container.querySelector('[data-item="effort"]')).toBeNull();
		expect(container.querySelector('[data-item="model"]')).not.toBeNull();
	});

	test("omits context without a context window", () => {
		const { container } = render(StatusBand, {
			props: props({ usage: { ...usage, contextWindow: null } }),
		});
		expect(container.querySelector('[data-item="context"]')).toBeNull();
	});

	test("does not leave the sole concrete effort blank alongside auto", () => {
		const { container } = render(StatusBand, {
			props: props({
				models: [{ ...model, efforts: ["auto", "medium"] }],
				status: { ...status, effort: "medium" },
			}),
		});
		const glyph = container.querySelector('[aria-label="Effort medium"]');
		expectGlyph(glyph?.textContent ?? undefined, 0xf0873);
	});

	test("omits effort when the model has fewer than two levels", () => {
		const { container } = render(StatusBand, {
			props: props({ models: [{ ...model, efforts: ["high"] }] }),
		});
		expect(container.querySelector('[data-item="effort"]')).toBeNull();
	});

	test("renders >=24px embedded static 3-state candy marks paired with plain status words and zero raw token counts", () => {
		const states: readonly CandyStatus[] = [
			{ state: "intact", label: "Ready" },
			{ state: "hairline-crack", label: "High context · 85%+" },
			{ state: "hairline-crack", label: "Stuck · 3 fails" },
			{ state: "stamped-clean", label: "Verified" },
		];
		for (const candy of states) {
			cleanup();
			const { container } = render(StatusBand, { props: props({ candy }) });
			const img = container.querySelector<HTMLImageElement>(
				'[data-item="mark"] img.mark',
			);
			expect(img).not.toBeNull();
			expect(Number(img?.getAttribute("width"))).toBeGreaterThanOrEqual(24);
			expect(Number(img?.getAttribute("height"))).toBeGreaterThanOrEqual(24);
			expect(img?.getAttribute("data-candy-state")).toBe(candy.state);
			expect(img?.getAttribute("src")).toMatch(/^data:image\/svg\+xml/);
			expect(
				container.querySelector('[data-item="mark"] .candy-word')?.textContent,
			).toBe(candy.label);
			const banner = container.querySelector(".candy-banner");
			expect(banner?.textContent).toBe(candy.label);
			expect(
				banner instanceof Element ? getComputedStyle(banner).display : "",
			).toBe("none");
			expect(container.textContent).not.toContain("50000");
			expect(container.textContent).not.toContain("200000");
		}
	});

	test("keeps the plain candy status word visible when statusHide hides the mark", () => {
		for (const candy of [
			{ state: "hairline-crack", label: "High context · 85%+" },
			{ state: "hairline-crack", label: "Stuck · 4 fails" },
		] satisfies readonly CandyStatus[]) {
			cleanup();
			const { container } = render(StatusBand, {
				props: props({ statusHide: ["mark"], candy }),
			});
			expect(container.querySelector('[data-item="mark"]')).toBeNull();
			const banner = container.querySelector(".candy-banner.visible");
			expect(banner?.textContent).toBe(candy.label);
			expect(banner?.getAttribute("data-candy-state")).toBe(candy.state);
			expect(
				banner instanceof Element ? getComputedStyle(banner).display : "",
			).toBe("block");
		}
	});

	test("renders distinct sandbox glyphs for read-only, workspace-write, and off or fallback", () => {
		const cases: readonly {
			sandbox: string;
			codePoint: number;
			sandboxFallback?: { cause: string; choice: string | null };
			wantLabel?: string;
		}[] = [
			{ sandbox: "read-only", codePoint: 0xf0341 },
			{ sandbox: "workspace-write", codePoint: 0xf03d7 },
			{ sandbox: "off", codePoint: 0xf002a },
			{
				sandbox: "accept",
				codePoint: 0xf002a,
				sandboxFallback: { cause: "no landlock", choice: "accept" },
				wantLabel: "Sandbox accept · fallback: no landlock (accept)",
			},
		];
		for (const tc of cases) {
			cleanup();
			const { container } = render(StatusBand, {
				props: props({
					status: {
						...status,
						sandbox: tc.sandbox,
						sandboxFallback: tc.sandboxFallback ?? null,
					},
				}),
			});
			const glyph = container.querySelector('[data-item="sandbox"] .glyph');
			expectGlyph(glyph?.textContent ?? undefined, tc.codePoint);
			if (tc.wantLabel !== undefined) {
				expect(glyph?.getAttribute("aria-label")).toBe(tc.wantLabel);
			}
		}
	});

	test("reserves the same effort width so auto picks cannot shift adjacent items", async () => {
		const models = [{ ...model, efforts: ["auto", ...model.efforts] }];
		const { container, rerender } = render(StatusBand, {
			props: props({ models }),
		});
		const auto = { ...status, effort: "auto" };
		const widths = [];
		for (const state of [
			{ status, effortPick: null },
			{ status: auto, effortPick: null },
			{ status: auto, effortPick: { effort: "medium", auto: true } },
		]) {
			await rerender(state);
			const item = container.querySelector('[data-item="effort"]');
			if (!(item instanceof HTMLElement)) throw new Error("missing effort");
			widths.push(getComputedStyle(item).width);
		}
		expect(widths[0]).not.toMatch(/^(auto|0px)?$/);
		expect(new Set(widths).size).toBe(1);
	});

	test("auto shows as text before a pick and with the level after", () => {
		const autoModel = { ...model, efforts: ["auto", "low", "medium", "high"] };
		const autoStatus = { ...status, effort: "auto" };
		const before = render(StatusBand, {
			props: props({ status: autoStatus, models: [autoModel] }),
		});
		const item = before.container.querySelector('[data-item="effort"]');
		expect(item?.textContent).toContain("auto");
		expect(item?.textContent).not.toContain("·");
		expect(item?.querySelector(".glyph")).toBeNull();
		cleanup();
		const after = render(StatusBand, {
			props: {
				...props({ status: autoStatus, models: [autoModel] }),
				effortPick: { effort: "high", auto: true },
			},
		});
		const picked = after.container.querySelector('[data-item="effort"]');
		expect(picked?.textContent).toContain("auto · high");
		expectGlyph(picked?.querySelector(".glyph")?.textContent ?? "", 0xf0874);
	});
});
