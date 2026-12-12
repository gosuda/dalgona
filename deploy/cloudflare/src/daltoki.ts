export type DaltokiEnv = {
	DALTOKI_RELAY: DurableObjectNamespace;
	DALTOKI_WEBHOOK_SECRET?: string;
	DALTOKI_RELAY_TOKEN?: string;
};

export type RelayEnvelope = {
	deliveryID: string;
	event: string;
	receivedAt: string;
	bodySHA256: string;
	signature: string;
	body: string;
};

type EnvelopeHead = {
	seq: number;
	deliveryID: string;
	event: string;
	receivedAt: string;
	bodySHA256: string;
	signature: string;
	chunks: number;
	rawBytes: number;
};

type StoredDelivery = {
	seq: number;
	digest: string;
	receivedAt: string;
	tombstoneUntil: string;
	expKey: string;
};

type TombstoneExpiry = {
	deliveryID: string;
	seq: number;
	expiresAt: number;
};

type PutOutcome = "stored" | "duplicate" | "conflict" | "full";

export const MAX_WEBHOOK_BYTES = 1048576;
export const MAX_QUEUE_ITEMS = 10000;
export const MAX_QUEUE_BYTES = 64 * 1024 * 1024;
const RETENTION_MS = 7 * 24 * 3600 * 1000;
const TOMBSTONE_MS = 30 * 24 * 3600 * 1000;
const VALUE_CHUNK_BYTES = 96 * 1024;
const MAX_PULL_BODY_BYTES = 768 * 1024;
const LIST_PAGE = 1000;
const TOMBSTONE_WRITE_BATCH = 64;
const TOMBSTONE_ALARM_BATCH = 256;
const ALARM_CONTINUE_MS = 1000;
const HEAD_PREFIX = "head:";
const EXP_PREFIX = "exp:";
const LEGACY_ENV_PREFIX = "env:";
const SCHEMA_VERSION_KEY = "meta:schemaVersion";
const CURRENT_SCHEMA_VERSION = 2;

const textEncoder = new TextEncoder();

function padKey(value: number): string {
	return String(Math.max(0, Math.floor(value))).padStart(16, "0");
}

function headKey(seq: number): string {
	return `${HEAD_PREFIX}${padKey(seq)}`;
}

function chunkKey(seq: number, index: number): string {
	return `chunk:${seq}:${index}`;
}

function expiryKey(expiresAt: number, seq: number): string {
	return `${EXP_PREFIX}${padKey(expiresAt)}:${padKey(seq)}`;
}

export type DaltokiStorage = {
	get<T = unknown>(key: string): Promise<T | undefined>;
	put(key: string, value: unknown): Promise<void>;
	delete(key: string): Promise<boolean>;
	list<T = unknown>(options?: {
		prefix?: string;
		startAfter?: string;
		limit?: number;
	}): Promise<Map<string, T>>;
	getAlarm?: () => Promise<number | null>;
	setAlarm?: (scheduledTime: number | Date) => Promise<void>;
};

export type DaltokiContext = {
	storage: DaltokiStorage;
};

function hexOf(bytes: ArrayBuffer): string {
	return [...new Uint8Array(bytes)]
		.map((b) => b.toString(16).padStart(2, "0"))
		.join("");
}

function sameBytes(left: string, right: string): boolean {
	const a = textEncoder.encode(left);
	const b = textEncoder.encode(right);
	let difference = a.length ^ b.length;
	const length = Math.max(a.length, b.length);
	for (let i = 0; i < length; i += 1) {
		difference |= (a[i] ?? 0) ^ (b[i] ?? 0);
	}
	return difference === 0;
}

export async function hmacHex(
	secret: string,
	body: ArrayBuffer,
): Promise<string> {
	const key = await crypto.subtle.importKey(
		"raw",
		textEncoder.encode(secret),
		{ name: "HMAC", hash: "SHA-256" },
		false,
		["sign"],
	);
	return hexOf(await crypto.subtle.sign("HMAC", key, body));
}

export async function sha256Hex(body: ArrayBuffer): Promise<string> {
	return hexOf(await crypto.subtle.digest("SHA-256", body));
}

