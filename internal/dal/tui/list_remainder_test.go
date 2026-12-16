package tui

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
)

func TestListOverflowKeepsCursorAndCountsHiddenRows(t *testing.T) {
	t.Parallel()
	for n := 1; n <= 30; n++ {
		body := make([]string, n)
		for i := range body {
			body[i] = fmt.Sprint(i)
		}
		for rows := 1; rows <= 31; rows++ {
			for cursor := range body {
				checkListRemainder(t, body, rows, cursor)
			}
		}
	}
}

func checkListRemainder(t *testing.T, body []string, rows, cursor int) {
	t.Helper()
	for scroll := range len(body) + 1 {
		p := panelView{layout: panelList, body: body, cursor: cursor, scroll: scroll}
		start, shown := unicodeIcons.bodyWindow(p, rows)
		if len(shown) != min(rows, len(body)) || !slices.Contains(shown, strconv.Itoa(cursor)) {
			t.Fatalf("n=%d rows=%d cursor=%d scroll=%d: wrong height or missing selection in %q", len(body), rows, cursor, scroll, shown)
		}
		hiddenBelow := shown[len(shown)-1] != strconv.Itoa(len(body)-1)
		for i, line := range shown {
			want := strconv.Itoa(start + i)
			if rows > 1 && i == len(shown)-1 && hiddenBelow {
				want = fmt.Sprintf("↓ %d more lines · Ctrl+O full view · ↑/↓ scroll", len(body)-start-i)
			}
			if line != want {
				t.Fatalf("n=%d rows=%d cursor=%d scroll=%d: got %q, want %q", len(body), rows, cursor, scroll, line, want)
			}
		}
	}
}
