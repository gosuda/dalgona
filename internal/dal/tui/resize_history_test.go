package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestTmuxResizeWithoutEnvironmentRecoversClippedReserve(t *testing.T) {
	t.Setenv("TMUX", "")
	m := anchorTestModel()
	m.updateTerminal(tea.TerminalVersionMsg{Name: "tmux 3.6"})
	m.resizeTerminal(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.out.geometry = m.currentGeometry()
	var wire strings.Builder
	output := &dockOutput{writer: &wire}
	m.anchorState().output = output
	for _, step := range []struct {
		width, height, reserve int
		move                   string
	}{
		{60, 20, 30, ansi.CursorUp(1) + ansi.CursorDown(1)},
		{100, 30, 15, ""},
		{120, 36, 15, ansi.CursorUp(36) + ansi.CursorDown(2)},
		{60, 20, 13, ansi.CursorUp(1)},
	} {
		m.anchorState().reserve = step.reserve
		m.resizeTerminal(tea.WindowSizeMsg{Width: step.width, Height: step.height})
		m.settle()
		wire.Reset()
		if _, err := output.Write([]byte(ansi.EraseScreenBelow)); err != nil {
			t.Fatal(err)
		}
		want := step.move + ansi.EraseScreenBelow
		if wire.String() != want {
			t.Errorf("%dx%d erase = %q, want %q", step.width, step.height, wire.String(), want)
		}
	}
}

func TestResizeErasesReflowedDockFromFirstRow(t *testing.T) {
	t.Setenv("TMUX", "test")
	family := strings.Repeat("\U0001f468\u200d\U0001f469\u200d\U0001f467", 4) + "\nnext"
	for _, tc := range []struct {
		name                    string
		oldWidth, width, height int
		method                  ansi.Method
		draft                   string
		up                      int
	}{
		{"height grows", 150, 60, 31, ansi.WcWidth, "", 2},
		{"scalar joined emoji", 80, 20, 30, ansi.WcWidth, family, 4},
		{"cluster joined emoji", 80, 20, 30, ansi.GraphemeWidth, family, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := anchorTestModel()
			m.screen.method = tc.method
			m.resizeTerminal(tea.WindowSizeMsg{Width: tc.oldWidth, Height: 30})
			m.input.composer.SetValue(tc.draft)
			m.out.geometry = m.currentGeometry()
			var wire strings.Builder
			output := &dockOutput{writer: &wire}
			m.anchorState().output = output
			m.resizeTerminal(tea.WindowSizeMsg{Width: tc.width, Height: tc.height})
			if _, err := output.Write([]byte(ansi.EraseScreenBelow)); err != nil {
				t.Fatal(err)
			}
			if want := ansi.CursorUp(tc.up) + ansi.EraseScreenBelow; wire.String() != want {
				t.Fatalf("erase = %q, want %q", wire.String(), want)
			}
		})
	}
}

func TestLiveWidthChangeDoesNotCommitDockReserveBeforeAnswer(t *testing.T) {
	t.Setenv("TMUX", "test")
	synctest.Test(t, func(t *testing.T) {
		em, run := startInitialized(150, 30)
		defer run.stop()
		run.send(resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t1"}}})
		bandAtBottom(t, run, em, 30, "thread started")
		run.send(turnStartedMsg())
		run.send(promptEcho("take your time"))
		run.waitFor(t, "prompt", func(_, s string) bool { return strings.Contains(s, "take your time") })
		run.send(answerDelta("a1", "Starting."))
		time.Sleep(time.Second)
		synctest.Wait()
		dockRows := len(run.dock())
		for _, width := range []int{60, 150} {
			dock := run.dock()
			run.mu.Lock()
			em.Resize(width, 30)
			run.width = width
			run.mu.Unlock()
			if width == 60 {
				reflowWideDock(t, run, dock, width)
			}
			run.send(tea.WindowSizeMsg{Width: width, Height: 30})
			time.Sleep(time.Second)
			synctest.Wait()
			bandAtBottom(t, run, em, 30, "streaming")
			if got := len(run.dock()); got != dockRows {
				t.Fatalf("dock height at width %d = %d, want %d", width, got, dockRows)
			}
		}
		run.send(turnCompleted("interrupted"))
		run.waitFor(t, "answer committed", func(_, s string) bool { return strings.Contains(s, "Starting.") })
		run.send(commitRows("flush", 31))
		run.waitFor(t, "answer in history", func(h, _ string) bool { return strings.Contains(h, "Starting.") })
		checkResizeHistory(t, run)
	})
}

func checkResizeHistory(t *testing.T, run *emulatedRun) {
	t.Helper()
	history := run.history()
	if strings.Count(history, "take your time") != 1 || strings.Count(history, "Starting.") != 1 {
		t.Fatalf("history should contain prompt and answer exactly once:\n%s", history)
	}
	between := rowsBetween(t, strings.Split(history, "\n"), "take your time", "Starting.")
	if len(between) > 1 || strings.TrimSpace(strings.Join(between, "")) != "" {
		t.Fatalf("%d rows between prompt and answer in history, want at most one blank separator", len(between))
	}
}

func reflowWideDock(t *testing.T, run *emulatedRun, dock []string, width int) {
	t.Helper()
	below := 2 + (ansi.StringWidth(dock[3])-1)/width
	redraw := ansi.SetModeAutoWrap + ansi.CursorUp(1) + "\r" + strings.Join(dock, "\n")
	caret := "\r" + ansi.CursorUp(below) + ansi.CursorForward(2)
	if _, err := run.wire.Write([]byte(redraw + caret)); err != nil {
		t.Fatalf("emulate tmux reflow: %v", err)
	}
}
