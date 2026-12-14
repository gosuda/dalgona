import type { EffortPick } from "../types";

export interface EffortPicks {
	readonly turns: Readonly<Record<string, EffortPick>>;
	readonly seeds: Readonly<Record<string, EffortPick>>;
}

interface EffortView {
	readonly label: string;
	readonly level: string | null;
}

export const noEffortPicks: EffortPicks = { turns: {}, seeds: {} };

const autoEffort = "auto";

function turnKey(threadId: string, turnId: string): string {
	return `${threadId}\u0000${turnId}`;
}

export function withTurnPick(
	picks: EffortPicks,
	threadId: string,
	turnId: string,
	pick: EffortPick,
): EffortPicks {
	return {
		...picks,
		turns: { ...picks.turns, [turnKey(threadId, turnId)]: pick },
	};
}

export function withSeed(
	picks: EffortPicks,
	threadId: string,
	pick: EffortPick | null,
): EffortPicks {
	const { [threadId]: _, ...others } = picks.seeds;
	return {
		...picks,
		seeds: pick === null ? others : { ...others, [threadId]: pick },
	};
}

export function pickForTurn(
	picks: EffortPicks,
	threadId: string,
	turnId: string | null,
	running: boolean,
): EffortPick | null {
	if (!running) return null;
	const turn =
		turnId === null ? undefined : picks.turns[turnKey(threadId, turnId)];
	return turn ?? picks.seeds[threadId] ?? null;
}

export function effortView(
	configured: string | null,
	pick: EffortPick | null,
): EffortView | null {
	if (pick?.auto === true) {
		return {
			label: pick.effort === null ? autoEffort : `auto · ${pick.effort}`,
			level: pick.effort,
		};
	}
	const level = pick?.effort ?? configured;
	if (level === null) return null;
	return { label: level, level: level === autoEffort ? null : level };
}

export function isAutoView(view: EffortView): boolean {
	return view.label.startsWith(autoEffort);
}

export function pickableLevels(efforts: readonly string[]): readonly string[] {
	return efforts.filter((level) => level !== autoEffort);
}
