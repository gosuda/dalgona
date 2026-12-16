export const stateWords = {
	awaitingApproval: "Waiting",
	completed: "Done",
	declined: "Declined",
	disconnected: "Offline",
	failed: "Failed",
	idle: "Ready",
	inProgress: "Working",
	interrupted: "Stopped",
	timedOut: "Timed out",
} as const;

export const waitingReasons = {
	answer: "needs an answer",
	approval: "needs approval",
} as const;
