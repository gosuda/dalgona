<script lang="ts">
import { graphemeBoundaries } from "#lib/text/graphemes.ts";
import type { KeywordMatch } from "#lib/types.ts";

interface Props {
	readonly text: string;
	readonly matches: readonly KeywordMatch[];
}

interface Piece {
	readonly key: string;
	readonly value: string;
	readonly marked: boolean;
}

let { text, matches }: Props = $props();

function boundary(bytes: Uint8Array, offset: number): boolean {
	return (
		Number.isInteger(offset) &&
		offset >= 0 &&
		offset <= bytes.length &&
		((bytes[offset] ?? 0) & 0xc0) !== 0x80
	);
}

function spansHold(
	source: string,
	bytes: Uint8Array,
	found: readonly KeywordMatch[],
): boolean {
	if (!source.isWellFormed()) return false;
	let cursor = 0;
	for (const { byteRange } of found) {
		const { start, end } = byteRange;
		if (start < cursor || end <= start) return false;
		if (!boundary(bytes, start) || !boundary(bytes, end)) return false;
		cursor = end;
	}
	return true;
}

function pieces(
	source: string,
	found: readonly KeywordMatch[],
): readonly Piece[] {
	const bytes = new TextEncoder().encode(source);
	if (!spansHold(source, bytes, found)) {
		return [{ key: "t0", value: source, marked: false }];
	}
	const decoder = new TextDecoder();
	const edges = graphemeBoundaries(source);
	const out: Piece[] = [];
	let byte = 0;
	let units = 0;
	const unit = (offset: number) => {
		units += decoder.decode(bytes.subarray(byte, offset)).length;
		byte = offset;
		return units;
	};
	let edge = 0;
	let cursor = 0;
	for (const { byteRange } of found) {
		const from = unit(byteRange.start);
		const to = unit(byteRange.end);
		while ((edges[edge + 1] ?? Infinity) <= from) edge++;
		const start = Math.max(cursor, edges[edge] ?? 0);
		while ((edges[edge] ?? source.length) < to) edge++;
		const end = edges[edge] ?? source.length;
		if (end <= start) continue;
		if (start > cursor) {
			out.push({
				key: `t${cursor}`,
				value: source.slice(cursor, start),
				marked: false,
			});
		}
		out.push({
			key: `k${start}`,
			value: source.slice(start, end),
			marked: true,
		});
		cursor = end;
	}
	if (cursor < source.length) {
		out.push({
			key: `t${cursor}`,
			value: source.slice(cursor),
			marked: false,
		});
	}
	return out;
}

const parts = $derived(pieces(text, matches));
</script>

{#each parts as part (part.key)}
	{#if part.marked}
		<mark class="keyword">{part.value}</mark>
	{:else}
		{part.value}
	{/if}
{/each}

<style>
	.keyword {
		background: none;
		color: inherit;
		font-weight: 650;
		text-decoration: underline;
		text-decoration-thickness: 2px;
		text-underline-offset: 0.2em;
	}
</style>
