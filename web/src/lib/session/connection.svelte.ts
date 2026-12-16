import { rpcSocketUrl, tokenFromHash } from "../protocol";
import type {
	AppNotification,
	ConnectionState,
	InitializeInfo,
	JsonValue,
	NoticeAction,
	NoticeTone,
	RequestId,
	RpcHandlers,
	ServerRequest,
} from "../types";
import { parseInitializeResponse } from "../validation";

const RECONNECT_ATTEMPTS = 3;
const RECONNECT_FIRST_WAIT_MS = 1000;
const CONNECT_DEADLINE_MS = 30000;
const STABLE_CONNECTION_MS = 20000;

export interface RpcPort {
	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T>;
	notify(method: string, params: JsonValue): void;
	respond(id: RequestId, result: JsonValue): void;
	open(): Promise<void>;
	close(): void;
}

export interface SessionLocation {
	readonly hash: string;
	readonly host: string;
	readonly pathname: string;
	readonly protocol: string;
	readonly search: string;
}

export interface ConnectionCallbacks {
	readonly getState: () => ConnectionState;
	readonly setState: (state: ConnectionState) => void;
	readonly setUserAgent: (userAgent: string | null) => void;
	readonly notify: (
		tone: NoticeTone,
		text: string,
		actions?: readonly NoticeAction[],
	) => number;
	readonly dismiss: (id: number) => void;
	readonly clearErrors: () => void;
	readonly resetOnConnect: () => void;
	readonly bumpSelection: () => void;
	readonly onInitialized: (generation: number) => Promise<void>;
	readonly onNotification: (notification: AppNotification) => void;
	readonly onRequest: (request: ServerRequest) => void;
}

export function errorMessage(error: unknown): string {
	return error instanceof Error ? error.message : String(error);
}

export function errorSentence(error: unknown): string {
	const detail = errorMessage(error);
	return detail.endsWith(".") ? detail : `${detail}.`;
}

export class ConnectionDriver {
	private readonly dial: (url: string, handlers: RpcHandlers) => RpcPort;
	private readonly callbacks: ConnectionCallbacks;
	private client: RpcPort | undefined;
	private location: SessionLocation = {
		hash: "",
		host: "",
		pathname: "/",
		protocol: "http:",
		search: "",
	};
	private accessToken = "";
	private connectionGeneration = 0;
	private cancelHandshake: (() => void) | null = null;
	private reconnectAttempt = 0;
	private reconnectNoticeId = 0;
	private cancelScheduledAttempt: (() => void) | null = null;
	private cancelStableCheck: (() => void) | null = null;

	platformFamily: string | null = null;

	constructor(
		dial: (url: string, handlers: RpcHandlers) => RpcPort,
		callbacks: ConnectionCallbacks,
	) {
		this.dial = dial;
		this.callbacks = callbacks;
	}

	get generation(): number {
		return this.connectionGeneration;
	}

	get optionalClient(): RpcPort | undefined {
		return this.client;
	}

	requireClient(): RpcPort {
		if (this.client === undefined) throw new Error("rpc client is not ready");
		return this.client;
	}

	reconnectAction(): NoticeAction {
		return { label: "Reconnect", run: () => void this.connect() };
	}

	start(location: SessionLocation): void {
		this.location = location;
		void this.connect();
	}

	private advanceGeneration(): number {
		this.connectionGeneration += 1;
		this.callbacks.bumpSelection();
		this.cancelHandshake?.();
		this.cancelHandshake = null;
		this.cancelStable();
		this.client?.close();
		return this.connectionGeneration;
	}

	stop(): void {
		this.advanceGeneration();
		this.client = undefined;
		this.cancelReconnect();
	}

	exit(): void {
		this.stop();
		this.callbacks.setState("disconnected");
		this.callbacks.clearErrors();
		this.reconnectNoticeId = this.callbacks.notify(
			"info",
			"Disconnected from dalgona.",
			[this.reconnectAction()],
		);
	}

	async connect(): Promise<void> {
		this.cancelReconnect();
		await this.openConnection(false);
	}

