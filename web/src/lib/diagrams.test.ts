import { D2 } from "@d2lang/d2";
import { afterAll, afterEach, describe, expect, test, vi } from "vitest";
import { disposeD2, renderD2 } from "./diagrams";

afterEach(() => {
	vi.restoreAllMocks();
});

afterAll(async () => {
	await disposeD2();
});

describe("@d2lang/d2 rendering", () => {
	test("reuses a single pooled D2 instance across valid and failing renders until disposed", async () => {
		const dispose = vi.spyOn(D2.prototype, "dispose");
		const renderSpy = vi.spyOn(D2.prototype, "renderSVG");
		const svg = await renderD2("a -> b");
		expect(svg.toLowerCase()).toContain("<svg");
		expect(svg).toContain(">a<");
		expect(svg).toContain(">b<");
		expect(dispose).not.toHaveBeenCalled();

		await expect(renderD2("bad {")).rejects.toThrow(
			"maps must be terminated with }",
		);
		expect(dispose).not.toHaveBeenCalled();

		const second = await renderD2("c -> d");
		expect(second.toLowerCase()).toContain("<svg");
		expect(second).toContain(">c<");
		expect(renderSpy).toHaveBeenCalledTimes(3);

		await disposeD2();
		expect(dispose).toHaveBeenCalledTimes(1);
	});
});
