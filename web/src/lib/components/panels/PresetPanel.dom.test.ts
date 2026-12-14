import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import PresetPanel from "#lib/components/panels/PresetPanel.svelte";
import type { DeciderCheck, DeciderList } from "#lib/decider.ts";
import { RpcError } from "#lib/protocol.ts";
import { Session } from "#lib/session.svelte.ts";
import type { JsonValue, PresetListResult } from "#lib/types.ts";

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

const candidate = {
	spec: "decisions:typesafe/jev-latest",
	label: "TypeSafe",
	provider: "typesafe",
	authenticated: true,
};
const automatic: DeciderList = {
	selected: "",
	resolved: candidate.spec,
	candidates: [candidate],
};

function renderDeciders() {
	const session = fakeSession(null);
	session.openPanel("preset");
	vi.spyOn(session, "listPresets").mockResolvedValue({
		active: "",
		presets: [],
	});
	const list = vi.spyOn(session, "listDeciders").mockResolvedValue(automatic);
	const check = vi.spyOn(session, "checkDecider");
	const { rerender } = render(PresetPanel, { props: { session, open: true } });
	return { session, list, check, rerender };
}

describe("PresetPanel scoped presets and 4-role overrides", () => {
	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	test("saving one role preserves every other model and effort draft", async () => {
		const { session } = renderDeciders();
		vi.spyOn(session, "setRole").mockResolvedValue(undefined);
		await screen.findByLabelText("default model");
		const others = ["slow", "smol", "advisor"];
		for (const role of others) {
			await fireEvent.input(screen.getByLabelText(`${role} model`), {
				target: { value: `${role}-draft` },
			});
			await fireEvent.change(screen.getByLabelText(`${role} effort`), {
				target: { value: "high" },
			});
		}
		await fireEvent.input(screen.getByLabelText("default model"), {
			target: { value: "saved" },
		});
		vi.mocked(session.listPresets).mockResolvedValue({
			active: "",
			presets: [],
			roles: {
				default: { role: "default", model: "resolved", inherited: false },
			},
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save default" }));
		await screen.findByDisplayValue("resolved");
		for (const role of others) {
			expect(screen.getByLabelText(`${role} model`)).toHaveProperty(
				"value",
				`${role}-draft`,
			);
			expect(screen.getByLabelText(`${role} effort`)).toHaveProperty(
				"value",
				"high",
			);
		}
	});

	test.each([
		["preset/list", "", "load presets"],
		["preset/set", "Apply preset", "apply preset"],
		["preset/set", "Reset to global", "reset thread preset"],
		["role/set", "Save slow", "save slow override"],
		["role/set", "Reset slow", "reset slow override"],
		["decider/list", "", "load deciders"],
		["decider/set", "^TypeSafe", "save decider"],
		["decider/check", "^Automatic", "check decider"],
	] as const)(
		"failed %s (%s) retries the original request without RPC codes",
		async (method, button, action) => {
			const requests: JsonValue[] = [];
			const replies: Record<string, object> = {
				initialize: {
					userAgent: "dalgona",
					platformFamily: "linux",
					platformOs: "linux",
					codexHome: "/test",
				},
				"thread/list": { data: [], nextCursor: null },
				"model/list": { data: [] },
				"config/read": { config: {}, origins: {} },
				"dalgona/keywords/list": [],
				"dalgona/settings/read": { version: "a".repeat(64), settings: [] },
				"dalgona/decider/list": automatic,
				"dalgona/preset/list": {
					active: "Balanced",
					presets: [{ name: "Balanced" }, { name: "Fast" }],
					presetInherited: false,
					roles: {
						slow: {
							role: "slow",
							inherited: false,
							model: "original",
							effort: "high",
						},
					},
				},
			};
			const apply = button === "Apply preset";
			const session = new Session(
				() => ({
					open: async () => {},
					close: () => {},
					notify: () => {},
					respond: () => {},
					async call(name, params, parse) {
						if (name === `dalgona/${method}`) {
							requests.push(params);
							throw apply
								? new RpcError(-32010, "unavailable")
								: new RpcError(-32602, "invalid choice");
						}
						return parse(replies[name]);
					},
				}),
				() => {},
			);
			session.start({
				hash: "#token=abc",
				host: "localhost",
				pathname: "/",
				protocol: "http:",
				search: "",
			});
			try {
				await waitFor(() => expect(session.connection).toBe("connected"));
				session.activeThreadId = apply ? null : "thread-a";
				session.openPanel("preset");
				render(PresetPanel, { props: { session, open: true } });
				if (button)
					await fireEvent.click(
						await screen.findByRole("button", { name: new RegExp(button) }),
					);
				const retry = await screen.findByRole("button", { name: "Try again" });
				expect(requests).toHaveLength(1);
				const detail = apply
					? "Sign in to the preset’s provider"
					: "invalid choice";
				const dialog = screen.getByRole("dialog");
				expect(dialog.textContent).toContain(`Unable to ${action}: ${detail}.`);
				expect(dialog.textContent).not.toContain("rpc error");
				if (apply)
					await fireEvent.click(screen.getByRole("button", { name: /^Fast/ }));
				if (button === "Save slow")
					await fireEvent.input(screen.getByLabelText("slow model"), {
						target: { value: "changed" },
					});
				expect(dialog.contains(retry)).toBe(true);
				await fireEvent.click(retry);
				await waitFor(() =>
					expect(requests).toEqual([requests[0], requests[0]]),
				);
			} finally {
				session.stop();
			}
		},
	);

	test("reactivating a checking Decider keeps focus without sending a second check", async () => {
		const { check } = renderDeciders();
		const pending = Promise.withResolvers<DeciderCheck>();
		check.mockReturnValue(pending.promise);
		const row = await screen.findByRole("button", { name: /^Automatic/ });
		row.focus();
		await fireEvent.click(row);
		await fireEvent.click(row);
		expect(check).toHaveBeenCalledTimes(1);
		expect(row.getAttribute("aria-disabled")).toBe("true");
		expect(document.activeElement).toBe(row);
		pending.resolve({ ok: true, model: "jev-latest", elapsedMs: 1 });
		await screen.findByRole("button", { name: /^Automatic.*Ready/ });
		await fireEvent.click(row);
		expect(check).toHaveBeenCalledTimes(2);
	});

	test.each(["success", "failure"])(
		"a late Decider save %s cannot replace the next visit's loading state",
		async (outcome) => {
			const { session, list, check, rerender } = renderDeciders();
			const save = Promise.withResolvers<DeciderList>();
			const next = Promise.withResolvers<DeciderList>();
			const set = vi.spyOn(session, "setDecider").mockReturnValue(save.promise);
			await fireEvent.click(
				await screen.findByRole("button", { name: /^TypeSafe/ }),
			);
			expect(set).toHaveBeenCalledWith(candidate.spec);
			session.closePanel();
			await rerender({ open: false });
			list.mockReturnValueOnce(next.promise);
			session.openPanel("preset");
			await rerender({ open: true });
			if (outcome === "success")
				save.resolve({ ...automatic, selected: candidate.spec });
			else save.reject(new Error("old save failed"));
			await Promise.allSettled([save.promise]);
			await tick();
			expect(screen.queryByText("old save failed")).toBeNull();
			expect(screen.getByText("Loading")).toBeTruthy();
			expect(check).not.toHaveBeenCalled();
			next.resolve(automatic);
			await screen.findByRole("button", { name: /^Automatic/ });
		},
	);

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
