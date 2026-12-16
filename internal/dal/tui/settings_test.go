package tui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type failingSaveCaller struct {
	fakeCaller
}

func (f *failingSaveCaller) Call(ctx context.Context, method string, params, result any) error {
	if method == "config/batchWrite" {
		f.calls = append(f.calls, callRecord{method: method, params: params})
		return errors.New("disk full")
	}
	return f.fakeCaller.Call(ctx, method, params, result)
}

func openSettingsPanel(t *testing.T, m model, approval string) model {
	t.Helper()
	m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "approval", Value: approval}}}})
	m.input.composer.SetValue("/settings")
	m, cmd := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	return runPickCommand(t, m, cmd)
}

func pressKeys(t *testing.T, m model, keys ...tea.KeyPressMsg) model {
	t.Helper()
	for _, key := range keys {
		m, _ = drive(t, m, key)
	}
	return m
}

func batchEdits(client *fakeCaller) []settingEdit {
	var edits []settingEdit
	for _, call := range client.calls {
		if batch, ok := call.params.(settingsBatch); ok && call.method == "config/batchWrite" {
			edits = append(edits, batch.Edits...)
		}
	}
	return edits
}

func focusSettingRow(t *testing.T, m model, key string) model {
	t.Helper()
	for range len(m.settings.rows) {
		if m.focusedRow().key == key {
			return m
		}
		m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	t.Fatalf("setting row %q not found", key)
	return m
}

func TestSettingsRowsInOrder(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	text := dockText(m)
	if !strings.Contains(text, "Settings") {
		t.Fatalf("settings panel did not open:\n%s", text)
	}
	wantKeys := []string{
		"approval", "sandbox.mode", "sandbox.writable_roots", "sandbox.network", "sandbox.on_unavailable",
		"tool_mode", "edit_style", "shell_env", "usage_reserve_pct",
		"verbosity", "theme", "icons", "statusHide", "editReview", "memory.enabled", "lsp.enabled", "notifications", "reduce_motion",
	}
	if len(m.settings.rows) != len(wantKeys) {
		t.Fatalf("settings row count = %d, want %d", len(m.settings.rows), len(wantKeys))
	}
	for i, want := range wantKeys {
		if m.settings.rows[i].key != want {
			t.Fatalf("row %d = %q, want %q", i, m.settings.rows[i].key, want)
		}
	}
}

func TestSettingsPanelSavesChangedRows(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, command)
	edits := batchEdits(caller)
	if len(edits) != 1 || edits[0].KeyPath != "approval" || edits[0].Value != "auto" {
		t.Fatalf("batch edits = %#v, want one approval edit set to auto", edits)
	}
}