function toBase64(body: ArrayBuffer): string {
	const bytes = new Uint8Array(body);
	let text = "";
	for (const b of bytes) {
		text += String.fromCharCode(b);
	}
	return btoa(text);
}

function fromBase64(body: string): ArrayBuffer {
	const text = atob(body);
	const bytes = new Uint8Array(text.length);
	for (let i = 0; i < text.length; i += 1) {
		bytes[i] = text.charCodeAt(i);
	}
	return bytes.buffer;
}

export class DaltokiRelay {
	private ctx: DaltokiContext;
	private migrated = false;

	constructor(ctx: DaltokiContext) {
		this.ctx = ctx;
	}

	private get storage(): DaltokiStorage {
		return this.ctx.storage;
	}

	private async ensureMigrated(now: number): Promise<void> {
		if (this.migrated) {
			return;
		}
		const version = (await this.storage.get<number>(SCHEMA_VERSION_KEY)) ?? 0;
		if (version >= CURRENT_SCHEMA_VERSION) {
			this.migrated = true;
			return;
		}
		await this.migrateLegacyEnvelopes();
		await this.migrateLegacyDeliveries(now);
		await this.storage.put(SCHEMA_VERSION_KEY, CURRENT_SCHEMA_VERSION);
		this.migrated = true;
	}

	private async migrateLegacyEnvelopes(): Promise<void> {
		let cursor = "";
		for (;;) {
			const page = await this.storage.list<unknown>(
				cursor === ""
					? { prefix: LEGACY_ENV_PREFIX, limit: LIST_PAGE }
					: {
							prefix: LEGACY_ENV_PREFIX,
							startAfter: cursor,
							limit: LIST_PAGE,
						},
			);
			if (page.size === 0) {
				break;
			}
			for (const [key, value] of page) {
				cursor = key;
				const suffix = key.slice(LEGACY_ENV_PREFIX.length);
				if (suffix.includes(":")) {
					continue;
				}
				const seq = Number(suffix);
				if (!Number.isInteger(seq) || seq <= 0) {
					continue;
				}
				await this.migrateOneLegacyEnvelope(
					seq,
					value as Omit<EnvelopeHead, "seq" | "rawBytes">,
				);
			}
			if (page.size < LIST_PAGE) {
				break;
			}
		}
	}

	private async migrateOneLegacyEnvelope(
		seq: number,
		legacy: Omit<EnvelopeHead, "seq" | "rawBytes">,
	): Promise<void> {
		let body = "";
		for (let index = 0; index < legacy.chunks; index += 1) {
			const legacyChunkKey = `${LEGACY_ENV_PREFIX}${seq}:${index}`;
			const piece = (await this.storage.get<string>(legacyChunkKey)) ?? "";
			body += piece;
			await this.storage.put(chunkKey(seq, index), piece);
		}
		let rawBytes = 0;
		try {
			rawBytes = fromBase64(body).byteLength;
		} catch {
			rawBytes = 0;
		}
		await this.storage.put(headKey(seq), {
			seq,
			deliveryID: legacy.deliveryID,
			event: legacy.event,
			receivedAt: legacy.receivedAt,
			bodySHA256: legacy.bodySHA256,
			signature: legacy.signature,
			chunks: legacy.chunks,
			rawBytes,
		} satisfies EnvelopeHead);
		await this.storage.delete(`${LEGACY_ENV_PREFIX}${seq}`);
		for (let index = 0; index < legacy.chunks; index += 1) {
			await this.storage.delete(`${LEGACY_ENV_PREFIX}${seq}:${index}`);
		}
	}

