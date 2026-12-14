import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import PresetPanel from "#lib/components/panels/PresetPanel.svelte";
import type { DeciderCheck, DeciderList } from "#lib/decider.ts";
import { Session } from "#lib/session.svelte.ts";

const candidates = [
	{
		spec: "decisions:typesafe/jev-latest",
		label: "TypeSafe",
		provider: "typesafe",
		authenticated: true,
	},
	{
		spec: "decisions:nace/drex-latest",
		label: "Nace",
		provider: "nace",
		authenticated: true,
	},
	{
		spec: "decisions:openrouter/typesafe/jev-1.14",
		label: "OpenRouter",
		provider: "openrouter",
		authenticated: false,
	},
] as const;

function listing(selected: string): DeciderList {
	return {
		selected,
		resolved: selected === "" ? candidates[0].spec : selected,
		candidates,
	};
}

const readyCheck: DeciderCheck = {
	ok: true,
	model: "jev-latest",
	elapsedMs: 312,
};

function fakeSession(): Session {
	const session = new Session(
		() => ({
			open: () => Promise.resolve(),
			notify: () => undefined,
			call: () => Promise.reject(new Error("unmocked")),
			respond: () => undefined,
			close: () => undefined,
		}),
		() => undefined,
	);
	session.connection = "connected";
	session.activeThreadId = null;
	vi.spyOn(session, "listPresets").mockResolvedValue({
		active: "",
		presets: [],
	});
	return session;
}

function row(name: RegExp): HTMLElement {
	return screen.getByRole("button", { name });
}

function nonEmptyAlerts(): string[] {
	return screen
		.queryAllByRole("alert")
		.map((node) => node.textContent ?? "")
		.filter((text) => text !== "");
}

async function openPanel(session: Session): Promise<void> {
	render(PresetPanel, { props: { session, open: true } });
	await screen.findByRole("button", { name: /^Automatic/ });
}