func TestSettingsSaveErrorSurvivesKeyPress(t *testing.T) {
	t.Parallel()
	caller := new(failingSaveCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	assertContains(t, stripANSI(m.liveText()), "Could not save settings: disk full; press Enter to try again")
}

func TestSettingsSecondEnterWhileSavingSendsNothing(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, first := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, second := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if second != nil {
		t.Fatal("a second Enter while the save is in flight sent a command")
	}
	m = runPickCommand(t, m, first)
	saves := 0
	for _, call := range caller.calls {
		if call.method == "config/batchWrite" {
			saves++
		}
	}
	if saves != 1 {
		t.Fatalf("config/batchWrite calls = %d, want 1", saves)
	}
	if m.saving != nil {
		t.Fatal("save still in flight after its result")
	}
}

func TestSettingsEscRevertsPreview(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	before := m.screen.dockTheme().name
	m = focusSettingRow(t, m, "theme")
	m = pressKeys(t, m,
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.KeyPressMsg{Code: tea.KeyRight},
	)
	if m.screen.themeSetting != "day" || m.screen.dockTheme().name == before {
		t.Fatalf("theme preview = %q (%s), want day applied at once", m.screen.themeSetting, m.screen.dockTheme().name)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.screen.themeSetting != "auto" || m.screen.dockTheme().name != before {
		t.Fatalf("after Esc theme = %q (%s), want the saved auto theme (%s)", m.screen.themeSetting, m.screen.dockTheme().name, before)
	}
	if strings.Contains(dockText(m), "Settings") {
		t.Fatalf("Esc did not close the settings panel:\n%s", dockText(m))
	}
}

func TestSettingsSavesIconsAndStatusHide(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	m = focusSettingRow(t, m, "icons")
	m = pressKeys(t, m,
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.KeyPressMsg{Code: tea.KeyDown},
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.KeyPressMsg{Code: tea.KeySpace, Text: " "},
	)
	for range slices.Index(statusItemIDs, "mark") - slices.Index(statusItemIDs, "folder") {
		m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, command)
	values := map[string]any{}
	for _, edit := range batchEdits(caller) {
		values[edit.KeyPath] = edit.Value
	}
	if got := values["icons"]; got != "nerd" {
		t.Fatalf("icons edit = %#v, want nerd in %#v", got, values)
	}
	if got := values["statusHide"]; !reflect.DeepEqual(got, []string{"folder", "mark"}) {
		t.Fatalf("statusHide edit = %#v, want [folder mark]", got)
	}
}

func TestSettingsSaveNamesSettingsAndDestination(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.reportSettingsSave(nil, "config.toml")
	if m.notice != "settings saved to config.toml" {
		t.Errorf("notice = %q, want %q", m.notice, "settings saved to config.toml")
	}
	m.reportSettingsSave(map[string]string{"approval": "ask"}, "config.toml")
	if m.notice != "settings saved to config.toml; open threads keep their approval and sandbox" {
		t.Errorf("notice = %q, want %q", m.notice, "settings saved to config.toml; open threads keep their approval and sandbox")
	}
	m.reportSettingsSave(nil, "")
	if m.notice != "settings saved" {
		t.Errorf("notice = %q, want %q", m.notice, "settings saved")
	}
}

func TestSettingsApprovalNotice(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "ask")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	if want := "settings saved; open threads keep their approval and sandbox"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

func TestSettingsDockSteady(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	m = focusSettingRow(t, m, "statusHide")
	var keys []tea.KeyPressMsg
	for range 50 {
		keys = append(keys, tea.KeyPressMsg{Code: tea.KeyRight}, tea.KeyPressMsg{Code: tea.KeyLeft})
	}
	for range 50 {
		keys = append(keys, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	m = assertSteadyDock(t, m, keys)
	if got := len(m.dockLines()); got != 21 {
		t.Fatalf("dock has %d rows, want 21 (hairline 1, input 1, settings 17, live 1, band 1)", got)
	}
}

func TestDalSettingsSkipsReviewAndSavesNotifications(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.product = "dal"
	m = openSettingsPanel(t, m, "auto")
	if want := 15; len(m.settings.rows) != want {
		t.Fatalf("DAL settings row count = %d, want %d", len(m.settings.rows), want)
	}
	if strings.Contains(dockText(m), "Edit review") || strings.Contains(dockText(m), "Memory") || strings.Contains(dockText(m), "LSP") {
		t.Fatalf("DAL offers dalgona-only settings:\n%s", dockText(m))
	}
	m = focusSettingRow(t, m, "statusHide")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeySpace})
	if m.focusedRow().key != "notifications" {
		t.Fatalf("row after Status = %q, want notifications", m.focusedRow().key)
	}
	if got := len(m.dockLines()); got != 21 {
		t.Fatalf("DAL settings dock has %d rows, want 21", got)
	}
	m.settings.preview["editReview"] = "on"
	m.settings.preview["memory.enabled"] = "off"
	m.settings.preview["lsp.enabled"] = "on"
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, command)
	edits := batchEdits(caller)
	if !reflect.DeepEqual(edits, []settingEdit{{KeyPath: "notifications", Value: false, MergeStrategy: "replace"}}) {
		t.Fatalf("DAL batch edits = %#v, want only notifications=false", edits)
	}
}

func TestDalgonaSettingsKeepsReviewAndNotifications(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.product = "dalgona"
	m = openSettingsPanel(t, m, "auto")
	if len(m.settings.rows) != 18 {
		t.Fatalf("dalgona settings row count = %d, want %d", len(m.settings.rows), 18)
	}
	m = focusSettingRow(t, m, "editReview")
	if m.focusedRow().key != "editReview" {
		t.Fatalf("row = %q, want editReview", m.focusedRow().key)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeySpace}, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.focusedRow().key != "memory.enabled" {
		t.Fatalf("row after editReview = %q, want memory.enabled", m.focusedRow().key)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.focusedRow().key != "lsp.enabled" {
		t.Fatalf("row after memory.enabled = %q, want lsp.enabled", m.focusedRow().key)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeySpace})
	if m.focusedRow().key != "notifications" {
		t.Fatalf("row after LSP = %q, want notifications", m.focusedRow().key)
	}
	if got := len(m.dockLines()); got != 21 {
		t.Fatalf("dalgona settings dock has %d rows, want 21", got)
	}
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, command)
	edits := batchEdits(caller)
	if !reflect.DeepEqual(edits, []settingEdit{
		{KeyPath: "editReview", Value: true, MergeStrategy: "replace"},
		{KeyPath: "notifications", Value: false, MergeStrategy: "replace"},
	}) {
		t.Fatalf("dalgona batch edits = %#v, want editReview=true then notifications=false", edits)
	}
}