	private async migrateLegacyDeliveries(now: number): Promise<void> {
		let cursor = "";
		let minExpiry = (await this.storage.get<number>("meta:nextExpiry")) ?? 0;
		for (;;) {
			const page = await this.storage.list<Partial<StoredDelivery>>(
				cursor === ""
					? { prefix: "dlv:", limit: LIST_PAGE }
					: { prefix: "dlv:", startAfter: cursor, limit: LIST_PAGE },
			);
			if (page.size === 0) {
				break;
			}
			for (const [key, record] of page) {
				cursor = key;
				if (
					typeof record.expKey === "string" &&
					record.expKey !== "" &&
					typeof record.seq === "number"
				) {
					continue;
				}
				if (
					typeof record.seq !== "number" ||
					typeof record.digest !== "string" ||
					typeof record.receivedAt !== "string" ||
					typeof record.tombstoneUntil !== "string"
				) {
					continue;
				}
				const deliveryID = key.slice("dlv:".length);
				const parsed = Date.parse(record.tombstoneUntil);
				const expiresAt = Number.isNaN(parsed) ? now + TOMBSTONE_MS : parsed;
				const exp = expiryKey(expiresAt, record.seq);
				await this.storage.put(exp, {
					deliveryID,
					seq: record.seq,
					expiresAt,
				} satisfies TombstoneExpiry);
				await this.storage.put(key, {
					seq: record.seq,
					digest: record.digest,
					receivedAt: record.receivedAt,
					tombstoneUntil: record.tombstoneUntil,
					expKey: exp,
				} satisfies StoredDelivery);
				if (minExpiry === 0 || expiresAt < minExpiry) {
					minExpiry = expiresAt;
				}
			}
			if (page.size < LIST_PAGE) {
				break;
			}
		}
		if (minExpiry > 0) {
			await this.storage.put("meta:nextExpiry", minExpiry);
			const nextAlarm = minExpiry <= now ? now + ALARM_CONTINUE_MS : minExpiry;
			await this.scheduleAlarm(nextAlarm, now);
		}
	}

	async fetch(request: Request): Promise<Response> {
		const url = new URL(request.url);
		if (url.pathname === "/put" && request.method === "POST") {
			return this.put(await request.json());
		}
		if (url.pathname === "/pull" && request.method === "POST") {
			return this.pull(await request.json());
		}
		if (url.pathname === "/ack" && request.method === "POST") {
			return this.ack(await request.json());
		}
		return new Response("not found", { status: 404 });
	}

	async alarm(): Promise<void> {
		const now = Date.now();
		await this.ensureMigrated(now);
		await this.sweepExpiredTombstones(now, TOMBSTONE_ALARM_BATCH);
	}

	private async scheduleAlarm(at: number, now: number): Promise<void> {
		if (this.storage.setAlarm === undefined) {
			return;
		}
		const current =
			this.storage.getAlarm === undefined
				? null
				: await this.storage.getAlarm();
		if (current === null || current <= now || at < current) {
			await this.storage.setAlarm(at);
		}
	}

	private async counters(): Promise<{
		count: number;
		bytes: number;
		head: number;
	}> {
		const count = (await this.storage.get<number>("meta:count")) ?? 0;
		const bytes = (await this.storage.get<number>("meta:bytes")) ?? 0;
		const head = (await this.storage.get<number>("meta:head")) ?? 0;
		return { count, bytes, head };
	}

