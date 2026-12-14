import { cleanup, render, screen } from "@testing-library/svelte";
import { afterEach, expect, test, vi } from "vitest";
import NewThreadPanel from "#lib/components/panels/NewThreadPanel.svelte";
import { Session } from "#lib/session.svelte.ts";

afterEach(cleanup);

test("a reopened Start thread stays focusable without starting again", () => {
	const session = new Session(() => {
		throw new Error("unexpected connection");
	});
	session.startingThread = true;
	const create = vi.spyOn(session, "createThread").mockResolvedValue();
	render(NewThreadPanel, { props: { session, open: true } });
	const start = screen.getByRole("button", { name: "Start thread" });
	start.focus();
	start.click();
	expect(create).not.toHaveBeenCalled();
	expect(document.activeElement).toBe(start);
	expect(start.getAttribute("aria-disabled")).toBe("true");
});