func TestSettingsPanelNamesReviewRecipient(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	m = focusSettingRow(t, m, "editReview")
	if m.focusedRow().key != "editReview" {
		t.Fatalf("row = %q, want editReview", m.focusedRow().key)
	}
	assertContains(t, dockText(m), "Sends each edit's masked diff to the decider model.")
	if got := len(m.dockLines()); got != 21 {
		t.Fatalf("dock with review detail has %d rows, want 21", got)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.focusedRow().key != "statusHide" {
		t.Fatalf("row above Edit review = %q, want statusHide", m.focusedRow().key)
	}
	if strings.Contains(dockText(m), "Sends each edit's masked diff to the decider model.") {
		t.Fatalf("review sentence shows on the Status row:\n%s", dockText(m))
	}
	if got := len(m.dockLines()); got != 21 {
		t.Fatalf("dock without review detail has %d rows, want 21", got)
	}
}

func TestSettingsRowPaintsFocusAndChange(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	row := m.settings.rows[0]
	if row.key != "approval" {
		t.Fatalf("first settings row = %q, want approval", row.key)
	}
	rowTheme := m.screen.dockTheme()
	value := m.settingValue(row)
	plainHead := fmt.Sprintf("%-*s", settingsLabelCells, row.label)

	got := m.settingLine(row, true, false)
	want := rowTheme.paintBold(roleText, plainHead) + rowTheme.paintBold(roleText, value)
	if got != want {
		t.Fatalf("focused unchanged row = %q, want %q", got, want)
	}

	got = m.settingLine(row, false, true)
	want = fmt.Sprintf("%-*s", settingsLabelCells, row.label+"*") + rowTheme.paint(roleAccentText, value)
	if got != want {
		t.Fatalf("changed row = %q, want %q", got, want)
	}

	assertContains(t, stripANSI(m.settingLine(row, true, true)), row.label+"*")
	got = m.settingLine(row, false, false)
	if got != plainHead+value {
		t.Fatalf("plain row = %q, want %q", got, plainHead+value)
	}
}

func TestSettingsStatusValueSummarizesHidden(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	var row settingRow
	for _, r := range m.settings.rows {
		if r.key == "statusHide" {
			row = r
		}
	}
	if row.key == "" {
		t.Fatal("settings rows have no statusHide row")
	}
	if got := m.settingValue(row); got != "all shown" {
		t.Fatalf("statusHide value with nothing hidden = %q, want all shown", got)
	}
	m.settings.preview["statusHide"] = "folder,mark"
	if got := m.settingValue(row); got != "2 hidden" {
		t.Fatalf("statusHide value with two hidden = %q, want 2 hidden", got)
	}
}

func TestSettingsPanelMarksCursorRow(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	lines := strings.Split(strings.Join(m.dockLines(), "\n"), "\n")
	approval := settingsRowLine(t, lines, "Approval")
	sandbox := settingsRowLine(t, lines, "Sandbox")
	if !strings.HasPrefix(stripANSI(approval), "┃ ● Approval") {
		t.Fatalf("focused Approval row = %q, want the rail and marker", approval)
	}
	if !strings.Contains(approval, "\x1b[1m") {
		t.Fatalf("focused Approval row is not bold: %q", approval)
	}
	if strings.HasPrefix(stripANSI(sandbox), "┃") || strings.Contains(sandbox, "\x1b[1m") {
		t.Fatalf("unfocused Sandbox row carries focus marks: %q", sandbox)
	}
}

func settingsRowLine(t *testing.T, lines []string, label string) string {
	t.Helper()
	for _, line := range lines {
		if strings.Contains(stripANSI(line), label) {
			return line
		}
	}
	t.Fatalf("settings row %s missing from dock:\n%s", label, strings.Join(lines, "\n"))
	return ""
}

func TestSettingsSaveErrorPrintsWholeInANarrowWindow(t *testing.T) {
	t.Parallel()
	const want = "Could not save settings: disk full; press Enter to try again"
	for _, width := range []int{40, 30} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			caller := new(failingSaveCaller)
			m := failSettingsSave(t, caller, width)
			if cells := cellCount(m, m.liveText()); cells <= m.liveFreeWidth() {
				t.Fatalf("precondition: the live row shows the error in %d cells, free width %d", cells, m.liveFreeWidth())
			}
			requireWholeErrorRow(t, m, width, want)
			m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
			m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
			m = runPickCommand(t, m, command)
			if saves := saveCalls(&caller.fakeCaller); saves != 2 {
				t.Fatalf("config/batchWrite calls = %d, want 2", saves)
			}
			if len(m.out.entries) != 1 {
				t.Fatalf("a key press or a second failed save printed the error again: %+v", m.out.entries)
			}
		})
	}
}

