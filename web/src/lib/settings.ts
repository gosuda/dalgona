import { themeSettings } from "./theme/theme";
import type {
	JsonValue,
	SandboxMode,
	SandboxNetwork,
	SandboxOnUnavailable,
	SandboxPolicy,
} from "./types";
import type { SettingValue } from "./validation";

interface ChoiceOption {
	readonly value: string;
	readonly label: string;
}

export interface SettingsDraft {
	readonly approval: string;
	readonly sandboxMode: string;
	readonly sandboxWritableRoots: readonly string[];
	readonly sandboxNetwork: string;
	readonly sandboxOnUnavailable: string;
	readonly verbosity: string;
	readonly theme: string;
	readonly statusHide: readonly string[];
	readonly editReview: boolean;
}

export interface SettingEdit {
	readonly keyPath: string;
	readonly value: JsonValue;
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

const SANDBOX_SETTING_KEYS: readonly string[] = [
	"sandbox.mode",
	"sandbox.writable_roots",
	"sandbox.network",
	"sandbox.on_unavailable",
];

export function hasSandboxSettings(values: readonly SettingValue[]): boolean {
	return values.some((entry) => SANDBOX_SETTING_KEYS.includes(entry.key));
}

export const approvalOptions: readonly ChoiceOption[] = [
	{ value: "ask", label: "Ask" },
	{ value: "auto", label: "Auto" },
	{ value: "yolo", label: "Yolo" },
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

export const hideableItemOptions: readonly ChoiceOption[] = [
	{ value: "effort", label: "Effort" },
	{ value: "approval", label: "Approval" },
	{ value: "sandbox", label: "Sandbox" },
	{ value: "folder", label: "Folder" },
	{ value: "queue", label: "Queue" },
	{ value: "context", label: "Context" },
	{ value: "mark", label: "Product mark" },
];

const enumChoices: readonly {
	readonly key: "approval" | "verbosity" | "theme";
	readonly label: string;
	readonly values: readonly string[];
}[] = [
	{
		key: "approval",
		label: "policy for approvals",
		values: approvalOptions.map((option) => option.value),
	},
	{
		key: "verbosity",
		label: "level of detail",
		values: verbosityOptions.map((option) => option.value),
	},
	{ key: "theme", label: "theme", values: themeSettings },
];

const optionalEnumChoices: readonly {
	readonly key: "sandboxMode" | "sandboxNetwork" | "sandboxOnUnavailable";
	readonly label: string;
	readonly values: readonly string[];
}[] = [
	{
		key: "sandboxMode",
		label: "sandbox mode",
		values: sandboxModeOptions.map((option) => option.value),
	},
	{
		key: "sandboxNetwork",
		label: "sandbox network policy",
		values: sandboxNetworkOptions.map((option) => option.value),
	},
	{
		key: "sandboxOnUnavailable",
		label: "sandbox fallback policy",
		values: sandboxOnUnavailableOptions.map((option) => option.value),
	},
];

function textSetting(values: readonly SettingValue[], key: string): string {
	const value = values.find((entry) => entry.key === key)?.value;
	return typeof value === "string" ? value : "";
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
		sandboxMode: textSetting(values, "sandbox.mode"),
		sandboxWritableRoots: listSetting(values, "sandbox.writable_roots"),
		sandboxNetwork: textSetting(values, "sandbox.network"),
		sandboxOnUnavailable: textSetting(values, "sandbox.on_unavailable"),
		verbosity: textSetting(values, "verbosity"),
		theme: textSetting(values, "theme"),
		statusHide: listSetting(values, "statusHide"),
		editReview:
			values.find((entry) => entry.key === "editReview")?.value === true,
	};
}

export function draftProblem(draft: SettingsDraft): string | null {
	for (const choice of enumChoices) {
		if (!choice.values.includes(draft[choice.key])) {
			return `Choose a ${choice.label}.`;
		}
	}
	for (const choice of optionalEnumChoices) {
		const value = draft[choice.key];
		if (value !== "" && !choice.values.includes(value)) {
			return `Choose a ${choice.label}.`;
		}
	}
	return null;
}

function sortedItems(items: readonly string[]): string {
	return [...items].sort((a, b) => a.localeCompare(b)).join("\n");
}

export function settingEdits(
	saved: SettingsDraft,
	draft: SettingsDraft,
): readonly SettingEdit[] {
	const edits: SettingEdit[] = [];
	if (draft.approval !== saved.approval) {
		edits.push({ keyPath: "approval", value: draft.approval });
	}
	if (draft.sandboxMode !== saved.sandboxMode) {
		edits.push({ keyPath: "sandbox.mode", value: draft.sandboxMode });
	}
	if (
		draft.sandboxWritableRoots.join("\n") !==
		saved.sandboxWritableRoots.join("\n")
	) {
		edits.push({
			keyPath: "sandbox.writable_roots",
			value: [...draft.sandboxWritableRoots],
		});
	}
	if (draft.sandboxNetwork !== saved.sandboxNetwork) {
		edits.push({ keyPath: "sandbox.network", value: draft.sandboxNetwork });
	}
	if (draft.sandboxOnUnavailable !== saved.sandboxOnUnavailable) {
		edits.push({
			keyPath: "sandbox.on_unavailable",
			value: draft.sandboxOnUnavailable,
		});
	}
	if (draft.verbosity !== saved.verbosity) {
		edits.push({ keyPath: "verbosity", value: draft.verbosity });
	}
	if (draft.theme !== saved.theme) {
		edits.push({ keyPath: "theme", value: draft.theme });
	}
	if (sortedItems(saved.statusHide) !== sortedItems(draft.statusHide)) {
		edits.push({ keyPath: "statusHide", value: [...draft.statusHide] });
	}
	if (draft.editReview !== saved.editReview) {
		edits.push({ keyPath: "editReview", value: draft.editReview });
	}
	return edits;
}
