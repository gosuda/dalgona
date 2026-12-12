import { strict as assert } from "node:assert";
import { createHash, createHmac } from "node:crypto";
import { test } from "node:test";
import {
	DaltokiRelay,
	type DaltokiStorage,
	handleDaltokiRelay,
	handleDaltokiWebhook,
	type RelayEnvelope,
} from "./daltoki.ts";

const WEBHOOK_SECRET = "webhook-secret-for-tests";
const RELAY_TOKEN = "relay-token-for-tests";

type HandlerEnv = Parameters<typeof handleDaltokiWebhook>[1];

type ListCall = {
	prefix: string | undefined;
	startAfter: string | undefined;
	limit: number | undefined;
	returnedKeys: string[];
};

function createStorage(): {
	storage: DaltokiStorage;
	values: () => unknown[];
	keys: () => string[];
	listCalls: ListCall[];
	alarms: () => number[];
	clearListCalls: () => void;
} {
	const data = new Map<string, unknown>();
	const listCalls: ListCall[] = [];
	const alarms: number[] = [];
	let scheduledAlarm: number | null = null;
	return {
		storage: {
			get: async <T>(key: string) => data.get(key) as T | undefined,
			put: async (key: string, value: unknown) => {
				data.set(key, value);
			},
			delete: async (key: string) => data.delete(key),
			list: async <T>({
				prefix,
				startAfter,
				limit,
			}: {
				prefix?: string;
				startAfter?: string;
				limit?: number;
			} = {}) => {
				const out = new Map<string, unknown>();
				const sorted = [...data.keys()].sort();
				for (const key of sorted) {
					if (prefix !== undefined && !key.startsWith(prefix)) {
						continue;
					}
					if (startAfter !== undefined && key <= startAfter) {
						continue;
					}
					if (out.size >= (limit ?? Number.POSITIVE_INFINITY)) {
						break;
					}
					out.set(key, data.get(key));
				}
				listCalls.push({
					prefix,
					startAfter,
					limit,
					returnedKeys: [...out.keys()],
				});
				return out as Map<string, T>;
			},
			getAlarm: async () => scheduledAlarm,
			setAlarm: async (scheduledTime: number | Date) => {
				const at =
					scheduledTime instanceof Date
						? scheduledTime.getTime()
						: scheduledTime;
				scheduledAlarm = at;
				alarms.push(at);
			},
		} as DaltokiStorage,
		values: () => [...data.values()],
		keys: () => [...data.keys()].sort(),
		listCalls,
		alarms: () => [...alarms],
		clearListCalls: () => {
			listCalls.length = 0;
		},
	};
}

function createHarness(): {
	env: HandlerEnv;
	relay: DaltokiRelay;
	storage: DaltokiStorage;
	values: () => unknown[];
	keys: () => string[];
	listCalls: ListCall[];
	alarms: () => number[];
	clearListCalls: () => void;
} {
	const { storage, values, keys, listCalls, alarms, clearListCalls } =
		createStorage();
	const relay = new DaltokiRelay({ storage });
	const namespace = {
		getByName: (_name: string) => ({
			fetch: (request: Request) => relay.fetch(request),
		}),
	};
	const env = {
		DALTOKI_WEBHOOK_SECRET: WEBHOOK_SECRET,
		DALTOKI_RELAY_TOKEN: RELAY_TOKEN,
		DALTOKI_RELAY: namespace,
	} as unknown as HandlerEnv;
	return {
		env,
		relay,
		storage,
		values,
		keys,
		listCalls,
		alarms,
		clearListCalls,
	};
}

const START = Date.UTC(2026, 0, 1);
const DAY_MS = 86400000;
const ALPHABET =
	"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";

function jsonString(size: number): Buffer {
	const raw = Buffer.alloc(size);
	raw[0] = 0x22;
	raw[size - 1] = 0x22;
	for (let i = 1; i < size - 1; i += 1) {
		raw[i] = ALPHABET.charCodeAt((i + Math.floor(i / 62)) % 62);
	}
	return raw;
}

