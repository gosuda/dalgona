package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPanelDescriptionFollowsFocusBelow61Columns(t *testing.T) {
	t.Parallel()
	for _, width := range []int{120, 80, 61, 60, 40} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			t.Parallel()
			m := narrowPanelModel(t, width, 12)
			m.openList(newModelList([]rpc.Model{
				{ID: "first", DisplayName: "Amber"},
				{ID: "second", DisplayName: "Cobalt"},
			}, "", ""))
			m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
			rows := m.panelLines()
			assertFrame(t, m.dockLines(), width, 12)
			if len(rows) != 8 || cellCount(m, rows[0]) != min(78, width-1) {
				t.Fatalf("unexpected panel dimensions: %q", rows)
			}
			t.Logf("%d columns: header %d, selected body %d, footer %d cells", width, cellCount(m, rows[0]), cellCount(m, rows[2]), cellCount(m, rows[len(rows)-1]))
			text := stripANSI(strings.Join(rows, "\n"))
			assertContains(t, text, "┃ ● second", "2/2")
			if width >= 61 {
				assertContains(t, text, "first   Amber", "second  Cobalt", "╰─ ↑/↓ choose")
				return
			}
			assertContains(t, text, "┃ ● second\n", "│   Cobalt\n╰─ Esc close")
			if strings.Contains(text, "Amber") || strings.Count(text, "Cobalt") != 1 {
				t.Fatalf("expected only the focused description:\n%s", text)
			}
		})
	}
}

func TestPaletteWidthBoundaryKeepsOneFocusedDescription(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{120, 40}, {80, 24}, {61, 15}, {60, 15}, {40, 12}} {
		width, height := size[0], size[1]
		m := typeKeys(t, narrowPanelModel(t, width, height), "/")
		m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
		assertFrame(t, m.dockLines(), width, height)
		rows := m.panelLines()
		if len(rows) != 8 {
			t.Fatalf("%d columns: popup height %d", width, len(rows))
		}
		selection := stripANSI(rows[1])
		assertContains(t, selection, "┃ ● /resume")
		if width >= 61 {
			assertContains(t, stripANSI(rows[0]), "Choose a model")
			assertContains(t, selection, "Search threads")
			continue
		}
		text := stripANSI(strings.Join(rows, "\n"))
		if strings.Contains(text, "Choose a model") || strings.Count(text, "Search threads") != 1 {
			t.Fatalf("%d columns: expected only the focused command description:\n%s", width, text)
		}
		assertContains(t, stripANSI(rows[6]), "Search threads")
		assertContains(t, stripANSI(rows[7]), "╰─ Esc close")
	}
}

func panelBodyLabels(m model) []string {
	if m.settings == nil {
		return m.helpBody()
	}
	labels := make([]string, len(m.settings.rows))
	for i, row := range m.settings.rows {
		labels[i] = row.label
	}
	return labels
}

func TestCompactPanelFooterKeepsFiveRowsAndExactRemainder(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"help", "settings"} {
		m := narrowOpenerNamed(name).open(t, narrowPanelModel(t, 40, 12))
		body := panelBodyLabels(m)
		rows := m.panelLines()
		if len(rows) != 8 {
			t.Fatalf("%s: received %d rows", name, len(rows))
		}
		for i, want := range body[:5] {
			if !strings.Contains(stripANSI(rows[i+1]), stripANSI(want)) {
				t.Fatalf("%s lost row %d (%q): %q", name, i+1, want, rows)
			}
		}
		assertContains(t, stripANSI(rows[6]), fmt.Sprintf("↓ %d more", len(body)-5))
		assertContains(t, stripANSI(rows[7]), "╰─ Esc close · ↑/↓")
		if name == "settings" {
			m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
			m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
			assertContains(t, stripANSI(m.View().Content), "Sandbox", m.settings.preview["sandbox.mode"])
		}
	}
}

func TestCompactListEscapeTracksFilterAndBack(t *testing.T) {
	t.Parallel()
	m := narrowPanelModel(t, 40, 12)
	m.openList(newModelList([]rpc.Model{{ID: "test"}}, "", ""))
	m = typeKeys(t, m, "zz")
	assertContains(t, dockText(m), "╰─ Esc clear")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	assertContains(t, dockText(m), "┃ ● test", "╰─ Esc close")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.panelOpen() {
		t.Fatal("Esc left the unfiltered picker open")
	}
	m.openList(&listPanel{kind: deciderKind, items: []listItem{{label: "candidate"}}})
	assertContains(t, dockText(m), "╰─ Esc back")
}

