import { getAbortSignal } from "svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { TreeTurn } from "#lib/types.ts";

export class TurnSelection {
	turns: readonly TreeTurn[] = $state.raw([]);
	selected: string | null = $state(null);
	error: string = $state("");

	async load(
		session: Session,
		panel: "fork" | "rewind" | "tree",
	): Promise<void> {
		const signal = getAbortSignal();
		const opened = session.openedPanel;
		const threadId = session.activeThreadId;
		const preset = session.panelTurnId;
		const current = () =>
			!signal.aborted &&
			session.openedPanel === opened &&
			session.activeThreadId === threadId;
		this.turns = [];
		this.selected = null;
		this.error = "";
		try {
			const turns = await session.threadTurns();
			if (!current()) return;
			const choices =
				panel === "rewind" ? turns.filter((turn) => turn.active) : turns;
			this.turns = choices;
			this.selected =
				choices.find((turn) =>
					panel === "tree" ? turn.active : turn.turnId === preset,
				)?.turnId ?? null;
		} catch (failure) {
			if (current()) this.error = errorMessage(failure);
		}
	}
}
