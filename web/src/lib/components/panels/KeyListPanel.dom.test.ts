import { cleanup, fireEvent, render } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test } from "vitest";
import App from "#lib/components/App.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type { RpcHandlers } from "#lib/types.ts";

afterEach(() => {
	cleanup();
	document.body.replaceChildren();
});

function idlePort(): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond: (): void => undefined,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
}

describe("key list panel", () => {
	test("? opens the key list and Esc returns focus", async () => {
		const dial = (_url: string, _handlers: RpcHandlers): RpcPort => idlePort();
		const session = new Session(dial);
		render(App, { props: { session } });
		const opener = document.createElement("button");
		document.body.append(opener);
		opener.focus();

		await fireEvent.keyDown(opener, { key: "?" });
		expect(session.panel).toBe("keys");
		await tick();
		const dialog = document.querySelector<HTMLElement>("dialog[open]");
		expect(dialog?.textContent).toContain("Composer");

		await fireEvent.keyDown(dialog as HTMLElement, { key: "Escape" });
		expect(session.panel).toBeNull();
		expect(document.querySelector("dialog[open]")).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
