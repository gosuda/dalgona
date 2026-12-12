import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, test } from "vitest";

const srcRoot = fileURLToPath(new URL("../../", import.meta.url));
const borderPxPattern =
	/\bborder[^;:{}\n]*:[^;{}\n]*\b\d+(?:\.\d+)?px\b[^;{}\n]*/g;

function walkStyleFiles(dir: string): string[] {
	const files: string[] = [];
	for (const entry of readdirSync(dir, { withFileTypes: true })) {
		const fullPath = join(dir, entry.name);
		if (entry.isDirectory()) {
			files.push(...walkStyleFiles(fullPath));
		} else if (entry.name.endsWith(".css") || entry.name.endsWith(".svelte")) {
			files.push(fullPath);
		}
	}
	return files;
}

function extractCssBlocks(filePath: string, source: string): string[] {
	if (filePath.endsWith(".css")) {
		return [source];
	}
	const blocks: string[] = [];
	for (const match of source.matchAll(/<style\b[^>]*>([\s\S]*?)<\/style>/g)) {
		const block = match[1];
		if (block !== undefined) {
			blocks.push(block);
		}
	}
	return blocks;
}

function findRawBorderPx(css: string): string[] {
	return Array.from(css.matchAll(borderPxPattern), (match) => match[0].trim());
}

describe("design contract: tokenized CSS border widths", () => {
	test("detector catches raw CSS border px literals (negative control)", () => {
		const offending = `
			.a { border: 1px solid var(--line); }
			.b { border-inline-start-width: 3px; }
			.c { border-inline-start: 2px solid var(--text); }
			.d { border-radius: 8px; }
			.ok { border: var(--border-width) solid var(--line); border-radius: var(--radius-tag); }
		`;
		expect(findRawBorderPx(offending)).toEqual([
			"border: 1px solid var(--line)",
			"border-inline-start-width: 3px",
			"border-inline-start: 2px solid var(--text)",
			"border-radius: 8px",
		]);
	});

	test("web stylesheets contain zero raw CSS border*px literals", () => {
		const violations: string[] = [];
		for (const filePath of walkStyleFiles(srcRoot)) {
			const source = readFileSync(filePath, "utf8");
			for (const block of extractCssBlocks(filePath, source)) {
				for (const hit of findRawBorderPx(block)) {
					violations.push(`${relative(srcRoot, filePath)}: ${hit}`);
				}
			}
		}
		expect(violations).toEqual([]);
	});
});