	private async put(envelope: RelayEnvelope): Promise<Response> {
		if (
			typeof envelope?.deliveryID !== "string" ||
			envelope.deliveryID === "" ||
			typeof envelope?.event !== "string" ||
			envelope.event === "" ||
			typeof envelope?.bodySHA256 !== "string" ||
			typeof envelope?.body !== "string" ||
			envelope.body === ""
		) {
			return Response.json(
				{ error: "daltoki: malformed relay envelope" },
				{ status: 400 },
			);
		}
		let bodyBytes: ArrayBuffer;
		try {
			bodyBytes = fromBase64(envelope.body);
		} catch {
			return Response.json(
				{ error: "daltoki: malformed relay envelope" },
				{ status: 400 },
			);
		}
		const now = Date.now();
		await this.ensureMigrated(now);
		await this.sweepExpiredTombstones(now, TOMBSTONE_WRITE_BATCH);
		const existing = await this.storage.get<StoredDelivery>(
			`dlv:${envelope.deliveryID}`,
		);
		if (existing !== undefined && Date.parse(existing.tombstoneUntil) <= now) {
			await this.storage.delete(`dlv:${envelope.deliveryID}`);
			await this.storage.delete(existing.expKey);
		} else if (existing !== undefined) {
			if (existing.digest === envelope.bodySHA256.toLowerCase()) {
				return Response.json({ result: "duplicate" satisfies PutOutcome });
			}
			return Response.json(
				{ error: "daltoki: delivery id conflict" },
				{ status: 409 },
			);
		}
		const { count, bytes, head } = await this.counters();
		if (
			count >= MAX_QUEUE_ITEMS ||
			bytes + bodyBytes.byteLength > MAX_QUEUE_BYTES
		) {
			return Response.json(
				{ error: "daltoki: relay queue is full" },
				{ status: 503 },
			);
		}
		const receivedAt = Date.parse(envelope.receivedAt);
		const seq = head + 1;
		const chunks = Math.max(
			1,
			Math.ceil(envelope.body.length / VALUE_CHUNK_BYTES),
		);
		const expiresAt =
			(Number.isNaN(receivedAt) ? now : receivedAt) + TOMBSTONE_MS;
		const exp = expiryKey(expiresAt, seq);
		await this.storage.put(headKey(seq), {
			seq,
			deliveryID: envelope.deliveryID,
			event: envelope.event,
			receivedAt: envelope.receivedAt,
			bodySHA256: envelope.bodySHA256,
			signature: envelope.signature,
			chunks,
			rawBytes: bodyBytes.byteLength,
		} satisfies EnvelopeHead);
		for (let index = 0; index < chunks; index += 1) {
			await this.storage.put(
				chunkKey(seq, index),
				envelope.body.slice(
					index * VALUE_CHUNK_BYTES,
					(index + 1) * VALUE_CHUNK_BYTES,
				),
			);
		}
		await this.storage.put(`dlv:${envelope.deliveryID}`, {
			seq,
			digest: envelope.bodySHA256.toLowerCase(),
			receivedAt: envelope.receivedAt,
			tombstoneUntil: new Date(expiresAt).toISOString(),
			expKey: exp,
		} satisfies StoredDelivery);
		await this.storage.put(exp, {
			deliveryID: envelope.deliveryID,
			seq,
			expiresAt,
		} satisfies TombstoneExpiry);
		await this.storage.put("meta:count", count + 1);
		await this.storage.put("meta:bytes", bytes + bodyBytes.byteLength);
		await this.storage.put("meta:head", seq);
		const nextExpiry = (await this.storage.get<number>("meta:nextExpiry")) ?? 0;
		if (nextExpiry === 0 || expiresAt < nextExpiry) {
			await this.storage.put("meta:nextExpiry", expiresAt);
			await this.scheduleAlarm(expiresAt, now);
		}
		return Response.json({ result: "stored" satisfies PutOutcome });
	}

	private async pull(payload: {
		after?: unknown;
		limit?: unknown;
	}): Promise<Response> {
		let limit = 100;
		if (typeof payload?.limit === "number" && Number.isFinite(payload.limit)) {
			limit = Math.min(100, Math.max(1, Math.floor(payload.limit)));
		}
		const after = typeof payload?.after === "string" ? payload.after : "";
		const now = Date.now();
		await this.ensureMigrated(now);
		const { count, head } = await this.counters();
		if (count === 0) {
			return Response.json({ items: [], next: after });
		}
		let afterSeq = 0;
		if (after !== "") {
			const record = await this.storage.get<StoredDelivery>(`dlv:${after}`);
			if (record !== undefined) {
				afterSeq = record.seq;
			}
		}
		if (afterSeq >= head) {
			return Response.json({ items: [], next: after });
		}
		const items: RelayEnvelope[] = [];
		let next = after;
		let bodyBytes = 0;
		let cursor = afterSeq > 0 ? headKey(afterSeq) : "";
		while (items.length < limit && bodyBytes < MAX_PULL_BODY_BYTES) {
			const pageLimit = Math.min(LIST_PAGE, limit - items.length);
			const page = await this.storage.list<EnvelopeHead>(
				cursor === ""
					? { prefix: HEAD_PREFIX, limit: pageLimit }
					: { prefix: HEAD_PREFIX, startAfter: cursor, limit: pageLimit },
			);
			if (page.size === 0) {
				break;
			}
			for (const [key, envelope] of page) {
				cursor = key;
				if (items.length >= limit || bodyBytes >= MAX_PULL_BODY_BYTES) {
					break;
				}
				if (Date.parse(envelope.receivedAt) + RETENTION_MS < now) {
					await this.removeEnvelope(envelope);
					continue;
				}
				const full = await this.readEnvelope(envelope);
				bodyBytes += full.body.length;
				items.push(full);
				next = full.deliveryID;
			}
			if (page.size < pageLimit) {
				break;
			}
		}
		return Response.json({ items, next });
	}

