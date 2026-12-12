import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, expect, test } from "vitest";
import App from "#lib/components/App.svelte";
import { Session } from "#lib/session.svelte.ts";

afterEach(cleanup);

test("an unavailable sandbox stays off while the draft pickers request read-only", async () => {
	const session = new Session(() => {
		throw new Error("picking a sandbox must not connect");
	});
	session.connection = "connected";
	session.sandboxCapabilities = {
		backend: "landlock",
		available: false,
		unavailableCause: "no landlock",
		networkEnforcement: "none",
	};
	render(App, { props: { session } });
	const picker = screen.getByRole("button", { name: "Sandbox · off" });
	await fireEvent.click(picker);
	await fireEvent.click(
		screen.getByRole("menuitemradio", { name: "read-only" }),
	);
	expect(screen.getByRole("img", { name: "Sandbox off" })).toBeTruthy();
	expect(picker.textContent).toContain("off (requested: read-only)");
	await fireEvent.click(picker);
	expect(
		screen.getByRole("menuitemradio", { name: "read-only", checked: true }),
	).toBeTruthy();
	await fireEvent.keyDown(picker, { key: "Escape" });

	session.openPanel("sandbox");
	await tick();
	const panel = within(screen.getByRole("dialog", { name: "Sandbox" }));
	expect(
		panel.getByText("Effective mode").nextElementSibling?.textContent,
	).toBe("off");
	expect(
		panel.getByRole("radio", { name: "read-only", checked: true }),
	).toBeTruthy();
});
