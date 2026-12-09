import { type ShellRun, shellOutput, shellText } from "../attachments";
import { threadTitle } from "../labels";
import {
	type AttentionKind,
	attentionTexts,
	type DesktopNotifications,
	desktopState,
	notificationPermission,
	visibilityState,
} from "../notifications";
import type {
	AppNotification,
	Notice,
	NoticeAction,
	NoticeTone,
	RetryWait,
	ThreadSummary,
	TranscriptItem,
	TranscriptState,
} from "../types";
import { parseCommandExecResponse } from "../validation";
import { errorMessage, type RpcPort } from "./connection.svelte";

const MAX_NOTICES = 5;
const SHELL_TIMEOUT_MS = 120000;
const SHELL_OUTPUT_BYTES = 65536;

export type Effect<K extends AppNotification["type"]> = (
	notification: Extract<AppNotification, { readonly type: K }>,
) => void;

export const effectKinds = [
	"threadStarted",
	"threadStatus",
	"threadName",
	"advisorNote",
	"requestResolved",
	"requestWarning",
	"retryWait",
	"tokenUsage",
	"fileChangesUpdated",
	"loginCompleted",
] as const;

export type EffectKind = (typeof effectKinds)[number];

export const reducerKinds = [
	"turnStarted",
	"turnCompleted",
	"itemStarted",
	"itemCompleted",
	"delta",
	"error",
	"plan",
	"childSpawned",
	"toolJudged",
	"turnJudged",
] as const;

export type ReducerKind = (typeof reducerKinds)[number];

export const _everyNotificationListed: [
	Exclude<AppNotification["type"], EffectKind | ReducerKind>,
] extends [never]
	? true
	: never = true;

export type Effects = { readonly [K in EffectKind]: Effect<K> };

export function isEffectKind(
	type: AppNotification["type"],
): type is EffectKind {
	return (effectKinds as readonly string[]).includes(type);
}

function shellArgv(command: string, platformFamily: string | null): string[] {
	return platformFamily === "windows"
		? ["cmd", "/C", command]
		: ["sh", "-c", command];
}

export async function runShellCommand(
	rpc: RpcPort,
	platformFamily: string | null,
	n: number,
	cwd: string,
	command: string,
): Promise<{
	readonly item: Extract<TranscriptItem, { readonly kind: "commandExecution" }>;
	readonly run: ShellRun | null;
}> {
	const id = `shell-${n}`;
	const started = Date.now();
	try {
		const result = await rpc.call(
			"command/exec",
			{
				command: shellArgv(command, platformFamily),
				cwd,
				timeoutMs: SHELL_TIMEOUT_MS,
				outputBytesCap: SHELL_OUTPUT_BYTES,
			},
			parseCommandExecResponse,
		);
		const { output, lines } = shellOutput(result.stdout, result.stderr);
		return {
			item: {
				kind: "commandExecution",
				id,
				command,
				output,
				status: result.exitCode === 0 ? "completed" : "failed",
				exitCode: result.exitCode,
				durationMs: Date.now() - started,
			},
			run: {
				n,
				exitCode: result.exitCode,
				lines,
				text: shellText(command, result.exitCode, output),
			},
		};
	} catch (error) {
		return {
			item: {
				kind: "commandExecution",
				id,
				command,
				output: errorMessage(error),
				status: "failed",
				exitCode: null,
				durationMs: Date.now() - started,
			},
			run: null,
		};
	}
}

export function pushNoticeList(
	notices: readonly Notice[],
	id: number,
	tone: NoticeTone,
	text: string,
	actions: readonly NoticeAction[],
): readonly Notice[] {
	const kept = notices.filter((notice) => notice.text !== text);
	return [...kept, { id, tone, text, actions }].slice(-MAX_NOTICES);
}

export function deliverAttentionNotification(
	kind: AttentionKind,
	threadId: string,
	threads: readonly ThreadSummary[],
): DesktopNotifications {
	const permission = notificationPermission();
	const state = desktopState(permission);
	if (permission !== "granted" || visibilityState() !== "hidden") {
		return state;
	}
	const thread = threads.find((entry) => entry.id === threadId);
	try {
		new Notification(attentionTexts[kind], {
			body: thread === undefined ? threadId : threadTitle(thread),
			tag: threadId,
		});
		return state;
	} catch {
		return "unsupported";
	}
}

export function collectHistoryTexts(
	transcript: TranscriptState,
	sentTexts: readonly string[],
): readonly string[] {
	const texts: string[] = [];
	const prompts = transcript.items.flatMap((item) =>
		item.kind === "userMessage" ? [item.text] : [],
	);
	for (const text of prompts) {
		if (text !== "" && texts[texts.length - 1] !== text) texts.push(text);
	}
	for (const text of sentTexts) {
		if (text !== "" && !texts.includes(text)) texts.push(text);
	}
	return texts;
}

export function nextRetryWaits(
	retryWaits: Readonly<Record<string, RetryWait>>,
	threadId: string,
	turnId: string,
	remainingMs: number,
): Readonly<Record<string, RetryWait>> {
	const { [threadId]: _, ...others } = retryWaits;
	return remainingMs > 0
		? { ...others, [threadId]: { turnId, remainingMs } }
		: others;
}
