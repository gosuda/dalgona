//go:build gui

package composer

import (
	"slices"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

const exitText = "/exit"

type command struct {
	match       ranker.Match
	name        string
	summary     string
	needs       shell.Needs
	acceptsArgs bool
}

var commands, commandCandidates = paletteCommands()

func paletteCommands() ([]command, []ranker.Candidate) {
	out := make([]command, len(shell.Commands))
	candidates := make([]ranker.Candidate, len(shell.Commands))
	for i, c := range shell.Commands {
		out[i] = command{name: c.Name, summary: c.Summary, needs: c.Needs, acceptsArgs: c.Name == "run" || c.Name == "sandbox"}
		candidates[i] = ranker.Candidate{ID: c.Name, Fields: []string{c.Name}}
	}
	return out, candidates
}

type threadContext struct {
	open    bool
	running bool
}

func (c command) unmet(ctx threadContext) string {
	return c.needs.Unmet(ctx.open, ctx.running)
}

func lookupCommand(name string) (command, bool) {
	at := slices.IndexFunc(commands, func(c command) bool { return c.name == name })
	if at < 0 {
		return command{}, false
	}
	return commands[at], true
}

func rankCommands(query string) []command {
	if query == "" {
		return commands
	}
	matches := ranker.Rank(query, commandCandidates, 0)
	out := make([]command, len(matches))
	for i, match := range matches {
		out[i] = commands[match.Index]
		out[i].match = match
	}
	return out
}
