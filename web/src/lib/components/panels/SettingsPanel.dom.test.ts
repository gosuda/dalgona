import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, test, vi } from "vitest";
import SettingsPanel from "#lib/components/panels/SettingsPanel.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type { JsonValue, RpcHandlers } from "#lib/types.ts";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

type Answer = (params: JsonValue) => JsonValue;

interface Call {
	readonly method: string;
	readonly params: JsonValue;
}

class RecordingPort implements RpcPort {
	private readonly log: Call[] = [];
	private readonly handlers: RpcHandlers;
	private readonly table: Record<string, Answer>;

	constructor(handlers: RpcHandlers, table: Record<string, Answer>) {
		this.handlers = handlers;
		this.table = table;
	}

	get calls(): readonly Call[] {
		return this.log;
	}

	open(): Promise<void> {
		this.handlers.onStateChange("connected");
		return Promise.resolve();
	}

	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> {
		this.log.push({ method, params });
		const answer = this.table[method];
		if (answer === undefined) {
			return Promise.reject(new Error(`no answer for ${method}`));
		}
		return Promise.resolve(parse(answer(params)));
	}

	notify(_method: string, _params: JsonValue): void {}
	respond(_id: string, _result: JsonValue): void {}
	close(): void {}
}

interface RawEditsParams {
	readonly edits?: JsonValue;
}

interface RawEdit {
	readonly keyPath?: JsonValue;
	readonly value?: JsonValue;
}

