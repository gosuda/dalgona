import type { AppNotification } from "../types";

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
