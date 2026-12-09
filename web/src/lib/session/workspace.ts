import type { SettingEdit } from "../settings";
import {
	applyTheme,
	parseThemeSetting,
	type ThemeSetting,
} from "../theme/theme";
import type {
	AppNotification,
	AuthFlowKind,
	AuthStatus,
	JsonValue,
	LoginFlow,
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
	method: AuthFlowKind,
): LoginFlow {
	return {
		provider,
		method,
		transactionId: null,
		authorizationUrl: null,
		verificationUrl: null,
		userCode: null,
		prompt: null,
		error: null,
		pending: true,
	};
}

export function authCallbackMode(method: AuthFlowKind): string | undefined {
	if (method === "browserCallback") return "backendLoopback";
	if (method === "manualCode") return "manualPaste";
	if (method === "deviceCode") return "device";
	return undefined;
}

export function authStartParams(
	method: AuthFlowKind,
	provider: string,
	operationId: string,
): JsonValue {
	const callbackMode = authCallbackMode(method);
	return {
		target: { kind: "provider", id: provider },
		flow: method,
		...(callbackMode === undefined ? {} : { callbackMode }),
		operationId,
	};
}

export function authSubmitParams(
	transactionId: string,
	kind: "apiKey" | "redirectUrl" | "authorizationCode",
	value: string,
	operationId: string,
): JsonValue {
	return {
		transactionId,
		response: { kind, value },
		operationId,
	};
}

export function authLogoutParams(
	provider: string,
	operationId: string,
): JsonValue {
	return {
		target: { kind: "provider", id: provider },
		operationId,
	};
}

export function liveAuthState(state: AuthStatus["state"]): boolean {
	return (
		state === "awaitingInput" || state === "waiting" || state === "exchanging"
	);
}

export function applyAuthStatus(
	flow: LoginFlow,
	status: AuthStatus,
): LoginFlow {
	const exchanging = status.state === "exchanging";
	const keep = exchanging && status.challenge === null;
	return {
		...flow,
		pending: exchanging,
		transactionId: status.transactionId,
		authorizationUrl:
			status.challenge?.authorizationUrl ??
			(keep ? flow.authorizationUrl : null),
		verificationUrl:
			status.challenge?.verificationUrl ?? (keep ? flow.verificationUrl : null),
		userCode: status.challenge?.userCode ?? (keep ? flow.userCode : null),
		prompt: status.challenge?.prompt ?? (keep ? flow.prompt : null),
		error: status.error,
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
		flow.transactionId !== null
			? notification.transactionId === flow.transactionId
			: notification.provider === flow.provider;
	if (!ours) return null;
	if (!notification.success) {
		if (notification.state === "cancelled") {
			return {
				nextFlow: null,
				retry: false,
				signedInProvider: null,
			};
		}
		if (flow.method === "apiKey") {
			return {
				nextFlow: {
					...flow,
					transactionId: null,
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