func TestSettingsSaveErrorThatFitsStaysInTheLiveRow(t *testing.T) {
	t.Parallel()
	m := failSettingsSave(t, new(failingSaveCaller), 120)
	assertContains(t, stripANSI(m.liveRow()), "Could not save settings: disk full; press Enter to try again")
	if len(m.out.entries) != 0 {
		t.Fatalf("a settings error that fits the live row printed rows: %+v", m.out.entries)
	}
}

func failSettingsSave(t *testing.T, caller *failingSaveCaller, width int) model {
	t.Helper()
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m.screen.width = width
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	return runPickCommand(t, m, command)
}

func requireWholeErrorRow(t *testing.T, m model, width int, want string) {
	t.Helper()
	if len(m.out.entries) != 1 || strings.Join(strings.Fields(plainRows(m.out.entries[0].text)), " ") != want {
		t.Fatalf("committed rows = %+v, want one row with %q", m.out.entries, want)
	}
	for line := range strings.SplitSeq(m.out.entries[0].text, "\n") {
		if cells := cellCount(m, line); cells >= width {
			t.Fatalf("committed line %q takes %d cells in a %d column window", line, cells, width)
		}
	}
}

func saveCalls(caller *fakeCaller) int {
	saves := 0
	for _, call := range caller.calls {
		if call.method == "config/batchWrite" {
			saves++
		}
	}
	return saves
}

