package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func helpModel(t *testing.T) model {
	t.Helper()
	m := bandModel("/work/ws")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, press('?', 0, "?"))
	return m
}

func plainBody(body []string) []string {
	out := make([]string, len(body))
	for i, line := range body {
		out[i] = stripANSI(line)
	}
	return out
}

func TestHelpOverlayListsKeysAndCloses(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, press('?', 0, "?"))
	assertContains(t, m.View().Content, "Compose", "sends the prompt")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if strings.Contains(m.View().Content, "Compose") {
		t.Fatalf("help panel stayed open after esc:\n%s", m.View().Content)
	}
}

func TestHelpStatusLegendPerShownItem(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "statusHide", Value: []any{"folder"}}}}})
	m, _ = drive(t, m, press('?', 0, "?"))
	for range 20 {
		m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	view := m.View().Content
	assertContains(t, view, "Status", "model gpt-test", "effort high", "approval auto", "sandbox workspace-write", "queue 2", "context 25%", "mark dalgona")
	if strings.Contains(view, "folder") {
		t.Fatalf("hidden folder item has a legend line:\n%s", view)
	}
	body := plainBody(m.helpBody())
	start := slices.Index(body, "Status")
	if start < 0 {
		t.Fatalf("help body has no Status header:\n%s", strings.Join(body, "\n"))
	}
	if got := len(body) - start - 1; got != 7 {
		t.Fatalf("status legend has %d lines, want 7:\n%s", got, strings.Join(body[start+1:], "\n"))
	}
}

func TestHelpStatusLegendSkipsBlankEffort(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.thread.turnSent = true
	check := func(stage string) {
		t.Helper()
		legend := strings.Join(plainBody(m.statusLegend()), "\n")
		assertContains(t, legend, "model gpt-test", "approval auto")
		if strings.Contains(legend, "effort") {
			t.Fatalf("%s: empty reservation has a legend entry:\n%s", stage, legend)
		}
	}
	check("sent")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"active","items":[],"status":"inProgress"}}`)))
	check("started")
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"active","effort":""}`)
	check("resolved empty")
}

func TestHelpStatusLegendUsesResolvedRank(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.thread.turnID = "active"
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"active","effort":"low"}`)
	if got := plainBody(m.statusLegend()); !slices.Contains(got, "⣀ effort low") {
		t.Fatalf("fixed turn rank replaced by the high default: %q", got)
	}
	m = autoBandModel()
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"turn-2","effort":"high","auto":true}`)
	if got := plainBody(m.statusLegend()); !slices.Contains(got, "auto · ⣶ effort high") {
		t.Fatalf("auto pick lost its rank: %q", got)
	}
}

func TestHelpStatusLegendNamesCost(t *testing.T) {
	t.Parallel()
	priced := costModel(12345000, true)
	body := plainBody(priced.helpBody())
	if !slices.Contains(body, "cost $12.35+") {
		t.Fatalf("help body has no legend line for the partial cost:\n%s", strings.Join(body, "\n"))
	}
	unpriced := bandModel("/work/ws")
	for _, line := range plainBody(unpriced.helpBody()) {
		if strings.HasPrefix(line, "cost ") {
			t.Fatalf("help body names a cost that is unknown: %q", line)
		}
	}
}

func TestHelpScrollReachesLastLine(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	if strings.Contains(m.View().Content, "mark dalgona") {
		t.Fatalf("last legend line is visible before scrolling:\n%s", m.View().Content)
	}
	for range 20 {
		m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	assertContains(t, m.View().Content, "mark dalgona")
}

func TestHelpDockSteady(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	if got := len(m.dockLines()); got != 18 {
		t.Fatalf("help dock has %d rows, want 18", got)
	}
	keys := make([]tea.KeyPressMsg, 50)
	for i := range keys {
		keys[i] = tea.KeyPressMsg{Code: tea.KeyDown}
	}
	assertSteadyDock(t, m, keys)
}

func TestHelpDockKeepsInputLineWithPaste(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	m, _ = drive(t, m, tea.PasteMsg{Content: "one\ntwo\nthree"})
	if got := len(m.dockLines()); got != 18 {
		t.Fatalf("help dock with a pasted draft has %d rows, want 18", got)
	}
}

func TestHelpKeyColumnHasSpace(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	body := plainBody(m.helpBody())
	for i, line := range body {
		if strings.HasPrefix(line, "  Up, Ctrl+P, Down, Ctrl+N") {
			if line != "  Up, Ctrl+P, Down, Ctrl+N" || strings.TrimSpace(body[i+1]) != "move the list cursor" {
				t.Fatalf("keys wider than the key column take their own row: %q, %q", line, body[i+1])
			}
			return
		}
	}
	t.Fatal("help body has no row for the list cursor keys")
}

func TestHelpNotOpenedInShellMode(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, press('!', 0, "!"))
	m, _ = drive(t, m, press('?', 0, "?"))
	if strings.Contains(m.View().Content, "Compose") {
		t.Fatalf("? opened help in shell mode:\n%s", m.View().Content)
	}
	if got := m.input.composer.Value(); got != "?" {
		t.Fatalf("shell line = %q, want the typed ?", got)
	}
}
