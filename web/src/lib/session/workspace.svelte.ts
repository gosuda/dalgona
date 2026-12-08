import {
	type PanelKind,
	panelsRefusedWhileRunning,
	slashCommands,
} from "../commands";
import type { SettingEdit } from "../settings";
import {
	applyTheme,
	parseThemeSetting,
	type ThemeSetting,
} from "../theme/theme";
import type {
	JsonValue,
	KeywordDefinition,
	KeywordMatch,
	ModelOption,
	StatusInfo,
} from "../types";
import type { SettingValue } from "../validation";
import {
	parseConfigReadResponse,
	parseKeywordMatches,
	parseKeywordsResponse,
	parseModelListResponse,
	parseSettingsReadResponse,
	parseVoidResponse,
} from "../validation";
import { parseVerbosity, type Verbosity } from "../verbosity";
import type { ConnectionManager } from "./connection.svelte";

export function applyThemeToPage(setting: ThemeSetting): void {
	if (typeof document === "undefined") return;
	applyTheme(setting, document, localStorage);
}

export interface WorkspaceHost {
	readonly isRunning: () => boolean;
	readonly activeThreadId: () => string | null;
	readonly cancelLogin: () => void;
	readonly loadLoginProviders: () => Promise<void>;
	readonly interruptTurn: () => Promise<void>;
}

export class WorkspaceStore {
	private readonly connection: ConnectionManager;
	private readonly applyThemeSetting: (setting: ThemeSetting) => void;
	private readonly host: WorkspaceHost;
	private panelGeneration = 0;

	models: readonly ModelOption[] = $state([]);
	selectedModel: string = $state("");
	status: StatusInfo = $state({
		model: "Default",
		approval: "auto",
		sandbox: "workspace-write",
		effort: null,
	});
	statusHide: readonly string[] = $state([]);
	keywords: readonly KeywordDefinition[] = $state([]);
	verbosity: Verbosity = $state("medium");
	settingValues: readonly SettingValue[] = $state([]);
	panel: PanelKind | null = $state(null);
	panelTurnId: string | null = $state(null);

	constructor(
		connection: ConnectionManager,
		host: WorkspaceHost,
		applyThemeSetting: (setting: ThemeSetting) => void = applyThemeToPage,
	) {
		this.connection = connection;
		this.host = host;
		this.applyThemeSetting = applyThemeSetting;
	}

	get openedPanel(): number {
		return this.panelGeneration;
	}

	get modelAcceptsImages(): boolean {
		const model = this.models.find((entry) => entry.id === this.selectedModel);
		return model === undefined || model.inputModalities.includes("image");
	}

	openPanel(kind: PanelKind, turnId: string | null = null): void {
		if (this.host.isRunning() && panelsRefusedWhileRunning[kind] === true) {
			this.refuseWhileRunning(kind);
			return;
		}
		if (this.panel === "login" && kind !== "login") this.host.cancelLogin();
		this.panelGeneration += 1;
		this.panel = kind;
		this.panelTurnId = turnId;
		if (kind === "login") {
			this.host
				.loadLoginProviders()
				.catch((error: unknown) =>
					this.connection.reportFailure(
						"Unable to load login providers",
						error,
						() => this.openPanel("login"),
					),
				);
		}
	}

	closePanel(): void {
		if (this.panel === "login") this.host.cancelLogin();
		this.panelGeneration += 1;
		this.panel = null;
		this.panelTurnId = null;
	}

	closePanelIf(generation: number): void {
		if (generation === this.panelGeneration) this.closePanel();
	}

	private refuseWhileRunning(kind: PanelKind): void {
		const name =
			slashCommands.find((command) => command.panel === kind)?.name ?? kind;
		const text = `/${name} is unavailable while a turn is working; wait for it to finish or interrupt it first`;
		this.connection.notices.notify("warning", text, [
			{ label: "Interrupt", run: () => void this.host.interruptTurn() },
			{
				label: "Close",
				run: () => this.connection.notices.dismissText(text),
			},
		]);
	}

	async loadModels(generation: number): Promise<void> {
		const result = await this.connection
			.requireClient()
			.call("model/list", { includeHidden: false }, parseModelListResponse);
		if (generation !== this.connection.generation) return;
		this.models = result;
		const selected = result.find((model) => model.id === this.selectedModel);
		const first = result.find((model) => !model.hidden);
		if (selected === undefined && first !== undefined) {
			this.selectedModel = first.id;
		}
	}

