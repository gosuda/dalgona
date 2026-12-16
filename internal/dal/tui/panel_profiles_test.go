package tui

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var panelProfileWidths = [...]int{40, 60, 61, 80}

func asciiPanelText(t *testing.T, m model, authored ...string) string {
	t.Helper()
	rows := m.panelLines()
	assertFrame(t, rows, min(m.screen.width, 79), m.screen.height)
	text := stripANSI(strings.Join(rows, "\n"))
	chrome := text
	for _, token := range authored {
		assertContains(t, text, token)
		chrome = strings.ReplaceAll(chrome, token, "")
	}
	if strings.IndexFunc(chrome, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		t.Fatalf("%d columns: non-ASCII chrome:\n%s", m.screen.width, text)
	}
	return text
}

func TestPanelProfilesKeepFocusAndRemainder(t *testing.T) {
	t.Parallel()
	for _, width := range panelProfileWidths {
		for _, setting := range []string{"unicode", "nerd", "ascii"} {
			t.Run(fmt.Sprintf("%s/%d", setting, width), func(t *testing.T) {
				t.Parallel()
				m := narrowPanelModel(t, width, 12)
				m.screen.iconsSetting = setting
				checkPanelFocusAndRemainder(t, m)
			})
		}
	}
}

func checkPanelFocusAndRemainder(t *testing.T, m model) {
	t.Helper()
	const name, description = "界 · →", "木 · ↑/↓ …"
	source := make([]rpc.Model, 12)
	for i := range source {
		source[i] = rpc.Model{ID: fmt.Sprintf("m%d", i), DisplayName: "other"}
	}
	source[1] = rpc.Model{ID: name, DisplayName: description}
	m.openList(newModelList(source, "", ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	rows := plainBody(m.panelLines())
	assertFrame(t, rows, min(m.screen.width, 79), 12)
	top, side, focus, foot, overflow, arrows := "╭─ ", "│   ", "┃ ● ", "╰─ ", "↓ ", "↑/↓"
	if m.screen.iconsSetting == "ascii" {
		top, side, focus, foot, overflow, arrows = "+- ", "|   ", "> * ", "+- ", "v ", "Up/Down"
		asciiPanelText(t, m, name, description)
	}
	if len(rows) != 8 || ansi.StringWidth(rows[0]) != min(78, m.screen.width-1) || !strings.HasSuffix(rows[0], "2/12") {
		t.Fatalf("counter or frame changed: %q", rows)
	}
	assertContains(t, rows[0], top+"Choose a model")
	assertContains(t, rows[2], focus+name)
	if m.screen.width < 61 {
		assertContains(t, rows[5], side+overflow+"8 more")
		assertContains(t, rows[6], side+description)
		assertContains(t, rows[7], foot+"Esc close", "Enter select")
	} else {
		assertContains(t, rows[2], name+"  "+description)
		assertContains(t, rows[6], side+overflow+"7 more lines", arrows+" scroll")
		assertContains(t, rows[7], foot+arrows+" choose", "Enter select", "Esc close")
	}
	assertPanelSelectionHit(t, m, name, 1)
}

func assertPanelSelectionHit(t *testing.T, m model, label string, index int) {
	t.Helper()
	click := clickText(t, m, label)
	if got := m.mouseLayout().hit(tea.Mouse(click)); got.kind != "item" || got.index != index || click.X != 4 {
		t.Fatalf("focus at cell %d mapped to %+v, want item %d", click.X, got, index)
	}
}

func TestPanelASCIISaveFailureKeepsTheErrorAndCloseHint(t *testing.T) {
	t.Parallel()
	m := openModelPicker(t, &failedPickerWrite{key: "model"})
	m.screen.iconsSetting = "ascii"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 7})
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, save)
	assertContains(t, asciiPanelText(t, m), "Esc close", "Could not save")
}

func TestPanelASCIIPaletteRunsVisibleCommand(t *testing.T) {
	t.Parallel()
	for _, width := range panelProfileWidths {
		m, caller := lateModel(t)
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
		m.screen.iconsSetting = "ascii"
		m = typeKeys(t, m, "/")
		m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
		view := asciiPanelText(t, m)
		assertContains(t, view, "> * /resume", "Search threads")
		assertPanelSelectionHit(t, m, "/resume", 1)
		if width < 61 {
			assertContains(t, view, "|   v 3 more", "+- Esc close", "Tab complete")
		}
		m = typeKeys(t, m, "mo")
		assertContains(t, asciiPanelText(t, m), "> * /model")
		m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
		m = runCommand(t, m, cmd, "Enter did not open the highlighted picker")
		if len(caller.calls) != 1 || caller.calls[0].method != "model/list" {
			t.Fatalf("%d columns: Enter calls = %+v", width, caller.calls)
		}
		assertContains(t, asciiPanelText(t, m), "> * late-model")
		m = typeKeys(t, m, "late")
		if width < 61 {
			assertContains(t, asciiPanelText(t, m), "+- Esc clear filter")
		}
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		assertContains(t, asciiPanelText(t, m), "> * late-model", "Esc close")
	}
}

func TestPanelASCIIPopupPreservesAuthoredFields(t *testing.T) {
	t.Parallel()
	const name, kind, path = "名 · → …", "函 · ↑", "界 · ↓.go"
	for _, width := range panelProfileWidths {
		m := narrowPanelModel(t, width, 12)
		m.screen.iconsSetting, m.screen.asciiOnly = "nerd", true
		popup := newFileCompletion("m:", 1)
		popup.refreshMentions([]rpc.Model{{ID: "other", DisplayName: name}})
		m.input.popup = popup
		assertContains(t, asciiPanelText(t, m, name), "> * other", "model : "+name)
		popup = newFileCompletion("pick", 2)
		popup.search.symbols = []rpc.SymbolMatch{{Name: "pick", Kind: kind, Path: path, Line: 7}}
		popup.refreshMentions(nil)
		m.input.popup = popup
		assertContains(t, asciiPanelText(t, m, kind, path), "> * pick", kind+" : "+path+":L7")
	}
}

