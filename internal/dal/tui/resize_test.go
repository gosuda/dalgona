package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/vt"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestNarrowingKeepsComposerRowsInsideWindow(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m = typeText(t, m, strings.Repeat("x", 130))
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	assertFrame(t, m.dockLines(), 40, 24)
}

func TestNarrowingKeepsThreeComposerLinesInsideWindow(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m = typeText(t, m, "first")
	m, _ = drive(t, m, press('j', tea.ModCtrl, ""))
	m = typeText(t, m, "second")
	m, _ = drive(t, m, press('j', tea.ModCtrl, ""))
	m = typeText(t, m, "third")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	assertFrame(t, m.dockLines(), 40, 24)
}

func TestNarrowWindowKeepsCaretInside(t *testing.T) {
	t.Parallel()
	for _, open := range []string{"prompt", "filter"} {
		for width := 1; width <= 4; width++ {
			m := newTestModel(new(fakeCaller), Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
			if open == "filter" {
				m.openList(&listPanel{kind: "resume", title: "resume", items: []listItem{{id: "a", label: "alpha"}}})
			}
			m = typeText(t, m, "abc")
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
			if cursor := m.View().Cursor; cursor == nil || cursor.X > width-1 {
				t.Fatalf("%s at width %d: caret %+v, want a column below %d", open, width, cursor, width)
			}
		}
	}
}

func TestDockReturnsToBottomAfterOneRowWindow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		em := vt.NewEmulator(100, 24)
		tmuxMode(em)
		run := startEmulatedProgram(em, em, nil)
		defer run.stop()
		run.send(resultMsg{op: "initialize", value: &rpc.InitializeResult{UserAgent: "dalgona/test", PlatformFamily: "unix"}})
		run.send(commandDone("anchor-proof"))
		for _, size := range []tea.WindowSizeMsg{{Width: 100, Height: 24}, {Width: 1, Height: 1}, {Width: 100, Height: 24}} {
			run.mu.Lock()
			em.Resize(size.Width, size.Height)
			run.width = size.Width
			run.mu.Unlock()
			run.send(size)
			if size.Height < 2 {
				waitSettled(run)
				continue
			}
			run.waitFor(t, fmt.Sprintf("status band at the physical bottom of %dx%d", size.Width, size.Height), func(history, screen string) bool {
				return dockAtBottom(history, screen, em, size.Height, run)
			})
		}
	})
}