async function fill(
	relay: DaltokiRelay,
	count: number,
	raw: Uint8Array,
): Promise<void> {
	const body = Buffer.from(raw).toString("base64");
	const bodySHA256 = createHash("sha256").update(raw).digest("hex");
	for (let i = 1; i <= count; i += 1) {
		const response = await relay.fetch(
			new Request("https://relay/put", {
				method: "POST",
				body: JSON.stringify({
					deliveryID: `delivery-${i}`,
					event: "issues",
					receivedAt: new Date().toISOString(),
					bodySHA256,
					signature: "",
					body,
				} satisfies RelayEnvelope),
			}),
		);
		assert.deepEqual(
			[i, response.status, await response.json()],
			[i, 200, { result: "stored" }],
		);
	}
}

async function deliver(
	env: HandlerEnv,
	delivery: string,
	raw: Uint8Array,
): Promise<Response> {
	return handleDaltokiWebhook(webhookRequest(raw, { delivery }), env);
}

function sign(secret: string, body: Uint8Array): string {
	return `sha256=${createHmac("sha256", secret).update(body).digest("hex")}`;
}

function webhookRequest(
	body: Uint8Array,
	options: { secret?: string; delivery?: string; event?: string } = {},
): Request {
	const headers: Record<string, string> = {
		"X-GitHub-Delivery": options.delivery ?? "delivery-1",
		"X-GitHub-Event": options.event ?? "issues",
		"X-Hub-Signature-256": sign(options.secret ?? WEBHOOK_SECRET, body),
		"Content-Type": "application/json",
	};
	return new Request("https://example/daltoki/webhook", {
		method: "POST",
		headers,
		body,
	});
}

function relayRequest(
	path: "/daltoki/relay/pull" | "/daltoki/relay/ack",
	payload: unknown,
	token = RELAY_TOKEN,
): Request {
	return new Request(`https://example${path}`, {
		method: "POST",
		headers: {
			Authorization: `Bearer ${token}`,
			"Content-Type": "application/json",
		},
		body: JSON.stringify(payload),
	});
}

async function pull(
	env: HandlerEnv,
	after = "",
	limit = 100,
): Promise<{ items: RelayEnvelope[]; next: string }> {
	const response = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/pull", { after, limit }),
		env,
	);
	assert.equal(response.status, 200);
	return (await response.json()) as { items: RelayEnvelope[]; next: string };
}

test("webhook intake stores a signed envelope for relay pull", async () => {
	const { env } = createHarness();
	const raw = Buffer.from(JSON.stringify({ action: "opened" }));
	const response = await handleDaltokiWebhook(webhookRequest(raw), env);
	assert.equal(response.status, 202);
	const page = await pull(env);
	assert.equal(page.items.length, 1);
	const item = page.items[0] as RelayEnvelope;
	assert.equal(item.deliveryID, "delivery-1");
	assert.equal(item.event, "issues");
	assert.equal(item.bodySHA256, createHash("sha256").update(raw).digest("hex"));
	assert.equal(Buffer.from(item.body, "base64").toString(), raw.toString());
	assert.equal(page.next, "delivery-1");
});

test("duplicate delivery with identical bytes returns 202 without a second copy", async () => {
	const { env } = createHarness();
	const raw = Buffer.from(JSON.stringify({ action: "opened" }));
	const first = await handleDaltokiWebhook(webhookRequest(raw), env);
	const second = await handleDaltokiWebhook(webhookRequest(raw), env);
	assert.equal(first.status, 202);
	assert.equal(second.status, 202);
	const page = await pull(env);
	assert.equal(page.items.length, 1);
});

test("same delivery id with different bytes returns 409", async () => {
	const { env } = createHarness();
	const first = await handleDaltokiWebhook(
		webhookRequest(Buffer.from('{"action":"opened"}')),
		env,
	);
	assert.equal(first.status, 202);
	const conflict = await handleDaltokiWebhook(
		webhookRequest(Buffer.from('{"action":"closed"}')),
		env,
	);
	assert.equal(conflict.status, 409);
	assert.equal(await conflict.text(), "daltoki: delivery id conflict");
});