func TestSettingsSaveErrorPrintsWholeRightAfterANarrowingCutsIt(t *testing.T) {
	t.Parallel()
	const want = "Could not save settings: disk full; press Enter to try again"
	caller := new(failingSaveCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	if len(m.out.entries) != 0 {
		t.Fatalf("a settings error that fits the live row printed rows: %+v", m.out.entries)
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if saves := saveCalls(&caller.fakeCaller); saves != 1 {
		t.Fatalf("config/batchWrite calls = %d, want 1", saves)
	}
	requireWholeErrorRow(t, m, 40, want)
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, command = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	if saves := saveCalls(&caller.fakeCaller); saves != 2 {
		t.Fatalf("config/batchWrite calls = %d, want 2", saves)
	}
	if len(m.out.entries) != 1 {
		t.Fatalf("a second identical failed save printed the error again: %+v", m.out.entries)
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if len(m.out.entries) != 1 {
		t.Fatalf("widening and narrowing again printed the error again: %+v", m.out.entries)
	}
}

type causesSaveCaller struct {
	fakeCaller
	causes []string
}

func (f *causesSaveCaller) Call(ctx context.Context, method string, params, result any) error {
	if method == "config/batchWrite" {
		f.calls = append(f.calls, callRecord{method: method, params: params})
		return errors.New(f.causes[min(saveCalls(&f.fakeCaller), len(f.causes))-1])
	}
	return f.fakeCaller.Call(ctx, method, params, result)
}

func TestSettingsSaveErrorsWithDistinctCausesEachPrintWhole(t *testing.T) {
	t.Parallel()
	caller := &causesSaveCaller{causes: []string{"disk full", "permission denied"}}
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, command = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	var printed []string
	for _, entry := range m.out.entries {
		printed = append(printed, strings.Join(strings.Fields(plainRows(entry.text)), " "))
	}
	want := []string{
		"Could not save settings: disk full; press Enter to try again",
		"Could not save settings: permission denied; press Enter to try again",
	}
	if !slices.Equal(printed, want) {
		t.Fatalf("printed rows = %q, want %q", printed, want)
	}
}

func TestSettingsDetailShowsTheIconLegendOnlyOnIcons(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
	for _, key := range []string{"approval", "sandbox.mode", "sandbox.network", "sandbox.on_unavailable", "tool_mode", "edit_style", "shell_env", "verbosity", "theme", "icons"} {
		m = focusSettingRow(t, m, key)
		if key != "icons" && strings.TrimSpace(strings.Join(m.settingsDetail(), "")) != "" {
			t.Fatalf("row %s shows detail %q, want none", key, m.settingsDetail())
		}
	}
	legend := strings.Join(m.settingsDetail(), "\n")
	assertContains(t, legend, "Unicode", "Nerd", "⣀ ⣤ ⣶ ⣿", "? ✓ !", "⊡ ⊘", "▸", "+N", "\ue391 25%", "ASCII", "1 2 3 4", "? A !", "R W X")
	assertContains(t, dockText(m), "⣀ ⣤ ⣶ ⣿")
	m = focusSettingRow(t, m, "notifications")
	if m.focusedRow().key != "notifications" || strings.TrimSpace(strings.Join(m.settingsDetail(), "")) != "" {
		t.Fatalf("row %s shows detail %q, want none", m.focusedRow().key, m.settingsDetail())
	}
}

func TestSettingsStatusItemsMatchConfigContract(t *testing.T) {
	t.Parallel()
	wantIDs := []string{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark"}
	if !slices.Equal(statusItemIDs, wantIDs) {
		t.Fatalf("statusItemIDs = %q, want %q", statusItemIDs, wantIDs)
	}
	caller := new(fakeCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	m = focusSettingRow(t, m, "statusHide")
	for range len(statusItemIDs) {
		m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeySpace}, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, command)
	edits := batchEdits(caller)
	if len(edits) != 1 || edits[0].KeyPath != "statusHide" || !reflect.DeepEqual(edits[0].Value, wantIDs) {
		t.Fatalf("statusHide batch edits = %#v, want %q", edits, wantIDs)
	}
	bm := bandModel("/work/ws")
	bm.screen.width = 120
	bm, _ = drive(t, bm, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "statusHide", Value: []any{"status", "mark"}}}}})
	if row := stripANSI(bm.liveRow()); !strings.Contains(row, "Ready") {
		t.Fatalf("status word was hidden by statusHide: %q", row)
	}
}

func TestSettingsReadsAllKeysAndPreservesValues(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{
		{Key: "approval", Value: "yolo"},
		{Key: "sandbox.mode", Value: "read-only"},
		{Key: "sandbox.writable_roots", Value: []any{"/data, local"}},
		{Key: "sandbox.network", Value: "deny"},
		{Key: "sandbox.on_unavailable", Value: "prompt-each"},
		{Key: "tool_mode", Value: "eval-only"},
		{Key: "edit_style", Value: "hashline"},
		{Key: "shell_env", Value: "inherit"},
		{Key: "usage_reserve_pct", Value: float64(25)},
		{Key: "verbosity", Value: "high"},
		{Key: "theme", Value: "night"},
		{Key: "icons", Value: "nerd"},
		{Key: "statusHide", Value: []any{"cost"}},
		{Key: "editReview", Value: true},
		{Key: "memory.enabled", Value: false},
		{Key: "lsp.enabled", Value: true},
		{Key: "notifications", Value: false},
		{Key: "reduce_motion", Value: true},
	}}})
	m.input.composer.SetValue("/settings")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	want := map[string]string{
		"approval": "yolo",

		"sandbox.mode":           "read-only",
		"sandbox.writable_roots": "/data, local",
		"sandbox.network":        "deny",
		"sandbox.on_unavailable": "prompt-each",

		"tool_mode":         "eval-only",
		"edit_style":        "hashline",
		"shell_env":         "inherit",
		"usage_reserve_pct": "25",
		"verbosity":         "high",
		"theme":             "night",
		"icons":             "nerd",
		"statusHide":        "cost",
		"editReview":        "on",
		"memory.enabled":    "off",
		"lsp.enabled":       "on",
		"notifications":     "off",
		"reduce_motion":     "on",
	}
	for key, wantVal := range want {
		if got := m.settings.saved[key]; got != wantVal {
			t.Fatalf("saved[%q] = %q, want %q", key, got, wantVal)
		}
	}
}