func TestPanelASCIILoginPreservesAccountAndEscape(t *testing.T) {
	t.Parallel()
	const account = "名 · →"
	for _, width := range panelProfileWidths {
		m := narrowPanelModel(t, width, 12)
		m.screen.iconsSetting, m.conn.startup = "ascii", startupSignIn
		m.openLogin("")
		assertContains(t, asciiPanelText(t, m), "No model yet : choose a provider", "Loading providers...")
		providers := &rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
			Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "host"}, SignedIn: true, AccountLabel: account,
			Flows: []string{rpc.AuthFlowAPIKey, rpc.AuthFlowBrowserCallback},
		}}}
		m.applyProviders(resultMsg{value: providers})
		m = typeKeys(t, m, "h")
		view := asciiPanelText(t, m, account)
		assertContains(t, view, "> * host", "Signed in : "+account)
		assertPanelSelectionHit(t, m, "host", 0)
		if width < 61 {
			assertContains(t, view, "+- Esc clear filter")
		}
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		assertContains(t, asciiPanelText(t, m, account), "Esc close")
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		assertContains(t, asciiPanelText(t, m), "Log in to host", "> * API key", "Esc back")
		m.login.phase = loginWaiting
		assertContains(t, asciiPanelText(t, m), "Starting sign-in...", "Esc stop sign-in")
		m.login.cancelled = true
		assertContains(t, asciiPanelText(t, m), "Stopping sign-in...")
	}
}

func TestPanelASCIIMachinesKeepFormAndSelection(t *testing.T) {
	t.Parallel()
	for _, width := range panelProfileWidths {
		m := labeledModel(t, new(labeledCatalog), "proof")
		active := &m.active.model
		active.screen.width, active.screen.height, active.screen.iconsSetting = width, 12, "ascii"
		m.openMachinePanel()
		assertContains(t, asciiPanelText(t, *active), "> * proof : idle : selected", "2/2", "Enter select")
		m.machineKey(press('a', 0, "a"))
		m.panel.insert("local name")
		m.machineKey(press(tea.KeyEnter, 0, ""))
		view := asciiPanelText(t, *active)
		assertContains(t, view, "SSH destination", "Enter continue")
		if width < 61 {
			assertContains(t, view, "+- Esc back")
		}
		m.machineKey(press(tea.KeyEscape, 0, ""))
		assertContains(t, asciiPanelText(t, *active), "Machines", "> * proof", "Esc close")
		m.openMachineForm("pair")
		m.panel.working = true
		assertContains(t, asciiPanelText(t, *active), "Adding machine...", "Esc stop setup")
	}
}

func TestPanelASCIIHelpAndUsageKeepScrollHints(t *testing.T) {
	t.Parallel()
	for _, width := range panelProfileWidths {
		m := narrowPanelModel(t, width, 12)
		m.screen.iconsSetting = "ascii"
		m.openHelp()
		assertContains(t, asciiPanelText(t, m), "Up/Down scroll", "Esc close", "v ")
		m.usageCommand("")
		assertContains(t, asciiPanelText(t, m), "Loading...", "Up/Down scroll", "Esc close")
		m.info.loading = false
		m.info.body = m.renderUsageBody(&rpc.UsageReadResult{Quotas: []rpc.ProviderQuotaSnapshot{{Provider: "host", Status: "ok", UsedPct: 40}}})
		assertContains(t, asciiPanelText(t, m), "Thread $0.00 : Total $0.00")
		m.info.scroll = 2
		assertContains(t, asciiPanelText(t, m), "****oooooo")
	}
}

func TestPanelASCIIPickersDoNotTranslateUserText(t *testing.T) {
	t.Parallel()
	const name = "木 · →"
	for _, width := range panelProfileWidths {
		m := narrowPanelModel(t, width, 24)
		m.screen.iconsSetting = "ascii"
		tree := branchedTree()
		tree.Turns[4].Preview = name
		m.applyTree("tree", tree)
		assertContains(t, asciiPanelText(t, m, name), "+- "+name, "|  four b", "`- three a")
		m.openAdvisorList([]rpc.AdvisorState{{Name: name, Model: "fast", Status: "idle", Notes: 3}})
		assertContains(t, asciiPanelText(t, m, name), name+" : idle", "fast : 3 notes")
		m.openThreadList(narrowThreads())
		m.list.search = &resumeSearch{err: name}
		assertContains(t, asciiPanelText(t, m, name), "Tab retry", "Search failed: "+name)
		m.closeList()
		m.applyPresets(resultMsg{value: &rpc.PresetListResult{Presets: []rpc.PresetItem{{Name: name, Default: "A", Slow: "B"}}}})
		presets := asciiPanelText(t, m, name)
		assertContains(t, presets, "Choose a preset : This thread", "default A : slow B", "Enter select", "Esc close")
		if width >= 61 {
			assertContains(t, presets, "Up/Down choose", "Tab switch scope", "Delete reset")
		}
		s := m.list.decider
		s.listReply.Resolved = name
		m.applyDecider(resultMsg{op: deciderListOp, value: s.listReply})
		m.list.cursor = len(m.list.items) - 1
		assertContains(t, asciiPanelText(t, m, name), "Automatic : "+name+" : Not checked")
	}
}
