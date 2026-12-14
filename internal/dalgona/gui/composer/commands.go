//go:build gui

package composer

import (
	"cmp"
	"slices"

	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

const exitText = "/exit"

type command struct {
	name        string
	summary     string
	needs       shell.Needs
	acceptsArgs bool
}

var commands = paletteCommands()

func paletteCommands() []command {
	out := make([]command, len(shell.Commands))
	for i, c := range shell.Commands {
		out[i] = command{name: c.Name, summary: c.Summary, needs: c.Needs, acceptsArgs: c.Name == "run" || c.Name == "sandbox"}
	}
	return out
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

type ranked struct {
	command command
	exact   bool
	prefix  bool
	spread  int
	order   int
}

func rankCommands(query string) []command {
	q := asciiLower(query)
	found := make([]ranked, 0, len(commands))
	for i, c := range commands {
		if r, ok := rankCommand(c, q); ok {
			r.order = i
			found = append(found, r)
		}
	}
	slices.SortStableFunc(found, compareRanked)
	out := make([]command, len(found))
	for i, r := range found {
		out[i] = r.command
	}
	return out
}

func compareRanked(a, b ranked) int {
	if a.exact != b.exact {
		return boolRank(a.exact)
	}
	if a.prefix != b.prefix {
		return boolRank(a.prefix)
	}
	return cmp.Or(cmp.Compare(a.spread, b.spread), cmp.Compare(a.order, b.order))
}

func boolRank(v bool) int {
	if v {
		return -1
	}
	return 1
}

func rankCommand(c command, q string) (ranked, bool) {
	if len(q) <= len(c.name) && c.name[:len(q)] == q {
		return ranked{command: c, exact: len(q) == len(c.name), prefix: true}, true
	}
	spread, ok := subsequenceSpread(c.name, q)
	return ranked{command: c, spread: spread}, ok
}

func subsequenceSpread(name, q string) (int, bool) {
	first, last, at := -1, -1, 0
	for i := 0; i < len(name) && at < len(q); i++ {
		if name[i] != q[at] {
			continue
		}
		if first < 0 {
			first = i
		}
		last = i
		at++
	}
	if at < len(q) {
		return 0, false
	}
	return last - first + 1, true
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
