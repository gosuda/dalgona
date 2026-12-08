import { rpcSocketUrl, tokenFromHash } from "../protocol";
import type {
	AppNotification,
	ConnectionState,
	NoticeAction,
	RpcHandlers,
	ServerRequest,
} from "../types";
import { parseInitializeResponse } from "../validation";
import type { NoticeStore } from "./notices.svelte";
import { errorMessage, type RpcPort, type SessionLocation } from "./types";

const RECONNECT_ATTEMPTS = 3;
const RECONNECT_FIRST_WAIT_MS = 1000;
const CONNECT_DEADLINE_MS = 30000;
const STABLE_CONNECTION_MS = 20000;

export interface ConnectionHost {
	readonly dial: (url: string, handlers: RpcHandlers) => RpcPort;
	readonly notices: NoticeStore;
	readonly resetOnConnect: () => void;
	readonly bumpSelection: () => void;
	readonly onInitialize: (generation: number) => Promise<void>;
	readonly onNotification: (notification: AppNotification) => void;
	readonly onRequest: (request: ServerRequest) => void;
}

export class ConnectionManager {
	private readonly host: ConnectionHost;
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
	private lostGeneration = 0;
	private reconnectAttempt = 0;
	private reconnectNoticeId = 0;
	private cancelScheduledAttempt: (() => void) | null = null;
	private cancelStableCheck: (() => void) | null = null;

	state: ConnectionState = $state("idle");
	userAgent: string | null = $state(null);
	platformFamily: string | null = null;

	constructor(host: ConnectionHost) {
		this.host = host;
	}

	get notices(): NoticeStore {
		return this.host.notices;
	}

	get generation(): number {
		return this.connectionGeneration;
	}

	get optionalClient(): RpcPort | undefined {
		return this.client;
	}

	start(location: SessionLocation): void {
		this.location = location;
		void this.connect();
	}

	stop(): void {
		this.connectionGeneration += 1;
		this.cancelReconnect();
		this.client?.close();
	}

	async connect(): Promise<void> {
		this.cancelReconnect();
		await this.openConnection(false);
	}

	requireClient(): RpcPort {
		if (this.client === undefined) throw new Error("rpc client is not ready");
		return this.client;
	}

	reconnectAction(): NoticeAction {
		return { label: "Reconnect", run: () => void this.connect() };
	}

	reportFailure(action: string, error: unknown, retry: () => void): number {
		const recovery: NoticeAction =
			this.state === "connected"
				? { label: "Try again", run: retry }
				: this.reconnectAction();
		return this.host.notices.reportFailure(action, error, recovery);
	}

	safeLoad(
		generation: number,
		title: string,
		load: () => Promise<void>,
	): Promise<void> {
		return load().catch((error: unknown) => {
			if (generation === this.connectionGeneration) {
				this.reportFailure(
					title,
					error,
					() => void this.safeLoad(generation, title, load),
				);
			}
		});
	}

	private async openConnection(automatic: boolean): Promise<void> {
		const generation = ++this.connectionGeneration;
		this.host.resetOnConnect();
		this.client?.close();
		this.cancelStable();
		this.host.notices.clearErrors();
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
			this.state = "disconnected";
			this.host.notices.notify(
				"error",
				"The URL has no access token. Open the full URL printed by dalgona web.",
			);
			return;
		}
		const rpc = this.host.dial(this.websocketUrl(), {
			onNotification: (notification) => {
				if (generation === this.connectionGeneration) {
					this.host.onNotification(notification);
				}
			},
			onRequest: (request) => {
				if (generation === this.connectionGeneration) {
					this.host.onRequest(request);
				}
			},
			onQuestion: (request) => {
				if (generation === this.connectionGeneration) {
					this.host.onRequest(request);
				}
			},
			onStateChange: (state) => {
				if (generation !== this.connectionGeneration) return;
				if (
					state === "connecting" &&
					(automatic || this.state === "disconnected")
				) {
					return;
				}
				const dropped = this.state === "connected" && state === "disconnected";
				this.state = state;
				if (state === "connected") this.armStable();
				else this.cancelStable();
				if (dropped) this.connectionDropped(generation);
			},
			onError: (message) => {
				if (generation === this.connectionGeneration) {
					this.host.notices.notify("error", `Connection error: ${message}.`, [
						this.reconnectAction(),
					]);
				}
			},
		});
		this.client = rpc;
		this.host.bumpSelection();
		try {
			await (automatic ? this.openWithinDeadline(rpc) : rpc.open());
			if (generation !== this.connectionGeneration) return;
			await this.initialize(rpc, generation);
		} catch (error) {
			this.connectFailed(generation, automatic, error);
		}
	}

	private async initialize(rpc: RpcPort, generation: number): Promise<void> {
		const info = await rpc.call(
			"initialize",
			{
				clientInfo: {
					name: "dalgona-web",
					title: "dalgona web",
					version: "0.1.0",
				},
				capabilities: null,
			},
			parseInitializeResponse,
		);
		if (generation !== this.connectionGeneration) return;
		this.userAgent = info.userAgent;
		this.platformFamily = info.platformFamily;
		rpc.notify("initialized", {});
		this.dismissReconnecting();
		await this.host.onInitialize(generation);
	}

	private async openWithinDeadline(rpc: RpcPort): Promise<void> {
		const deadline = Promise.withResolvers<never>();
		const timer = setTimeout(
			() => deadline.reject(new Error("connection timed out")),
			CONNECT_DEADLINE_MS,
		);
		try {
			await Promise.race([rpc.open(), deadline.promise]);
		} finally {
			clearTimeout(timer);
		}
	}

	private loseConnection(generation: number): boolean {
		if (
			generation !== this.connectionGeneration ||
			generation === this.lostGeneration
		) {
			return false;
		}
		this.lostGeneration = generation;
		this.connectionGeneration += 1;
		this.state = "disconnected";
		this.cancelStable();
		this.client?.close();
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
		const detail = errorMessage(error);
		this.host.notices.notify(
			"error",
			`Unable to connect to dalgona: ${detail}. Check that dalgona web is still running.`,
			[this.reconnectAction()],
		);
	}

	private scheduleReconnect(): void {
		this.host.notices.clearErrors();
		this.dismissReconnecting();
		if (this.reconnectAttempt >= RECONNECT_ATTEMPTS) {
			this.host.notices.notify("error", "Disconnected from dalgona.", [
				this.reconnectAction(),
			]);
			return;
		}
		this.reconnectAttempt += 1;
		const attempt = this.reconnectAttempt;
		this.reconnectNoticeId = this.host.notices.notify(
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
		this.cancelStable();
		this.dismissReconnecting();
	}

	private dismissReconnecting(): void {
		if (this.reconnectNoticeId === 0) return;
		this.host.notices.dismiss(this.reconnectNoticeId);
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
