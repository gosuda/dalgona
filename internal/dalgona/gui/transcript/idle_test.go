//go:build gui

package transcript

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestTranscriptIdleRequestsNoPollingFrames(t *testing.T) {
	withTranscript(t, spillTurn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settle()
		h.settleUntil("Showing the last 10 of 30000 lines.")
		_, _ = h.router.WakeupTime()
		for i := range 5 {
			h.frame()
			if wake, woke := h.router.WakeupTime(); woke {
				t.Fatalf("quiescent transcript frame %d requested wakeup at %v", i, wake)
			}
		}
	})
}

func TestTranscriptPendingAccessSchedulesDeadlineWithoutPolling(t *testing.T) {
	withTranscript(t, spillTurn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settle()
		h.ax = accesstest.New()
		h.frame()
		_, _ = h.router.WakeupTime()
		n := h.ax.Find(t, studyRangeName, platform.RoleDocument)
		call := readCall{content: h.d.turns[0].Items[0].Contents[2].ContentID, offset: accessPageBytes}
		gate := holdAccessRead(h, call)
		defer close(gate)
		h.ax.Request(t, n, platform.ActionFocus)
		h.frame()
		wake, woke := h.router.WakeupTime()
		want := h.now.Add(accessDeadline)
		if !woke || !wake.Equal(want) {
			t.Fatalf("pending access range wakeup = (%v, %v), want single deadline at %v", wake, woke, want)
		}
		if wake.Sub(h.now) < time.Second {
			t.Fatalf("pending access range scheduled fast poll %v", wake.Sub(h.now))
		}
	})
}

func TestTranscriptDragStopsInvalidatingAtViewportEdge(t *testing.T) {
	var lines strings.Builder
	for i := range 30 {
		fmt.Fprintf(&lines, "row %03d\n\n", i)
	}
	withTranscript(t, assistantTurn(lines.String()), func(t *testing.T, h *harness) {
		h.size = image.Pt(480, 180)
		h.frame()
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.keyPress(key.NameHome, 0)
		at := h.textPoint("row 000")
		h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
		h.frame()
		outside := f32.Pt(at.X, float32(h.size.Y+800))
		h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: outside})
		for range 80 {
			h.frame()
		}
		_, _ = h.router.WakeupTime()
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("clamped edge drag still requested wakeup at %v", wake)
		}
		h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: outside})
		h.frame()
	})
}

func TestTranscriptPendingLoaderAndCopyScheduleNoPollingFrames(t *testing.T) {
	withTranscript(t, spillTurn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settle()
		h.settleUntil("Showing the last 10 of 30000 lines.")
		contentID := h.d.turns[0].Items[0].Contents[2].ContentID
		gate := make(chan struct{})
		closed := false
		defer func() {
			if !closed {
				close(gate)
			}
		}()
		h.d.mu.Lock()
		h.d.readGate = map[readCall]<-chan struct{}{{content: contentID, offset: 0}: gate}
		h.d.mu.Unlock()

		h.tap(h.textPoint("row 30000"), 0)
		h.keyPress("A", key.ModShortcut)
		h.keyPress("C", key.ModShortcut)
		if h.tr.pendingCopy == nil {
			t.Fatal("pendingCopy was not armed")
		}
		_, _ = h.router.WakeupTime()
		for i := range 3 {
			h.frame()
			if wake, woke := h.router.WakeupTime(); woke {
				t.Fatalf("pending loader/copy frame %d requested polling wakeup at %v", i, wake)
			}
		}
		closed = true
		close(gate)
		h.settleUntil("Copied the selection.")
	})
}

