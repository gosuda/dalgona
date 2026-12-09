import { type Attachments, messageInput, NO_ATTACHMENTS } from "./attachments";
import type { JsonValue } from "./types";

export function turnSteerParams(
	threadId: string,
	expectedTurnId: string,
	text: string,
	attachments: Attachments = NO_ATTACHMENTS,
): JsonValue {
	if (threadId === "") {
		throw new Error("turnSteerParams requires a non-empty threadId");
	}
	if (expectedTurnId === "") {
		throw new Error("turnSteerParams requires a non-empty expectedTurnId");
	}
	return {
		threadId,
		expectedTurnId,
		input: messageInput(text, attachments),
	};
}
