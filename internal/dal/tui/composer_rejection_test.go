package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestBusyAltEnterRejectsExactCommandArgumentsWithoutQueuing(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"/exit", "/clear"} {
		m, _ := drive(t, runningModel(new(fakeCaller)), tea.WindowSizeMsg{Width: 160, Height: 30})
		draft := command + " 잘못"
		m = typeKeys(t, m, draft)
		m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
		assertContains(t, stripANSI(m.View().Content), "usage: "+command, draft)
	}
}

func TestReopenedMentionRejectsPreviousRoleResult(t *testing.T) {
	t.Parallel()
	synctest.Test(t, rejectPreviousRoleResult)
}

func rejectPreviousRoleResult(t *testing.T) {
	caller := &humaneCaller{presets: rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{"advisor": {Model: "vendor/expired"}}}}
	m := mentionModel(t, caller)
	m.thread.id = "thread-1"
	m, old := typeCommand(t, m, "@m:")
	if old == nil {
		t.Fatal("opening @m: did not request roles")
	}
	late := commandMsgs(old)
	m = pressKeys(t, m, press(tea.KeyEsc, 0, ""), press(tea.KeyBackspace, 0, ""))
	caller.presets.Roles = map[string]rpc.RoleOverrideState{"advisor": {Model: "vendor/current"}}
	m, current := typeCommand(t, m, ":")
	m = runResults(t, m, current)
	assertContains(t, stripANSI(m.View().Content), "vendor/current")
	for _, reply := range late {
		m, _ = drive(t, m, reply)
	}
	view := stripANSI(m.View().Content)
	assertContains(t, view, "vendor/current")
	if strings.Contains(view, "vendor/expired") {
		t.Fatalf("previous role leaked into reopened palette: %s", view)
	}
}

func TestImagePasteRejectsOnlyTotalsAboveTenMiBWithoutRoundingAwayOverflow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkImagePasteTotals)
}

func checkImagePasteTotals(t *testing.T) {
	folder := t.TempDir()
	first := writePNG(t, filepath.Join(folder, "first.png"), 2, 2, 5<<20)
	second := writePNG(t, filepath.Join(folder, "second.png"), 2, 2, 4<<20)
	m := imageModel(t, new(fakeCaller), "text", "image")
	for _, path := range []string{first, second} {
		next, read := drive(t, m, tea.PasteMsg{Content: path})
		m = runCommand(t, next, read, "image paste started no read")
	}
	for _, delta := range []int{-1, 0, 1} {
		last := writePNG(t, filepath.Join(folder, "last.png"), 3, 2, 1<<20+delta)
		next, read := drive(t, m, tea.PasteMsg{Content: last})
		m = runCommand(t, next, read, "image paste started no read")
		view := stripANSI(m.View().Content)
		assertContains(t, view, "Image #1", "Image #2")
		if delta <= 0 {
			assertContains(t, view, "Image #3")
			m, _ = drive(t, m, press(tea.KeyBackspace, 0, ""))
			continue
		}
		assertShown(t, m, "over 10 MiB")
		if strings.Contains(view, "Image #3") {
			t.Fatalf("accepted a one-byte overflow: %s", view)
		}
	}
}

func TestCtrlGReportsMissingTemporaryDirectoryAndPreservesDraft(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := humaneModel(t, new(humaneCaller), t.TempDir())
	m, _ = drive(t, m, tea.EnvMsg{"EDITOR=ed"})
	m = typeKeys(t, m, "surviving draft")
	missing := filepath.Join(t.TempDir(), "absent-temp")
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, missing)
	}
	m, _ = drive(t, m, press('g', tea.ModCtrl, ""))
	assertShown(t, m, "absent-temp")
	assertContains(t, stripANSI(m.View().Content), "surviving draft")
}
