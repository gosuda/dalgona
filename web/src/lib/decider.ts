type DeciderCheckKind = "signin" | "rate" | "network" | "answer" | "timeout";

const deciderCheckKinds: ReadonlySet<string> = new Set<DeciderCheckKind>([
	"signin",
	"rate",
	"network",
	"answer",
	"timeout",
]);

export interface DeciderCandidate {
	readonly spec: string;
	readonly label: string;
	readonly provider: string;
	readonly authenticated: boolean;
}

export interface DeciderList {
	readonly selected: string;
	readonly resolved: string;
	readonly candidates: readonly DeciderCandidate[];
}

export interface DeciderCheckError {
	readonly kind: DeciderCheckKind;
	readonly message: string;
}

export interface DeciderCheck {
	readonly ok: boolean;
	readonly model: string;
	readonly elapsedMs: number;
	readonly error?: DeciderCheckError;
}

export type DeciderCheckState =
	| { readonly spec: string; readonly phase: "checking" }
	| {
			readonly spec: string;
			readonly phase: "done";
			readonly result: DeciderCheck;
	  };

type DeciderWord =
	| "checking"
	| "saving"
	| "ready"
	| "signin"
	| "unavailable"
	| "unchecked";

export interface DeciderRow {
	readonly spec: string;
	readonly provider: string;
	readonly name: string;
	readonly status: string;
	readonly word: DeciderWord;
	readonly detail: string;
	readonly selected: boolean;
	readonly signIn: boolean;
}

export function isDeciderCheckKind(value: unknown): value is DeciderCheckKind {
	return typeof value === "string" && deciderCheckKinds.has(value);
}

export function failedCheck(message: string): DeciderCheck {
	return {
		ok: false,
		model: "",
		elapsedMs: 0,
		error: { kind: "network", message },
	};
}

function checkWord(
	check: DeciderCheckState | null,
	spec: string,
): DeciderWord | null {
	if (check === null || check.spec !== spec) return null;
	if (check.phase === "checking") return "checking";
	const { result } = check;
	if (result.ok) return "ready";
	return result.error?.kind === "signin" ? "signin" : "unavailable";
}

function checkDetail(check: DeciderCheckState | null): string {
	if (check === null || check.phase !== "done") return "";
	const { result } = check;
	if (result.error !== undefined) return result.error.message;
	return [result.model, `${result.elapsedMs} ms`]
		.filter((part) => part !== "")
		.join(" · ");
}

function wordText(word: DeciderWord, provider: string): string {
	switch (word) {
		case "checking":
			return "Checking";
		case "saving":
			return "Saving";
		case "ready":
			return "Ready";
		case "signin":
			return `Sign in with /login ${provider}`;
		case "unavailable":
			return "Unavailable";
		case "unchecked":
			return "Not checked";
	}
}

function stateWord(
	authenticated: boolean,
	checked: DeciderWord | null,
	saving: boolean,
): DeciderWord {
	if (saving) return "saving";
	if (!authenticated) return "signin";
	return checked ?? "unchecked";
}

function candidateRow(
	candidate: DeciderCandidate,
	selected: string,
	check: DeciderCheckState | null,
	saving: string | null,
): DeciderRow {
	const checked = checkWord(check, candidate.spec);
	const word = stateWord(
		candidate.authenticated,
		checked,
		saving === candidate.spec,
	);
	return {
		spec: candidate.spec,
		provider: candidate.provider,
		name: candidate.label,
		status: wordText(word, candidate.provider),
		word,
		detail: checked !== null && word === checked ? checkDetail(check) : "",
		selected: candidate.spec === selected,
		signIn: word === "signin",
	};
}

function automaticRow(
	list: DeciderList,
	check: DeciderCheckState | null,
	saving: string | null,
): DeciderRow {
	const resolved = list.candidates.find(
		(candidate) => candidate.spec === list.resolved,
	);
	const provider = resolved?.provider ?? "";
	const checked = checkWord(check, "");
	const word = stateWord(
		resolved?.authenticated ?? true,
		checked,
		saving === "",
	);
	return {
		spec: "",
		provider,
		name: ["Automatic", resolved?.label ?? list.resolved]
			.filter((part) => part !== "")
			.join(" · "),
		status: wordText(word, provider),
		word,
		detail: checked !== null && word === checked ? checkDetail(check) : "",
		selected: list.selected === "",
		signIn: word === "signin" && provider !== "",
	};
}

export function deciderRows(
	list: DeciderList,
	check: DeciderCheckState | null,
	saving: string | null,
): readonly DeciderRow[] {
	return [
		automaticRow(list, check, saving),
		...list.candidates.map((candidate) =>
			candidateRow(candidate, list.selected, check, saving),
		),
	];
}
