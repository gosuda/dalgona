//go:build gui

package shell

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type findablePart struct {
	focusPart
	findOpened int
}

func (f *findablePart) OpenFind() {
	f.findOpened++
}

func TestPaletteHangulAndUnicodeHighlightsUseOriginalLabelScalars(t *testing.T) {
	h := newHarness(t)
	v := connectedView(summary("korean", "세션 목록", ""), summary("unicode", "한a_b_c", "")).View()
	f := h.shell.prepare(Frame{Theme: theme.Night, View: v})
	for _, tc := range []struct {
		query, label, marked string
	}{
		{"ㅅㅅ", "세션 목록", "세션"},
		{"셋", "세션 목록", "세션"},
		{"ㄴㄷㅅ샤", "Settings", "Setti"},
		{"abc", "한a_b_c", "abc"},
		{"settXngs", "Settings", "Settngs"},
	} {
		rows := h.shell.paletteRows(f, tc.query)
		at := slices.IndexFunc(rows, func(row paletteItem) bool { return row.label == tc.label })
		if at < 0 {
			t.Fatalf("%q lost %q", tc.query, tc.label)
		}
		var marked string
		for _, run := range splitHitRuns(tc.label, rows[at].hits) {
			if run.hit {
				marked += run.text
			}
		}
		if marked != tc.marked {
			t.Errorf("%q highlighted %q in %q, want %q", tc.query, marked, tc.label, tc.marked)
		}
	}
}

func TestPaletteRanksPrefixBeforeRecentSubsequenceAndKeepsDisabledLast(t *testing.T) {
	h := newHarness(t)
	v := connectedView(summary("scattered", "a_b_c", ""), summary("prefix", "ABC task", "")).View()
	f := h.shell.prepare(Frame{Theme: theme.Night, View: v})
	rows := h.shell.paletteRows(f, "abc")
	if len(rows) < 2 {
		t.Fatalf("missing thread matches: %v", rows)
	}
	h.shell.palette.recordRecent(rows[1].id)
	rows = h.shell.paletteRows(f, "abc")
	if rows[0].label != "ABC task" || rows[1].label != "a_b_c" {
		t.Fatalf("recent subsequence displaced a prefix: %v", rows)
	}
	disabled := false
	for _, row := range h.shell.paletteRows(f, "") {
		if disabled && row.reason == "" {
			t.Fatalf("enabled row %q placed after a disabled action", row.label)
		}
		disabled = row.reason != ""
	}
}

func setPaletteQuery(t *testing.T, h *harness, v *state.View, q string) {
	t.Helper()
	if err := h.shell.palette.editor.SetDraft(textinput.Draft{Text: q}); err != nil {
		t.Fatal(err)
	}
	h.settle(v)
}

func assertHasLabels(t *testing.T, h *harness, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !h.has(want) {
			t.Fatalf("missing %q in %v", want, h.labels())
		}
	}
}

func TestPaletteOpensOnShortcutsRanksRecentAndPreservesPreconditions(t *testing.T) {
	h := newHarness(t)
	waiting := summary("t-wait", "Fix database migration", "")
	waiting.Cwd = "/work/api"
	waiting.Status = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
	v := connectedView(waiting, summary("t-other", "Write release notes", "")).View()
	h.settle(v)
	h.press(v, "K", key.ModShortcut)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	assertHasLabels(t, h, "Model", "Settings")
	setPaletteQuery(t, h, v, "compact")
	assertHasLabels(t, h, "Compact context", ReasonNeedsThread)
	setPaletteQuery(t, h, v, "fix")
	assertHasLabels(t, h, "Fix database migration")
	setPaletteQuery(t, h, v, "ㄴㄷㅅ샤")
	h.press(v, key.NameReturn, 0)
	h.settle(v)
	if h.shell.palette.open || len(h.panels["settings"].opened) != 1 {
		t.Fatalf("Hangul-QWERTY submit: open=%v settings=%d, want false and 1", h.shell.palette.open, len(h.panels["settings"].opened))
	}
	h.shell.closePanel()
	h.frame(v)
	h.press(v, "P", key.ModShortcut|key.ModShift)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	rows := h.shell.paletteRows(h.shell.prepare(Frame{Theme: theme.Night, View: v}), "")
	if !h.shell.palette.open || len(rows) == 0 || rows[0].id != "cmd:settings" || !rows[0].recent {
		t.Fatalf("recent command not ranked first: open=%v rows=%+v", h.shell.palette.open, rows[:min(len(rows), 3)])
	}
}

