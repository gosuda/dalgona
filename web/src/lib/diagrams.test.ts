import { D2 } from "@d2lang/d2";
import { afterEach, describe, expect, test, vi } from "vitest";
import { renderD2 } from "./diagrams";

afterEach(() => {
	vi.restoreAllMocks();
});

describe("@d2lang/d2 rendering", () => {
	test("renders valid D2 source to SVG and disposes the instance", async () => {
		const dispose = vi.spyOn(D2.prototype, "dispose");
		const svg = await renderD2("a -> b");
		expect(svg.toLowerCase()).toContain("<svg");
		expect(svg).toContain(">a<");
		expect(svg).toContain(">b<");
		expect(dispose).toHaveBeenCalledTimes(1);
	});

	test("rejects invalid D2 syntax and still disposes the instance", async () => {
		const dispose = vi.spyOn(D2.prototype, "dispose");
		await expect(renderD2("bad {")).rejects.toThrow(
			"maps must be terminated with }",
		);
		expect(dispose).toHaveBeenCalledTimes(1);
	});
});
