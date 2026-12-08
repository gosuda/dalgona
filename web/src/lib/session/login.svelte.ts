import type {
	AppNotification,
	JsonValue,
	LoginFlow,
	LoginMethod,
	LoginProvider,
} from "../types";
import {
	parseLoginProvidersResponse,
	parseLoginStartResponse,
	parseVoidResponse,
} from "../validation";
import type { ConnectionManager } from "./connection.svelte";
import { errorMessage } from "./types";

export class LoginStore {
	private readonly connection: ConnectionManager;
	private readonly onSignedIn: () => void;

	providers: readonly LoginProvider[] = $state([]);
	flow: LoginFlow | null = $state.raw(null);

	constructor(connection: ConnectionManager, onSignedIn: () => void) {
		this.connection = connection;
		this.onSignedIn = onSignedIn;
	}

	async loadProviders(): Promise<void> {
		const generation = this.connection.generation;
		const providers = await this.connection
			.requireClient()
			.call("dalgona/account/providers/list", {}, parseLoginProvidersResponse);
		if (generation !== this.connection.generation) return;
		this.providers = providers;
	}

	async start(
		provider: string,
		method: LoginMethod,
		apiKey: string = "",
	): Promise<void> {
		const flow: LoginFlow = {
			provider,
			method,
			loginId: null,
			authUrl: null,
			verificationUrl: null,
			userCode: null,
			error: null,
			pending: true,
		};
		this.flow = flow;
		try {
			const start = await this.connection
				.requireClient()
				.call(
					"account/login/start",
					this.startParams(method, provider, apiKey),
					parseLoginStartResponse,
				);
			if (start.type === "apiKey") {
				if (this.flow === flow) this.flow = { ...flow, pending: false };
				return;
			}
			if (this.flow !== flow) {
				this.sendCancel(start.loginId);
				return;
			}
			this.flow = {
				...flow,
				pending: false,
				loginId: start.loginId,
				authUrl: start.type === "chatgpt" ? start.authUrl : null,
				verificationUrl:
					start.type === "chatgptDeviceCode" ? start.verificationUrl : null,
				userCode: start.type === "chatgptDeviceCode" ? start.userCode : null,
			};
		} catch (error) {
			if (this.flow !== flow) return;
			const text = errorMessage(error);
			if (method === "apiKey") {
				this.flow = { ...flow, pending: false, error: text };
				return;
			}
			this.flow = null;
			this.connection.notices.notify("error", `Login failed: ${text}`, [
				{
					label: "Try again",
					run: () => void this.start(provider, method),
				},
			]);
		}
	}

	cancel(): void {
		const loginId = this.flow?.loginId ?? null;
		this.flow = null;
		if (loginId !== null) this.sendCancel(loginId);
	}

	handleCompleted(
		notification: Extract<AppNotification, { readonly type: "loginCompleted" }>,
	): void {
		const flow = this.flow;
		if (flow === null) return;
		const ours =
			notification.loginId !== null
				? notification.loginId === flow.loginId
				: notification.provider === flow.provider;
		if (!ours) return;
		if (!notification.success) {
			if (flow.method === "apiKey") {
				this.flow = {
					...flow,
					pending: false,
					error: notification.error ?? "login failed",
				};
				return;
			}
			this.flow = null;
			this.connection.notices.notify(
				"error",
				`Login failed: ${notification.error ?? "unknown error"}`,
				[
					{
						label: "Try again",
						run: () => void this.start(flow.provider, flow.method),
					},
				],
			);
			return;
		}
		this.flow = null;
		this.onSignedIn();
		this.connection.notices.notify("info", `Signed in to ${flow.provider}`);
	}

	private sendCancel(loginId: string): void {
		this.connection.optionalClient
			?.call("account/login/cancel", { loginId }, parseVoidResponse)
			.catch(() => undefined);
	}

	private startParams(
		method: LoginMethod,
		provider: string,
		apiKey: string,
	): JsonValue {
		if (method === "apiKey") return { type: "apiKey", provider, apiKey };
		return { type: method === "browser" ? "chatgpt" : "chatgptDeviceCode" };
	}
}
