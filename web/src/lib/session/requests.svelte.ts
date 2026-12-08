import { questionResponse, resolutionNotice } from "../question";
import {
	forgetPatchChanges,
	itemKey,
	keepPendingPatchChanges,
	type PatchChanges,
	recordPatchChanges,
	resolveRequest,
	trackRequest,
} from "../reducer";
import type {
	AppNotification,
	ApprovalDecision,
	ApprovalRequest,
	FileChange,
	QuestionRequest,
	QuestionSelection,
	QuestionSubmission,
	RequestId,
	ServerRequest,
} from "../types";
import type { ConnectionManager } from "./connection.svelte";

export class RequestStore {
	private readonly connection: ConnectionManager;
	private readonly notifyWaiting: (threadId: string) => void;

	requests: readonly ServerRequest[] = $state([]);
	timedOutQuestions: ReadonlySet<string> = $state(new Set());
	questionSubmissions: ReadonlyMap<RequestId, QuestionSubmission> = $state.raw(
		new Map(),
	);
	patchChanges: PatchChanges = $state({});

	constructor(
		connection: ConnectionManager,
		notifyWaiting: (threadId: string) => void,
	) {
		this.connection = connection;
		this.notifyWaiting = notifyWaiting;
	}

	resetForConnect(): void {
		this.requests = [];
		this.questionSubmissions = new Map();
	}

	keepPending(): void {
		this.patchChanges = keepPendingPatchChanges(
			this.patchChanges,
			this.requests,
		);
	}

	trackIncoming(request: ServerRequest): void {
		this.requests = trackRequest(this.requests, request);
		this.notifyWaiting(request.threadId);
	}

	respondApproval(request: ApprovalRequest, decision: ApprovalDecision): void {
		this.connection.requireClient().respond(request.id, { decision });
		this.settleRequest(request);
	}

	answerQuestion(
		request: QuestionRequest,
		selections: readonly QuestionSelection[],
	): void {
		if (this.questionSubmissions.get(request.id)?.correction === null) return;
		this.connection
			.requireClient()
			.respond(request.id, questionResponse(request, selections));
		this.questionSubmissions = new Map(this.questionSubmissions).set(
			request.id,
			{ selections, correction: null },
		);
	}

	cancelQuestion(request: QuestionRequest): void {
		if (this.questionSubmissions.get(request.id)?.correction === null) return;
		this.connection.requireClient().respond(request.id, { answers: {} });
		this.questionSubmissions = new Map(this.questionSubmissions).set(
			request.id,
			{ selections: [], correction: null },
		);
	}

	handleResolved(
		notification: Extract<
			AppNotification,
			{ readonly type: "requestResolved" }
		>,
	): void {
		const request = this.requests.find(
			(entry) => entry.id === notification.requestId,
		);
		if (request === undefined) return;
		if (notification.resolution === "timedOut") {
			this.timedOutQuestions = new Set([
				...this.timedOutQuestions,
				itemKey(request.turnId, request.itemId),
			]);
		}
		const submitted = this.questionSubmissions.has(request.id);
		this.settleRequest(request);
		const text = resolutionNotice(notification.resolution, submitted);
		if (text !== null) this.connection.notices.notify("info", text);
	}

	handleWarning(
		notification: Extract<AppNotification, { readonly type: "requestWarning" }>,
	): void {
		const submission = this.questionSubmissions.get(notification.requestId);
		const request = this.requests.find(
			(open) => open.id === notification.requestId,
		);
		if (
			submission === undefined ||
			request?.threadId !== notification.threadId
		) {
			return;
		}
		this.questionSubmissions = new Map(this.questionSubmissions).set(
			notification.requestId,
			{
				selections: submission.selections,
				correction: {
					field: notification.field,
					reason: notification.reason,
					message: notification.message,
				},
			},
		);
	}

	recordPatchChanges(
		threadId: string,
		itemId: string,
		changes: readonly FileChange[],
	): void {
		this.patchChanges = recordPatchChanges(
			this.patchChanges,
			threadId,
			itemId,
			changes,
		);
	}

	private settleRequest(request: ServerRequest): void {
		this.requests = resolveRequest(this.requests, request.id);
		this.patchChanges = forgetPatchChanges(this.patchChanges, request);
		if (this.questionSubmissions.has(request.id)) {
			const submissions = new Map(this.questionSubmissions);
			submissions.delete(request.id);
			this.questionSubmissions = submissions;
		}
	}
}
