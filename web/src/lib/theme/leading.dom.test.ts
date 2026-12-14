import { globSync, readFileSync } from "node:fs";
import { expect, test } from "vitest";
import { scale } from "./scale.ts";

test("every explicit line height follows a design leading token when the scale changes", () => {
	const probe = document.createElement("span");
	for (const key of Object.keys(scale)) {
		if (!key.startsWith("leading")) continue;
		const name = key.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`);
		probe.style.setProperty(`--${name}`, "3");
	}
	document.body.append(probe);
	try {
		for (const path of globSync("src/**/*.{css,svelte}")) {
			const source = readFileSync(path, "utf8");
			const css = path.endsWith(".css")
				? source
				: source.split(/<style\b[^>]*>/)[1];
			if (!css) continue;
			for (const [, value] of css.matchAll(/\bline-height:\s*([^;}]+)/g)) {
				probe.style.lineHeight = value ?? "";
				expect.soft(getComputedStyle(probe).lineHeight, path).toBe("3");
			}
		}
	} finally {
		probe.remove();
	}
});
