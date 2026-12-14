import { describe, expect, test } from "vitest";
import {
	attachmentsOf,
	type ImageChip,
	messageInput,
	quoteText,
	shellText,
} from "./attachments";

test("quoteText fences any body", () => {
	let seed = 59;
	for (let i = 0; i < 100; i++) {
		seed = (seed * 48271) % 2147483647;
		const body = ["+code", "`".repeat(1 + (seed % 45)), "+tail"];
		const [label, opening, ...rest] = quoteText(
			"a.ts",
			"new",
			3,
			5,
			body,
		).split("\n");
		expect(label).toBe('File ```"a.ts"```:3-5 (new)');
		const marker = /^(`{3,})diff$/.exec(opening ?? "")?.[1];
		expect(marker).toBeDefined();
		const close = rest.findIndex(
			(line) =>
				/^ {0,3}`+\s*$/.test(line) &&
				line.trim().length >= (marker?.length ?? 0),
		);
		expect(rest.slice(0, close)).toEqual(body);
		expect(close).toBe(body.length);
	}
});

const shot: ImageChip = {
	kind: "image",
	id: 2,
	name: "shot.png",
	mime: "image/png",
	size: 8,
	dataUrl: "data:image/png;base64,iVBORw0KGgo=",
};

describe("messageInput", () => {
	test("puts the typed text first, then each paste, then the images", () => {
		expect(
			messageInput("please summarise", {
				texts: ["line 1\nline 2"],
				images: [shot],
			}),
		).toEqual([
			{
				type: "text",
				text: "please summarise\n\nline 1\nline 2",
				text_elements: [],
			},
			{
				type: "image",
				url: "data:image/png;base64,iVBORw0KGgo=",
				name: "shot.png",
			},
		]);
	});

	test("omits an empty typed text when attachments carry the message", () => {
		expect(messageInput("", { texts: ["pasted"], images: [] })).toEqual([
			{ type: "text", text: "pasted", text_elements: [] },
		]);
	});
});

describe("attachmentsOf", () => {
	test("sends a shell chip's text as one more text part", () => {
		expect(
			attachmentsOf([
				{
					kind: "shell",
					id: 3,
					n: 1,
					exitCode: 0,
					lines: 1,
					text: "Output of `ls` (exit 0):",
				},
			]),
		).toEqual({ texts: ["Output of `ls` (exit 0):"], images: [] });
	});
});

describe("shellText", () => {
	test("fences the output with a fence longer than any backtick run in it", () => {
		expect(shellText("cat notes.md", 0, "a\n```\nb")).toBe(
			"Output of `cat notes.md` (exit 0):\n````\na\n```\nb\n````",
		);
	});

	test("keeps the three-backtick fence when the output has no longer run", () => {
		expect(shellText("ls", 0, "x `` y")).toBe(
			"Output of `ls` (exit 0):\n```\nx `` y\n```",
		);
	});
});
