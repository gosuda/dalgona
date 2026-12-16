import { type Match, rank } from "./completion";

export interface Ranked<T> {
	readonly item: T;
	readonly match: Match;
}

export function rankItems<T>(
	query: string,
	items: readonly T[],
	fields: (item: T) => readonly string[],
	limit: number = 0,
): Ranked<T>[] {
	const candidates = items.map((item) => ({
		fields: fields(item),
	}));
	return rank(query, candidates, limit).flatMap((match) => {
		const item = items[match.index];
		return item === undefined ? [] : [{ item, match }];
	});
}
