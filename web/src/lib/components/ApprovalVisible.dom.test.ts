import { cleanup, render } from "@testing-library/svelte";
import { afterEach, expect, test, vi } from "vitest";
import ApprovalCard from "#lib/components/ApprovalCard.svelte";
import type { ApprovalRequest } from "#lib/types.ts";

afterEach(cleanup);

function commandText(detail: string) {
	const request: ApprovalRequest = {
		id: "approval",
		method: "item/commandExecution/requestApproval",
		threadId: "thread",
		turnId: "turn",
		itemId: "item",
		title: "Run this command?",
		detail,
		reason: null,
	};
	const { container } = render(ApprovalCard, {
		props: {
			request,
			changes: [],
			position: 1,
			total: 1,
			subagent: null,
			onDecision: vi.fn(),
		},
	});
	return container.querySelector("pre")?.textContent ?? "";
}

test("command controls cannot hide or imitate literal escapes", () => {
	let source = "echo שלום <U+202E> <U+003C> ";
	for (let cp = 0; cp <= 0xffff; cp++) {
		const char = String.fromCodePoint(cp);
		if (
			/[\p{Cc}\p{Bidi_Control}\p{Default_Ignorable_Code_Point}\u2028\u2029]/u.test(
				char,
			)
		)
			source += char;
	}
	const shown = commandText(source);
	expect(shown).toContain("\t\n");
	expect(shown.replaceAll(/[\t\n]/g, "")).not.toMatch(
		/[\p{Cc}\p{Bidi_Control}\p{Default_Ignorable_Code_Point}\u2028\u2029]/u,
	);
	expect(
		shown.replace(/<U\+([0-9A-F]{4,6})>/g, (_, hex: string) =>
			String.fromCodePoint(Number.parseInt(hex, 16)),
		),
	).toBe(source);
});
