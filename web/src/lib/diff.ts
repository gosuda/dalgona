export interface DiffLine {
	readonly kind: "add" | "del" | "hunk" | "meta" | "context" | "note";
	readonly text: string;
	readonly old: number | null;
	readonly new: number | null;
}

export type SplitDiffRow =
	| {
			readonly kind: "wide";
			readonly lineKind: "hunk" | "meta" | "note" | "more";
			readonly text: string;
	  }
	| {
			readonly kind: "pair";
			readonly left: DiffLine | null;
			readonly right: DiffLine | null;
	  };

interface Hunk {
	old: number;
	new: number;
	oldLeft: number;
	newLeft: number;
	readonly numbered: boolean;
	open: boolean;
}

const closed: Hunk = {
	old: 0,
	new: 0,
	oldLeft: 0,
	newLeft: 0,
	numbered: false,
	open: false,
};
const header = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;
const bodyKinds: ReadonlySet<DiffLine["kind"]> = new Set([
	"add",
	"del",
	"context",
	"note",
]);

export function parseDiff(diff: string): readonly DiffLine[] {
	const lines = diff.split("\n");
	if (lines[lines.length - 1] === "") {
		lines.pop();
	}
	const parsed: DiffLine[] = [];
	let hunk = closed;
	for (const text of lines) {
		const previous = parsed.at(-1);
		if (text.startsWith("@@")) {
			hunk = openHunk(text);
			parsed.push({ kind: "hunk", text, old: null, new: null });
		} else if (
			previous !== undefined &&
			bodyKinds.has(previous.kind) &&
			text.startsWith("\\")
		) {
			parsed.push({ kind: "note", text, old: null, new: null });
		} else if (!hunk.open) {
			parsed.push({ kind: "meta", text, old: null, new: null });
		} else {
			parsed.push(bodyLine(hunk, text));
		}
	}
	return parsed;
}

export function quoteRange(
	lines: readonly DiffLine[],
	from: number,
	to: number,
): {
	readonly side: "old" | "new";
	readonly lines: readonly DiffLine[];
} | null {
	const anchor = lines[from];
	if (!anchor || !lines[to]) return null;
	const side = anchor.kind === "del" ? "old" : "new";
	const selected: DiffLine[] = [];
	let previous: number | undefined;
	const end = Math.max(from, to);
	for (let i = Math.min(from, to); i <= end; i++) {
		const line = lines[i];
		if (
			!line ||
			line.kind === "hunk" ||
			line.kind === "meta" ||
			line.kind === "note"
		)
			return null;
		if ((line.kind === "del") !== (side === "old")) continue;
		const number = line[side];
		if (number === null || (previous !== undefined && number !== previous + 1))
			return null;
		selected.push(line);
		previous = number;
	}
	return { side, lines: selected };
}

export function numberDigits(lines: readonly DiffLine[]): number {
	let top = 0;
	for (const line of lines) {
		top = Math.max(top, line.old ?? 0, line.new ?? 0);
	}
	return top === 0 ? 0 : String(top).length;
}

export function toSplitDiff(
	lines: readonly (
		| DiffLine
		| {
				readonly kind: "more";
				readonly text: string;
				readonly old: null;
				readonly new: null;
		  }
	)[],
): readonly SplitDiffRow[] {
	const rows: SplitDiffRow[] = [];
	let index = 0;
	while (index < lines.length) {
		const line = lines[index];
		if (line === undefined) break;
		if (
			line.kind === "hunk" ||
			line.kind === "meta" ||
			line.kind === "note" ||
			line.kind === "more"
		) {
			rows.push({ kind: "wide", lineKind: line.kind, text: line.text });
			index += 1;
			continue;
		}
		if (line.kind === "context") {
			rows.push({ kind: "pair", left: line, right: line });
			index += 1;
			continue;
		}
		if (line.kind === "del") {
			const dels: DiffLine[] = [];
			while (index < lines.length && lines[index]?.kind === "del") {
				dels.push(lines[index] as DiffLine);
				index += 1;
			}
			const adds: DiffLine[] = [];
			while (index < lines.length && lines[index]?.kind === "add") {
				adds.push(lines[index] as DiffLine);
				index += 1;
			}
			const count = Math.max(dels.length, adds.length);
			for (let offset = 0; offset < count; offset += 1) {
				rows.push({
					kind: "pair",
					left: dels[offset] ?? null,
					right: adds[offset] ?? null,
				});
			}
			continue;
		}
		rows.push({ kind: "pair", left: null, right: line });
		index += 1;
	}
	return rows;
}

function openHunk(text: string): Hunk {
	const match = header.exec(text);
	const oldRange = match === null ? null : range(match[1], match[2]);
	const newRange = match === null ? null : range(match[3], match[4]);
	if (oldRange === null || newRange === null) {
		return { ...closed, open: true };
	}
	const [old, oldLeft] = oldRange;
	const [fresh, newLeft] = newRange;
	return {
		old,
		new: fresh,
		oldLeft,
		newLeft,
		numbered: true,
		open: oldLeft + newLeft > 0,
	};
}

function range(
	start: string | undefined,
	count: string | undefined,
): readonly [number, number] | null {
	const first = Number(start);
	const length = count === undefined ? 1 : Number(count);
	if (!Number.isSafeInteger(first + length) || (length > 0 && first < 1)) {
		return null;
	}
	return [first, length];
}

function bodyLine(hunk: Hunk, text: string): DiffLine {
	let line: DiffLine;
	if (text.startsWith("+")) {
		line = { kind: "add", text, old: null, new: takeNew(hunk) };
	} else if (text.startsWith("-")) {
		line = { kind: "del", text, old: takeOld(hunk), new: null };
	} else if (hunk.oldLeft > 0 && hunk.newLeft > 0) {
		line = { kind: "context", text, old: takeOld(hunk), new: takeNew(hunk) };
	} else {
		line = { kind: "context", text, old: null, new: null };
	}
	hunk.open = !hunk.numbered || hunk.oldLeft + hunk.newLeft > 0;
	return line;
}

function takeOld(hunk: Hunk): number | null {
	if (hunk.oldLeft === 0) return null;
	hunk.oldLeft--;
	return hunk.old++;
}

function takeNew(hunk: Hunk): number | null {
	if (hunk.newLeft === 0) return null;
	hunk.newLeft--;
	return hunk.new++;
}
