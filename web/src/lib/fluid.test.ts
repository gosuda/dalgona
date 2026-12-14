import { describe, expect, test } from "vitest";
import {
	appendVelocitySample,
	clampWithRubberband,
	DECELERATION_RATE,
	decideSheetDismiss,
	projectVelocity,
	RUBBERBAND_CONSTANT,
	releaseVelocity,
	rubberband,
	stepSpring,
} from "#lib/fluid.ts";

describe("apple fluid physics primitives", () => {
	test("rubberband follows the exact progressive Apple formula with symmetry and strict damping", () => {
		const dim = 400;
		const overshoot = 100;
		const expected =
			(overshoot * dim * RUBBERBAND_CONSTANT) /
			(dim + RUBBERBAND_CONSTANT * Math.abs(overshoot));
		expect(rubberband(overshoot, dim)).toBeCloseTo(expected, 10);
		expect(rubberband(-overshoot, dim)).toBeCloseTo(-expected, 10);
		expect(Math.abs(rubberband(overshoot, dim))).toBeLessThan(overshoot);
		expect(rubberband(10_000, dim)).toBeLessThan(dim);
		expect(rubberband(0, dim)).toBe(0);
		expect(rubberband(overshoot, 0)).toBe(0);

		expect(clampWithRubberband(50, 0, 200, dim)).toBe(50);
		expect(clampWithRubberband(-100, 0, 200, dim)).toBeCloseTo(-expected, 10);
		expect(clampWithRubberband(300, 0, 200, dim)).toBeCloseTo(
			200 + expected,
			10,
		);
	});

	test("projectVelocity matches Apple exponential deceleration projection and drives sheet dismissal", () => {
		const expected =
			((1000 / 1000) * DECELERATION_RATE) / (1 - DECELERATION_RATE);
		expect(projectVelocity(1000)).toBeCloseTo(expected, 10);
		expect(projectVelocity(1000)).toBeCloseTo(499, 6);
		expect(projectVelocity(-500)).toBeCloseTo(-249.5, 6);
		expect(projectVelocity(0)).toBe(0);
		expect(projectVelocity(Number.NaN)).toBe(0);

		expect(decideSheetDismiss(40, 500, 360)).toBe(true);
		expect(decideSheetDismiss(40, 0, 360)).toBe(false);
		expect(decideSheetDismiss(220, 0, 360)).toBe(true);
		expect(decideSheetDismiss(220, -400, 360)).toBe(false);
	});

	test("velocity window tracks recent samples and computes px/s release velocity", () => {
		let samples = appendVelocitySample([], 0, 0, 0);
		samples = appendVelocitySample(samples, 20, 10, 50);
		samples = appendVelocitySample(samples, 100, -30, 150);
		expect(samples).toHaveLength(2);
		const velocity = releaseVelocity(samples);
		expect(velocity.vx).toBeCloseTo(800, 6);
		expect(velocity.vy).toBeCloseTo(-400, 6);
		expect(releaseVelocity([{ x: 0, y: 0, timeMs: 10 }])).toEqual({
			vx: 0,
			vy: 0,
		});
	});

	test("a fast release cannot carry a sheet or diagram through its snap point", () => {
		for (const direction of [-1, 1]) {
			const target = direction * 360;
			const start = target - direction * 8;
			const next = stepSpring(start, direction * 2000, target, 1 / 60);
			expect(next).toEqual({ position: target, velocity: 0, settled: true });
		}
	});

	test("stepSpring hands off live velocity and converges smoothly to target", () => {
		let state = { position: 100, velocity: 1500, settled: false };
		const firstStep = stepSpring(
			state.position,
			state.velocity,
			0,
			1 / 60,
			0.3,
		);
		expect(firstStep.position).toBeGreaterThan(100);
		state = firstStep;
		for (let frame = 0; frame < 180 && !state.settled; frame += 1) {
			state = stepSpring(state.position, state.velocity, 0, 1 / 60, 0.3);
		}
		expect(state.settled).toBe(true);
		expect(state.position).toBe(0);
		expect(state.velocity).toBe(0);
	});
});
