package tui

import (
	"strings"
	"testing"
)

func TestApprovalCommandDistinguishesInvisibleAndLiteralEscapes(t *testing.T) {
	m := newModel(nil, Options{}, nil)
	current := approval{command: "echo \u200b<U+200B>\n\tcat <file"}
	got := strings.Join(m.approvalDetails(current, true), "\n")
	if got != "$ echo <U+200B><U+003C>U+200B>\n\tcat <file" {
		t.Fatalf("ambiguous approval command: %q", got)
	}
}
