import { themeSettings } from "./theme/theme";
import type {
	JsonValue,
	SandboxMode,
	SandboxNetwork,
	SandboxOnUnavailable,
	SandboxPolicy,
} from "./types";
import type { SettingValue } from "./validation";

export interface ChoiceOption {
	readonly value: string;
	readonly label: string;
}

export type SettingGroupId =
	| "execution"
	| "appearance"
	| "features"
	| "notifications"
	| "terminal";

export type SettingKey = keyof SettingsDraft;

export type EnumSettingKey =
	| "approval"
	| "sandbox.mode"
	| "sandbox.network"
	| "sandbox.on_unavailable"
	| "tool_mode"
	| "edit_style"
	| "shell_env"
	| "verbosity"
	| "theme"
	| "icons";

export type BooleanSettingKey =
	| "editReview"
	| "memory.enabled"
	| "lsp.enabled"
	| "notifications"
	| "reduce_motion";

export interface SettingsDraft {
	readonly approval: string;
	readonly "sandbox.mode": string;
	readonly "sandbox.writable_roots": string;
	readonly "sandbox.network": string;
	readonly "sandbox.on_unavailable": string;
	readonly tool_mode: string;
	readonly edit_style: string;
	readonly shell_env: string;
	readonly usage_reserve_pct: string;
	readonly verbosity: string;
	readonly theme: string;
	readonly icons: string;
	readonly statusHide: readonly string[];
	readonly editReview: boolean;
	readonly "memory.enabled": boolean;
	readonly "lsp.enabled": boolean;
	readonly notifications: boolean;
	readonly reduce_motion: boolean;
}

export interface SettingEdit {
	readonly keyPath: string;
	readonly value: JsonValue;
}

export type SettingSpec =
	| {
			readonly key: EnumSettingKey;
			readonly kind: "enum";
			readonly group: SettingGroupId;
			readonly title: string;
			readonly description: string;
			readonly emptyLabel: string;
			readonly options: readonly ChoiceOption[];
			readonly validValues: readonly string[];
	  }
	| {
			readonly key: "sandbox.writable_roots";
			readonly kind: "paths";
			readonly group: SettingGroupId;
			readonly title: string;
			readonly description: string;
	  }
	| {
			readonly key: "usage_reserve_pct";
			readonly kind: "integer";
			readonly group: SettingGroupId;
			readonly title: string;
			readonly description: string;
			readonly min: number;
			readonly max: number;
	  }
	| {
			readonly key: "statusHide";
			readonly kind: "multi";
			readonly group: SettingGroupId;
			readonly title: string;
			readonly description: string;
			readonly options: readonly ChoiceOption[];
	  }
	| {
			readonly key: BooleanSettingKey;
			readonly kind: "boolean";
			readonly group: SettingGroupId;
			readonly title: string;
			readonly description: string;
	  };

export interface SettingGroup {
	readonly id: SettingGroupId;
	readonly title: string;
	readonly specs: readonly SettingSpec[];
}

export const SANDBOX_MODES: readonly SandboxMode[] = [
	"read-only",
	"workspace-write",
	"off",
];

export function isSandboxMode(value: string): value is SandboxMode {
	return (
		value === "read-only" || value === "workspace-write" || value === "off"
	);
}

export function sandboxPolicyForMode(mode: SandboxMode): SandboxPolicy {
	switch (mode) {
		case "read-only":
			return { type: "readOnly" };
		case "workspace-write":
			return { type: "workspaceWrite" };
		case "off":
			return { type: "dangerFullAccess" };
	}
}

export const sandboxModeOptions: readonly {
	readonly value: SandboxMode;
	readonly label: string;
}[] = [
	{ value: "read-only", label: "Read-only" },
	{ value: "workspace-write", label: "Workspace write" },
	{ value: "off", label: "Off" },
];

export const sandboxNetworkOptions: readonly {
	readonly value: SandboxNetwork;
	readonly label: string;
}[] = [
	{ value: "deny", label: "Deny" },
	{ value: "allow", label: "Allow" },
];

export const sandboxOnUnavailableOptions: readonly {
	readonly value: SandboxOnUnavailable;
	readonly label: string;
}[] = [
	{ value: "adaptive", label: "Adaptive" },
	{ value: "ask", label: "Ask" },
	{ value: "prompt-each", label: "Prompt each" },
	{ value: "allow", label: "Allow" },
	{ value: "fail", label: "Fail" },
];

export const approvalOptions: readonly ChoiceOption[] = [
	{ value: "auto", label: "Auto: Decide automatically" },
	{ value: "yolo", label: "Yolo: Run without approval prompts" },
	{ value: "ask", label: "Ask: Request your approval" },
];