test("invalid webhook signature returns 401", async () => {
	const { env } = createHarness();
	const response = await handleDaltokiWebhook(
		webhookRequest(Buffer.from("{}"), { secret: "wrong-secret" }),
		env,
	);
	assert.equal(response.status, 401);
	assert.equal(await response.text(), "daltoki: invalid webhook signature");
});

test("oversize webhook payload returns 413", async () => {
	const { env } = createHarness();
	const raw = Buffer.alloc(1048576 + 1, 7);
	const response = await handleDaltokiWebhook(webhookRequest(raw), env);
	assert.equal(response.status, 413);
	assert.equal(await response.text(), "daltoki: webhook exceeds 1048576 bytes");
	assert.equal((await pull(env)).items.length, 0);
});

test("missing delivery headers return 400", async () => {
	const { env } = createHarness();
	const request = new Request("https://example/daltoki/webhook", {
		method: "POST",
		body: "{}",
	});
	const response = await handleDaltokiWebhook(request, env);
	assert.equal(response.status, 400);
});

test("relay routes reject a missing or wrong bearer token", async () => {
	const { env } = createHarness();
	const missing = await handleDaltokiRelay(
		new Request("https://example/daltoki/relay/pull", {
			method: "POST",
			body: "{}",
		}),
		env,
	);
	assert.equal(missing.status, 401);
	const wrong = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/pull", { after: "" }, "wrong"),
		env,
	);
	assert.equal(wrong.status, 401);
	const ackWrong = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/ack", { through: "delivery-1" }, "wrong"),
		env,
	);
	assert.equal(ackWrong.status, 401);
});

test("ack after durability removes only acknowledged envelopes", async () => {
	const { env } = createHarness();
	for (const id of ["delivery-1", "delivery-2"]) {
		const response = await handleDaltokiWebhook(
			webhookRequest(Buffer.from(`{"id":"${id}"}`), { delivery: id }),
			env,
		);
		assert.equal(response.status, 202);
	}
	const ack = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/ack", { through: "delivery-1" }),
		env,
	);
	assert.equal(ack.status, 204);
	const page = await pull(env, "delivery-1");
	assert.equal(page.items.length, 1);
	assert.equal((page.items[0] as RelayEnvelope).deliveryID, "delivery-2");
	const drained = await pull(env, "delivery-2");
	assert.equal(drained.items.length, 0);
	assert.equal(drained.next, "delivery-2");
});

test("tombstone keeps deduplicating after ack", async () => {
	const { env } = createHarness();
	const raw = Buffer.from(JSON.stringify({ action: "opened" }));
	assert.equal(
		(await handleDaltokiWebhook(webhookRequest(raw), env)).status,
		202,
	);
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "delivery-1" }),
				env,
			)
		).status,
		204,
	);
	assert.equal(
		(await handleDaltokiWebhook(webhookRequest(raw), env)).status,
		202,
	);
	assert.equal((await pull(env)).items.length, 0);
});

test("pull stops adding envelopes once 786432 base64 bytes are reached", async () => {
	const { env } = createHarness();
	const raw = jsonString(300000);
	for (const id of ["delivery-1", "delivery-2", "delivery-3"]) {
		assert.equal((await deliver(env, id, raw)).status, 202);
	}
	const first = await pull(env);
	assert.deepEqual(
		first.items.map((item) => item.deliveryID),
		["delivery-1", "delivery-2"],
	);
	assert.equal(
		first.items.reduce((sum, item) => sum + item.body.length, 0),
		800000,
	);
	assert.equal(first.next, "delivery-2");
	const second = await pull(env, first.next);
	assert.deepEqual(
		second.items.map((item) => item.deliveryID),
		["delivery-3"],
	);
});

