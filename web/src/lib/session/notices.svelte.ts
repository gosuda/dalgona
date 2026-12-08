import { threadTitle } from "../labels";
import {
	type AttentionKind,
	attentionTexts,
	type DesktopNotifications,
	desktopState,
	notificationPermission,
	visibilityState,
} from "../notifications";
import type { Notice, NoticeAction, NoticeTone, ThreadSummary } from "../types";
import { errorMessage } from "./types";

const MAX_NOTICES = 5;

export class NoticeStore {
	private noticeSeq = 0;

	notices: readonly Notice[] = $state([]);
	desktopNotifications: DesktopNotifications = $state(
		desktopState(notificationPermission()),
	);

	notify(
		tone: NoticeTone,
		text: string,
		actions: readonly NoticeAction[] = [],
	): number {
		const id = ++this.noticeSeq;
		const kept = this.notices.filter((notice) => notice.text !== text);
		this.notices = [...kept, { id, tone, text, actions }].slice(-MAX_NOTICES);
		return id;
	}

	dismiss(id: number): void {
		this.notices = this.notices.filter((notice) => notice.id !== id);
	}

	dismissText(text: string): void {
		this.notices = this.notices.filter((notice) => notice.text !== text);
	}

	clearErrors(): void {
		this.notices = this.notices.filter((notice) => notice.tone !== "error");
	}

	reportFailure(
		action: string,
		error: unknown,
		recovery: NoticeAction,
	): number {
		const detail = errorMessage(error);
		const sentence = detail.endsWith(".") ? detail : `${detail}.`;
		return this.notify("error", `${action}: ${sentence}`, [recovery]);
	}

	async requestDesktopNotifications(): Promise<void> {
		if (notificationPermission() === undefined) return;
		await Notification.requestPermission();
		this.desktopNotifications = desktopState(notificationPermission());
	}

	notifyAttention(
		kind: AttentionKind,
		threadId: string,
		threads: readonly ThreadSummary[],
	): void {
		const permission = notificationPermission();
		this.desktopNotifications = desktopState(permission);
		if (permission !== "granted" || visibilityState() !== "hidden") return;
		const thread = threads.find((entry) => entry.id === threadId);
		try {
			new Notification(attentionTexts[kind], {
				body: thread === undefined ? threadId : threadTitle(thread),
				tag: threadId,
			});
		} catch {
			this.desktopNotifications = "unsupported";
		}
	}
}
