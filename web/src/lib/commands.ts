export type PanelKind =
	| "model"
	| "settings"
	| "login"
	| "resume"
	| "new"
	| "clear"
	| "compact"
	| "fork"
	| "tree"
	| "rewind"
	| "advisor"
	| "mail"
	| "review"
	| "keys"
	| "preset"
	| "usage"
	| "flow"
	| "agents"
	| "btw"
	| "undo-files"
	| "bug"
	| "handoff"
	| "copy"
	| "mcp"
	| "keywords"
	| "sandbox";

export type SlashCommand =
	| {
			readonly name: string;
			readonly summary: string;
			readonly panel: PanelKind;
	  }
	| {
			readonly name: "exit";
			readonly summary: string;
			readonly panel: null;
	  };

export const slashCommands: readonly SlashCommand[] = [
	{ name: "model", summary: "Choose a model or preset", panel: "model" },
	{
		name: "settings",
		summary:
			"Change theme, verbosity, approval, status items, edit review, and notifications",
		panel: "settings",
	},
	{ name: "login", summary: "Log in to a provider", panel: "login" },
	{ name: "resume", summary: "Open an earlier thread", panel: "resume" },
	{ name: "new", summary: "Start a new thread", panel: "new" },
	{
		name: "clear",
		summary:
			"Reset model context without changing the thread or removing its history",
		panel: "clear",
	},
	{
		name: "exit",
		summary: "Disconnect this client and stop automatic reconnects",
		panel: null,
	},
	{ name: "compact", summary: "Compact this thread", panel: "compact" },
	{ name: "fork", summary: "Fork this thread at a turn", panel: "fork" },
	{
		name: "tree",
		summary: "Move to another branch of this thread",
		panel: "tree",
	},
	{ name: "revert", summary: "Rewind to before a turn", panel: "rewind" },
	{ name: "advisor", summary: "Show or change the advisor", panel: "advisor" },
	{
		name: "mail",
		summary: "Show mail and turn run-on-mail on or off",
		panel: "mail",
	},
	{ name: "review", summary: "Review changes", panel: "review" },
	{ name: "help", summary: "Show keys", panel: "keys" },
	{
		name: "preset",
		summary: "Choose a model preset or configure the Decider",
		panel: "preset",
	},
	{
		name: "usage",
		summary: "Show spending and provider quotas",
		panel: "usage",
	},
	{
		name: "flow",
		summary: "Inspect callers of changed symbols",
		panel: "flow",
	},
	{
		name: "agents",
		summary: "Inspect subagent topology and lanes",
		panel: "agents",
	},
	{
		name: "btw",
		summary: "Ask a side question without changing the thread",
		panel: "btw",
	},
	{
		name: "undo-files",
		summary: "Restore files edited in the last turn",
		panel: "undo-files",
	},
	{
		name: "bug",
		summary: "Prepare a redacted diagnostic bundle",
		panel: "bug",
	},
	{
		name: "handoff",
		summary: "Start a fresh thread with a handoff brief",
		panel: "handoff",
	},
	{
		name: "copy",
		summary: "Copy or export the current thread",
		panel: "copy",
	},
	{ name: "mcp", summary: "Inspect and manage MCP servers", panel: "mcp" },
	{
		name: "run",
		summary: "Run a recipe or workflow",
		panel: "agents",
	},
	{
		name: "keywords",
		summary: "Inspect active prompt keywords",
		panel: "keywords",
	},
	{
		name: "sandbox",
		summary: "Inspect or change the thread sandbox mode",
		panel: "sandbox",
	},
];

export const panelsRefusedWhileRunning: Partial<Record<PanelKind, true>> = {
	new: true,
	clear: true,
	compact: true,
	fork: true,
	tree: true,
	rewind: true,
	"undo-files": true,
	handoff: true,
};

export type ComposerInput =
	| { readonly kind: "message"; readonly text: string }
	| { readonly kind: "command"; readonly query: string }
	| { readonly kind: "shell"; readonly command: string }
	| { readonly kind: "localShell"; readonly command: string };

export function parseComposerText(text: string): ComposerInput {
	if (text.startsWith("!!")) {
		return { kind: "localShell", command: text.slice(2) };
	}
	if (text.startsWith("!")) {
		return { kind: "shell", command: text.slice(1) };
	}
	if (text.startsWith("//")) {
		return { kind: "message", text: text.slice(1) };
	}
	if (!text.startsWith("/")) {
		return { kind: "message", text };
	}
	const word = text.split(/\s/, 1)[0] ?? "";
	if (word.indexOf("/", 1) !== -1) {
		return { kind: "message", text };
	}
	return { kind: "command", query: text.slice(1) };
}
