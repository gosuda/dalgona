import { describe, expect, test } from "vitest";
import { parseComposerText, slashCommands } from "#lib/commands.ts";

describe("composer text", () => {
	test("// sends a literal slash", () => {
		expect(parseComposerText("//etc is odd")).toEqual({
			kind: "message",
			text: "/etc is odd",
		});
		expect(parseComposerText("//")).toEqual({
			kind: "message",
			text: "/",
		});
	});

	test("/mod is a command query", () => {
		expect(parseComposerText("/mod")).toEqual({
			kind: "command",
			query: "mod",
		});
		expect(parseComposerText("/")).toEqual({
			kind: "command",
			query: "",
		});
	});

	test("/model foo is a command query for the whole text, so no command matches", () => {
		expect(parseComposerText("/model foo")).toEqual({
			kind: "command",
			query: "model foo",
		});
	});

	test("/etc/hosts with a space is a message", () => {
		expect(parseComposerText("/etc/hosts with a space")).toEqual({
			kind: "message",
			text: "/etc/hosts with a space",
		});
	});

	test("plain text is a message", () => {
		expect(parseComposerText("fix the test")).toEqual({
			kind: "message",
			text: "fix the test",
		});
	});

	test("a leading ! is a shell line that keeps its exact text", () => {
		expect(parseComposerText("!  ls -la ")).toEqual({
			kind: "shell",
			command: "  ls -la ",
		});
	});

	test("a leading !! is a local shell escape that keeps its exact text", () => {
		expect(parseComposerText("!!git status -sb")).toEqual({
			kind: "localShell",
			command: "git status -sb",
		});
	});

	test("removing the // escape keeps the rest exactly", () => {
		expect(parseComposerText("// help \n")).toEqual({
			kind: "message",
			text: "/ help \n",
		});
	});

	test("fullwidth lookalikes stay message text", () => {
		for (const text of ["\uff0fhelp", "\uff01ls", "\uff20file"]) {
			expect(parseComposerText(text)).toEqual({ kind: "message", text });
		}
	});

	test("registers all 11 humane-harness shared slash commands", () => {
		const names = new Set(slashCommands.map((entry) => entry.name));
		for (const required of [
			"preset",
			"usage",
			"flow",
			"agents",
			"btw",
			"undo-files",
			"bug",
			"handoff",
			"copy",
			"mcp",
			"run",
			"keywords",
		]) {
			expect(names.has(required), required).toBe(true);
		}
	});
});