test("pull holds a second large envelope for the next pull", async () => {
	const { env } = createHarness();
	const raw = jsonString(600000);
	assert.equal((await deliver(env, "delivery-1", raw)).status, 202);
	assert.equal((await deliver(env, "delivery-2", raw)).status, 202);
	const first = await pull(env);
	assert.deepEqual(
		first.items.map((item) => item.deliveryID),
		["delivery-1"],
	);
	assert.equal((first.items[0] as RelayEnvelope).body.length, 800000);
	const second = await pull(env, first.next);
	assert.deepEqual(
		second.items.map((item) => item.deliveryID),
		["delivery-2"],
	);
});

test("pull delivers one maximum-size webhook above the byte cap", async () => {
	const { env } = createHarness();
	const raw = jsonString(1048576);
	assert.equal((await deliver(env, "delivery-1", raw)).status, 202);
	const page = await pull(env);
	assert.equal(page.items.length, 1);
	const body = (page.items[0] as RelayEnvelope).body;
	assert.equal(body.length, 1398104);
	assert.ok(Buffer.from(body, "base64").equals(raw));
});

test("queue of 10000 items rejects the next delivery with 503", async () => {
	const { env, relay } = createHarness();
	const raw = Buffer.from("{}");
	await fill(relay, 10000, raw);
	const full = await deliver(env, "delivery-10001", raw);
	assert.equal(full.status, 503);
	assert.equal(await full.text(), "daltoki: relay queue is full");
	const ack = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/ack", { through: "delivery-1" }),
		env,
	);
	assert.equal(ack.status, 204);
	assert.equal((await deliver(env, "delivery-10001", raw)).status, 202);
});

test("queue of 64 MiB rejects one more byte with 503", async () => {
	const { env, relay } = createHarness();
	await fill(relay, 64, jsonString(1048576));
	const full = await deliver(env, "delivery-65", Buffer.from("1"));
	assert.equal(full.status, 503);
	assert.equal(await full.text(), "daltoki: relay queue is full");
});

test("pull drops an envelope after seven days", async (t) => {
	t.mock.timers.enable({ apis: ["Date"], now: START });
	const { env } = createHarness();
	assert.equal(
		(await deliver(env, "delivery-1", Buffer.from("{}"))).status,
		202,
	);
	t.mock.timers.setTime(START + 7 * DAY_MS - 1000);
	assert.equal((await pull(env)).items.length, 1);
	t.mock.timers.setTime(START + 7 * DAY_MS + 1000);
	assert.equal((await pull(env)).items.length, 0);
});

test("tombstone expires after 30 days and readmits the delivery id", async (t) => {
	t.mock.timers.enable({ apis: ["Date"], now: START });
	const { env } = createHarness();
	const opened = Buffer.from('{"action":"opened"}');
	const closed = Buffer.from('{"action":"closed"}');
	assert.equal((await deliver(env, "delivery-1", opened)).status, 202);
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "delivery-1" }),
				env,
			)
		).status,
		204,
	);
	t.mock.timers.setTime(START + 30 * DAY_MS - 1000);
	assert.equal((await pull(env)).items.length, 0);
	assert.equal((await deliver(env, "delivery-1", closed)).status, 409);
	t.mock.timers.setTime(START + 30 * DAY_MS + 1000);
	assert.equal((await deliver(env, "delivery-1", closed)).status, 202);
	const page = await pull(env);
	assert.equal(page.items.length, 1);
	assert.ok(
		Buffer.from((page.items[0] as RelayEnvelope).body, "base64").equals(closed),
	);
});

test("200 KiB body round-trips across segments of at most 96 KiB", async () => {
	const { env, values } = createHarness();
	const raw = jsonString(204800);
	assert.equal((await deliver(env, "delivery-1", raw)).status, 202);
	const segments = values().filter(
		(value): value is string => typeof value === "string",
	);
	assert.deepEqual(
		segments.map((segment) => segment.length),
		[98304, 98304, 76460],
	);
	const page = await pull(env);
	assert.equal(page.items.length, 1);
	assert.ok(
		Buffer.from((page.items[0] as RelayEnvelope).body, "base64").equals(raw),
	);
});

