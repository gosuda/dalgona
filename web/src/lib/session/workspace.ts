import type { SettingEdit } from "../settings";
import {
	applyTheme,
	parseThemeSetting,
	type ThemeSetting,
} from "../theme/theme";
import type {
	AppNotification,
	JsonValue,
	LoginFlow,
	LoginMethod,
	LoginStart,
	ModelOption,
} from "../types";
import type { SettingValue } from "../validation";
import { parseVerbosity, type Verbosity } from "../verbosity";

export function applyThemeToPage(setting: ThemeSetting): void {
	if (typeof document === "undefined") return;
	applyTheme(setting, document, localStorage);
}

export function pickSelectedModel(
	models: readonly ModelOption[],
	current: string,
): string {
	const selected = models.find((model) => model.id === current);
	if (selected !== undefined) return current;
	const first = models.find((model) => !model.hidden);
	return first !== undefined ? first.id : current;
}

export function applySettingsValues(
	settings: readonly SettingValue[],
	applyThemeSetting: (setting: ThemeSetting) => void,
): {
	readonly verbosity?: Verbosity;
	readonly statusHide?: readonly string[];
} {
	const theme = settings.find((setting) => setting.key === "theme");
	if (theme !== undefined) {
		applyThemeSetting(parseThemeSetting(theme.value));
	}
	const verbosity = settings.find((setting) => setting.key === "verbosity");
	const hidden = settings.find((setting) => setting.key === "statusHide");
	return {
		...(verbosity === undefined
			? {}
			: { verbosity: parseVerbosity(verbosity.value) }),
		...(hidden !== undefined && Array.isArray(hidden.value)
			? {
					statusHide: hidden.value.filter(
						(item): item is string => typeof item === "string",
					),
				}
			: {}),
	};
}

export function modelBatchEdits(
	model: string,
	effort: string | null,
): readonly { keyPath: string; value: string; mergeStrategy: string }[] {
	const edits: { keyPath: string; value: string; mergeStrategy: string }[] = [
		{ keyPath: "model", value: model, mergeStrategy: "replace" },
	];
	if (effort !== null) {
		edits.push({
			keyPath: "model_reasoning_effort",
			value: effort,
			mergeStrategy: "replace",
		});
	}
	return edits;
}

export function settingsBatchEdits(
	edits: readonly SettingEdit[],
): readonly { keyPath: string; value: JsonValue; mergeStrategy: string }[] {
	return edits.map((edit) => ({
		keyPath: edit.keyPath,
		value: edit.value,
		mergeStrategy: "replace",
	}));
}

export function initialLoginFlow(
	provider: string,
	method: LoginMethod,
): LoginFlow {
	return {
		provider,
		method,
		loginId: null,
		authUrl: null,
		verificationUrl: null,
		userCode: null,
		error: null,
		pending: true,
	};
}

export function loginStartParams(
	method: LoginMethod,
	provider: string,
	apiKey: string,
): JsonValue {
	if (method === "apiKey") return { type: "apiKey", provider, apiKey };
	return { type: method === "browser" ? "chatgpt" : "chatgptDeviceCode" };
}

export function applyLoginStartResult(
	flow: LoginFlow,
	start: Exclude<LoginStart, { readonly type: "apiKey" }>,
): LoginFlow {
	return {
		...flow,
		pending: false,
		loginId: start.loginId,
		authUrl: start.type === "chatgpt" ? start.authUrl : null,
		verificationUrl:
			start.type === "chatgptDeviceCode" ? start.verificationUrl : null,
		userCode: start.type === "chatgptDeviceCode" ? start.userCode : null,
	};
}

export function resolveLoginCompletion(
	flow: LoginFlow | null,
	notification: Extract<AppNotification, { readonly type: "loginCompleted" }>,
): {
	readonly nextFlow: LoginFlow | null;
	readonly retry: boolean;
	readonly signedInProvider: string | null;
} | null {
	if (flow === null) return null;
	const ours =
		notification.loginId !== null
			? notification.loginId === flow.loginId
			: notification.provider === flow.provider;
	if (!ours) return null;
	if (!notification.success) {
		if (flow.method === "apiKey") {
			return {
				nextFlow: {
					...flow,
					pending: false,
					error: notification.error ?? "login failed",
				},
				retry: false,
				signedInProvider: null,
			};
		}
		return {
			nextFlow: null,
			retry: true,
			signedInProvider: null,
		};
	}
	return {
		nextFlow: null,
		retry: false,
		signedInProvider: flow.provider,
	};
}