export const toolModeOptions: readonly ChoiceOption[] = [
	{ value: "normal", label: "Normal" },
	{ value: "eval-first", label: "Eval first" },
	{ value: "eval-only", label: "Eval only" },
];

export const editStyleOptions: readonly ChoiceOption[] = [
	{ value: "anchor", label: "Anchor" },
	{ value: "magic", label: "Magic" },
	{ value: "hashline", label: "Hashline" },
];

export const shellEnvOptions: readonly ChoiceOption[] = [
	{ value: "snapshot", label: "Snapshot" },
	{ value: "inherit", label: "Inherit" },
];

export const verbosityOptions: readonly ChoiceOption[] = [
	{ value: "low", label: "Low" },
	{ value: "medium", label: "Medium" },
	{ value: "high", label: "High" },
];

export const themeOptions: readonly ChoiceOption[] = [
	{ value: "auto", label: "Auto" },
	{ value: "auto-soft", label: "Auto soft" },
	{ value: "day", label: "Day" },
	{ value: "soft-day", label: "Soft day" },
	{ value: "night", label: "Night" },
	{ value: "soft-night", label: "Soft night" },
];

export const iconsOptions: readonly ChoiceOption[] = [
	{ value: "auto", label: "Auto" },
	{ value: "unicode", label: "Unicode" },
	{ value: "nerd", label: "Nerd" },
	{ value: "ascii", label: "ASCII" },
];

export const hideableItemOptions: readonly ChoiceOption[] = [
	{ value: "effort", label: "Effort" },
	{ value: "approval", label: "Approval" },
	{ value: "sandbox", label: "Sandbox" },
	{ value: "folder", label: "Folder" },
	{ value: "queue", label: "Queue" },
	{ value: "cost", label: "Cost" },
	{ value: "context", label: "Context" },
	{ value: "mark", label: "Product mark" },
];

export const settingSpecs: readonly SettingSpec[] = [
	{
		key: "approval",
		kind: "enum",
		group: "execution",
		title: "Approval",
		description: "Policy for approving tool and command execution.",
		emptyLabel: "policy for approvals",
		options: approvalOptions,
		validValues: approvalOptions.map((option) => option.value),
	},
	{
		key: "sandbox.mode",
		kind: "enum",
		group: "execution",
		title: "Sandbox mode",
		description: "Filesystem and process isolation for tool runs.",
		emptyLabel: "sandbox mode",
		options: sandboxModeOptions,
		validValues: sandboxModeOptions.map((option) => option.value),
	},
	{
		key: "sandbox.writable_roots",
		kind: "paths",
		group: "execution",
		title: "Sandbox writable roots",
		description: "One path per line.",
	},
	{
		key: "sandbox.network",
		kind: "enum",
		group: "execution",
		title: "Sandbox network",
		description: "Network access for sandboxed commands.",
		emptyLabel: "sandbox network policy",
		options: sandboxNetworkOptions,
		validValues: sandboxNetworkOptions.map((option) => option.value),
	},
	{
		key: "sandbox.on_unavailable",
		kind: "enum",
		group: "execution",
		title: "When sandbox is unavailable",
		description: "How to handle commands when isolation is unavailable.",
		emptyLabel: "sandbox fallback policy",
		options: sandboxOnUnavailableOptions,
		validValues: sandboxOnUnavailableOptions.map((option) => option.value),
	},
	{
		key: "tool_mode",
		kind: "enum",
		group: "execution",
		title: "Tool mode",
		description: "Default execution strategy for agent tool calls.",
		emptyLabel: "tool mode",
		options: toolModeOptions,
		validValues: toolModeOptions.map((option) => option.value),
	},
	{
		key: "edit_style",
		kind: "enum",
		group: "execution",
		title: "Edit style",
		description: "Patch format used when modifying files.",
		emptyLabel: "edit style",
		options: editStyleOptions,
		validValues: editStyleOptions.map((option) => option.value),
	},
	{
		key: "shell_env",
		kind: "enum",
		group: "execution",
		title: "Shell environment",
		description: "How shell commands inherit environment variables.",
		emptyLabel: "shell environment mode",
		options: shellEnvOptions,
		validValues: shellEnvOptions.map((option) => option.value),
	},
	{
		key: "usage_reserve_pct",
		kind: "integer",
		group: "execution",
		title: "Usage reserve",
		description: "Quota percentage reserved before fallback (0 to 100).",
		min: 0,
		max: 100,
	},
	{
		key: "verbosity",
		kind: "enum",
		group: "appearance",
		title: "Verbosity",
		description: "Detail level for transcript tool output.",
		emptyLabel: "level of detail",
		options: verbosityOptions,
		validValues: verbosityOptions.map((option) => option.value),
	},
	{
		key: "theme",
		kind: "enum",
		group: "appearance",
		title: "Theme",
		description: "Color palette for light and dark surfaces.",
		emptyLabel: "theme",
		options: themeOptions,
		validValues: themeSettings,
	},
	{
		key: "icons",
		kind: "enum",
		group: "appearance",
		title: "Icons",
		description:
			"Choose the symbols for prompts and status in the terminal only.",
		emptyLabel: "terminal icon style",
		options: iconsOptions,
		validValues: iconsOptions.map((option) => option.value),
	},
	{
		key: "statusHide",
		kind: "multi",
		group: "appearance",
		title: "Hidden status items",
		description: "Choose status items to hide from the header bar.",
		options: hideableItemOptions,
	},
	{
		key: "editReview",
		kind: "boolean",
		group: "features",
		title: "Review edits",
		description: "Sends each edit's masked diff to the decider model.",
	},
	{
		key: "memory.enabled",
		kind: "boolean",
		group: "features",
		title: "Memory",
		description: "Persist and recall learned workspace facts across threads.",
	},
	{
		key: "lsp.enabled",
		kind: "boolean",
		group: "features",
		title: "Language server",
		description: "Enable language server diagnostics and symbol navigation.",
	},
	{
		key: "notifications",
		kind: "boolean",
		group: "notifications",
		title: "Notifications",
		description: "Notify when a turn finishes or awaits approval.",
	},
	{
		key: "reduce_motion",
		kind: "boolean",
		group: "terminal",
		title: "Reduce motion",
		description:
			"Terminal only. Keep the Working dot still while elapsed time updates.",
	},
];

