export const RUBBERBAND_CONSTANT: number = 0.55;
export const DECELERATION_RATE: number = 0.998;
export const VELOCITY_WINDOW_MS: number = 100;

export interface VelocitySample {
	readonly x: number;
	readonly y: number;
	readonly timeMs: number;
}

export interface Velocity2D {
	readonly vx: number;
	readonly vy: number;
}

export interface SpringState {
	readonly position: number;
	readonly velocity: number;
	readonly settled: boolean;
}

export function rubberband(
	overshoot: number,
	dimension: number,
	constant: number = RUBBERBAND_CONSTANT,
): number {
	if (
		!Number.isFinite(overshoot) ||
		!Number.isFinite(dimension) ||
		!Number.isFinite(constant) ||
		overshoot === 0 ||
		dimension <= 0 ||
		constant <= 0
	) {
		return 0;
	}
	return (
		(overshoot * dimension * constant) /
		(dimension + constant * Math.abs(overshoot))
	);
}

export function clampWithRubberband(
	value: number,
	min: number,
	max: number,
	dimension: number,
	constant: number = RUBBERBAND_CONSTANT,
): number {
	if (value < min) {
		return min + rubberband(value - min, dimension, constant);
	}
	if (value > max) {
		return max + rubberband(value - max, dimension, constant);
	}
	return value;
}

export function projectVelocity(
	velocityPxPerSec: number,
	decelerationRate: number = DECELERATION_RATE,
): number {
	if (
		!Number.isFinite(velocityPxPerSec) ||
		!Number.isFinite(decelerationRate) ||
		velocityPxPerSec === 0 ||
		decelerationRate <= 0 ||
		decelerationRate >= 1
	) {
		return 0;
	}
	return (
		((velocityPxPerSec / 1000) * decelerationRate) / (1 - decelerationRate)
	);
}

export function appendVelocitySample(
	samples: readonly VelocitySample[],
	x: number,
	y: number,
	timeMs: number,
): VelocitySample[] {
	const cutoff = timeMs - VELOCITY_WINDOW_MS;
	const recent = samples.filter((entry) => entry.timeMs >= cutoff);
	recent.push({ x, y, timeMs });
	return recent.slice(-8);
}

export function releaseVelocity(
	samples: readonly VelocitySample[],
): Velocity2D {
	if (samples.length < 2) {
		return { vx: 0, vy: 0 };
	}
	const first = samples[0];
	const last = samples[samples.length - 1];
	if (first === undefined || last === undefined) {
		return { vx: 0, vy: 0 };
	}
	const dtMs = last.timeMs - first.timeMs;
	if (dtMs <= 0) {
		return { vx: 0, vy: 0 };
	}
	const dtSec = dtMs / 1000;
	return {
		vx: (last.x - first.x) / dtSec,
		vy: (last.y - first.y) / dtSec,
	};
}

export function stepSpring(
	position: number,
	velocity: number,
	target: number,
	dtSec: number,
	responseSec: number = 0.35,
): SpringState {
	const clampedDt = Math.min(Math.max(dtSec, 0), 0.05);
	if (clampedDt === 0) {
		return { position, velocity, settled: false };
	}
	const omega = (2 * Math.PI) / responseSec;
	const stiffness = omega * omega;
	const damping = 2 * omega;
	const substeps = Math.max(1, Math.ceil(clampedDt / 0.004));
	const stepDt = clampedDt / substeps;
	let x = position;
	let v = velocity;
	for (let index = 0; index < substeps; index += 1) {
		const acceleration = -stiffness * (x - target) - damping * v;
		v += acceleration * stepDt;
		x += v * stepDt;
	}
	if (
		(position - target) * (x - target) <= 0 ||
		(Math.abs(x - target) < 0.25 && Math.abs(v) < 2)
	) {
		return { position: target, velocity: 0, settled: true };
	}
	return { position: x, velocity: v, settled: false };
}

export function decideSheetDismiss(
	offsetX: number,
	velocityX: number,
	width: number,
): boolean {
	if (width <= 0) return false;
	const projected = offsetX + projectVelocity(velocityX);
	return projected >= width * 0.5;
}

export function sheetOpacity(offsetX: number, width: number): number {
	if (width <= 0) return 1;
	const progress = Math.min(1, Math.max(0, offsetX / width));
	return Number((1 - progress * 0.2).toFixed(3));
}

export function prefersReducedMotion(): boolean {
	return (
		typeof window !== "undefined" &&
		window.matchMedia?.("(prefers-reduced-motion: reduce)").matches === true
	);
}
