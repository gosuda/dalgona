export interface DiffLine {
	readonly kind: "add" | "del" | "hunk" | "meta" | "context" | "note";
	readonly text: string;
	readonly old: number | null;
	readonly new: number | null;
}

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

export function numberDigits(lines: readonly DiffLine[]): number {
	let top = 0;
	for (const line of lines) {
		top = Math.max(top, line.old ?? 0, line.new ?? 0);
	}
	return top === 0 ? 0 : String(top).length;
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
