package tui

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestChangeRowsExposeHiddenPathDifference(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	item := rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{
		{Kind: "update", Path: "a.go"},
		{Kind: "update", Path: "a\u200b.go"},
	}}
	for _, level := range []string{verbosityMedium, verbosityFull} {
		text := stripANSI(strings.Join(m.renderItem(item, level), "\n"))
		if !strings.Contains(text, "Edited a.go") || !strings.Contains(text, "Edited a<U+200B>.go") || strings.Contains(text, "\u200b") {
			t.Errorf("%s: indistinguishable change paths: %q", level, text)
		}
	}
}
