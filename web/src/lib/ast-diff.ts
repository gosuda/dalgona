import type { ASTDiffSummary, ASTSymbolDelta } from "./types";

export function hasStructuralDelta(
	summary: ASTDiffSummary | undefined,
): summary is ASTDiffSummary {
	if (summary === undefined) return false;
	return (
		summary.symbols.length > 0 ||
		summary.importsAdded.length > 0 ||
		summary.importsRemoved.length > 0 ||
		summary.callsChanged.length > 0
	);
}

export function shouldCollapseAstDiff(
	summary: ASTDiffSummary | undefined,
): boolean {
	return hasStructuralDelta(summary) && summary.collapseBody;
}

function plural(count: number, one: string, many: string): string {
	return `${count} ${count === 1 ? one : many}`;
}

export function formatAstDiffHeader(summary: ASTDiffSummary): string {
	let added = 0;
	let removed = 0;
	let sigChanged = 0;
	let bodyChanged = 0;
	for (const sym of summary.symbols) {
		if (sym.change === "added") added += 1;
		else if (sym.change === "removed") removed += 1;
		else if (sym.change === "signature") sigChanged += 1;
		else bodyChanged += 1;
	}
	const parts: string[] = [];
	if (added > 0) parts.push(`+${plural(added, "symbol", "symbols")}`);
	if (sigChanged > 0) parts.push(`~${plural(sigChanged, "sig", "sigs")}`);
	if (bodyChanged > 0) parts.push(`~${plural(bodyChanged, "body", "bodies")}`);
	if (removed > 0) parts.push(`-${plural(removed, "symbol", "symbols")}`);
	if (summary.importsAdded.length > 0) {
		parts.push(`+${plural(summary.importsAdded.length, "import", "imports")}`);
	}
	if (summary.importsRemoved.length > 0) {
		parts.push(
			`-${plural(summary.importsRemoved.length, "import", "imports")}`,
		);
	}
	if (summary.callsChanged.length > 0) {
		parts.push(`${plural(summary.callsChanged.length, "call", "calls")}`);
	}
	if (parts.length === 0) {
		return plural(summary.changedLines, "changed line", "changed lines");
	}
	return parts.join(" · ");
}

export function formatSymbolDelta(delta: ASTSymbolDelta): string {
	const prefix =
		delta.change === "added" ? "+" : delta.change === "removed" ? "-" : "~";
	const sig =
		delta.signatureBefore && delta.signatureAfter
			? ` (${delta.signatureBefore} -> ${delta.signatureAfter})`
			: delta.signatureAfter
				? ` (${delta.signatureAfter})`
				: "";
	const loc = delta.line > 0 ? ` L${delta.line}` : "";
	return `${prefix} ${delta.kind} ${delta.name}${sig}${loc}`;
}
