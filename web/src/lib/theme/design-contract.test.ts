import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, test } from "vitest";
import { contrastRatio } from "./contrast";
import {
	concreteThemes,
	contrastRules,
	type Hex,
	huePair,
	hues,
	palette,
} from "./palette";
import { scale } from "./scale";
import { tokenCss } from "./theme";

interface DesignRow {
	readonly cells: readonly string[];
}

interface DesignTable {
	readonly heading: string;
	readonly columns: readonly string[];
	readonly rows: readonly DesignRow[];
}

const designMarkdown = readFileSync(
	fileURLToPath(new URL("../../../../DESIGN.md", import.meta.url)),
	"utf8",
);

const NUMBER =
	/(?<![A-Za-z0-9_.-])(-?\d+(?:\.\d+)?)(?:\s*)(px|ms|s|ch|rem|em|%)?/g;
const CURVE_CALL = /cubic-bezier\([^)]*\)/g;
const TOLERANCE = 0.000001;

function isTableLine(line: string): boolean {
	return line.trimStart().startsWith("|");
}

function isSeparatorRow(cells: readonly string[]): boolean {
	return cells.every((cell) => /^:?-+:?$/.test(cell));
}

function splitRow(line: string): string[] {
	const trimmed = line.trim();
	const body = trimmed.startsWith("|") ? trimmed.slice(1) : trimmed;
	const end =
		body.endsWith("|") && !body.endsWith("\\|") ? body.length - 1 : body.length;
	const cells: string[] = [];
	let current = "";
	let inTicks = false;
	for (let index = 0; index < end; index += 1) {
		const char = body[index];
		if (char === "\\" && body[index + 1] === "|") {
			current += "|";
			index += 1;
			continue;
		}
		if (char === "`") {
			inTicks = !inTicks;
			continue;
		}
		if (char === "|" && !inTicks) {
			cells.push(current);
			current = "";
			continue;
		}
		current += char;
	}
	cells.push(current);
	return cells.map((cell) => {
		const trimmedCell = cell.trim();
		return trimmedCell.startsWith("`") && trimmedCell.endsWith("`")
			? trimmedCell.slice(1, -1)
			: trimmedCell;
	});
}