func TestSettingsEnumCyclingAndBooleanToggles(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	for _, key := range []string{"sandbox.mode", "sandbox.network", "sandbox.on_unavailable", "tool_mode", "edit_style", "shell_env", "memory.enabled", "lsp.enabled"} {
		m = focusSettingRow(t, m, key)
		m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	edits := batchEdits(caller)
	want := []settingEdit{
		{KeyPath: "sandbox.mode", Value: "off", MergeStrategy: "replace"},
		{KeyPath: "sandbox.network", Value: "deny", MergeStrategy: "replace"},
		{KeyPath: "sandbox.on_unavailable", Value: "ask", MergeStrategy: "replace"},
		{KeyPath: "tool_mode", Value: "eval-only", MergeStrategy: "replace"},
		{KeyPath: "edit_style", Value: "magic", MergeStrategy: "replace"},
		{KeyPath: "shell_env", Value: "inherit", MergeStrategy: "replace"},
		{KeyPath: "memory.enabled", Value: false, MergeStrategy: "replace"},
		{KeyPath: "lsp.enabled", Value: true, MergeStrategy: "replace"},
	}
	if !reflect.DeepEqual(edits, want) {
		t.Fatalf("batch edits = %#v, want %#v", edits, want)
	}
	if want := "settings saved; open threads keep their approval and sandbox"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	m.input.composer.SetValue("/settings")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.settings.saved["tool_mode"] != "eval-only" || m.settings.saved["memory.enabled"] != "off" || m.settings.saved["lsp.enabled"] != "on" {
		t.Fatalf("reopened saved prefs = %#v", m.settings.saved)
	}
}

func TestSettingsSandboxModeOnlyChangesNewThreadsWithoutFlag(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ flag, want string }{
		{"", "read-only"},
		{"workspace-write", "workspace-write"},
	} {
		caller := new(fakeCaller)
		m := openSettingsPanel(t, newTestModel(caller, Options{Sandbox: tc.flag}), "auto")
		m.thread.sandbox = "off"
		m = focusSettingRow(t, m, "sandbox.mode")
		m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyLeft})
		m, cmd := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
		m = runPickCommand(t, m, cmd)
		if m.thread.sandbox != "off" {
			t.Fatalf("saving sandbox.mode changed the open thread to %q", m.thread.sandbox)
		}
		started := m.newThread()().(resultMsg)
		params := caller.calls[len(caller.calls)-1].params.(rpc.ThreadStartParams)
		if params.Sandbox != tc.want {
			t.Fatalf("thread/start with --sandbox=%q sent %q, want %q", tc.flag, params.Sandbox, tc.want)
		}
		started.value = &rpc.ThreadStartResponse{
			Thread:           rpc.Thread{ID: "t1"},
			ApprovalPolicy:   "never",
			EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off"},
		}
		m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "sandbox.mode", Value: "off"}}}})
		m, _ = drive(t, m, started)
		if m.thread.sandbox != tc.want || m.sandboxStatus() != "off" {
			t.Fatalf("delayed yolo start requested/effective = %q/%q, want %q/off", m.thread.sandbox, m.sandboxStatus(), tc.want)
		}
	}
}