function isRecord<T extends object>(value: unknown): value is T {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isList(value: JsonValue | undefined): value is readonly JsonValue[] {
	return Array.isArray(value);
}

function editsOf(params: JsonValue): { keyPath: string; value: JsonValue }[] {
	if (!isRecord<RawEditsParams>(params)) return [];
	const { edits } = params;
	if (!isList(edits)) return [];
	return edits.flatMap((edit) => {
		if (!isRecord<RawEdit>(edit)) return [];
		const { keyPath, value } = edit;
		if (typeof keyPath !== "string") return [];
		return [{ keyPath, value: value ?? null }];
	});
}

function savedSettings(
	saved: Record<string, JsonValue>,
	reads: Record<string, JsonValue> = saved,
): Record<string, Answer> {
	return {
		initialize: () => ({
			userAgent: "dalgona/0.1.0",
			codexHome: "/home/dev/.codex",
			platformFamily: "linux",
			platformOs: "linux",
		}),
		"dalgona/settings/read": () => ({
			settings: Object.entries(reads).map(([key, value]) => ({
				key,
				value,
				defaultValue: value,
				options: [],
			})),
		}),
		"config/batchWrite": (params) => {
			for (const edit of editsOf(params)) saved[edit.keyPath] = edit.value;
			return { filePath: "/home/settings.toml", status: "ok", version: "v2" };
		},
	};
}

async function openSettings(
	initial: Record<string, JsonValue>,
	options: {
		readonly staleRead?: boolean;
		readonly desktopNotifications?: "off" | "on" | "blocked" | "unsupported";
	} = {},
): Promise<{
	readonly session: Session;
	readonly ports: RecordingPort[];
	readonly applied: string[];
}> {
	const saved = { ...initial };
	const reads = options.staleRead === true ? { ...initial } : saved;
	const ports: RecordingPort[] = [];
	const applied: string[] = [];
	const dial = (_url: string, handlers: RpcHandlers): RpcPort => {
		const port = new RecordingPort(handlers, savedSettings(saved, reads));
		ports.push(port);
		return port;
	};
	const session = new Session(dial, (setting) => applied.push(setting));
	if (options.desktopNotifications !== undefined) {
		session.desktopNotifications = options.desktopNotifications;
	}
	session.start({
		hash: "#token=test",
		host: "127.0.0.1:1",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	await vi.waitFor(() => {
		expect(session.settingValues).toHaveLength(Object.keys(initial).length);
	});
	session.openPanel("settings");
	render(SettingsPanel, {
		props: {
			session,
			open: true,
			onClose: () => session.closePanel(),
		},
	});
	return { session, ports, applied };
}

const dalgonaBaseline: Record<string, JsonValue> = {
	approval: "auto",
	"sandbox.mode": "workspace-write",
	"sandbox.writable_roots": [],
	"sandbox.network": "deny",
	"sandbox.on_unavailable": "adaptive",
	tool_mode: "eval-first",
	edit_style: "anchor",
	shell_env: "snapshot",
	usage_reserve_pct: 15,
	verbosity: "medium",
	theme: "auto",
	icons: "auto",
	statusHide: [],
	editReview: false,
	"memory.enabled": true,
	"lsp.enabled": false,
	notifications: true,
};

const dalBaseline: Record<string, JsonValue> = {
	approval: "auto",
	"sandbox.mode": "workspace-write",
	"sandbox.writable_roots": [],
	"sandbox.network": "deny",
	"sandbox.on_unavailable": "adaptive",
	tool_mode: "eval-first",
	edit_style: "anchor",
	shell_env: "snapshot",
	usage_reserve_pct: 15,
	verbosity: "medium",
	theme: "auto",
	icons: "auto",
	statusHide: [],
	"lsp.enabled": false,
	notifications: true,
};

function batchCalls(port: RecordingPort | undefined): JsonValue[] {
	return (port?.calls ?? [])
		.filter((call) => call.method === "config/batchWrite")
		.map((call) => call.params);
}

function renderedSettingKeys(): string[] {
	return Array.from(
		document.querySelectorAll<HTMLElement>("[data-setting-row]"),
	).map((node) => node.getAttribute("data-setting-row") ?? "");
}

describe("settings panel", () => {
	test("renders all 17 dalgona settings in server order with notifications and desktop notifications last", async () => {
		await openSettings(dalgonaBaseline, { desktopNotifications: "off" });
		const keys = renderedSettingKeys();
		expect(keys).toEqual([
			"approval",
			"sandbox.mode",
			"sandbox.writable_roots",
			"sandbox.network",
			"sandbox.on_unavailable",
			"tool_mode",
			"edit_style",
			"shell_env",
			"usage_reserve_pct",
			"verbosity",
			"theme",
			"icons",
			"statusHide",
			"editReview",
			"memory.enabled",
			"lsp.enabled",
			"notifications",
		]);
		const lastRow = document.querySelector<HTMLElement>(
			'[data-setting-row="notifications"]',
		);
		expect(lastRow?.querySelector(".desktop-notifications")).not.toBeNull();
		expect(
			screen.getByRole("button", { name: "Allow desktop notifications" }),
		).toBeTruthy();
	});

	test("renders all 15 dal settings omitting editReview and memory.enabled", async () => {
		await openSettings(dalBaseline, { desktopNotifications: "off" });
		const keys = renderedSettingKeys();
		expect(keys).toEqual([
			"approval",
			"sandbox.mode",
			"sandbox.writable_roots",
			"sandbox.network",
			"sandbox.on_unavailable",
			"tool_mode",
			"edit_style",
			"shell_env",
			"usage_reserve_pct",
			"verbosity",
			"theme",
			"icons",
			"statusHide",
			"lsp.enabled",
			"notifications",
		]);
		expect(screen.queryByLabelText("Review edits")).toBeNull();
		expect(screen.queryByLabelText("Memory")).toBeNull();
		expect(screen.getByLabelText("Language server")).toBeTruthy();
		expect(
			screen.getByRole("checkbox", { name: "Notifications" }),
		).toBeTruthy();
	});

	test("saves only changed keys", async () => {
		const { session, ports } = await openSettings(dalgonaBaseline);
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "yolo" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{ keyPath: "approval", value: "yolo", mergeStrategy: "replace" },
				],
			},
		]);
		expect(session.panel).toBeNull();
	});

	test("writes usage_reserve_pct as an integer and updates expanded settings keys", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		await fireEvent.change(screen.getByLabelText("Tool mode"), {
			target: { value: "eval-only" },
		});
		await fireEvent.change(screen.getByLabelText("Edit style"), {
			target: { value: "hashline" },
		});
		await fireEvent.change(screen.getByLabelText("Shell environment"), {
			target: { value: "inherit" },
		});
		await fireEvent.input(screen.getByLabelText("Usage reserve"), {
			target: { value: "25" },
		});
		await fireEvent.click(screen.getByLabelText("Memory"));
		await fireEvent.click(screen.getByLabelText("Language server"));
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		const edits = editsOf(batchCalls(ports[0])[0] ?? null);
		const reserve = edits.find((edit) => edit.keyPath === "usage_reserve_pct");
		expect(typeof reserve?.value).toBe("number");
		expect(Number.isInteger(reserve?.value)).toBe(true);
		expect(reserve?.value).toBe(25);
		expect(edits).toEqual([
			{ keyPath: "tool_mode", value: "eval-only" },
			{ keyPath: "edit_style", value: "hashline" },
			{ keyPath: "shell_env", value: "inherit" },
			{ keyPath: "usage_reserve_pct", value: 25 },
			{ keyPath: "memory.enabled", value: false },
			{ keyPath: "lsp.enabled", value: true },
		]);
	});

	test("rejects non-integer or out-of-range usage_reserve_pct without saving", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		const input = screen.getByLabelText("Usage reserve");
		for (const bad of ["12.5", "101", "-5", ""]) {
			await fireEvent.input(input, { target: { value: bad } });
			await fireEvent.click(screen.getByRole("button", { name: "Save" }));
			expect(
				await screen.findByText(
					"Enter a whole number from 0 to 100 for usage reserve.",
				),
			).toBeTruthy();
			expect(batchCalls(ports[0])).toHaveLength(0);
		}
	});

	test("Save stays focusable and reports aria-disabled while the settings save", async () => {
		const { session, ports } = await openSettings(dalgonaBaseline);
		await fireEvent.change(screen.getByRole("combobox", { name: "Approval" }), {
			target: { value: "yolo" },
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		const answer = Promise.withResolvers<void>();
		const write = vi.fn();
		const call = port.call.bind(port);
		vi.spyOn(port, "call").mockImplementation((method, params, parse) => {
			if (method !== "config/batchWrite") return call(method, params, parse);
			write(params);
			return answer.promise.then(() =>
				parse({ filePath: "/home/config.toml", status: "ok", version: "v2" }),
			);
		});
		const button = screen.getByRole("button", { name: "Save" });
		const user = userEvent.setup();
		button.focus();
		await user.keyboard("{Enter}");
		expect(write).toHaveBeenCalledOnce();
		expect(document.activeElement).toBe(button);
		expect(button.getAttribute("aria-disabled")).toBe("true");
		expect(button.hasAttribute("disabled")).toBe(false);
		await user.keyboard("{Enter}");
		await user.click(button);
		expect(write).toHaveBeenCalledOnce();
		answer.resolve();
		await vi.waitFor(() => {
			expect(session.panel).toBeNull();
		});
	});

	test("applies the theme after save", async () => {
		const { ports, applied } = await openSettings(dalgonaBaseline, {
			staleRead: true,
		});
		await fireEvent.change(screen.getByLabelText("Theme"), {
			target: { value: "night" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(applied).toContain("night");
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [{ keyPath: "theme", value: "night", mergeStrategy: "replace" }],
			},
		]);
	});

	test("hides a status item under the statusHide wire key", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		await fireEvent.click(screen.getByLabelText("Folder"));
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{
						keyPath: "statusHide",
						value: ["folder"],
						mergeStrategy: "replace",
					},
				],
			},
		]);
	});

	test("turns review edits on under the editReview wire key", async () => {
		const { ports } = await openSettings(dalgonaBaseline);
		await fireEvent.click(screen.getByLabelText("Review edits"));
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{ keyPath: "editReview", value: true, mergeStrategy: "replace" },
				],
			},
		]);
	});

	test("names the review recipient as the checkbox description", async () => {
		await openSettings(dalgonaBaseline);
		const review = screen.getByLabelText("Review edits");
		const describedBy = review.getAttribute("aria-describedby") ?? "";
		expect(describedBy).not.toBe("");
		expect(document.getElementById(describedBy)?.textContent?.trim()).toBe(
			"Sends each edit's masked diff to the decider model.",
		);
		expect(
			screen.getByLabelText("Folder").getAttribute("aria-describedby"),
		).toBeNull();
	});

	test("rejects an empty choice with a message", async () => {
		const { ports } = await openSettings({ ...dalgonaBaseline, approval: "" });
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		expect(
			await screen.findByText("Choose a policy for approvals."),
		).toBeTruthy();
		expect(batchCalls(ports[0])).toHaveLength(0);
	});

	test("reads and saves the 4-key sandbox settings under sandbox.* keys", async () => {
		const { ports } = await openSettings({
			...dalgonaBaseline,
			"sandbox.writable_roots": ["/tmp/cache"],
		});
		const roots = screen.getByLabelText("Sandbox writable roots");
		expect(roots).toHaveProperty("value", "/tmp/cache");
		await fireEvent.change(screen.getByLabelText("Sandbox mode"), {
			target: { value: "read-only" },
		});
		await fireEvent.change(screen.getByLabelText("Sandbox network"), {
			target: { value: "allow" },
		});
		await fireEvent.change(
			screen.getByLabelText("When sandbox is unavailable"),
			{
				target: { value: "fail" },
			},
		);
		await fireEvent.input(roots, {
			target: { value: "/tmp/cache\n/var/tmp/out\n" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Save" }));
		await vi.waitFor(() => {
			expect(batchCalls(ports[0])).toHaveLength(1);
		});
		expect(batchCalls(ports[0])).toEqual([
			{
				edits: [
					{
						keyPath: "sandbox.mode",
						value: "read-only",
						mergeStrategy: "replace",
					},
					{
						keyPath: "sandbox.writable_roots",
						value: ["/tmp/cache", "/var/tmp/out"],
						mergeStrategy: "replace",
					},
					{
						keyPath: "sandbox.network",
						value: "allow",
						mergeStrategy: "replace",
					},
					{
						keyPath: "sandbox.on_unavailable",
						value: "fail",
						mergeStrategy: "replace",
					},
				],
			},
		]);
	});

	test("constrains statusHide checkbox grid to reflow cleanly inside narrow 320px viewports", async () => {
		await openSettings(dalgonaBaseline);
		const control = document.querySelector<HTMLElement>(
			'.settings-list [data-setting-row="statusHide"] .settings-row-control',
		);
		expect(control).not.toBeNull();
		if (control === null) return;
		const checks = control.querySelector<HTMLElement>(".checks");
		expect(checks).not.toBeNull();
		const source = readFileSync(
			resolve(import.meta.dirname, "SettingsPanel.svelte"),
			"utf8",
		);
		const styleMatch = source.match(/<style>([\s\S]*?)<\/style>/);
		expect(styleMatch).not.toBeNull();
		const css = styleMatch?.[1] ?? "";
		expect(css).toMatch(
			/\.settings-list\s+:global\(\.settings-row-control\)\s*\{[^}]*min-width:\s*0;[^}]*max-width:\s*100%;/s,
		);
		expect(css).not.toContain("repeat(2, minmax(8rem, 1fr))");
		expect(css).toMatch(
			/\.checks\s*\{[^}]*grid-template-columns:\s*repeat\(auto-fit,\s*minmax\(min\(8rem,\s*100%\),\s*1fr\)\);[^}]*max-width:\s*100%;[^}]*min-width:\s*0;/s,
		);
	});

	test("preserves valid configured edit_style values outside interactive choices during unrelated saves", async () => {
		for (const style of ["hashline-enhanced", "replace", "apply_patch"]) {
			const { ports } = await openSettings({
				...dalgonaBaseline,
				edit_style: style,
			});
			const editStyleSelect = screen.getByLabelText(
				"Edit style",
			) as HTMLSelectElement;
			expect(editStyleSelect.value).toBe(style);
			await fireEvent.change(
				screen.getByRole("combobox", { name: "Approval" }),
				{
					target: { value: "yolo" },
				},
			);
			await fireEvent.click(screen.getByRole("button", { name: "Save" }));
			await vi.waitFor(() => {
				expect(batchCalls(ports[0])).toHaveLength(1);
			});
			expect(batchCalls(ports[0])).toEqual([
				{
					edits: [
						{ keyPath: "approval", value: "yolo", mergeStrategy: "replace" },
					],
				},
			]);
			cleanup();
			document.body.replaceChildren();
		}
	});
});
