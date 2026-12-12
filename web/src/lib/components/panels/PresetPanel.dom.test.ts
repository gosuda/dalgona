import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import PresetPanel from "#lib/components/panels/PresetPanel.svelte";
import { Session } from "#lib/session.svelte.ts";
import type { PresetListResult } from "#lib/types.ts";

function fakeSession(activeThreadId: string | null = "t-1"): Session {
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
	session.activeThreadId = activeThreadId;
	return session;
}

describe("PresetPanel scoped presets and 4-role overrides", () => {
	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	test("toggles between This thread and Global default, resets thread preset, and saves/resets role overrides", async () => {
		const session = fakeSession("t-1");
		const listPresets = vi
			.spyOn(session, "listPresets")
			.mockResolvedValueOnce({
				active: "deep",
				scope: "thread",
				globalActive: "fast",
				threadPreset: "deep",
				presetInherited: false,
				advisor: "gpt-5-pro",
				presets: [
					{
						name: "fast",
						default: "gpt-5-mini",
						slow: "gpt-5",
						smol: "gpt-5-nano",
						advisor: "gpt-5",
						active: false,
						builtin: true,
					},
					{
						name: "deep",
						default: "gpt-5-pro",
						slow: "gpt-5-pro",
						smol: "gpt-5-mini",
						advisor: "gpt-5-pro",
						active: true,
						builtin: false,
					},
				],
				roles: {
					default: {
						role: "default",
						model: "gpt-5-pro",
						inherited: true,
					},
					slow: {
						role: "slow",
						model: "claude-opus-4-6",
						effort: "high",
						inherited: false,
						scope: "thread",
					},
					smol: {
						role: "smol",
						model: "gpt-5-mini",
						inherited: true,
					},
					advisor: {
						role: "advisor",
						model: "gpt-5-pro",
						inherited: true,
					},
				},
			})
			.mockResolvedValueOnce({
				active: "deep",
				scope: "thread",
				globalActive: "fast",
				threadPreset: "deep",
				presetInherited: false,
				presets: [
					{
						name: "fast",
						default: "gpt-5-mini",
						slow: "gpt-5",
						smol: "gpt-5-nano",
						advisor: "gpt-5",
						active: true,
						builtin: true,
					},
				],
				roles: {
					default: { role: "default", model: "gpt-5-mini", inherited: true },
					slow: {
						role: "slow",
						model: "claude-opus-4-6",
						effort: "high",
						inherited: false,
						scope: "global",
					},
					smol: { role: "smol", model: "gpt-5-nano", inherited: true },
					advisor: {
						role: "advisor",
						model: "claude-opus-4-6",
						effort: "xhigh",
						inherited: false,
						scope: "thread",
					},
				},
			})
			.mockResolvedValueOnce({
				active: "fast",
				scope: "global",
				globalActive: "fast",
				presets: [
					{
						name: "fast",
						default: "gpt-5-mini",
						slow: "gpt-5",
						smol: "gpt-5-nano",
						advisor: "gpt-5",
						active: true,
						builtin: true,
					},
				],
				roles: {
					default: { role: "default", model: "gpt-5-mini", inherited: true },
					slow: {
						role: "slow",
						model: "claude-opus-4-6",
						effort: "high",
						inherited: false,
						scope: "global",
					},
					smol: { role: "smol", model: "gpt-5-nano", inherited: true },
					advisor: { role: "advisor", model: "gpt-5", inherited: true },
				},
			})
			.mockResolvedValue({
				active: "deep",
				scope: "thread",
				globalActive: "fast",
				threadPreset: "deep",
				presetInherited: false,
				presets: [
					{
						name: "fast",
						default: "gpt-5-mini",
						slow: "gpt-5",
						smol: "gpt-5-nano",
						advisor: "gpt-5",
						active: true,
						builtin: true,
					},
				],
				roles: {
					default: { role: "default", model: "gpt-5-mini", inherited: true },
					slow: { role: "slow", model: "gpt-5", inherited: true },
					smol: { role: "smol", model: "gpt-5-nano", inherited: true },
					advisor: { role: "advisor", model: "gpt-5", inherited: true },
				},
			});
		const setPreset = vi.spyOn(session, "setPreset").mockResolvedValue(true);
		const setRole = vi.spyOn(session, "setRole").mockResolvedValue(undefined);

		render(PresetPanel, { props: { session, open: true } });
		expect(await screen.findByText("Advisor")).toBeTruthy();

		expect(screen.getAllByText("Inherited")).toHaveLength(3);
		expect(screen.getByText("Custom (thread)")).toBeTruthy();
		expect(
			screen
				.getByRole("button", { name: "Reset default" })
				.getAttribute("aria-disabled"),
		).toBe("true");
		expect(
			screen
				.getByRole("button", { name: "Reset slow" })
				.getAttribute("aria-disabled"),
		).toBeNull();

		await fireEvent.input(screen.getByLabelText("advisor model"), {
			target: { value: "claude-opus-4-6" },
		});
		await fireEvent.change(screen.getByLabelText("advisor effort"), {
			target: { value: "xhigh" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save advisor" }));
		await waitFor(() => {
			expect(setRole).toHaveBeenCalledWith(
				"advisor",
				"claude-opus-4-6",
				"xhigh",
				"thread",
			);
		});

		await fireEvent.click(
			screen.getByRole("button", { name: "Global default" }),
		);
		await fireEvent.click(screen.getByRole("button", { name: "Reset slow" }));
		await waitFor(() => {
			expect(setRole).toHaveBeenCalledWith("slow", "", "", "global", true);
		});

		await fireEvent.click(screen.getByRole("button", { name: "This thread" }));
		await fireEvent.click(
			screen.getByRole("button", { name: "Reset to global" }),
		);
		await waitFor(() => {
			expect(setPreset).toHaveBeenCalledWith("", "thread", true);
		});
		expect(listPresets.mock.calls.length).toBeGreaterThanOrEqual(2);
	});

	test("reloads global preset values and reset state when switching scope", async () => {
		const session = fakeSession("t-1");
		const threadState: PresetListResult = {
			active: "Focus",
			globalActive: "Balanced",
			threadPreset: "Focus",
			presetInherited: false,
			scope: "thread",
			presets: [
				{
					name: "Balanced",
					default: "gpt-5-mini",
					slow: "gpt-5",
					smol: "gpt-5-nano",
					advisor: "gpt-5",
					active: false,
					builtin: true,
				},
				{
					name: "Focus",
					default: "gpt-6",
					slow: "gpt-6-pro",
					smol: "gpt-5-mini",
					advisor: "gpt-6",
					active: true,
					builtin: true,
				},
			],
			roles: {
				default: {
					role: "default",
					model: "gpt-6",
					effort: "high",
					inherited: false,
					scope: "thread",
				},
				slow: {
					role: "slow",
					model: "gpt-6-pro",
					effort: "xhigh",
					inherited: true,
				},
				smol: { role: "smol", model: "gpt-5-mini", inherited: true },
				advisor: { role: "advisor", model: "gpt-6", inherited: true },
			},
		};
		const globalState: PresetListResult = {
			active: "Balanced",
			globalActive: "Balanced",
			scope: "global",
			presets: [
				{
					name: "Balanced",
					default: "gpt-5-mini",
					slow: "gpt-5",
					smol: "gpt-5-nano",
					advisor: "gpt-5",
					active: true,
					builtin: true,
				},
				{
					name: "Focus",
					default: "gpt-6",
					slow: "gpt-6-pro",
					smol: "gpt-5-mini",
					advisor: "gpt-6",
					active: false,
					builtin: true,
				},
			],
			roles: {
				default: { role: "default", model: "gpt-5-mini", inherited: true },
				slow: {
					role: "slow",
					model: "claude-opus-4-6",
					effort: "high",
					inherited: false,
					scope: "global",
				},
				smol: { role: "smol", model: "gpt-5-nano", inherited: true },
				advisor: { role: "advisor", model: "gpt-5", inherited: true },
			},
		};
		const listPresets = vi
			.spyOn(session, "listPresets")
			.mockImplementation(async (requestedScope) =>
				requestedScope === "global" ? globalState : threadState,
			);
		const setRole = vi.spyOn(session, "setRole").mockResolvedValue(undefined);

		render(PresetPanel, { props: { session, open: true } });
		await waitFor(() => {
			expect(
				(screen.getByLabelText("slow model") as HTMLInputElement).value,
			).toBe("gpt-6-pro");
		});
		expect(
			screen
				.getByRole("button", { name: "Reset slow" })
				.getAttribute("aria-disabled"),
		).toBe("true");

		await fireEvent.click(
			screen.getByRole("button", { name: "Global default" }),
		);
		await waitFor(() => {
			expect(listPresets).toHaveBeenCalledWith("global");
			expect(
				(screen.getByLabelText("slow model") as HTMLInputElement).value,
			).toBe("claude-opus-4-6");
		});
		expect(
			screen
				.getByRole("button", { name: "Reset slow" })
				.getAttribute("aria-disabled"),
		).toBeNull();

		await fireEvent.click(screen.getByRole("button", { name: "Save slow" }));
		await waitFor(() => {
			expect(setRole).toHaveBeenCalledWith(
				"slow",
				"claude-opus-4-6",
				"high",
				"global",
			);
			expect(listPresets).toHaveBeenLastCalledWith("global");
		});

		await fireEvent.click(screen.getByRole("button", { name: "This thread" }));
		await waitFor(() => {
			expect(listPresets).toHaveBeenLastCalledWith("thread");
			expect(
				(screen.getByLabelText("slow model") as HTMLInputElement).value,
			).toBe("gpt-6-pro");
		});
	});
});
