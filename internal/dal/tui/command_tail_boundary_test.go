package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestCommandPreviewNeverTradesOneLineForAMarker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ count, hidden int }{{9, 0}, {10, 0}, {11, 0}, {12, 2}, {13, 3}} {
		m := rawUpdate(t, verbosityModel(t, "medium"), commandOutput("seq", numberedOutput(tc.count)))
		preview := strings.Join(pendingRows(m), "\n")
		if strings.Contains(preview, "earlier line") != (tc.hidden > 0) {
			t.Fatalf("%d lines: wrong omission marker in %q", tc.count, preview)
		}
		if tc.hidden > 0 && !strings.Contains(preview, fmt.Sprintf("%d earlier lines", tc.hidden)) {
			t.Fatalf("%d lines: wrong hidden count in %q", tc.count, preview)
		}
		for i := 1; i <= tc.count; i++ {
			line := fmt.Sprintf("out-%02d", i)
			if strings.Contains(preview, line) != (i > tc.hidden) {
				t.Fatalf("%d lines: wrong visibility for %s in %q", tc.count, line, preview)
			}
		}
	}
}

func TestReviewWrapPreservesWideCombiningOutputAtRightMargin(t *testing.T) {
	t.Parallel()
	for _, width := range []int{59, 60, 61} {
		const cluster = "界e\u0301"
		m := rawUpdate(t, rowModel(t, width), commandOutput("seq", strings.Repeat(cluster, 20)))
		m = rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
		view := ansi.Strip(m.View().Content)
		var body strings.Builder
		for row := range strings.SplitSeq(view, "\n") {
			if strings.ContainsAny(row, "界\u0301") {
				if !strings.HasPrefix(row, "  ") || ansi.StringWidth(row) > width || strings.HasPrefix(strings.TrimSpace(row), "\u0301") {
					t.Fatalf("%d cells: broken margin or detached mark in %q", width, row)
				}
				body.WriteString(strings.TrimSpace(row))
			}
		}
		if body.String() != strings.Repeat(cluster, 20) {
			t.Fatalf("%d cells: review lost output: %q", width, view)
		}
	}
}
