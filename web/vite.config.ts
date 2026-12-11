import { availableParallelism } from "node:os";
import { resolve } from "node:path";
import adapter from "@sveltejs/adapter-static";
import { sveltekit } from "@sveltejs/kit/vite";
import { svelteTesting } from "@testing-library/svelte/vite";
import type { UserConfig } from "vite";
import { defineConfig } from "vitest/config";

const config: UserConfig = defineConfig({
	plugins: [
		sveltekit({
			adapter: adapter({
				pages: "../internal/dalgona/webui/dist",
				assets: "../internal/dalgona/webui/dist",
				fallback: "200.html",
			}),
			compilerOptions: {
				runes: true,
			},
		}),
		svelteTesting(),
	],
	test: {
		maxWorkers: Math.min(2, availableParallelism()),
		projects: [
			{
				extends: true,
				resolve: {
					alias: {
						"@d2lang/d2": resolve(
							import.meta.dirname,
							"node_modules/@d2lang/d2/dist/node-esm/index.js",
						),
					},
				},
				test: {
					name: "unit",
					environment: "node",
					sequence: { groupOrder: 0 },
					include: ["src/lib/**/*.test.ts"],
					exclude: ["src/lib/**/*.dom.test.ts"],
					server: {
						deps: {
							external: ["@d2lang/d2"],
						},
					},
				},
			},
			{
				extends: true,
				test: {
					name: "dom",
					environment: "happy-dom",
					sequence: { groupOrder: 1 },
					setupFiles: ["src/dom-setup.ts"],
					css: {
						include: [/DiffCard\.svelte/, /StatusBand\.svelte/],
					},
					include: ["src/lib/**/*.dom.test.ts"],
				},
			},
		],
	},
});

export default config;