func assertFocusedHit(t *testing.T, m model, label string, index int) {
	t.Helper()
	click := clickText(t, m, "┃ ● "+label)
	if got := m.mouseLayout().hit(tea.Mouse(click)); got.kind != "item" || got.index != index {
		t.Fatalf("height %d: hit %+v instead of item %d", m.screen.height, got, index)
	}
}

func TestCompactPanelKeepsSelectedHitAtShortHeights(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 61, 80, 120} {
		for _, height := range []int{5, 6, 7, 8, 12} {
			t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
				t.Parallel()
				checkShortSelection(t, width, height)
			})
		}
	}
}

func checkShortSelection(t *testing.T, width, height int) {
	t.Helper()
	m := narrowPanelModel(t, width, height)
	m.openList(longList(20))
	m.list.cursor = 13
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	assertFrame(t, m.dockLines(), width, height)
	assertFocusedHit(t, m, m.list.items[14].label, 14)
	rows := m.panelLines()
	if len(rows) != height-4 {
		t.Fatalf("unexpected panel height: %q", rows)
	}
	if height >= 6 {
		assertContains(t, stripANSI(rows[len(rows)-1]), "Esc close")
	}
	if height >= 7 {
		assertContains(t, stripANSI(rows[0]), "╭─ ", "15/20")
	}
}

func TestShortPanelKeepsStatusWhenThereIsNoSelection(t *testing.T) {
	t.Parallel()
	for _, width := range []int{61, 80, 120} {
		m := narrowPanelModel(t, width, 7)
		p := &infoPanel{kind: infoBtw, title: "Side question", cursor: -1, body: []string{"Previous answer"}, actions: []string{"Enter ask · Esc close"}}
		m.openInfo(p)
		p.err = "Request failed"
		assertContains(t, dockText(m), p.err, "Esc close")
		p.err, p.status = "", "Answer pending"
		assertContains(t, dockText(m), p.status, "Esc close")
	}
}

func TestShortListFailureKeepsReasonWithEscape(t *testing.T) {
	t.Parallel()
	for _, height := range []int{6, 7} {
		m := narrowPanelModel(t, 80, height)
		m.openList(&listPanel{kind: "advisor", title: "Advisor", items: []listItem{{label: "Current"}}, err: "Advisor unavailable"})
		assertContains(t, dockText(m), "Current", "Esc close", "Advisor unavailable")
	}
}

type failedPickerWrite struct {
	fakeCaller
	key string
}

func (c *failedPickerWrite) Call(ctx context.Context, method string, params, result any) error {
	if write, ok := params.(rpc.ConfigValueWriteParams); ok && method == "config/value/write" && write.KeyPath == c.key {
		return fmt.Errorf("write failed:\n%s is read-only", c.key)
	}
	return c.fakeCaller.Call(ctx, method, params, result)
}

func TestCompactPickerSaveFailureKeepsSelectionAndEscape(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"model", "model_reasoning_effort"} {
		for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 6}, {Width: 40, Height: 7}, {Width: 40, Height: 16}, {Width: 60, Height: 16}, {Width: 61, Height: 6}, {Width: 120, Height: 6}} {
			t.Run(fmt.Sprintf("%s/%dx%d", key, size.Width, size.Height), func(t *testing.T) {
				t.Parallel()
				checkCompactPickerFailure(t, key, size)
			})
		}
	}
}

func failPickerWrite(t *testing.T, key, filter string, size tea.WindowSizeMsg) model {
	t.Helper()
	m := openModelPicker(t, &failedPickerWrite{key: key})
	m, _ = drive(t, m, size)
	if filter != "" {
		m = typeKeys(t, m, filter)
	}
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, _ = drive(t, m, press(tea.KeyRight, 0, ""))
	m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
	return runPickCommand(t, m, save)
}

func checkCompactPickerFailure(t *testing.T, key string, size tea.WindowSizeMsg) {
	t.Helper()
	filter, escape := "", "Esc close"
	if key == "model_reasoning_effort" {
		filter, escape = "gpt", "Esc clear filter"
	}
	m := failPickerWrite(t, key, filter, size)
	assertFrame(t, strings.Split(m.View().Content, "\n"), size.Width, size.Height)
	assertFocusedHit(t, m, "openai/gpt-mini", 1)
	if clickText(t, m, "Could not save").Y != clickText(t, m, escape).Y {
		t.Fatalf("save failure is not in the escape footer:\n%s", dockText(m))
	}
	m, _ = drive(t, m, press(tea.KeyUp, 0, ""))
	assertFocusedHit(t, m, "openai/gpt-test", 0)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if filter != "" {
		assertFocusedHit(t, m, "openai/gpt-test", 0)
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	}
	if m.panelOpen() {
		t.Fatal("Esc did not close the unfiltered picker after a failed write")
	}
}