func withWakeTranscript(t *testing.T, save func(context.Context, platform.DialogRequest) (platform.DialogResult, error), body func(t *testing.T, h *harness, woke <-chan struct{})) {
	t.Helper()
	shaper, err := sharedShaper()
	if err != nil {
		t.Fatal(err)
	}
	woke := make(chan struct{}, 64)
	wake := func() {
		select {
		case woke <- struct{}{}:
		default:
		}
	}
	d := &daemon{t: t, thread: "t1", contents: map[string][]byte{}, images: map[string][]byte{}, failing: map[readCall]bool{}}
	d.owner = state.New(wake, t.TempDir())
	d.turns = spillTurn(d)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.owner.Run(ctx, d) }()
	h := &harness{
		t: t, d: d, tr: New(Deps{Wake: wake, Save: save}), router: new(input.Router), shaper: shaper,
		now: time.Unix(1_800_000_000, 0), key: state.ThreadKey{Endpoint: "local", Thread: "t1"},
		size: image.Pt(800, 600), wait: func() { time.Sleep(2 * time.Millisecond) },
		metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, theme: theme.Night,
	}
	defer h.tr.Close()
	d.owner.Submit(state.Connect{Endpoint: "local"})
	d.owner.Submit(state.OpenView{Window: "w1", Thread: h.key})
	driveOnWake(t, h, woke, func() bool {
		h.frame()
		return h.has("Details")
	})
	h.click("Details")
	driveOnWake(t, h, woke, func() bool {
		h.frame()
		return h.has("Showing the last 10 of 30000 lines.")
	})
	body(t, h, woke)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func failWakeTimeout(t *testing.T, h *harness, msg string) {
	t.Helper()
	h.tr.review.mu.Lock()
	status := h.tr.review.status
	h.tr.review.mu.Unlock()
	t.Fatalf("%s; reviewBusy=%v status=%q notice=%q", msg, h.tr.review.busy(), status, h.tr.notice)
}

func driveOnWake(t *testing.T, h *harness, woke <-chan struct{}, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			failWakeTimeout(t, h, "timed out waiting for event-driven wakeup")
		}
		select {
		case <-woke:
		case <-time.After(remaining):
			failWakeTimeout(t, h, "timed out waiting for Wake signal")
		}
		h.frame()
		if wakeAt, ok := h.router.WakeupTime(); ok && wakeAt.Sub(h.now) <= 100*time.Millisecond && !wakeAt.IsZero() {
			t.Fatalf("event-driven review frame scheduled polling timer %v", wakeAt.Sub(h.now))
		}
	}
}

func drainWakes(woke <-chan struct{}) {
	for {
		select {
		case <-woke:
		default:
			return
		}
	}
}

func TestReviewAsyncOperationsWakeWindowWithoutPolling(t *testing.T) {
	t.Run("export", testReviewExportWake)
	t.Run("copy all", testReviewCopyAllWake)
	t.Run("spilled selection", testReviewSpillSelectionWake)
	t.Run("find", testReviewFindWake)
}

func testReviewExportWake(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "full.txt")
	allowSave := make(chan struct{})
	save := func(context.Context, platform.DialogRequest) (platform.DialogResult, error) {
		<-allowSave
		return platform.DialogResult{Files: []string{outPath}}, nil
	}
	withWakeTranscript(t, save, func(t *testing.T, h *harness, woke <-chan struct{}) {
		h.keyPress("O", key.ModShortcut)
		h.frame()
		drainWakes(woke)
		h.click("Export")
		close(allowSave)
		driveOnWake(t, h, woke, func() bool {
			return !h.tr.review.busy() && h.has("Exported the full text to "+outPath)
		})
		data, err := os.ReadFile(outPath)
		if err != nil || !strings.Contains(string(data), "row 00001") || !strings.Contains(string(data), "row 30000") {
			t.Fatalf("exported content incomplete (%d bytes, err=%v)", len(data), err)
		}
	})
}

func testReviewCopyAllWake(t *testing.T) {
	withWakeTranscript(t, nil, func(t *testing.T, h *harness, woke <-chan struct{}) {
		h.keyPress("O", key.ModShortcut)
		h.frame()
		drainWakes(woke)
		h.click("Copy all")
		var clip string
		driveOnWake(t, h, woke, func() bool {
			if _, raw, ok := h.router.WriteClipboard(); ok {
				clip = string(raw)
			}
			return clip != "" && !h.tr.review.busy()
		})
		if !strings.Contains(clip, "row 00001") || !strings.Contains(clip, "row 30000") {
			t.Fatalf("Copy all wrote %d bytes without expected spill lines", len(clip))
		}
	})
}