test("pull returns at most 100 items", async () => {
	const { env } = createHarness();
	for (let i = 1; i <= 101; i += 1) {
		assert.equal(
			(await deliver(env, `delivery-${i}`, Buffer.from("{}"))).status,
			202,
		);
	}
	const clamped = await pull(env, "", 1000);
	assert.equal(clamped.items.length, 100);
	assert.equal(clamped.next, "delivery-100");
	const unset = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/pull", { after: "" }),
		env,
	);
	assert.equal(
		((await unset.json()) as { items: RelayEnvelope[] }).items.length,
		100,
	);
	const rest = await pull(env, clamped.next);
	assert.deepEqual(
		rest.items.map((item) => item.deliveryID),
		["delivery-101"],
	);
	assert.equal((await pull(env, "", 2)).items.length, 2);
});

test("empty and caught-up pull performs zero storage list scans", async () => {
	const { env, listCalls, clearListCalls } = createHarness();
	for (let i = 1; i <= 25; i += 1) {
		assert.equal(
			(await deliver(env, `delivery-${i}`, Buffer.from("{}"))).status,
			202,
		);
	}
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "delivery-25" }),
				env,
			)
		).status,
		204,
	);
	clearListCalls();
	assert.deepEqual(await pull(env), { items: [], next: "" });
	assert.deepEqual(await pull(env, "delivery-25"), {
		items: [],
		next: "delivery-25",
	});
	assert.equal(listCalls.length, 0);
});

test("active pull reads bounded head keys without scanning tombstones or body chunks", async () => {
	const { env, listCalls, clearListCalls } = createHarness();
	for (let i = 1; i <= 10; i += 1) {
		assert.equal(
			(await deliver(env, `old-${i}`, Buffer.from("{}"))).status,
			202,
		);
	}
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "old-10" }),
				env,
			)
		).status,
		204,
	);
	const raw = jsonString(204800);
	for (const id of ["big-1", "big-2", "big-3"]) {
		assert.equal((await deliver(env, id, raw)).status, 202);
	}
	clearListCalls();
	const first = await pull(env, "", 1);
	assert.deepEqual(
		first.items.map((item) => item.deliveryID),
		["big-1"],
	);
	assert.ok(
		Buffer.from((first.items[0] as RelayEnvelope).body, "base64").equals(raw),
	);
	assert.equal(listCalls.filter((call) => call.prefix === "dlv:").length, 0);
	const totalListed = listCalls.reduce(
		(sum, call) => sum + call.returnedKeys.length,
		0,
	);
	assert.equal(totalListed, 1);
	const rest = await pull(env, "big-1", 10);
	assert.deepEqual(
		rest.items.map((item) => item.deliveryID),
		["big-2", "big-3"],
	);
	clearListCalls();
	const caughtUp = await pull(env, "big-3", 10);
	assert.deepEqual(caughtUp, { items: [], next: "big-3" });
	assert.equal(listCalls.length, 0);
});

test("tombstone cleanup runs via alarm and write batches without scanning on pull", async (t) => {
	t.mock.timers.enable({ apis: ["Date"], now: START });
	const { env, relay, keys, listCalls, alarms, clearListCalls } =
		createHarness();
	for (let i = 1; i <= 5; i += 1) {
		assert.equal(
			(await deliver(env, `batch1-${i}`, Buffer.from("{}"))).status,
			202,
		);
	}
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "batch1-5" }),
				env,
			)
		).status,
		204,
	);
	assert.ok(alarms().includes(START + 30 * DAY_MS));
	t.mock.timers.setTime(START + 30 * DAY_MS + 1000);
	clearListCalls();
	assert.deepEqual(await pull(env), { items: [], next: "" });
	assert.equal(listCalls.length, 0);
	const alarmable = relay as unknown as { alarm?: () => Promise<void> };
	assert.equal(typeof alarmable.alarm, "function");
	await alarmable.alarm?.();
	assert.equal(keys().filter((key) => key.startsWith("dlv:")).length, 0);

	const secondStart = START + 31 * DAY_MS;
	t.mock.timers.setTime(secondStart);
	for (let i = 1; i <= 3; i += 1) {
		assert.equal(
			(await deliver(env, `batch2-${i}`, Buffer.from("{}"))).status,
			202,
		);
	}
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "batch2-3" }),
				env,
			)
		).status,
		204,
	);
	t.mock.timers.setTime(secondStart + 30 * DAY_MS + 1000);
	assert.equal((await deliver(env, "batch3-1", Buffer.from("{}"))).status, 202);
	assert.deepEqual(
		keys().filter((key) => key.startsWith("dlv:")),
		["dlv:batch3-1"],
	);
});

