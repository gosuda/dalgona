import { describe, expect, it, vi } from "vitest";
import batch from "../../../internal/dal/tool/ask/testdata/transitions/client-batch.json";
import { RpcClient, rpcSocketUrl, tokenFromHash } from "./protocol.js";
import { QUESTION_METHOD } from "./types";

describe("tokenFromHash", () => {
	it("reads the token from the URL fragment", () => {
		expect(tokenFromHash("#token=abc123")).toBe("abc123");
	});

	it("returns an empty string when no token is present", () => {
		expect(tokenFromHash("")).toBe("");
		expect(tokenFromHash("#foo=bar")).toBe("");
	});
});

describe("rpcSocketUrl", () => {
	it("builds the websocket URL with an encoded token", () => {
		expect(rpcSocketUrl("example.com", true, "a b")).toBe(
			"wss://example.com/rpc?token=a%20b",
		);
		expect(rpcSocketUrl("example.com:8080", false, "abc")).toBe(
			"ws://example.com:8080/rpc?token=abc",
		);
		expect(rpcSocketUrl("example.com", true, "a&b=c+d/e")).toBe(
			"wss://example.com/rpc?token=a%26b%3Dc%2Bd%2Fe",
		);
	});
});

it("accepts a structured Ask through the socket and rejects a partial offer without delivering it", async () => {
	const send = vi.fn();
	const onQuestion = vi.fn();
	const onError = vi.fn();
	class Wire extends EventTarget {
		static readonly OPEN = 1;
		readonly readyState = 1;
		send = send;
		constructor() {
			super();
			queueMicrotask(() => {
				this.dispatchEvent(new Event("open"));
				for (const [id, params] of [
					batch,
					{ ...batch, serverTime: null },
				].entries()) {
					this.dispatchEvent(
						new MessageEvent("message", {
							data: JSON.stringify({
								jsonrpc: "2.0",
								method: QUESTION_METHOD,
								id: `req-${id}`,
								params,
							}),
						}),
					);
				}
			});
		}
	}
	vi.stubGlobal("WebSocket", Wire);
	try {
		const client = new RpcClient("ws://localhost", {
			onQuestion,
			onError,
			onRequest: vi.fn(),
			onNotification: vi.fn(),
			onStateChange: vi.fn(),
		});
		await client.open();
		expect(onQuestion).toHaveBeenCalledExactlyOnceWith(
			expect.objectContaining({ id: "req-0", expiresAt: batch.expiresAt }),
		);
		expect(onError).toHaveBeenCalledExactlyOnceWith("invalid question request");
		expect(JSON.parse(send.mock.calls[0]?.[0])).toMatchObject({
			id: "req-1",
			error: { code: -32602 },
		});
	} finally {
		vi.unstubAllGlobals();
	}
});
