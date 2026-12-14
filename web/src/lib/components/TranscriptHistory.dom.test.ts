import { cleanup, render, screen } from "@testing-library/svelte";
import { createRawSnippet, tick } from "svelte";
import { afterEach, expect, test, vi } from "vitest";
import Transcript from "#lib/components/Transcript.svelte";
import { transcriptForThread } from "#lib/reducer.ts";
import type { TranscriptItem } from "#lib/types.ts";
import Layout from "../../routes/+layout.svelte";

afterEach(cleanup);

test("a render failure leaves a visible reload action", async () => {
	const children = createRawSnippet(() => ({
		render: () => {
			throw new Error("broken transcript");
		},
	}));
	render(Layout, { props: { children } });
	await tick();
	expect(screen.getByRole("alert").textContent).toBe(
		"Unable to display this page. Reload to try again.",
	);
	expect(screen.getByRole("button", { name: "Reload" })).toBeDefined();
});

test("reopening reused command ids renders declined, interrupted and accepted rows", () => {
	const call: TranscriptItem = {
		kind: "commandExecution",
		id: "call-exec",
		command: "first-command",
		status: "declined",
		output: "",
		exitCode: null,
		durationMs: null,
	};
	const { items } = transcriptForThread({
		summary: {
			id: "thread",
			title: "",
			preview: "",
			status: "idle",
			updatedAt: 0,
			model: null,
			cwd: "/",
		},
		turns: [
			{
				id: "one",
				status: "interrupted",
				error: null,
				items: [
					call,
					{ ...call, command: "second-command", status: "interrupted" },
				],
			},
			{
				id: "two",
				status: "completed",
				error: null,
				items: [{ ...call, command: "third-command", status: "completed" }],
			},
		],
	});
	render(Transcript, {
		props: {
			threadId: "thread",
			items,
			turnStatus: "completed",
			error: null,
			plan: null,
			turnReview: null,
			connected: true,
			loading: false,
			awaitingApproval: new Set<string>(),
			childThreadIds: [],
			threads: [],
			userAgent: null,
			starting: false,
			onOpenThread: vi.fn(),
			onStart: vi.fn(),
			readOutput: vi.fn(),
			verbosity: "high",
		},
	});
	for (const command of [
		"$ first-command",
		"$ second-command",
		"$ third-command",
	]) {
		expect(screen.getByText(command)).toBeDefined();
	}
});