func TestPaletteKeyboardWrapPageNavigationAndScrimDismiss(t *testing.T) {
	h := newHarness(t)
	v := connectedView(manyRows(10)...).View()
	h.settle(v)
	h.shell.OpenPalette("")
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	rows := h.shell.paletteRows(h.shell.prepare(Frame{Theme: theme.Night, View: v}), "")
	first := firstEnabledRow(rows)
	if h.shell.palette.active != first {
		t.Fatalf("initial active row = %d, want %d", h.shell.palette.active, first)
	}
	h.press(v, key.NameUpArrow, 0)
	h.frame(v)
	if h.shell.palette.active <= first {
		t.Fatalf("UpArrow did not wrap from %d: active=%d", first, h.shell.palette.active)
	}
	h.press(v, key.NameDownArrow, 0)
	h.frame(v)
	if h.shell.palette.active != first {
		t.Fatalf("DownArrow did not wrap back to %d: active=%d", first, h.shell.palette.active)
	}
	h.press(v, key.NamePageDown, 0)
	h.frame(v)
	afterPage := h.shell.palette.active
	if afterPage <= first {
		t.Fatalf("PageDown did not advance selection: active=%d first=%d", afterPage, first)
	}
	h.press(v, key.NamePageUp, 0)
	h.frame(v)
	if h.shell.palette.active >= afterPage {
		t.Fatalf("PageUp did not move back: active=%d afterPage=%d", h.shell.palette.active, afterPage)
	}
	h.clickAt(image.Rect(10, 10, 20, 20))
	h.frame(v)
	if h.shell.palette.open {
		t.Fatal("backdrop scrim click did not dismiss command palette")
	}
}

func TestGlobalShortcutsDispatchAndRespectModalPrecedence(t *testing.T) {
	h := newHarness(t)
	finder := &findablePart{focusPart: focusPart{label: "fake transcript", height: 200}}
	h.shell.parts.Transcript = finder
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	snap := connectedView(manyRows(1)...)
	snap.Threads = []*state.ThreadView{openThread(key0, "Thread 0")}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 0")
	h.focus(v, h.composer.FocusTag())
	h.press(v, "F", key.ModShortcut)
	if finder.findOpened != 1 {
		t.Fatalf("Cmd/Ctrl+F from composer opened find %d times, want 1", finder.findOpened)
	}
	if envs := finder.envs; len(envs) == 0 || !envs[len(envs)-1].FindRequested {
		t.Fatal("Env.FindRequested was not set on global Cmd/Ctrl+F")
	}
	h.frame(v)
	if envs := finder.envs; envs[len(envs)-1].FindRequested {
		t.Fatal("Env.FindRequested did not reset after one frame")
	}
	h.press(v, ",", key.ModShortcut)
	h.frame(v)
	if len(h.panels["settings"].opened) != 1 {
		t.Fatalf("Cmd/Ctrl+, opened settings %d times, want 1", len(h.panels["settings"].opened))
	}
	h.press(v, "N", key.ModShortcut)
	h.frame(v)
	if len(h.panels["new"].opened) != 0 {
		t.Fatal("Cmd/Ctrl+N fired while Settings modal was open")
	}
	h.shell.closePanel()
	h.frame(v)
	h.press(v, "N", key.ModShortcut)
	h.frame(v)
	if len(h.panels["new"].opened) != 1 {
		t.Fatalf("Cmd/Ctrl+N opened new thread %d times, want 1", len(h.panels["new"].opened))
	}
}

func TestBandTooltipAndPaletteEnterSettleToZeroIdleFrames(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	approval, ok := h.button("Approval ask")
	if !ok {
		t.Fatal("missing Approval ask band control")
	}
	center := f32.Pt(float32(approval.Desc.Bounds.Min.X+approval.Desc.Bounds.Max.X)/2, float32(approval.Desc.Bounds.Min.Y+approval.Desc.Bounds.Max.Y)/2)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: center})
	h.frame(v)
	if !h.woke || h.shell.band.tips[bandApproval].Visible() {
		t.Fatalf("hover start: woke=%v visible=%v, want true and false", h.woke, h.shell.band.tips[bandApproval].Visible())
	}
	h.now = h.now.Add(chrome.TooltipDelay)
	h.frame(v)
	if !h.shell.band.tips[bandApproval].Visible() {
		t.Fatal("band tooltip did not appear after 700ms")
	}
	assertQuiescentFrames(t, h, v, "visible band tooltip")
	h.shell.OpenPalette("")
	h.frame(v)
	if !h.woke {
		t.Fatal("palette open did not animate entrance")
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	assertQuiescentFrames(t, h, v, "settled command palette")
}

func TestPaletteSameFrameQueryEditSyncsSelectionAndRunsUpdatedMatch(t *testing.T) {
	h := newHarness(t)
	v := connectedView(summary("t1", "Alpha", "")).View()
	h.settle(v)
	h.shell.OpenPalette("")
	h.settle(v)
	for range 4 {
		h.press(v, key.NameDownArrow, 0)
	}
	if h.shell.palette.active == 0 {
		t.Fatal("expected active selection to move away from index 0")
	}
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "settings"},
		key.SelectionEvent{Start: 8, End: 8},
	)
	h.frame(v)
	if h.shell.palette.active != 0 {
		t.Fatalf("narrowing query left stale active=%d, want 0 immediately", h.shell.palette.active)
	}
	h.shell.OpenPalette("")
	h.settle(v)
	for range 4 {
		h.press(v, key.NameDownArrow, 0)
	}
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "settings"},
		key.SelectionEvent{Start: 8, End: 8},
		key.Event{Name: key.NameReturn, State: key.Press},
	)
	h.frame(v)
	if len(h.panels["settings"].opened) != 1 {
		t.Fatalf("same-frame query edit + Return opened settings %d times, want 1", len(h.panels["settings"].opened))
	}
}
