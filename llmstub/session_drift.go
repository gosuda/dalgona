package llmstub

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

var sessionTurnReference = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(t-[a-z0-9-]+(?:-[a-z0-9]+)*)`)

func SessionDrift(script Script, tables string) (missing, orphans []string) {
	var named []string
	for _, match := range sessionTurnReference.FindAllStringSubmatch(tables, -1) {
		if !slices.Contains(named, match[1]) {
			named = append(named, match[1])
		}
	}
	for _, id := range named {
		if !slices.ContainsFunc(script.Turns, func(turn Turn) bool { return turn.ID == id }) {
			missing = append(missing, id)
		}
	}
	for _, turn := range script.Turns {
		if turn.When.ToolResult != "" || slices.Contains(named, turn.ID) {
			continue
		}
		if !strings.Contains(tables, cmp.Or(turn.When.User, turn.When.UserExact, turn.When.AnyText)) {
			orphans = append(orphans, turn.ID)
		}
	}
	return missing, orphans
}