func TestNarrowFilteredPickerSaveFailureKeepsFocusAndEscape(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"model", "model_reasoning_effort"} {
		for _, tc := range []struct {
			width, height int
			escape        string
		}{
			{25, 12, "Esc clear filter"},
			{32, 7, "Esc clear filter"},
			{39, 12, "Esc clear filter"},
			{39, 6, "Esc clear filter"},
			{25, 6, "Esc clear"},
		} {
			t.Run(fmt.Sprintf("%s/%dx%d", key, tc.width, tc.height), func(t *testing.T) {
				t.Parallel()
				size := tea.WindowSizeMsg{Width: tc.width, Height: tc.height}
				m := failPickerWrite(t, key, "gpt", size)
				assertFrame(t, strings.Split(m.View().Content, "\n"), tc.width, tc.height)
				rows := m.panelLines()
				if len(rows) != tc.height-4 {
					t.Fatalf("save failure changed panel height: %q", rows)
				}
				assertContains(t, stripANSI(rows[len(rows)-1]), tc.escape)
				assertContains(t, stripANSI(m.View().Content), "filter: gpt", "Could not save", "< high >")
				assertFocusedHit(t, m, "openai/", 1)
				m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
				assertContains(t, dockText(m), "Esc close", "Could not save")
				assertFocusedHit(t, m, "openai/", 0)
			})
		}
	}
}

func TestCompactPaletteEnterRunsVisibleCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ typed, label, method, item string }{
		{"mo", "/model", "model/list", "late-model"},
		{"resume", "/resume", "thread/list", "other work"},
		{"", "/resume", "thread/list", "other work"},
	} {
		synctest.Test(t, func(t *testing.T) {
			caller := new(lateCaller)
			m := newTestModel(caller, Options{})
			m.thread.id = "t1"
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
			m = typeKeys(t, m, "/")
			m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
			rows := m.panelLines()
			text := stripANSI(strings.Join(rows, "\n"))
			assertContains(t, text, "┃ ● /resume [id]\n", "│   Search threads", "╰─ Esc close")
			if len(rows) != 8 || strings.Contains(text, "Choose a model") {
				t.Fatalf("unfocused descriptions or changed popup height:\n%s", text)
			}
			m = typeKeys(t, m, tc.typed)
			assertContains(t, dockText(m), "┃ ● "+tc.label)
			m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
			m = runCommand(t, m, cmd, "no picker request")
			if len(caller.calls) != 1 || caller.calls[0].method != tc.method {
				t.Fatalf("Enter called %+v, want %s", caller.calls, tc.method)
			}
			assertContains(t, dockText(m), "┃ ● "+tc.item, "╰─ Esc close")
		})
	}
}

func TestCompactPaletteWindowTracksMouseAndTab(t *testing.T) {
	t.Parallel()
	m := typeKeys(t, narrowPanelModel(t, 40, 12), "/")
	m.mouseEnabled = true
	for range 7 {
		m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	}
	for height := 5; height <= 12; height++ {
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: height})
		rows := m.panelLines()
		if len(rows) != height-4 {
			t.Fatalf("height %d: popup has %d rows", height, len(rows))
		}
		assertFocusedHit(t, m, m.input.popup.items[7].label, 7)
	}
	rows := m.panelLines()
	for _, token := range []string{"╰─ Esc close", stripANSI(rows[len(rows)-2])} {
		click := clickText(t, m, token)
		if got := m.mouseLayout().hit(tea.Mouse(click)); got.kind == "item" {
			t.Fatalf("%s selected item %d", token, got.index)
		}
	}
	chosen := m.input.popup.items[6]
	m, _ = drive(t, m, clickText(t, m, chosen.label))
	assertContains(t, dockText(m), "┃ ● "+chosen.label)
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	if got := m.input.composer.Value(); got != "/"+chosen.id+" " || m.panelOpen() {
		t.Fatalf("Tab on clicked item gave %q", got)
	}
}