	private async readEnvelope(head: EnvelopeHead): Promise<RelayEnvelope> {
		let body = "";
		for (let index = 0; index < head.chunks; index += 1) {
			body += (await this.storage.get<string>(chunkKey(head.seq, index))) ?? "";
		}
		return {
			deliveryID: head.deliveryID,
			event: head.event,
			receivedAt: head.receivedAt,
			bodySHA256: head.bodySHA256,
			signature: head.signature,
			body,
		};
	}

	private async removeEnvelope(envelope: EnvelopeHead): Promise<void> {
		await this.storage.delete(headKey(envelope.seq));
		for (let index = 0; index < envelope.chunks; index += 1) {
			await this.storage.delete(chunkKey(envelope.seq, index));
		}
		const count = (await this.storage.get<number>("meta:count")) ?? 0;
		const bytes = (await this.storage.get<number>("meta:bytes")) ?? 0;
		await this.storage.put("meta:count", Math.max(0, count - 1));
		await this.storage.put(
			"meta:bytes",
			Math.max(0, bytes - envelope.rawBytes),
		);
	}

	private async sweepExpiredTombstones(
		now: number,
		batchSize: number,
	): Promise<void> {
		const nextExpiry = (await this.storage.get<number>("meta:nextExpiry")) ?? 0;
		if (nextExpiry === 0 || now < nextExpiry) {
			return;
		}
		const page = await this.storage.list<TombstoneExpiry>({
			prefix: EXP_PREFIX,
			limit: batchSize,
		});
		let remainingExpiry = 0;
		for (const [key, entry] of page) {
			if (entry.expiresAt > now) {
				remainingExpiry = entry.expiresAt;
				break;
			}
			await this.storage.delete(key);
			const existing = await this.storage.get<StoredDelivery>(
				`dlv:${entry.deliveryID}`,
			);
			if (existing !== undefined && existing.seq === entry.seq) {
				await this.storage.delete(`dlv:${entry.deliveryID}`);
			}
		}
		if (remainingExpiry === 0) {
			const peek = await this.storage.list<TombstoneExpiry>({
				prefix: EXP_PREFIX,
				limit: 1,
			});
			for (const entry of peek.values()) {
				remainingExpiry = entry.expiresAt;
			}
		}
		await this.storage.put("meta:nextExpiry", remainingExpiry);
		if (remainingExpiry > 0) {
			const nextAlarm =
				remainingExpiry <= now ? now + ALARM_CONTINUE_MS : remainingExpiry;
			await this.scheduleAlarm(nextAlarm, now);
		}
	}

	private async ack(payload: { through?: unknown }): Promise<Response> {
		const through = typeof payload?.through === "string" ? payload.through : "";
		if (through === "") {
			return Response.json(
				{ error: "daltoki: malformed relay ack" },
				{ status: 400 },
			);
		}
		const now = Date.now();
		await this.ensureMigrated(now);
		await this.sweepExpiredTombstones(now, TOMBSTONE_WRITE_BATCH);
		const record = await this.storage.get<StoredDelivery>(`dlv:${through}`);
		if (record === undefined) {
			return new Response(null, { status: 204 });
		}
		const ackedSeq = (await this.storage.get<number>("meta:ackedSeq")) ?? 0;
		if (record.seq <= ackedSeq) {
			return new Response(null, { status: 204 });
		}
		let remaining = record.seq - ackedSeq;
		let cursor = "";
		while (remaining > 0) {
			const pageLimit = Math.min(LIST_PAGE, remaining);
			const page = await this.storage.list<EnvelopeHead>(
				cursor === ""
					? { prefix: HEAD_PREFIX, limit: pageLimit }
					: { prefix: HEAD_PREFIX, startAfter: cursor, limit: pageLimit },
			);
			if (page.size === 0) {
				break;
			}
			let stopped = false;
			for (const [key, envelope] of page) {
				cursor = key;
				if (envelope.seq > record.seq) {
					stopped = true;
					break;
				}
				await this.removeEnvelope(envelope);
				remaining -= 1;
			}
			if (stopped || page.size < pageLimit) {
				break;
			}
		}
		await this.storage.put("meta:ackedSeq", record.seq);
		return new Response(null, { status: 204 });
	}
}