test("alarm at exact tombstone expiry millisecond deletes expired keys without rescheduling", async (t) => {
	t.mock.timers.enable({ apis: ["Date"], now: START });
	const { env, relay, keys, alarms } = createHarness();
	const opened = Buffer.from('{"action":"opened"}');
	const closed = Buffer.from('{"action":"closed"}');
	assert.equal((await deliver(env, "exact-1", opened)).status, 202);
	assert.equal(
		(
			await handleDaltokiRelay(
				relayRequest("/daltoki/relay/ack", { through: "exact-1" }),
				env,
			)
		).status,
		204,
	);
	const exactExpiry = START + 30 * DAY_MS;
	assert.deepEqual(alarms(), [exactExpiry]);
	t.mock.timers.setTime(exactExpiry);
	const alarmable = relay as unknown as { alarm?: () => Promise<void> };
	await alarmable.alarm?.();
	assert.equal(keys().filter((key) => key.startsWith("dlv:")).length, 0);
	assert.equal(alarms().length, 1);

	assert.equal((await deliver(env, "exact-2", opened)).status, 202);
	t.mock.timers.setTime(exactExpiry + 30 * DAY_MS);
	assert.equal((await deliver(env, "exact-2", closed)).status, 202);
});

test("legacy env and dlv records migrate before pull, ack, and alarm", async (t) => {
	t.mock.timers.enable({ apis: ["Date"], now: START });
	const { env, relay, storage, keys, alarms } = createHarness();
	const raw = jsonString(120 * 1024);
	const body = raw.toString("base64");
	const bodySHA256 = createHash("sha256").update(raw).digest("hex");
	const receivedAt = new Date(START).toISOString();
	const tombstoneUntil = new Date(START + 30 * DAY_MS).toISOString();
	const chunkSize = 96 * 1024;
	const chunks = Math.ceil(body.length / chunkSize);

	await storage.put("env:1", {
		deliveryID: "legacy-1",
		event: "issues",
		receivedAt,
		bodySHA256,
		signature: "",
		chunks,
	});
	for (let i = 0; i < chunks; i += 1) {
		await storage.put(
			`env:1:${i}`,
			body.slice(i * chunkSize, (i + 1) * chunkSize),
		);
	}
	await storage.put("dlv:legacy-1", {
		seq: 1,
		digest: bodySHA256,
		receivedAt,
		tombstoneUntil,
	});
	await storage.put("meta:count", 1);
	await storage.put("meta:bytes", raw.byteLength);
	await storage.put("meta:head", 1);

	const pulled = await pull(env);
	assert.equal(pulled.items.length, 1);
	assert.equal(pulled.items[0]?.deliveryID, "legacy-1");
	assert.equal(pulled.items[0]?.body, body);
	assert.equal(
		keys().some((key) => key.startsWith("env:")),
		false,
	);
	assert.ok(alarms().includes(START + 30 * DAY_MS));

	const ackResponse = await handleDaltokiRelay(
		relayRequest("/daltoki/relay/ack", { through: "legacy-1" }),
		env,
	);
	assert.equal(ackResponse.status, 204);
	assert.equal(await storage.get<number>("meta:count"), 0);
	assert.equal(await storage.get<number>("meta:bytes"), 0);

	t.mock.timers.setTime(START + 30 * DAY_MS + 1000);
	const alarmable = relay as unknown as { alarm?: () => Promise<void> };
	await alarmable.alarm?.();
	assert.equal(keys().filter((key) => key.startsWith("dlv:")).length, 0);
});
