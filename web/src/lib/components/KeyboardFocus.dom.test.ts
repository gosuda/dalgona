import { cleanup, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import { RpcError } from "#lib/protocol.ts";
import { Session } from "#lib/session.svelte.ts";
import type { JsonValue } from "#lib/types.ts";

afterEach(cleanup);

function workspace(thread: string | null) {
	let version = "a".repeat(64);
	let icons = "auto";
	const expectedVersionKey = "expectedVersion";
	const session = new Session(() => ({
		open: () => Promise.withResolvers<void>().promise,
		close: () => {},
		notify: () => {},
		respond: () => {},
		async call<T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		) {
			switch (method) {
				case "config/batchWrite": {
					if (version === "a".repeat(64)) version = "b".repeat(64);
					else if (
						typeof params === "object" &&
						params !== null &&
						"expectedVersion" in params &&
						params[expectedVersionKey] === version
					)
						icons = "unicode";
					else throw new RpcError(-32600, "version mismatch");
					return parse({ status: "ok", version });
				}
				case "config/read":
					return parse({ config: { model: "local/small" }, origins: {} });
				case "dalgona/settings/read":
					return parse({
						version,
						settings: [
							{ key: "icons", value: icons, defaultValue: "auto", options: [] },
						],
					});
				default:
					throw new Error(method);
			}
		},
	}));
	session.start({
		hash: "#token=test",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	session.connection = "connected";
	session.activeThreadId = thread;
	session.settingsVersion = version;
	session.settingValues = [{ key: "icons", value: icons }];
	render(App, { props: { session } });
	return { session, user: userEvent.setup() };
}

test("main Start thread hands focus to Message", async () => {
	const { session } = workspace(null);
	const start = document.querySelector<HTMLButtonElement>(
		".empty-state button",
	);
	if (!start) throw new Error("missing Start thread");
	start.focus();
	session.activeThreadId = "thread-1";
	await tick();
	expect(document.activeElement).toBe(screen.getByLabelText("Message"));
	session.stop();
});

test("exit and reconnect carry keyboard focus across both views", async () => {
	const { session, user } = workspace("thread-1");
	vi.spyOn(window, "close").mockImplementation(() => {});
	await user.type(screen.getByLabelText("Message"), "/exit{Enter}");
	const reconnect = screen.getByRole("button", { name: "Reconnect" });
	expect.soft(document.activeElement).toBe(reconnect);
	await user.click(reconnect);
	session.connection = "connected";
	await tick();
	expect(document.activeElement).toBe(screen.getByLabelText("Message"));
	session.stop();
});

test("one Settings save succeeds after switching models", async () => {
	const { session, user } = workspace("thread-1");
	session.openPanel("model");
	await session.saveModel("local/small", null);
	await user.type(screen.getByLabelText("Message"), "/settings{Enter}");
	await user.selectOptions(screen.getByLabelText("Icons"), "unicode");
	await user.click(screen.getByRole("button", { name: "Save" }));
	expect(session.panel).toBeNull();
	expect(session.settingValues).toEqual([{ key: "icons", value: "unicode" }]);
	session.stop();
});

test("Settings Save returns the typing caret to Message", async () => {
	const { session, user } = workspace("thread-1");
	const field = screen.getByLabelText("Message");
	await user.type(field, "/settings{Enter}");
	const save = screen.getByRole("button", { name: "Save" });
	const form = document.querySelector("dialog[open] form");
	if (!form) throw new Error("missing settings form");
	save.focus();
	document.getSelection()?.collapse(form, 0);
	await user.keyboard("{Enter}");
	expect(document.activeElement).toBe(field);
	expect(form.contains(document.getSelection()?.anchorNode ?? null)).toBe(
		false,
	);
	await user.keyboard("@notes");
	expect(field).toHaveProperty("value", "@notes");
	session.stop();
});