export async function handleDaltokiWebhook(
	request: Request,
	env: DaltokiEnv,
): Promise<Response> {
	if (request.method !== "POST") {
		return new Response("method not allowed", { status: 405 });
	}
	if (
		env.DALTOKI_WEBHOOK_SECRET === undefined ||
		env.DALTOKI_WEBHOOK_SECRET === ""
	) {
		return new Response("daltoki: relay is not configured", { status: 500 });
	}
	const deliveryID = request.headers.get("X-GitHub-Delivery") ?? "";
	const event = request.headers.get("X-GitHub-Event") ?? "";
	const signature = request.headers.get("X-Hub-Signature-256") ?? "";
	if (deliveryID === "" || event === "" || signature === "") {
		return new Response("daltoki: malformed webhook request", { status: 400 });
	}
	const announced = Number(request.headers.get("Content-Length") ?? Number.NaN);
	if (Number.isFinite(announced) && announced > MAX_WEBHOOK_BYTES) {
		return new Response("daltoki: webhook exceeds 1048576 bytes", {
			status: 413,
		});
	}
	const raw = await request.arrayBuffer();
	if (raw.byteLength > MAX_WEBHOOK_BYTES) {
		return new Response("daltoki: webhook exceeds 1048576 bytes", {
			status: 413,
		});
	}
	const expected = await hmacHex(env.DALTOKI_WEBHOOK_SECRET, raw);
	if (!sameBytes(expected, signature.replace(/^sha256=/, "").toLowerCase())) {
		return new Response("daltoki: invalid webhook signature", { status: 401 });
	}
	try {
		JSON.parse(new TextDecoder().decode(raw));
	} catch {
		return new Response("daltoki: malformed webhook payload", { status: 400 });
	}
	const envelope: RelayEnvelope = {
		deliveryID,
		event,
		receivedAt: new Date().toISOString(),
		bodySHA256: await sha256Hex(raw),
		signature: expected,
		body: toBase64(raw),
	};
	const relay = env.DALTOKI_RELAY.getByName("daltoki-relay");
	const stored = await relay.fetch(
		new Request("https://relay/put", {
			method: "POST",
			body: JSON.stringify(envelope),
		}),
	);
	if (stored.status === 409) {
		return new Response("daltoki: delivery id conflict", { status: 409 });
	}
	if (stored.status === 503) {
		return new Response("daltoki: relay queue is full", { status: 503 });
	}
	return new Response(null, { status: 202 });
}

function relayUnauthorized(request: Request, env: DaltokiEnv): boolean {
	const token = env.DALTOKI_RELAY_TOKEN ?? "";
	if (token === "") {
		return true;
	}
	const header = request.headers.get("Authorization") ?? "";
	const prefix = "Bearer ";
	if (!header.startsWith(prefix)) {
		return true;
	}
	return !sameBytes(header.slice(prefix.length), token);
}

export async function handleDaltokiRelay(
	request: Request,
	env: DaltokiEnv,
): Promise<Response> {
	if (request.method !== "POST") {
		return new Response("method not allowed", { status: 405 });
	}
	if (relayUnauthorized(request, env)) {
		return new Response("unauthorized", { status: 401 });
	}
	let payload: { after?: unknown; limit?: unknown; through?: unknown };
	try {
		payload = await request.json();
	} catch {
		return new Response("daltoki: malformed relay request", { status: 400 });
	}
	const url = new URL(request.url);
	const relay = env.DALTOKI_RELAY.getByName("daltoki-relay");
	if (url.pathname === "/daltoki/relay/pull") {
		return relay.fetch(
			new Request("https://relay/pull", {
				method: "POST",
				body: JSON.stringify(payload),
			}),
		);
	}
	if (url.pathname === "/daltoki/relay/ack") {
		return relay.fetch(
			new Request("https://relay/ack", {
				method: "POST",
				body: JSON.stringify(payload),
			}),
		);
	}
	return new Response("not found", { status: 404 });
}
