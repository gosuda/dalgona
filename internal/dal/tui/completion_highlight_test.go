package tui

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestModelPopupMarksOnlyVisibleMatch(t *testing.T) {
	t.Parallel()
	th := newTheme(themeNight, true)
	models := []rpc.Model{{ID: "other", DisplayName: "\x1b[31mred xyzabcd"}}
	items := modelMentionItems(models, "x", 0, 1)
	if len(items) != 1 {
		t.Fatalf("expected one visible match, got %v", items)
	}
	for _, sep := range []string{" · ", " : "} {
		want := th.paint(roleDim, "model"+sep+"red ") + th.mark("x") + th.paint(roleDim, "yzabcd")
		if got := th.popupDetail(items[0], sep); got != want {
			t.Errorf("expected only x marked, got %q, want %q", got, want)
		}
	}
	if got := th.popupText(items[0], false); got != th.paint(roleText, "other") {
		t.Errorf("unexpected label mark: %q", got)
	}
}

func TestPopupSelectionStaysVisible(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m.screen.width = 65
	files := newFileCompletion("alpha", 1)
	symbols := newFileCompletion("Alpha", 2)
	models := newFileCompletion("m:alpha", 3)
	var catalog []rpc.Model
	for _, name := range []string{"AlphaA", "AlphaB", "AlphaC", "AlphaD", "AlphaE", "AlphaF", "AlphaG", "AlphaH"} {
		files.search.files = append(files.search.files, fileHit{Path: name + ".go"})
		symbols.search.symbols = append(symbols.search.symbols, rpc.SymbolMatch{Name: name})
		catalog = append(catalog, rpc.Model{ID: name})
	}
	files.refreshMentions(nil)
	symbols.refreshMentions(nil)
	models.refreshMentions(catalog)
	for _, popup := range []*completion{newCompletion("", true), files, models, symbols} {
		m.input.popup = popup
		if len(popup.items) != 8 {
			t.Fatalf("%q: need eight candidates, got %d", popup.query, len(popup.items))
		}
		for height := 5; height <= 13; height++ {
			m.screen.height = height
			for i, item := range popup.items {
				popup.cursor = i
				rows := stripANSI(strings.Join(m.dockLines(), "\n"))
				if !strings.Contains(rows, "● "+item.label) {
					t.Fatalf("%q height %d selection %d: missing %q in %q", popup.query, height, i, item.label, rows)
				}
			}
		}
	}
}

func TestSymbolPopupMarksMatchedRunes(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m.screen.theme = newTheme(themeNight, true)
	popup := newFileCompletion("Zp", 1)
	popup.search.symbols = []rpc.SymbolMatch{{Name: "Zephyr"}}
	popup.refreshMentions(nil)
	m.input.popup = popup
	line := m.popupLines()[0]
	for _, mark := range []string{"Z", "p"} {
		if !strings.Contains(line, m.screen.theme.mark(mark)) {
			t.Errorf("missing symbol match %q in %q", mark, line)
		}
	}
}

func TestPopupMarksOnlyMatchedRunes(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	th := newTheme(themeNight, true)
	m.screen.theme = th
	models := []rpc.Model{{ID: "a_b_c"}, {ID: "other", DisplayName: "한글あ"}}
	for _, tc := range []struct {
		popup *completion
		marks string
	}{
		{newCompletion("mdl", true), "mdl"},
		{newFileCompletion("m:abc", 1), "abc"},
		{newFileCompletion("m:한あ", 2), "한あ"},
		{newFileCompletion("cmpl", 3), "cmpl"},
	} {
		m.input.popup = tc.popup
		if tc.popup.kind == popupFile {
			tc.popup.search.files = []fileHit{{Path: "src/c_m_p_l.go"}}
			tc.popup.refreshMentions(models)
		}
		line := m.popupLines()[0]
		for _, r := range tc.marks {
			if !strings.Contains(line, th.mark(string(r))) {
				t.Errorf("%q: missing isolated match %c in %q", tc.popup.query, r, line)
			}
		}
	}
}