const groupOrder: readonly {
	readonly id: SettingGroupId;
	readonly title: string;
}[] = [
	{ id: "execution", title: "Execution" },
	{ id: "appearance", title: "Appearance" },
	{ id: "features", title: "Features" },
	{ id: "notifications", title: "Notifications" },
	{ id: "terminal", title: "Terminal" },
];

const specByKey: ReadonlyMap<string, SettingSpec> = new Map(
	settingSpecs.map((spec) => [spec.key, spec]),
);

function withServerOptions(
	spec: SettingSpec,
	entry: SettingValue,
): SettingSpec {
	if (spec.key !== "icons") return spec;
	const values = entry.options?.length
		? entry.options
		: ["auto", "unicode", "nerd"];
	const options: ChoiceOption[] = [];
	for (const value of values) {
		const choice = spec.options.find((option) => option.value === value);
		if (choice !== undefined && !options.includes(choice)) options.push(choice);
	}
	return {
		...spec,
		options,
		validValues: options.map((option) => option.value),
	};
}

export function visibleSettingGroups(
	values: readonly SettingValue[],
): readonly SettingGroup[] {
	const grouped = new Map<SettingGroupId, SettingSpec[]>();
	for (const entry of values) {
		const spec = specByKey.get(entry.key);
		if (spec === undefined) continue;
		const bucket = grouped.get(spec.group);
		if (bucket?.some((item) => item.key === spec.key)) continue;
		const available = withServerOptions(spec, entry);
		if (bucket === undefined) grouped.set(spec.group, [available]);
		else bucket.push(available);
	}
	const result: SettingGroup[] = [];
	for (const group of groupOrder) {
		const specs = grouped.get(group.id);
		if (specs !== undefined && specs.length > 0) {
			result.push({ id: group.id, title: group.title, specs });
		}
	}
	return result;
}

function textSetting(values: readonly SettingValue[], key: string): string {
	const value = values.find((entry) => entry.key === key)?.value;
	return typeof value === "string" ? value : "";
}

function integerSetting(values: readonly SettingValue[], key: string): string {
	const value = values.find((entry) => entry.key === key)?.value;
	if (typeof value === "number" && Number.isFinite(value)) {
		return String(value);
	}
	return "";
}

function booleanSetting(values: readonly SettingValue[], key: string): boolean {
	return values.find((entry) => entry.key === key)?.value === true;
}

function listSetting(
	values: readonly SettingValue[],
	key: string,
): readonly string[] {
	const value = values.find((entry) => entry.key === key)?.value;
	if (!Array.isArray(value)) return [];
	return value.filter((item): item is string => typeof item === "string");
}

