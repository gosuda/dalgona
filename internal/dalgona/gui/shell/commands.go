//go:build gui

package shell

type Needs uint8

const (
	NeedsThread Needs = 1 << iota
	NeedsIdle
)

const (
	ReasonNeedsThread = "Open a thread first"
	ReasonNeedsIdle   = "Wait for the turn to finish or interrupt it first"
)

type Command struct {
	Name    string
	Label   string
	Summary string
	Needs   Needs
}

var Commands = [...]Command{
	{Name: "model", Label: "Model", Summary: "Choose a model or preset"},
	{Name: settingsRoute, Label: "Settings", Summary: "Change theme, verbosity, approval, status items, edit review, and notifications"},
	{Name: "login", Label: "Log in", Summary: "Log in to a provider"},
	{Name: "resume", Label: "Earlier threads", Summary: "Open an earlier thread"},
	{Name: newRoute, Label: "New thread", Summary: "Start a new thread"},
	{Name: "compact", Label: "Compact context", Summary: "Compact this thread", Needs: NeedsThread | NeedsIdle},
	{Name: "clear", Label: "Clear context", Summary: "Start fresh in this thread and keep its history", Needs: NeedsThread | NeedsIdle},
	{Name: "fork", Label: "Fork at a turn", Summary: "Fork this thread at a turn", Needs: NeedsThread | NeedsIdle},
	{Name: "tree", Label: "Branches", Summary: "Move to another branch of this thread", Needs: NeedsThread | NeedsIdle},
	{Name: "revert", Label: "Rewind", Summary: "Rewind to before a turn", Needs: NeedsThread | NeedsIdle},
	{Name: "advisor", Label: "Advisor", Summary: "Show or change the advisor", Needs: NeedsThread},
	{Name: "mail", Label: "Mail", Summary: "Show mail and turn run-on-mail on or off", Needs: NeedsThread},
	{Name: "review", Label: "Review changes", Summary: "Review changes", Needs: NeedsThread},
	{Name: helpRoute, Label: "Keyboard shortcuts", Summary: "Show keys"},
	{Name: "remote", Label: "Endpoints", Summary: "Manage daemon endpoints"},
	{Name: "runner", Label: "Runner", Summary: "Inspect the runner and transfer files", Needs: NeedsThread},
	{Name: "mcp", Label: "MCP servers", Summary: "Configure and authenticate MCP servers"},
	{Name: changesRoute, Label: "Changes", Summary: "Inspect changed files and diffs in this thread", Needs: NeedsThread},
	{Name: filesRoute, Label: "Files", Summary: "Browse and edit workspace files", Needs: NeedsThread},
	{Name: terminalRoute, Label: "Terminal", Summary: "Open or attach a terminal", Needs: NeedsThread},
	{Name: diagnosticsRoute, Label: "Diagnostics", Summary: "Run diagnostics"},
	{Name: "failures", Label: "Failures", Summary: "Inspect failure records and reporting consent"},
	{Name: "preset", Label: "Preset", Summary: "Choose a model preset or configure the Decider"},
	{Name: "usage", Label: "Usage", Summary: "Inspect thread spend and provider quotas"},
	{Name: "flow", Label: "Callers", Summary: "Inspect updated and untouched callers", Needs: NeedsThread},
	{Name: "agents", Label: "Agents", Summary: "Inspect subagent topology and status", Needs: NeedsThread},
	{Name: "btw", Label: "Side question", Summary: "Ask a side question without writing to the journal", Needs: NeedsThread},
	{Name: "undo-files", Label: "Undo files", Summary: "Restore files changed in the latest turn", Needs: NeedsThread | NeedsIdle},
	{Name: "bug", Label: "Report a bug", Summary: "Generate a masked diagnostic bundle or report an issue"},
	{Name: "handoff", Label: "Handoff", Summary: "Create a fresh thread with a compact handoff brief", Needs: NeedsThread | NeedsIdle},
	{Name: "copy", Label: "Copy output", Summary: "Copy the latest answer, diff, or exported thread", Needs: NeedsThread},
	{Name: "keywords", Label: "Keywords", Summary: "Inspect active prompt keywords and preview matches"},
	{Name: "run", Label: "Run recipe", Summary: "Run boost, teamwork, swarm, or a .star recipe", Needs: NeedsThread | NeedsIdle},
	{Name: sandboxRoute, Label: "Sandbox", Summary: "Inspect or change the thread sandbox mode"},
	{Name: "exit", Label: "Exit client", Summary: "Close this window"},
}

func (n Needs) Unmet(open, running bool) string {
	switch {
	case n&NeedsThread != 0 && !open:
		return ReasonNeedsThread
	case n&NeedsIdle != 0 && running:
		return ReasonNeedsIdle
	}
	return ""
}
