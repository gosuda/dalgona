package tui

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const wideAmbiguousChild = "DAL_TUI_WIDE_AMBIGUOUS_CHILD"

func assertAmbiguousCells(t *testing.T, each int) {
	t.Helper()
	const draft = "a§±한"
	for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
		screen := screenState{method: method}
		if got, want := screen.cells("§±"), 2*each; got != want {
			t.Errorf("method %d: cells of two ambiguous characters = %d, want %d", method, got, want)
		}
		if got := screen.cells("a한"); got != 3 {
			t.Errorf("method %d: cells of a narrow and a wide character = %d, want 3", method, got)
		}
		want := []string{"§§§§"}
		if each == 2 {
			want = []string{"§§", "§§"}
		}
		if got := screen.wrap("§§§§", 4); !slices.Equal(got, want) {
			t.Errorf("method %d: rows of four ambiguous characters at 4 cells = %q, want %q", method, got, want)
		}
		m := newTestModel(nil, Options{})
		m.screen.method = method
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 20, Height: 12})
		m.input.composer.SetValue(draft)
		_ = m.View()
		if got := m.input.composer.Value(); got != draft {
			t.Errorf("method %d: draft = %q, want %q unchanged", method, got, draft)
		}
		assertFrame(t, m.dockLines(), 20, 12)
		assertAmbiguousChrome(t, &m.screen)
	}
}

func assertAmbiguousChrome(t *testing.T, screen *screenState) {
	t.Helper()
	if cells := screen.cells(dockHairline(screen, 19)); cells > 19 {
		t.Errorf("method %d: hairline is %d cells in 19", screen.method, cells)
	}
	panel := framePanel(screen, panelView{
		layout: panelList, title: "Choose model", body: []string{"one", "two"},
		actions: []string{"[y] accept", "[n] decline"}, cursor: 0,
	}, 6)
	for i, line := range panel {
		if cells := screen.cells(line); cells > panelRowWidth(screen) {
			t.Errorf("method %d: panel row %d has %d cells, over %d", screen.method, i, cells, panelRowWidth(screen))
		}
	}
	firstAction := ansi.Strip(panel[len(panel)-2])
	secondAction := ansi.Strip(panel[len(panel)-1])
	firstBefore, _, ok1 := strings.Cut(firstAction, "[y]")
	secondBefore, _, ok2 := strings.Cut(secondAction, "[n]")
	if !ok1 || !ok2 || screen.cells(firstBefore) != screen.cells(secondBefore) {
		t.Errorf("method %d: action columns misaligned (%d vs %d): %q / %q", screen.method, screen.cells(firstBefore), screen.cells(secondBefore), firstAction, secondAction)
	}
}

func TestAmbiguousWidthFollowsRunewidthEastAsian(t *testing.T) {
	if os.Getenv(wideAmbiguousChild) != "" {
		assertAmbiguousCells(t, 2)
		return
	}
	if wide, err := strconv.ParseBool(os.Getenv("RUNEWIDTH_EASTASIAN")); err != nil || !wide {
		assertAmbiguousCells(t, 1)
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAmbiguousWidthFollowsRunewidthEastAsian$", "-test.count=1") //nolint:gosec // the test binary runs itself with a fixed argument list
	child.Env = append(os.Environ(), "RUNEWIDTH_EASTASIAN=1", wideAmbiguousChild+"=1")
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("with RUNEWIDTH_EASTASIAN=1: %v\n%s", err, out)
	}
}