	private async openConnection(automatic: boolean): Promise<void> {
		const generation = this.advanceGeneration();
		this.callbacks.resetOnConnect();
		this.callbacks.clearErrors();
		const hashed = tokenFromHash(this.location.hash);
		if (hashed !== "") {
			this.accessToken = hashed;
		}
		if (this.location.hash !== "") {
			history.replaceState(
				null,
				"",
				`${this.location.pathname}${this.location.search}`,
			);
		}
		if (this.accessToken === "") {
			this.callbacks.setState("disconnected");
			this.callbacks.notify(
				"error",
				"The URL has no access token. Open the full URL printed by dalgona web.",
			);
			return;
		}
		if (this.callbacks.getState() !== "disconnected") {
			this.callbacks.setState("connecting");
		}
		const rpc = this.dial(this.websocketUrl(), {
			onNotification: (notification) => {
				if (generation === this.connectionGeneration) {
					this.callbacks.onNotification(notification);
				}
			},
			onRequest: (request) => {
				if (generation === this.connectionGeneration) {
					this.callbacks.onRequest(request);
				}
			},
			onQuestion: (request) => {
				if (generation === this.connectionGeneration) {
					this.callbacks.onRequest(request);
				}
			},
			onStateChange: (state) => {
				if (
					generation !== this.connectionGeneration ||
					state !== "disconnected"
				) {
					return;
				}
				if (this.callbacks.getState() === "connected") {
					this.connectionDropped(generation);
				} else {
					this.connectFailed(
						generation,
						automatic,
						new Error("connection closed"),
					);
				}
			},
			onError: (message) => {
				if (generation === this.connectionGeneration) {
					this.callbacks.notify("error", `Connection error: ${message}.`, [
						this.reconnectAction(),
					]);
				}
			},
		});
		this.client = rpc;
		try {
			const info = await this.openAndInitialize(rpc, generation);
			if (info === null || generation !== this.connectionGeneration) return;
			this.callbacks.setUserAgent(info.userAgent);
			this.platformFamily = info.platformFamily;
			rpc.notify("initialized", {});
			this.callbacks.setState("connected");
			this.armStable();
			this.dismissReconnecting();
			await this.callbacks.onInitialized(generation);
		} catch (error) {
			this.connectFailed(generation, automatic, error);
		}
	}

	private async openAndInitialize(
		rpc: RpcPort,
		generation: number,
	): Promise<InitializeInfo | null> {
		const deadline = Promise.withResolvers<InitializeInfo | null>();
		const timer = setTimeout(
			() => deadline.reject(new Error("connection timed out")),
			CONNECT_DEADLINE_MS,
		);
		this.cancelHandshake = () => {
			clearTimeout(timer);
			deadline.resolve(null);
		};
		const handshake = async (): Promise<InitializeInfo | null> => {
			await rpc.open();
			if (generation !== this.connectionGeneration) return null;
			return rpc.call(
				"initialize",
				{
					clientInfo: {
						name: "dalgona-web",
						title: "dalgona web",
						version: "0.1.0",
					},
					capabilities: { structuredAsk: true },
				},
				parseInitializeResponse,
			);
		};
		try {
			return await Promise.race([handshake(), deadline.promise]);
		} finally {
			clearTimeout(timer);
			if (generation === this.connectionGeneration) this.cancelHandshake = null;
		}
	}

	private loseConnection(generation: number): boolean {
		if (generation !== this.connectionGeneration) return false;
		this.advanceGeneration();
		this.callbacks.setState("disconnected");
		return true;
	}

	private connectionDropped(generation: number): void {
		if (this.loseConnection(generation)) this.scheduleReconnect();
	}

	private connectFailed(
		generation: number,
		automatic: boolean,
		error: unknown,
	): void {
		if (!this.loseConnection(generation)) return;
		if (automatic) {
			this.scheduleReconnect();
			return;
		}
		this.callbacks.notify(
			"error",
			`Unable to connect to dalgona: ${errorMessage(error)}. Check that dalgona web is still running.`,
			[this.reconnectAction()],
		);
	}

	private scheduleReconnect(): void {
		this.callbacks.clearErrors();
		this.dismissReconnecting();
		if (this.reconnectAttempt >= RECONNECT_ATTEMPTS) {
			this.callbacks.notify("error", "Disconnected from dalgona.", [
				this.reconnectAction(),
			]);
			return;
		}
		this.reconnectAttempt += 1;
		const attempt = this.reconnectAttempt;
		this.reconnectNoticeId = this.callbacks.notify(
			"warning",
			`Reconnecting to dalgona (attempt ${attempt} of ${RECONNECT_ATTEMPTS}).`,
			[this.reconnectAction()],
		);
		const wait = RECONNECT_FIRST_WAIT_MS * 2 ** (attempt - 1);
		const timer = setTimeout(() => {
			this.cancelScheduledAttempt = null;
			void this.openConnection(true);
		}, wait);
		this.cancelScheduledAttempt = () => clearTimeout(timer);
	}

	private cancelReconnect(): void {
		this.cancelScheduledAttempt?.();
		this.cancelScheduledAttempt = null;
		this.dismissReconnecting();
	}

	private dismissReconnecting(): void {
		if (this.reconnectNoticeId === 0) return;
		this.callbacks.dismiss(this.reconnectNoticeId);
		this.reconnectNoticeId = 0;
	}

	private armStable(): void {
		this.cancelStable();
		const timer = setTimeout(() => {
			this.cancelStableCheck = null;
			this.reconnectAttempt = 0;
		}, STABLE_CONNECTION_MS);
		this.cancelStableCheck = () => clearTimeout(timer);
	}

	private cancelStable(): void {
		this.cancelStableCheck?.();
		this.cancelStableCheck = null;
	}

	private websocketUrl(): string {
		return rpcSocketUrl(
			this.location.host,
			this.location.protocol === "https:",
			this.accessToken,
		);
	}
}