	reloadModels(): void {
		this.loadModels(this.connection.generation).catch((error: unknown) =>
			this.connection.reportFailure("Unable to load models", error, () =>
				this.reloadModels(),
			),
		);
	}

	async loadConfig(generation: number): Promise<void> {
		const result = await this.connection
			.requireClient()
			.call("config/read", {}, parseConfigReadResponse);
		if (generation !== this.connection.generation) return;
		if (this.host.activeThreadId() === null) {
			this.status = result;
		} else {
			this.status = {
				...this.status,
				model: result.model,
				effort: result.effort,
			};
		}
		if (result.model) this.selectedModel = result.model;
	}

	async loadSettings(generation: number): Promise<void> {
		const settings = await this.connection
			.requireClient()
			.call("dalgona/settings/read", {}, parseSettingsReadResponse);
		if (generation !== this.connection.generation) return;
		this.settingValues = settings;
		const theme = settings.find((setting) => setting.key === "theme");
		if (theme !== undefined) {
			this.applyThemeSetting(parseThemeSetting(theme.value));
		}
		const verbosity = settings.find((setting) => setting.key === "verbosity");
		if (verbosity !== undefined) {
			this.verbosity = parseVerbosity(verbosity.value);
		}
		const hidden = settings.find((setting) => setting.key === "statusHide");
		if (hidden !== undefined && Array.isArray(hidden.value)) {
			this.statusHide = hidden.value.filter(
				(item): item is string => typeof item === "string",
			);
		}
	}

	async loadKeywords(generation: number): Promise<void> {
		const result = await this.connection
			.requireClient()
			.call("dalgona/keywords/list", {}, parseKeywordsResponse);
		if (generation !== this.connection.generation) return;
		this.keywords = result;
	}

	async matchKeywords(text: string): Promise<readonly KeywordMatch[]> {
		const threadId = this.host.activeThreadId();
		const params: JsonValue =
			threadId === null
				? { text, kind: "prompt" }
				: { threadId, text, kind: "prompt" };
		return this.connection
			.requireClient()
			.call("dalgona/keywords/match", params, parseKeywordMatches);
	}

	async saveModel(model: string, effort: string | null): Promise<boolean> {
		const opened = this.panelGeneration;
		const generation = this.connection.generation;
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
		try {
			await this.connection
				.requireClient()
				.call("config/batchWrite", { edits }, parseVoidResponse);
		} catch (error) {
			this.connection.reportFailure(
				"Unable to save model selection",
				error,
				() => void this.saveModel(model, effort),
			);
			return false;
		}
		this.selectedModel = model;
		try {
			await this.loadConfig(generation);
		} catch (error) {
			this.connection.reportFailure(
				"Unable to load configuration",
				error,
				() => void this.loadConfig(generation),
			);
		}
		this.closePanelIf(opened);
		return true;
	}

	async saveSettings(edits: readonly SettingEdit[]): Promise<boolean> {
		const opened = this.panelGeneration;
		const generation = this.connection.generation;
		try {
			await this.connection.requireClient().call(
				"config/batchWrite",
				{
					edits: edits.map((edit) => ({
						keyPath: edit.keyPath,
						value: edit.value,
						mergeStrategy: "replace",
					})),
				},
				parseVoidResponse,
			);
		} catch (error) {
			this.connection.reportFailure(
				"Unable to save settings",
				error,
				() => void this.saveSettings(edits),
			);
			return false;
		}
		const theme = edits.find((edit) => edit.keyPath === "theme");
		if (typeof theme?.value === "string") {
			this.applyThemeSetting(parseThemeSetting(theme.value));
		}
		try {
			await this.loadSettings(generation);
		} catch (error) {
			this.connection.reportFailure(
				"Unable to load settings",
				error,
				() => void this.loadSettings(generation),
			);
		}
		if (edits.some((edit) => edit.keyPath === "approval")) {
			this.connection.notices.notify(
				"info",
				"saved; open threads keep their approval and sandbox",
			);
		}
		this.closePanelIf(opened);
		return true;
	}
}
