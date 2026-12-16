import { countLabel } from "#lib/labels.ts";
import { approvalText } from "#lib/text/display.ts";
import type { TranscriptItem } from "#lib/types.ts";

const verbosityLevels = ["low", "medium", "high"] as const;

export type Verbosity = (typeof verbosityLevels)[number];

export interface RowPresentation {
	readonly mode: "full" | "line" | "tail";
	readonly tailLines: number;
}

export type ToolItem = Extract<
	TranscriptItem,
	{ readonly kind: "commandExecution" | "fileChange" | "toolCall" }
>;

type Call = Extract<ToolItem, { kind: "toolCall" }>;

export const fullPresentation: RowPresentation = { mode: "full", tailLines: 0 };
const linePresentation: RowPresentation = { mode: "line", tailLines: 0 };
const thinkingTail: RowPresentation = { mode: "tail", tailLines: 1 };
export const diffLines = 24;

export function parseVerbosity(value: unknown): Verbosity {
	return verbosityLevels.find((level) => level === value) ?? "medium";
}

export function isToolItem(item: TranscriptItem): item is ToolItem {
	return (
		item.kind === "commandExecution" ||
		item.kind === "fileChange" ||
		item.kind === "toolCall"
	);
}

export function isPrivateAsk(
	item: TranscriptItem,
): item is Call & { readonly name: "ask" } {
	return item.kind === "toolCall" && item.name === "ask";
}

export function presentRow(
	item: TranscriptItem,
	level: Verbosity,
	live: boolean,
): RowPresentation {
	if (isToolItem(item)) return linePresentation;
	if (item.kind !== "reasoning" || level === "high") return fullPresentation;
	return live ? thinkingTail : linePresentation;
}

export function isLiveItem(item: TranscriptItem): boolean {
	if (isToolItem(item)) return item.status === "inProgress";
	return (
		(item.kind === "agentMessage" || item.kind === "reasoning") &&
		!item.complete
	);
}

export function toolArguments(item: Call): string {
	if (isPrivateAsk(item) || item.arguments === null) return "";
	const args = item.arguments;
	if (typeof args === "object" && "omitted" in args) {
		const { omitted } = args;
		if (omitted === "Arguments unavailable") return omitted;
	}
	if (item.name === "eval" && typeof args === "object" && "code" in args) {
		const { code } = args;
		if (typeof code === "string") return approvalText(code);
	}
	return approvalText(JSON.stringify(args, null, 2));
}

const pathTools: Readonly<Record<string, true>> = {
	read: true,
	read_file: true,
	list: true,
	list_dir: true,
	glob: true,
	grep: true,
	find: true,
};

export function toolTarget(item: ToolItem): string {
	if (item.kind === "fileChange") {
		const path = item.changes[0]?.path ?? item.decline?.paths[0];
		return path ? approvalText(path) : "";
	}
	if (item.kind !== "toolCall" || !Object.hasOwn(pathTools, item.name))
		return "";
	const args = item.arguments;
	if (!args || typeof args !== "object" || !("path" in args)) return "";
	if ("omitted" in args) return "";
	const { path } = args;
	return typeof path === "string" ? approvalText(path) : "";
}

function changeCounts(item: Extract<ToolItem, { kind: "fileChange" }>): string {
	const files = item.changes.length || item.decline?.paths.length;
	const count = files ? countLabel(files, "file", "files") : "";
	if (!item.changes.length) return count;
	let added = 0;
	let removed = 0;
	for (const change of item.changes) {
		if (change.additions === undefined || change.deletions === undefined)
			return count;
		added += change.additions;
		removed += change.deletions;
	}
	return `${count} · +${added} −${removed}`;
}

export function toolProgress(item: ToolItem): string {
	if (isPrivateAsk(item)) return "";
	if (item.kind === "fileChange") return changeCounts(item);
	if (item.spill) return countLabel(item.spill.bytes, "byte", "bytes");
	if (!item.output) return "";
	const lines =
		countNewlines(item.output) + Number(!item.output.endsWith("\n"));
	const label = countLabel(lines, "line", "lines");
	return item.kind === "commandExecution" && item.outputTruncated
		? `${label} shown`
		: label;
}

function diagnosticSource(item: ToolItem): string | undefined {
	if (item.kind === "fileChange") return item.decline?.reason;
	if (isPrivateAsk(item) || item.spill) return undefined;
	if (item.kind === "commandExecution")
		return item.outputTruncated ? undefined : item.output;
	for (const match of item.output.matchAll(/[^\r\n]+/gu)) {
		if (!anchorLine.test(match[0]) && /\S/u.test(match[0])) return match[0];
	}
	return undefined;
}

export function firstDiagnostic(item: ToolItem): string {
	if (item.status !== "failed" && item.status !== "declined") return "";
	const line = diagnosticSource(item)?.match(/(\S[^\r\n]{0,159})([^\r\n])?/u);
	if (!line?.[1]) return "";
	return approvalText(line[1]) + (line[2] ? "…" : "");
}

function previousLineStart(body: string, lineStart: number): number {
	return lineStart < 2 ? 0 : body.lastIndexOf("\n", lineStart - 2) + 1;
}

function countNewlines(body: string): number {
	let total = 0;
	for (let at = body.indexOf("\n"); at >= 0; at = body.indexOf("\n", at + 1)) {
		total += 1;
	}
	return total;
}

export function lastLines(
	text: string,
	count: number,
): { readonly text: string; readonly total: number } {
	const body = text.endsWith("\n") ? text.slice(0, -1) : text;
	let tailStart = body.lastIndexOf("\n") + 1;
	for (let kept = 1; kept < count && tailStart > 0; kept += 1) {
		tailStart = previousLineStart(body, tailStart);
	}
	return { text: body.slice(tailStart), total: countNewlines(body) + 1 };
}

const anchorLine =
	/^\[.*\S(?:#[0-9A-F]{4}(?:[0-9A-F]{4})?|@r[0-9a-f]{32}\.[0-9a-z]+)\]$/u;

export function tailoredOutput(text: string): string {
	return text
		.split("\n")
		.filter((line) => !anchorLine.test(line))
		.join("\n");
}