export function draftFromSettings(
	values: readonly SettingValue[],
): SettingsDraft {
	return {
		approval: textSetting(values, "approval"),
		"sandbox.mode": textSetting(values, "sandbox.mode"),
		"sandbox.writable_roots": listSetting(
			values,
			"sandbox.writable_roots",
		).join("\n"),
		"sandbox.network": textSetting(values, "sandbox.network"),
		"sandbox.on_unavailable": textSetting(values, "sandbox.on_unavailable"),
		tool_mode: textSetting(values, "tool_mode"),
		edit_style: textSetting(values, "edit_style"),
		shell_env: textSetting(values, "shell_env"),
		usage_reserve_pct: integerSetting(values, "usage_reserve_pct"),
		verbosity: textSetting(values, "verbosity"),
		theme: textSetting(values, "theme"),
		icons: textSetting(values, "icons"),
		statusHide: listSetting(values, "statusHide"),
		editReview: booleanSetting(values, "editReview"),
		"memory.enabled": booleanSetting(values, "memory.enabled"),
		"lsp.enabled": booleanSetting(values, "lsp.enabled"),
		notifications: booleanSetting(values, "notifications"),
		reduce_motion: booleanSetting(values, "reduce_motion"),
	};
}

export function parseUsageReservePct(raw: string): number | null {
	const trimmed = raw.trim();
	if (!/^\d+$/.test(trimmed)) return null;
	const parsed = Number.parseInt(trimmed, 10);
	if (!Number.isInteger(parsed) || parsed < 0 || parsed > 100) return null;
	return parsed;
}

interface SettingProblem {
	readonly key: SettingKey;
	readonly message: string;
}

function draftProblem(
	spec: SettingSpec,
	draft: SettingsDraft,
	saved: SettingsDraft,
): string | null {
	if (spec.kind === "enum") {
		const value = draft[spec.key];
		if (value !== "" && value === saved[spec.key]) return null;
		if (!spec.validValues.includes(value)) {
			return `Choose a ${spec.emptyLabel}.`;
		}
	} else if (spec.kind === "integer") {
		if (parseUsageReservePct(draft[spec.key]) === null) {
			return "Enter a whole number from 0 to 100 for usage reserve.";
		}
	}
	return null;
}

function sortedItems(items: readonly string[]): string {
	return [...items].sort((a, b) => a.localeCompare(b)).join("\n");
}

function changedValue(
	spec: SettingSpec,
	saved: SettingsDraft,
	draft: SettingsDraft,
): JsonValue | undefined {
	if (draft[spec.key] === saved[spec.key]) return undefined;
	switch (spec.kind) {
		case "integer": {
			const next = parseUsageReservePct(draft[spec.key]);
			return next === parseUsageReservePct(saved[spec.key]) ? undefined : next;
		}
		case "paths": {
			const paths = draft[spec.key]
				.split(/\r?\n/)
				.map((entry) => entry.trim())
				.filter((entry) => entry !== "");
			return paths.join("\n") === saved[spec.key] ? undefined : paths;
		}
		case "multi":
			return sortedItems(saved.statusHide) === sortedItems(draft.statusHide)
				? undefined
				: [...draft.statusHide];
		default:
			return draft[spec.key];
	}
}

export function rebaseSettingsDraft(
	opened: readonly SettingValue[],
	draft: SettingsDraft,
	current: readonly SettingValue[],
): SettingsDraft {
	const saved = draftFromSettings(opened);
	const rebased = draftFromSettings(current);
	for (const spec of settingSpecs) {
		if (changedValue(spec, saved, draft) === undefined) continue;
		if (!current.some((entry) => entry.key === spec.key)) continue;
		Object.assign(rebased, { [spec.key]: draft[spec.key] });
	}
	return rebased;
}

export function prepareSettingsSave(
	opened: readonly SettingValue[],
	draft: SettingsDraft,
	current: readonly SettingValue[],
):
	| { readonly edits: readonly SettingEdit[] }
	| { readonly problem: SettingProblem } {
	const saved = draftFromSettings(opened);
	const latest = current === opened ? saved : draftFromSettings(current);
	function editStatus(
		spec: SettingSpec,
		active: SettingValue | undefined,
	): "write" | "current" | "conflict" {
		if (latest === saved) return "write";
		if (active === undefined) return "conflict";
		if (changedValue(spec, latest, draft) === undefined) return "current";
		return changedValue(spec, saved, latest) === undefined
			? "write"
			: "conflict";
	}

	const edits: SettingEdit[] = [];
	for (const spec of settingSpecs) {
		const { key } = spec;
		const original = opened.find((entry) => entry.key === key);
		if (original === undefined) continue;
		const active =
			current === opened
				? original
				: current.find((entry) => entry.key === key);
		const message = draftProblem(
			withServerOptions(spec, active ?? original),
			draft,
			saved,
		);
		if (message !== null) return { problem: { key, message } };
		const value = changedValue(spec, saved, draft);
		if (value === undefined) continue;
		const status = editStatus(spec, active);
		if (status === "current") continue;
		if (status === "conflict") {
			return {
				problem: {
					key,
					message: `${spec.title} changed elsewhere. Review your edits and save again.`,
				},
			};
		}
		edits.push({ keyPath: key, value });
	}
	return { edits };
}
