import type { TokenUsage } from "./types";

export const folderGlyph = "\u{F0256}";
export const queueGlyph = "\u{F051F}";

const effortGlyphs: readonly string[] = [
	"\u{F0873}",
	"\u{F0875}",
	"\u{F029A}",
	"\u{F0874}",
];

export interface ApprovalGlyphs {
	readonly ask: string;
	readonly auto: string;
	readonly yolo: string;
	readonly [mode: string]: string | undefined;
}

export const approvalGlyphs: ApprovalGlyphs = {
	ask: "\u{F0E47}",
	auto: "\u{F167A}",
	yolo: "\u{F0238}",
};

export function contextFraction(usage: TokenUsage): number | null {
	const window = usage.contextWindow;
	if (window === null || window <= 0) {
		return null;
	}
	const estimated = usage.estimatedContextTokens;
	const last = usage.last;
	const used =
		estimated !== null
			? estimated
			: last.inputTokens +
				last.cachedInputTokens +
				last.cacheWriteInputTokens +
				last.outputTokens;
	return Math.min(1, Math.max(0, used / window));
}

export function moonGlyph(fraction: number): string {
	return String.fromCodePoint(0xe38d + Math.round(fraction * 14));
}

export function effortGlyph(rank: number, levels: number): string {
	const intervals = Math.max(1, levels - 1);
	return effortGlyphs[Math.round((rank * 3) / intervals)] ?? "";
}