describe("PresetPanel decider row", () => {
	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	test("opening the panel lists the automatic row and every candidate with a status word beside it", async () => {
		const session = fakeSession();
		const listDeciders = vi
			.spyOn(session, "listDeciders")
			.mockResolvedValue(listing(""));
		await openPanel(session);
		expect(listDeciders).toHaveBeenCalledTimes(1);
		expect(
			row(/^Automatic · TypeSafe · Not checked Active$/).getAttribute(
				"aria-pressed",
			),
		).toBe("true");
		expect(row(/^TypeSafe · Not checked$/)).toBeTruthy();
		expect(row(/^OpenRouter · Sign in with \/login openrouter$/)).toBeTruthy();
		expect(row(/^Nace · Not checked$/).getAttribute("aria-pressed")).toBe(
			"false",
		);
	});

	test("choosing a candidate saves it, then checks it, and shows Ready with the measured time", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(listing(""));
		const calls: string[] = [];
		vi.spyOn(session, "setDecider").mockImplementation((spec) => {
			calls.push(`set ${spec}`);
			return Promise.resolve(listing(spec));
		});
		vi.spyOn(session, "checkDecider").mockImplementation((spec) => {
			calls.push(`check ${spec}`);
			return Promise.resolve(readyCheck);
		});
		await openPanel(session);
		await fireEvent.click(row(/^Nace/));
		await screen.findByText("Ready");
		expect(calls).toEqual([
			"set decisions:nace/drex-latest",
			"check decisions:nace/drex-latest",
		]);
		expect(row(/^Nace · Ready Active$/).getAttribute("aria-pressed")).toBe(
			"true",
		);
		expect(screen.getByText("jev-latest · 312 ms")).toBeTruthy();
		expect(screen.getByRole("status").textContent).toBe("Nace · Ready");
	});

	test("a saved model outside the candidates remains active and can be checked", async () => {
		const session = fakeSession();
		const spec = "llm:local/qwen-test";
		vi.spyOn(session, "listDeciders").mockResolvedValue(listing(spec));
		const check = vi
			.spyOn(session, "checkDecider")
			.mockResolvedValue(readyCheck);
		await openPanel(session);
		await fireEvent.click(row(/^llm:local\/qwen-test · Not checked Active$/));
		expect(check).toHaveBeenCalledWith(spec);
		expect(
			row(/^llm:local\/qwen-test · Ready Active$/).getAttribute("aria-pressed"),
		).toBe("true");
	});

	test("activating the selected row again checks without saving", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:typesafe/jev-latest"),
		);
		const setDecider = vi.spyOn(session, "setDecider");
		const checkDecider = vi
			.spyOn(session, "checkDecider")
			.mockResolvedValue(readyCheck);
		await openPanel(session);
		await fireEvent.click(row(/^TypeSafe/));
		await screen.findByText("Ready");
		expect(setDecider).not.toHaveBeenCalled();
		expect(checkDecider).toHaveBeenCalledWith("decisions:typesafe/jev-latest");
	});

	test("the automatic row saves an empty spec and checks the resolved value", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:nace/drex-latest"),
		);
		const setDecider = vi
			.spyOn(session, "setDecider")
			.mockResolvedValue(listing(""));
		const checkDecider = vi
			.spyOn(session, "checkDecider")
			.mockResolvedValue(readyCheck);
		await openPanel(session);
		await fireEvent.click(row(/^Automatic/));
		await screen.findByText("Ready");
		expect(setDecider).toHaveBeenCalledWith("");
		expect(checkDecider).toHaveBeenCalledWith("");
	});

	test("a candidate without sign-in opens the login panel for its provider and saves nothing", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(listing(""));
		const setDecider = vi.spyOn(session, "setDecider");
		const checkDecider = vi.spyOn(session, "checkDecider");
		const openLoginFor = vi
			.spyOn(session, "openLoginFor")
			.mockImplementation(() => undefined);
		await openPanel(session);
		await fireEvent.click(row(/^OpenRouter/));
		expect(openLoginFor).toHaveBeenCalledWith("openrouter");
		expect(setDecider).not.toHaveBeenCalled();
		expect(checkDecider).not.toHaveBeenCalled();
	});

	test("a failed save shows its message, keeps the previous selection and runs no check", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:typesafe/jev-latest"),
		);
		vi.spyOn(session, "setDecider").mockRejectedValue(
			new Error("decider is not writable"),
		);
		const checkDecider = vi.spyOn(session, "checkDecider");
		await openPanel(session);
		await fireEvent.click(row(/^Nace/));
		await waitFor(() => {
			expect(
				screen
					.getAllByRole("alert")
					.some(
						(a) =>
							a.textContent ===
							"Unable to save decider: decider is not writable.",
					),
			).toBe(true);
		});
		expect(row(/^TypeSafe/).getAttribute("aria-pressed")).toBe("true");
		expect(row(/^Nace/).getAttribute("aria-pressed")).toBe("false");
		expect(checkDecider).not.toHaveBeenCalled();
	});

	test("a failed check marks the row Unavailable with the server message", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:typesafe/jev-latest"),
		);
		vi.spyOn(session, "checkDecider").mockResolvedValue({
			ok: false,
			model: "jev-latest",
			elapsedMs: 8000,
			error: { kind: "timeout", message: "no answer within 8 seconds" },
		});
		await openPanel(session);
		await fireEvent.click(row(/^TypeSafe/));
		await screen.findByText("Unavailable");
		const detail = screen.getByText("no answer within 8 seconds");
		expect(row(/^TypeSafe/).getAttribute("aria-describedby")).toBe(detail.id);
		expect(nonEmptyAlerts()).toEqual([]);
	});

	test("a rejected key turns the row into a sign-in row that opens the login panel", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:typesafe/jev-latest"),
		);
		vi.spyOn(session, "checkDecider").mockResolvedValue({
			ok: false,
			model: "",
			elapsedMs: 40,
			error: { kind: "signin", message: "key rejected" },
		});
		const openLoginFor = vi
			.spyOn(session, "openLoginFor")
			.mockImplementation(() => undefined);
		await openPanel(session);
		await fireEvent.click(row(/^TypeSafe/));
		await screen.findByText("Sign in with /login typesafe");
		await fireEvent.click(row(/^TypeSafe/));
		expect(openLoginFor).toHaveBeenCalledWith("typesafe");
	});

	test("a check that finishes late for an older choice does not replace the newer result", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:typesafe/jev-latest"),
		);
		vi.spyOn(session, "setDecider").mockImplementation((spec) =>
			Promise.resolve(listing(spec)),
		);
		const slow = Promise.withResolvers<DeciderCheck>();
		vi.spyOn(session, "checkDecider").mockImplementation((spec) =>
			spec === "decisions:typesafe/jev-latest"
				? slow.promise
				: Promise.resolve(readyCheck),
		);
		await openPanel(session);
		await fireEvent.click(row(/^TypeSafe/));
		await screen.findByText("Checking");
		await fireEvent.click(row(/^Nace/));
		await screen.findByText("Ready");
		slow.resolve({
			ok: false,
			model: "",
			elapsedMs: 1,
			error: { kind: "network", message: "late failure" },
		});
		for (let turn = 0; turn < 10; turn += 1) await Promise.resolve();
		expect(screen.queryByText("late failure")).toBeNull();
		expect(row(/^Nace · Ready/)).toBeTruthy();
	});

	test("a check that throws is shown as Unavailable with the error text", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(
			listing("decisions:typesafe/jev-latest"),
		);
		vi.spyOn(session, "checkDecider").mockRejectedValue(
			new Error("connection closed"),
		);
		await openPanel(session);
		await fireEvent.click(row(/^TypeSafe/));
		await screen.findByText("Unavailable");
		expect(
			screen.getByText("Unable to check decider: connection closed."),
		).toBeTruthy();
	});

	test("a list that fails to load reads Unavailable with its message as detail and speaks no alert", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockRejectedValue(
			new Error("decider list unavailable"),
		);
		render(PresetPanel, { props: { session, open: true } });
		const detail = await screen.findByText(
			"Unable to load deciders: decider list unavailable.",
		);
		const failed = screen.getByRole("button", {
			name: /^Decider · Unavailable/,
		});
		expect(failed.getAttribute("aria-describedby")).toBe(detail.id);
		expect(screen.queryByRole("button", { name: /^Automatic/ })).toBeNull();
		expect(nonEmptyAlerts()).toEqual([]);
	});

	test("the panel keeps exactly one alert when the preset list and the decider list both fail", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listPresets").mockRejectedValue(
			new Error("preset list failed"),
		);
		vi.spyOn(session, "listDeciders").mockRejectedValue(
			new Error("decider list unavailable"),
		);
		render(PresetPanel, { props: { session, open: true } });
		await screen.findByText(
			"Unable to load deciders: decider list unavailable.",
		);
		await waitFor(() => {
			expect(nonEmptyAlerts()).toEqual([
				"Unable to load presets: preset list failed.",
			]);
		});
	});

	test("activating the Unavailable list row loads the list again", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders")
			.mockRejectedValueOnce(new Error("decider list unavailable"))
			.mockResolvedValue(listing(""));
		render(PresetPanel, { props: { session, open: true } });
		await fireEvent.click(
			await screen.findByRole("button", { name: /^Decider · Unavailable/ }),
		);
		expect(
			await screen.findByRole("button", { name: /^Automatic/ }),
		).toBeTruthy();
		expect(
			screen.queryByText("Unable to load deciders: decider list unavailable."),
		).toBeNull();
	});

	test("the section reads Loading until the list arrives", async () => {
		const session = fakeSession();
		const pending = Promise.withResolvers<DeciderList>();
		vi.spyOn(session, "listDeciders").mockReturnValue(pending.promise);
		render(PresetPanel, { props: { session, open: true } });
		await screen.findByText("Loading");
		pending.resolve(listing(""));
		await screen.findByRole("button", { name: /^Automatic/ });
		expect(screen.queryByText("Loading")).toBeNull();
	});

	test("the row being saved reads Saving and the other rows stay inert until the save ends", async () => {
		const session = fakeSession();
		vi.spyOn(session, "listDeciders").mockResolvedValue(listing(""));
		const saving = Promise.withResolvers<DeciderList>();
		const setDecider = vi
			.spyOn(session, "setDecider")
			.mockReturnValue(saving.promise);
		vi.spyOn(session, "checkDecider").mockResolvedValue(readyCheck);
		await openPanel(session);
		await fireEvent.click(row(/^Nace/));
		await screen.findByText("Saving");
		await fireEvent.click(row(/^TypeSafe/));
		expect(setDecider).toHaveBeenCalledTimes(1);
		saving.resolve(listing("decisions:nace/drex-latest"));
		await screen.findByText("Ready");
		expect(screen.queryByText("Saving")).toBeNull();
	});
});