func testReviewSpillSelectionWake(t *testing.T) {
	withWakeTranscript(t, nil, func(t *testing.T, h *harness, woke <-chan struct{}) {
		h.tap(h.textPoint("row 30000"), 0)
		h.keyPress("A", key.ModShortcut)
		drainWakes(woke)
		h.keyPress("C", key.ModShortcut)
		var clip string
		driveOnWake(t, h, woke, func() bool {
			if _, raw, ok := h.router.WriteClipboard(); ok {
				clip = string(raw)
			}
			return clip != "" && !h.tr.review.busy() && h.tr.pendingCopy == nil
		})
		if !strings.Contains(clip, "row 00001") || !strings.Contains(clip, "row 30000") {
			t.Fatalf("spilled selection copy wrote %d bytes without expected spill lines", len(clip))
		}
	})
}

func TestIdleZeroFPSAcrossCopiedTimerScrollbarTooltipsAndTurnRail(t *testing.T) {
	withTranscript(t, multiTurnWithCode, func(t *testing.T, h *harness) {
		h.size = image.Pt(860, 280)
		h.frame()
		assertNoIdleWakeups(t, h, "multi-turn scrollbar and turn rail at rest")
		checkTurnRailTooltipIdle(t, h)
		checkScrollbarIdle(t, h)
		checkCopiedOneShotTimerIdle(t, h)
	})
}

func assertNoIdleWakeups(t *testing.T, h *harness, phase string) {
	t.Helper()
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
	h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
	h.frame()
	_, _ = h.router.WakeupTime()
	for i := range 3 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("%s scheduled idle wakeup on frame %d at %v", phase, i, wake)
		}
	}
}

func checkTurnRailTooltipIdle(t *testing.T, h *harness) {
	t.Helper()
	btn, ok := h.button("Jump to turn 1: 1 · first prompt")
	if !ok {
		t.Fatal("missing first turn rail marker")
	}
	mid := f32.Pt(float32(btn.Desc.Bounds.Min.X+btn.Desc.Bounds.Max.X)/2, float32(btn.Desc.Bounds.Min.Y+btn.Desc.Bounds.Max.Y)/2)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: mid})
	h.frame()
	wake, woke := h.router.WakeupTime()
	want := h.now.Add(chrome.TooltipDelay)
	if !woke || !wake.Equal(want) {
		t.Fatalf("turn rail tooltip wakeup = (%v, %v), want %v", wake, woke, want)
	}
	h.now = want.Add(time.Millisecond)
	h.frame()
	_, _ = h.router.WakeupTime()
	h.frame()
	if wake, woke := h.router.WakeupTime(); woke {
		t.Fatalf("visible turn rail tooltip still scheduled wakeup at %v", wake)
	}
	h.click("Jump to turn 1: 1 · first prompt")
	h.settle()
	assertNoIdleWakeups(t, h, "turn rail after jump")
}

func checkScrollbarIdle(t *testing.T, h *harness) {
	t.Helper()
	trackX := float32(h.size.X - 4)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(trackX, 40)})
	h.frame()
	_, _ = h.router.WakeupTime()
	h.frame()
	if wake, woke := h.router.WakeupTime(); woke {
		t.Fatalf("hovered overlay scrollbar scheduled wakeup at %v", wake)
	}
	assertNoIdleWakeups(t, h, "scrollbar after unhover")
}

func checkCopiedOneShotTimerIdle(t *testing.T, h *harness) {
	t.Helper()
	h.click("Copy")
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
	h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
	h.frame()
	_, _ = h.router.WakeupTime()
	h.frame()
	wake, woke := h.router.WakeupTime()
	if !woke {
		t.Fatal("code Copy did not schedule one-shot Copied revert timer")
	}
	h.now = wake.Add(time.Millisecond)
	h.frame()
	assertNoIdleWakeups(t, h, "code block after Copied revert")
}

func testReviewFindWake(t *testing.T) {
	withWakeTranscript(t, nil, func(t *testing.T, h *harness, woke <-chan struct{}) {
		h.keyPress("O", key.ModShortcut)
		h.frame()
		h.keyPress("F", key.ModShortcut)
		h.frame()
		h.router.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "row 00002"})
		h.frame()
		if got := h.tr.review.find.Draft().Text; got != "row 00002" {
			t.Fatalf("find draft = %q, want %q", got, "row 00002")
		}
		drainWakes(woke)
		h.click("Find")
		driveOnWake(t, h, woke, func() bool {
			return !h.tr.review.busy() && h.has("1 match in 2 sections of the full text") && h.has("row 00002")
		})
	})
}