func TestSettingsWritableRootsPreservePathsAndClearWithEmptyList(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{
		{Key: "sandbox.writable_roots", Value: []any{"/work, one", "/work two"}},
	}}})
	m = focusSettingRow(t, openSettingsPanel(t, m, "auto"), "sandbox.writable_roots")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = drive(t, m, tea.PasteMsg{Content: "/three\r\n/four!\n"})
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace}, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m, cmd := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, cmd)
	want := []settingEdit{{KeyPath: "sandbox.writable_roots", Value: []string{"/work, one", "/work two", "/three", "/four"}, MergeStrategy: "replace"}}
	if got := batchEdits(caller); !reflect.DeepEqual(got, want) {
		t.Fatalf("root edits = %#v, want %#v", got, want)
	}
	if m.notice != "settings saved; open threads keep their approval and sandbox" {
		t.Fatalf("root-only save notice = %q", m.notice)
	}
	m = focusSettingRow(t, openSettingsPanel(t, m, "auto"), "sandbox.writable_roots")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m, cmd = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, cmd)
	want = append(want, settingEdit{KeyPath: "sandbox.writable_roots", Value: []string{}, MergeStrategy: "replace"})
	if got := batchEdits(caller); !reflect.DeepEqual(got, want) {
		t.Fatalf("root edits after clearing = %#v, want %#v", got, want)
	}
}

func TestSettingsUsageReservePctValidation(t *testing.T) {
	t.Parallel()
	for _, bad := range []any{-1, 101, 12.5, "20", true} {
		m := newTestModel(new(fakeCaller), Options{})
		m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "usage_reserve_pct", Value: bad}}}})
		m.input.composer.SetValue("/settings")
		m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
		if got := m.settings.saved["usage_reserve_pct"]; got != "10" {
			t.Fatalf("invalid usage_reserve_pct %#v produced %q, want default 10", bad, got)
		}
	}
}

func TestSettingsUsageReserveAcceptsEndpointsAndNonPresetIntegers(t *testing.T) {
	t.Parallel()
	for _, want := range []int{0, 37, 100} {
		caller := new(fakeCaller)
		m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
		m = focusSettingRow(t, m, "usage_reserve_pct")
		for _, digit := range fmt.Sprint(want) {
			m = pressKeys(t, m, press(digit, 0, string(digit)))
		}
		m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
		runPickCommand(t, m, command)
		edits := batchEdits(caller)
		if len(edits) != 1 || edits[0].KeyPath != "usage_reserve_pct" || edits[0].Value != want {
			t.Fatalf("usage_reserve_pct batch edits = %#v, want exactly one usage_reserve_pct edit with value %d", edits, want)
		}
	}
}

func TestSettingsUsageReservePctSteppingAndEditing(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "usage_reserve_pct", Value: int64(1)}}}})
	m = openSettingsPanel(t, m, "auto")
	m = focusSettingRow(t, m, "usage_reserve_pct")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft})
	if got := m.settings.preview["usage_reserve_pct"]; got != "0" {
		t.Fatalf("clamped low usage_reserve_pct = %q, want 0", got)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight}, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if got := m.settings.preview["usage_reserve_pct"]; got != "6" {
		t.Fatalf("stepped usage_reserve_pct = %q, want 6", got)
	}
	m = pressKeys(t, m,
		tea.KeyPressMsg{Code: '3', Text: "3"},
		tea.KeyPressMsg{Code: '7', Text: "7"},
		tea.KeyPressMsg{Code: '9', Text: "9"},
		tea.KeyPressMsg{Code: tea.KeyRight},
	)
	if got := m.settings.preview["usage_reserve_pct"]; got != "100" {
		t.Fatalf("clamped high usage_reserve_pct = %q, want 100", got)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got := m.settings.preview["usage_reserve_pct"]; got != "10" {
		t.Fatalf("after backspace usage_reserve_pct = %q, want 10", got)
	}
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	runPickCommand(t, m, command)
	edits := batchEdits(caller)
	if !reflect.DeepEqual(edits, []settingEdit{{KeyPath: "usage_reserve_pct", Value: 10, MergeStrategy: "replace"}}) {
		t.Fatalf("usage_reserve_pct batch edits = %#v, want int 10", edits)
	}
	if _, ok := edits[0].Value.(int); !ok {
		t.Fatalf("usage_reserve_pct wire type = %T, want int", edits[0].Value)
	}
}