function parseDesignTables(markdown: string): readonly DesignTable[] {
	const tables: { heading: string; table: DesignTable }[] = [];
	let heading = "";
	const lines = markdown.split("\n");
	for (let index = 0; index < lines.length; index += 1) {
		const line = lines[index] as string;
		const headingMatch = line.match(/^#{1,6}\s+(.*\S)\s*$/);
		if (headingMatch) {
			heading = headingMatch[1] ?? "";
			continue;
		}
		if (!isTableLine(line)) {
			continue;
		}
		const block: string[] = [];
		while (index < lines.length && isTableLine(lines[index] as string)) {
			block.push(lines[index] as string);
			index += 1;
		}
		index -= 1;
		const [header, separator, ...dataRows] = block;
		if (
			header === undefined ||
			separator === undefined ||
			dataRows.length === 0
		) {
			throw new Error(
				`malformed table under "${heading}": needs a header, a separator and at least one row`,
			);
		}
		const columns = splitRow(header);
		if (!isSeparatorRow(splitRow(separator))) {
			throw new Error(
				`malformed table under "${heading}": missing separator row`,
			);
		}
		if (columns.some((column) => column === "")) {
			throw new Error(`malformed table under "${heading}": empty header cell`);
		}
		const rows: DesignRow[] = [];
		for (const rowLine of dataRows) {
			const cells = splitRow(rowLine);
			if (cells.length !== columns.length) {
				throw new Error(
					`malformed table under "${heading}": row has ${cells.length} cells, expected ${columns.length}`,
				);
			}
			if (cells.some((cell) => cell === "")) {
				throw new Error(`malformed table under "${heading}": empty data cell`);
			}
			rows.push({ cells });
		}
		if (rows.length === 0) {
			throw new Error(`malformed table under "${heading}": no data rows`);
		}
		tables.push({
			heading,
			table: { heading, columns, rows },
		});
	}
	const identities = new Set<string>();
	for (const { table } of tables) {
		const identity = `${table.heading}\n${table.columns.join("\n")}`;
		if (identities.has(identity)) {
			throw new Error(`duplicate table identity under "${table.heading}"`);
		}
		identities.add(identity);
	}
	return tables.map(({ table }) => table);
}

function kebab(name: string): string {
	return name.replace(/([a-z])([A-Z0-9])/g, "$1-$2").toLowerCase();
}

function findTable(
	tables: readonly DesignTable[],
	heading: string,
): DesignTable {
	const matches = tables.filter((table) => table.heading === heading);
	if (matches.length !== 1) {
		throw new Error(
			`expected exactly one table under "${heading}", found ${matches.length}`,
		);
	}
	return matches[0] as DesignTable;
}

function unitMatches(found: string, expected: string): boolean {
	if (found === expected) return true;
	if (
		(found === "" || found === "px") &&
		(expected === "" || expected === "px")
	) {
		return true;
	}
	return false;
}

function columnIndex(table: DesignTable, name: string): number {
	const index = table.columns.indexOf(name);
	if (index === -1) {
		throw new Error(`table under "${table.heading}" has no "${name}" column`);
	}
	return index;
}

function cellAt(table: DesignTable, row: DesignRow, name: string): string {
	const value = row.cells[columnIndex(table, name)];
	if (value === undefined) {
		throw new Error(`table under "${table.heading}" row missing "${name}"`);
	}
	return value;
}
function numbersIn(text: string): { value: number; unit: string }[] {
	const found: { value: number; unit: string }[] = [];
	for (const match of text.matchAll(NUMBER)) {
		const unit = match[2] ?? "";
		found.push({ value: Number(match[1]), unit });
	}
	return found;
}

function valuesEqual(found: number, expected: number): boolean {
	return Math.abs(found - expected) <= TOLERANCE;
}

function extractFromCell(cell: string, expected: ParsedTokenValue): boolean {
	if (expected.ratio !== undefined) {
		return cell.replace(/\s+/g, "").includes(expected.ratio);
	}
	if (expected.curve !== undefined) {
		for (const match of cell.matchAll(CURVE_CALL)) {
			try {
				if (tokenValueEquals(parseTokenValue(match[0]), expected)) {
					return true;
				}
			} catch {}
		}
		return false;
	}
	return numbersIn(cell).some(
		(found) =>
			valuesEqual(found.value, expected.value) &&
			unitMatches(found.unit, expected.unit),
	);
}

interface ParsedTokenValue {
	readonly value: number;
	readonly unit: string;
	readonly raw: string;
	readonly literal?: string;
	readonly ratio?: string;
	readonly curve?: readonly [number, number, number, number];
}

function parseTokenValue(raw: string): ParsedTokenValue {
	const trimmed = raw.trim();
	const ratioMatch = trimmed.match(
		/^(-?\d+(?:\.\d+)?)\s*\/\s*(-?\d+(?:\.\d+)?)$/,
	);
	if (ratioMatch !== null) {
		const numerator = Number(ratioMatch[1]);
		const denominator = Number(ratioMatch[2]);
		if (denominator === 0) {
			throw new Error(`cannot parse token value "${raw}": zero denominator`);
		}
		return {
			value: numerator / denominator,
			unit: "",
			raw: trimmed,
			ratio: `${ratioMatch[1]}/${ratioMatch[2]}`,
		};
	}
	const curveMatch = trimmed.match(
		/^cubic-bezier\(\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*\)$/,
	);
	if (curveMatch !== null) {
		const points: readonly [number, number, number, number] = [
			Number(curveMatch[1]),
			Number(curveMatch[2]),
			Number(curveMatch[3]),
			Number(curveMatch[4]),
		];
		if (points[0] < 0 || points[0] > 1 || points[2] < 0 || points[2] > 1) {
			throw new Error(
				`cannot parse token value "${raw}": cubic-bezier x coordinates must lie in [0, 1]`,
			);
		}
		return {
			value: 0,
			unit: "",
			raw: trimmed,
			curve: points,
		};
	}
	const numeric = trimmed.match(/^(-?\d+(?:\.\d+)?)(px|ms|s|ch|rem|em|%)?$/);
	if (numeric !== null) {
		return {
			value: Number(numeric[1]),
			unit: numeric[2] ?? "",
			raw: trimmed,
		};
	}
	const found = numbersIn(trimmed);
	const [first] = found;
	if (
		first !== undefined &&
		found.length === 1 &&
		trimmed === `${first.value}${first.unit}`
	) {
		return { value: first.value, unit: first.unit, raw: trimmed };
	}
	if (/^[a-zA-Z-]+$/.test(trimmed)) {
		return { value: 0, unit: "", raw: trimmed, literal: trimmed };
	}
	throw new Error(`cannot parse token value "${raw}"`);
}

function tokenValueEquals(
	found: ParsedTokenValue,
	expected: ParsedTokenValue,
): boolean {
	if (found.literal !== undefined || expected.literal !== undefined) {
		return (
			found.literal !== undefined &&
			expected.literal !== undefined &&
			found.literal.toLowerCase() === expected.literal.toLowerCase()
		);
	}
	if (found.curve !== undefined || expected.curve !== undefined) {
		if (found.curve === undefined || expected.curve === undefined) {
			return false;
		}
		const foundCurve = found.curve;
		const expectedCurve = expected.curve;
		return foundCurve.every((point, index) =>
			valuesEqual(point, expectedCurve[index] as number),
		);
	}
	return (
		found.unit === expected.unit &&
		Math.abs(found.value - expected.value) <= TOLERANCE
	);
}

const tables = parseDesignTables(designMarkdown);
const scaleTable = findTable(tables, "Scale");
const bindingsTable = findTable(tables, "Component token bindings");

const scaleRows = scaleTable.rows.map((row) => ({
	token: cellAt(scaleTable, row, "Token"),
	property: cellAt(scaleTable, row, "CSS custom property"),
	value: cellAt(scaleTable, row, "Value"),
}));

const bindingRows = bindingsTable.rows.map((row) => ({
	token: cellAt(bindingsTable, row, "Token"),
	property: cellAt(bindingsTable, row, "CSS property"),
	citation: cellAt(bindingsTable, row, "Existing value or expression"),
}));

const valueTables = tables.filter(
	(table) =>
		table.heading !== "Scale" && table.heading !== "Component token bindings",
);
const partTables = valueTables.filter((table) =>
	table.columns.includes("Part"),
);
for (const used of [scaleTable, bindingsTable, ...partTables]) {
	if (new Set(used.columns).size !== used.columns.length) {
		throw new Error(`duplicate header cells in table under "${used.heading}"`);
	}
}
const BROWSER_TABLE_HEADINGS = new Set(["Browser controls", "Browser cards"]);
const COLUMN_ORDER = [
	"Geometry",
	"Type",
	"Colour",
	"Browser",
	"Terminal",
	"Property",
];

function cellsContaining(
	table: DesignTable,
	cells: readonly string[],
	expected: ParsedTokenValue,
): boolean {
	return COLUMN_ORDER.some((column) => {
		const index = table.columns.indexOf(column);
		const cell = index === -1 ? undefined : cells[index];
		return cell !== undefined && extractFromCell(cell, expected);
	});
}

const componentRowNames = new Set(
	partTables.flatMap((table) =>
		table.rows.map((row) => cellAt(table, row, "Part")),
	),
);

function rowCandidates(
	descriptor: string,
	expected: ParsedTokenValue,
): { table: DesignTable; cells: readonly string[] }[] {
	const named = new Set<string>();
	const collect = (text: string): void => {
		const trimmedText = text.trim();
		if (trimmedText === "") return;
		if (componentRowNames.has(trimmedText)) named.add(trimmedText);
		const comma = trimmedText.lastIndexOf(",");
		if (comma !== -1) collect(trimmedText.slice(0, comma));
		const space = trimmedText.search(/\s+\S+$/);
		if (space !== -1) collect(trimmedText.slice(0, space));
	};
	collect(descriptor);
	if (named.size > 0) {
		const matches: { table: DesignTable; cells: readonly string[] }[] = [];
		for (const name of named) {
			for (const table of partTables) {
				const partIndex = columnIndex(table, "Part");
				for (const row of table.rows) {
					if (row.cells[partIndex] === name) {
						matches.push({ table, cells: row.cells });
					}
				}
			}
		}
		const containing = matches.filter((match) =>
			cellsContaining(match.table, match.cells, expected),
		);
		const pool = containing.length > 0 ? containing : matches;
		const browser = pool.filter((match) =>
			BROWSER_TABLE_HEADINGS.has(match.table.heading),
		);
		return browser.length > 0 ? browser : pool;
	}
	const words = descriptor.toLowerCase().split(/\s+/).filter(Boolean);
	const phrase = words.join(" ");
	const matches: { table: DesignTable; cells: readonly string[] }[] = [];
	for (const table of valueTables) {
		const scope =
			`${table.heading} ${table.rows.map((row) => row.cells.join(" ")).join(" ")}`.toLowerCase();
		if (!words.every((word) => scope.includes(word))) continue;
		if (!scope.includes(phrase)) continue;
		for (const row of table.rows) {
			if (!cellsContaining(table, row.cells, expected)) continue;
			matches.push({ table, cells: row.cells });
		}
	}
	return matches;
}

function resolveBindingValue(
	token: string,
	citation: string,
): ParsedTokenValue {
	const valueMatch = citation.match(/,\s*([^,]+)$/);
	if (valueMatch === null) {
		throw new Error(`binding "${token}" citation has no value: "${citation}"`);
	}
	const valueText = (valueMatch[1] ?? "").trim();
	const expected = parseTokenValue(valueText);
	const descriptor = citation
		.slice(0, citation.length - valueMatch[0].length)
		.trim();
	const candidates = rowCandidates(descriptor, expected);
	if (candidates.length !== 1) {
		throw new Error(
			`binding "${token}" citation resolves to ${candidates.length} rows: "${citation}"`,
		);
	}
	const [candidate] = candidates;
	if (candidate === undefined) {
		throw new Error(
			`binding "${token}" citation resolved no row: "${citation}"`,
		);
	}
	const { table, cells } = candidate;
	for (const name of COLUMN_ORDER) {
		const index = table.columns.indexOf(name);
		const cell = index === -1 ? undefined : cells[index];
		if (cell !== undefined && extractFromCell(cell, expected)) {
			return expected;
		}
	}
	throw new Error(
		`binding "${token}" value ${valueText} not found in row under "${table.heading}"`,
	);
}

const scaleByToken = new Map(scaleRows.map((row) => [row.token, row]));
const bindingByToken = new Map(bindingRows.map((row) => [row.token, row]));
const runtimeScale: Readonly<Record<string, string>> = scale;
const css = tokenCss();

function requireScale(token: string): string {
	const value = runtimeScale[token];
	if (value === undefined) {
		throw new Error(`scale.${token} missing`);
	}
	return value;
}

describe("design contract: Scale table", () => {
	test("every Scale row is an exported token with the table value", () => {
		for (const row of scaleRows) {
			const exported = requireScale(row.token);
			expect(exported, `scale.${row.token} missing`).toBeDefined();
			const expected = parseTokenValue(row.value);
			const found = parseTokenValue(exported);
			expect(
				tokenValueEquals(found, expected),
				`scale.${row.token} value ${exported} != ${row.value}`,
			).toBe(true);
			expect(row.property).toBe(`--${kebab(row.token)}`);
			expect(css).toContain(`${row.property}:${exported};`);
		}
	});

	test("every exported scale token appears in the Scale or bindings table", () => {
		const tableTokens = new Set([
			...scaleByToken.keys(),
			...bindingByToken.keys(),
		]);
		const typeTableTokens = new Set(["faceTitle", "faceText", "faceMono"]);
		for (const token of Object.keys(runtimeScale)) {
			if (typeTableTokens.has(token)) continue;
			expect(
				tableTokens.has(token),
				`scale.${token} has no DESIGN.md token row`,
			).toBe(true);
		}
	});

	test("no duplicate token rows in either table", () => {
		expect(scaleByToken.size).toBe(scaleRows.length);
		expect(bindingByToken.size).toBe(bindingRows.length);
	});
});

describe("design contract: Component token bindings", () => {
	test("every binding resolves to its cited component value", () => {
		for (const row of bindingRows) {
			const expected = resolveBindingValue(row.token, row.citation);
			const exported = requireScale(row.token);
			expect(exported, `scale.${row.token} missing`).toBeDefined();
			const found = parseTokenValue(exported);
			expect(
				tokenValueEquals(found, expected),
				`scale.${row.token} value ${exported} != ${row.citation}`,
			).toBe(true);
			expect(row.property).toBe(`--${kebab(row.token)}`);
			expect(css).toContain(`${row.property}:${exported};`);
		}
	});

	test("negative control: a mutated table cell is detected", () => {
		const mutated = designMarkdown.replace(
			"|`space5`|`--space-5`|Button inline padding and Card padding, 20px|",
			"|`space5`|`--space-5`|Button inline padding and Card padding, 21px|",
		);
		expect(mutated).not.toBe(designMarkdown);
		const mutatedTables = parseDesignTables(mutated);
		const mutatedBindings = findTable(
			mutatedTables,
			"Component token bindings",
		);
		const mutatedRow = mutatedBindings.rows.find(
			(row) => row.cells[0] === "space5",
		);
		expect(mutatedRow).toBeDefined();
		if (mutatedRow === undefined) {
			throw new Error("space5 row missing from mutated bindings");
		}
		const citation = cellAt(
			mutatedBindings,
			mutatedRow,
			"Existing value or expression",
		);
		expect(() => resolveBindingValue("space5", citation)).toThrow(
			/not found in row|component rows/,
		);
	});

	test("negative control: a mutated runtime value is detected", () => {
		const mutatedScale = { ...runtimeScale, space5: "21px" };
		const expected = resolveBindingValue(
			"space5",
			"Button inline padding and Card padding, 20px",
		);
		const found = parseTokenValue(mutatedScale.space5);
		expect(Math.abs(found.value - expected.value)).toBeGreaterThan(TOLERANCE);
	});
});

function mediaBlock(source: string, condition: string): string {
	const needle = `@media ${condition}{`;
	const start = source.indexOf(needle);
	if (start === -1) {
		throw new Error(`missing media rule: ${needle}`);
	}
	let depth = 0;
	const bodyStart = start + needle.length;
	for (
		let index = start + needle.length - 1;
		index < source.length;
		index += 1
	) {
		const char = source[index];
		if (char === "{") depth += 1;
		if (char === "}") {
			depth -= 1;
			if (depth === 0) {
				return source.slice(bodyStart, index);
			}
		}
	}
	throw new Error(`unterminated media rule: ${needle}`);
}

function blendHex(fg: Hex, bg: Hex, alpha: number): Hex {
	const channel = (offset: number): string => {
		const f = Number.parseInt(fg.slice(offset, offset + 2), 16);
		const b = Number.parseInt(bg.slice(offset, offset + 2), 16);
		return Math.round(alpha * f + (1 - alpha) * b)
			.toString(16)
			.padStart(2, "0");
	};
	return `#${channel(1)}${channel(3)}${channel(5)}`;
}

describe("design contract: token parsing controls", () => {
	test("parses signed negative decimals and cubic-bezier curves strictly", () => {
		const negative = parseTokenValue("-0.022em");
		expect(negative.value).toBeCloseTo(-0.022, 6);
		expect(negative.unit).toBe("em");
		expect(numbersIn("tracking -0.015em and 0.01em")).toEqual([
			{ value: -0.015, unit: "em" },
			{ value: 0.01, unit: "em" },
		]);
		expect(tokenValueEquals(negative, parseTokenValue("0.022em"))).toBe(false);

		const curve = parseTokenValue("cubic-bezier(0.22, 1, 0.36, 1)");
		expect(curve.curve).toEqual([0.22, 1, 0.36, 1]);
		expect(
			tokenValueEquals(
				curve,
				parseTokenValue("cubic-bezier(0.23, 1, 0.36, 1)"),
			),
		).toBe(false);
		expect(() => parseTokenValue("cubic-bezier(1.2, 0, 0.3, 1)")).toThrow(
			/must lie in \[0, 1\]/,
		);
		expect(() => parseTokenValue("cubic-bezier(0.2, 1, 0.3)")).toThrow(
			/cannot parse token value/,
		);
		expect(() => parseTokenValue("unknown-fn(1, 2)")).toThrow(
			/cannot parse token value/,
		);
	});
});

describe("design contract: motion, tracking, and accessibility tokens", () => {
	test("tokenCss emits optical tracking, custom curves, tactile scales, and media fallbacks", () => {
		const expectedTokens: readonly [string, string][] = [
			["--tracking-display", "-0.022em"],
			["--tracking-title", "-0.015em"],
			["--tracking-body", "-0.005em"],
			["--tracking-caption", "0.01em"],
			["--motion-enter", "180ms"],
			["--ease-out-curve", "cubic-bezier(0.22, 1, 0.36, 1)"],
			["--ease-in-out-curve", "cubic-bezier(0.65, 0, 0.35, 1)"],
			["--press-scale", "0.97"],
			["--enter-scale", "0.96"],
			["--chrome-opacity", "0.95"],
			["--chrome-blur", "16px"],
			["--scrim-opacity", "0.8"],
		];
		for (const [prop, value] of expectedTokens) {
			expect(css).toContain(`${prop}:${value};`);
		}

		const display = parseTokenValue(scale.trackingDisplay).value;
		const title = parseTokenValue(scale.trackingTitle).value;
		const body = parseTokenValue(scale.trackingBody).value;
		const caption = parseTokenValue(scale.trackingCaption).value;
		expect(display).toBeLessThan(title);
		expect(title).toBeLessThan(body);
		expect(body).toBeLessThan(0);
		expect(caption).toBeGreaterThan(0);

		const press = parseTokenValue(scale.pressScale).value;
		const enter = parseTokenValue(scale.enterScale).value;
		expect(press).toBeGreaterThan(0);
		expect(press).toBeLessThan(1);
		expect(enter).toBeGreaterThan(0);
		expect(enter).toBeLessThan(1);
		expect(parseTokenValue(scale.chromeBlur).value).toBeLessThan(20);

		const reducedMotion = mediaBlock(css, "(prefers-reduced-motion: reduce)");
		expect(reducedMotion).toContain(":root{");
		for (const reset of [
			"--motion-breath:0s",
			"--motion-quick:0s",
			"--motion-enter:0s",
			"--press-scale:1",
			"--enter-scale:1",
		]) {
			expect(reducedMotion).toContain(reset);
		}

		const reducedTransparency = mediaBlock(
			css,
			"(prefers-reduced-transparency: reduce)",
		);
		expect(reducedTransparency).toContain(":root{");
		for (const reset of [
			"--chrome-opacity:1",
			"--chrome-blur:0px",
			"--scrim-opacity:1",
		]) {
			expect(reducedTransparency).toContain(reset);
		}

		const moreContrast = mediaBlock(css, "(prefers-contrast: more)");
		expect(moreContrast).toContain(":root,:root[data-theme]{");
		for (const rule of [
			"--line:var(--text)",
			"--strong:var(--text)",
			"--chrome-opacity:1",
			"--chrome-blur:0px",
			"--scrim-opacity:1",
		]) {
			expect(moreContrast).toContain(rule);
		}

		const forcedColors = mediaBlock(css, "(forced-colors: active)");
		expect(forcedColors).toContain(":root,:root[data-theme]{");
		for (const rule of [
			"--chrome-opacity:1",
			"--chrome-blur:0px",
			"--scrim-opacity:1",
		]) {
			expect(forcedColors).toContain(rule);
		}
	});

	test("all four concrete themes satisfy WCAG AA body text and boundary contrast over opaque and translucent chrome", () => {
		const chromeAlpha = Number(scale.chromeOpacity);
		expect(chromeAlpha).toBeGreaterThan(0);
		expect(chromeAlpha).toBeLessThan(1);

		const textRoles = [
			"text",
			"dim",
			"accentText",
			"failedText",
			"addedText",
			"warningText",
		] as const;

		for (const theme of concreteThemes) {
			const themePalette = palette[theme];
			for (const rule of contrastRules) {
				expect(
					contrastRatio(themePalette[rule.fg], themePalette[rule.bg]),
					`${theme} ${rule.fg} on ${rule.bg}`,
				).toBeGreaterThanOrEqual(rule.min);
			}
			const pair = huePair(theme);
			const underlying: Hex[] = [
				themePalette.canvas,
				themePalette.surface,
				themePalette.tone,
				themePalette.text,
				...hues.map((hue) => hue[pair].point),
			];
			for (const under of underlying) {
				const composited = blendHex(themePalette.surface, under, chromeAlpha);
				for (const role of textRoles) {
					expect(
						contrastRatio(themePalette[role], composited),
						`${theme} ${role} over translucent chrome on ${under}`,
					).toBeGreaterThanOrEqual(4.5);
				}
				expect(
					contrastRatio(themePalette.strong, composited),
					`${theme} strong over translucent chrome on ${under}`,
				).toBeGreaterThanOrEqual(3);
			}
			for (const ground of [
				themePalette.canvas,
				themePalette.surface,
				themePalette.tone,
			]) {
				expect(
					contrastRatio(themePalette.text, ground),
					`${theme} high-contrast edge on ${ground}`,
				).toBeGreaterThanOrEqual(3);
			}
		}

		const softNightDim = palette["soft-night"].dim;
		const unsafeSurface = blendHex(
			palette["soft-night"].surface,
			palette["soft-night"].text,
			0.85,
		);
		expect(contrastRatio(softNightDim, unsafeSurface)).toBeLessThan(4.5);
	});
});
