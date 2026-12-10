import { cleanup, render } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import StateTag from "#lib/components/StateTag.svelte";
import type { StateKey } from "#lib/labels.ts";

class MotionPreference extends EventTarget {
	readonly media = "(prefers-reduced-motion: reduce)";
	matches: boolean;

	constructor(reduced: boolean) {
		super();
		this.matches = reduced;
	}

	prefer(reduced: boolean): void {
		this.matches = reduced;
		this.dispatchEvent(new Event("change"));
	}
}

function stubMotion(reduced: boolean): MotionPreference {
	const preference = new MotionPreference(reduced);
	vi.stubGlobal("matchMedia", () => preference);
	return preference;
}

function elapsed(container: HTMLElement): string {
	return container.querySelector(".elapsed")?.textContent ?? "";
}

describe("StateTag", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		stubMotion(false);
	});

	afterEach(() => {
		cleanup();
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("only the point is filled, and Failed is bold text", () => {
		const { container, unmount } = render(StateTag, {
			props: { state: "inProgress", startedAtMs: Date.now(), point: true },
		});
		expect(container.querySelector(".tag.point")).not.toBeNull();
		unmount();

		const plain = render(StateTag, {
			props: { state: "inProgress", startedAtMs: Date.now(), point: false },
		});
		expect(plain.container.querySelector(".point")).toBeNull();
		plain.unmount();

		const failed = render(StateTag, { props: { state: "failed" } });
		const word = failed.container.querySelector(".failed");
		expect(word?.textContent).toBe("Failed");
		expect(word?.classList.contains("point")).toBe(false);
	});

	test("the counter does not tick under reduced motion", async () => {
		stubMotion(true);
		const { container } = render(StateTag, {
			props: { state: "inProgress", startedAtMs: Date.now(), point: false },
		});
		await tick();
		vi.advanceTimersByTime(3000);
		await tick();
		expect(elapsed(container)).toBe("0 ms");
	});

	test("the counter follows a motion preference that changes after it mounts", async () => {
		const motion = stubMotion(false);
		const { container } = render(StateTag, {
			props: {
				state: "inProgress",
				startedAtMs: Date.now() - 500,
				point: false,
			},
		});
		await tick();
		expect(elapsed(container)).toBe("500 ms");
		vi.advanceTimersByTime(2900);
		await tick();
		expect(elapsed(container)).toBe("2s");

		motion.prefer(true);
		await tick();
		expect(elapsed(container)).toBe("2s");
		vi.advanceTimersByTime(2000);
		await tick();
		expect(elapsed(container)).toBe("2s");

		motion.prefer(false);
		await tick();
		expect(elapsed(container)).toBe("5s");
		vi.advanceTimersByTime(2000);
		await tick();
		expect(elapsed(container)).toBe("7s");
	});

	test("a new item refreshes the held counter after the preference turns to reduce", async () => {
		const motion = stubMotion(false);
		const view = render(StateTag, {
			props: {
				state: "inProgress",
				startedAtMs: Date.now(),
				tick: 0,
				point: false,
			},
		});
		await tick();
		motion.prefer(true);
		await tick();
		vi.advanceTimersByTime(3000);
		await tick();
		expect(elapsed(view.container)).toBe("0 ms");

		await view.rerender({ tick: 1 });
		await tick();
		expect(elapsed(view.container)).toBe("3s");
	});

	test("counts the rate-limit wait down locally and holds zero until the server clears it", async () => {
		const view = render(StateTag, {
			props: {
				state: "inProgress",
				startedAtMs: Date.now(),
				point: false,
				retryRemainingMs: 125000,
			},
		});
		await tick();
		expect(elapsed(view.container)).toBe(
			"rate limited · retrying in 2m 05s · esc stops",
		);
		vi.advanceTimersByTime(3000);
		await tick();
		expect(elapsed(view.container)).toBe(
			"rate limited · retrying in 2m 02s · esc stops",
		);
		vi.advanceTimersByTime(125000);
		await tick();
		expect(elapsed(view.container)).toBe(
			"rate limited · retrying in 0m 00s · esc stops",
		);
		await view.rerender({ retryRemainingMs: null });
		await tick();
		expect(elapsed(view.container)).toBe("2m 08s");
	});

	test("a repeated wait report re-arms the countdown from the new value", async () => {
		const view = render(StateTag, {
			props: {
				state: "inProgress",
				startedAtMs: Date.now(),
				point: false,
				retryRemainingMs: 125000,
			},
		});
		await tick();
		vi.advanceTimersByTime(3000);
		await tick();
		expect(elapsed(view.container)).toBe(
			"rate limited · retrying in 2m 02s · esc stops",
		);
		await view.rerender({ retryRemainingMs: 90000 });
		await tick();
		expect(elapsed(view.container)).toBe(
			"rate limited · retrying in 1m 30s · esc stops",
		);
		await view.rerender({ retryRemainingMs: null });
		await tick();
		expect(elapsed(view.container)).toBe("3s");
	});

	test("renders the DESIGN.md state word for every state and marks only disconnected as offline", () => {
		const expected: readonly (readonly [StateKey, string])[] = [
			["inProgress", "Working"],
			["awaitingApproval", "Waiting"],
			["completed", "Done"],
			["failed", "Failed"],
			["declined", "Declined"],
			["interrupted", "Stopped"],
			["timedOut", "Timed out"],
			["idle", "Ready"],
			["disconnected", "Offline"],
		];
		for (const [state, word] of expected) {
			const view = render(StateTag, { props: { state } });
			expect(view.container.textContent?.trim(), state).toBe(word);
			const offline = view.container.querySelector(".offline");
			if (state === "disconnected") {
				expect(offline, state).not.toBeNull();
			} else {
				expect(offline, state).toBeNull();
			}
			view.unmount();
		}
	});
});
