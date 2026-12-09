function hexByte(value: number): string {
	return value.toString(16).padStart(2, "0");
}

export function newOperationId(nowMs: number = Date.now()): string {
	const bytes = new Uint8Array(16);
	crypto.getRandomValues(bytes);
	const ms = Math.floor(nowMs);
	const hi = Math.floor(ms / 0x100000000);
	const lo = ms >>> 0;
	bytes[0] = (hi >>> 8) & 0xff;
	bytes[1] = hi & 0xff;
	bytes[2] = (lo >>> 24) & 0xff;
	bytes[3] = (lo >>> 16) & 0xff;
	bytes[4] = (lo >>> 8) & 0xff;
	bytes[5] = lo & 0xff;
	bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x70;
	bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;
	const hex = Array.from(bytes, hexByte).join("");
	return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
