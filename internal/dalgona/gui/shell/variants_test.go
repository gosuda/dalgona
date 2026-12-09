//go:build gui

package shell

import (
	"fmt"
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func variantView() *state.View {
	usage := &rpc.ThreadTokenUsage{ModelContextWindow: 1000, Last: rpc.TokenUsageBreakdown{InputTokens: 500}}
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, usage)
	snap.Threads[0].ActiveTurn = "t1"
	snap.Threads[0].Turns = []state.TurnView{{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}}
	snap.Endpoints = append(snap.Endpoints, endpoint(remote, "lab", client.PhaseOffline))
	snap.Lanes[remote] = loaded(summary("thread-9", "Deploy", ""))
	snap.Notices = []state.Notice{{ID: 1, Endpoint: local, Text: "The queue is full", Tone: state.NoticeError}}
	return snap.View()
}

func TestShellHoldsItsLayoutUnderEveryThemeTextScaleAndMotionSetting(t *testing.T) {
	for _, name := range variantThemes() {
		for _, sp := range []float32{1, 2} {
			for _, moving := range []bool{false, true} {
				for _, size := range []image.Point{{X: 1280, Y: 800}, {X: 904, Y: 800}, {X: 600, Y: 1400}} {
					t.Run(fmt.Sprintf("theme %d text %v moving %v at %v", name, sp, moving, size), func(t *testing.T) {
						checkVariant(t, name, sp, moving, size)
					})
				}
			}
		}
	}
}

func variantThemes() []theme.Name {
	var names []theme.Name
	for _, base := range []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay} {
		names = append(names, base, base.WithHighContrast())
	}
	return names
}

func checkVariant(t *testing.T, name theme.Name, sp float32, moving bool, size image.Point) {
	h := newHarness(t)
	h.theme, h.metric, h.moving, h.size = name, unit.Metric{PxPerDp: 1, PxPerSp: sp}, moving, size
	v := variantView()
	h.settle(v)
	h.shell.Show(state.ThreadKey{Endpoint: local, Thread: "thread-0"})
	h.settle(v)
	window := image.Rectangle{Max: size}
	narrow := size.X <= int(theme.ShellStackWidth)
	checkVariantChrome(t, h, size, !narrow)
	if dock := h.region(dockLabel); dock.Max.Y != size.Y || dock.Dy() == 0 || !dock.In(window) {
		t.Errorf("dock %v must end at the bottom of the %v window", dock, size)
	}
	if narrow {
		h.click(v, sidebarToggleLabel)
		h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
		h.settle(v)
		checkVariantNav(t, h)
	}
	if nav := h.region(navigationLabel); nav.Min != (image.Point{}) || !nav.In(window) {
		t.Errorf("navigation %v must start at the window origin inside %v", nav, size)
	}
	if narrow {
		h.click(v, sidebarCollapseLabel)
		h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
		h.settle(v)
	}
	if h.animating() != moving {
		t.Errorf("a running turn requests frames = %v with motion allowed = %v", h.animating(), moving)
	}
	checkVariantDetails(t, h, v, size)
}

func checkVariantNav(t *testing.T, h *harness) {
	t.Helper()
	labels := h.labels()
	for _, want := range []string{"local, Connected", "lab, Offline"} {
		if !slices.Contains(labels, want) {
			t.Errorf("drawer lacks %q: %v", want, labels)
		}
	}
}

func checkVariantDetails(t *testing.T, h *harness, v *state.View, size image.Point) {
	t.Helper()
	h.click(v, "Approval ask")
	h.settle(v)
	done, ok := h.button(closeLabel)
	if !ok || !done.Desc.Bounds.In(image.Rectangle{Max: size}) {
		t.Fatalf("the details card keeps no Close control inside the %v window: %v %v", size, done.Desc.Bounds, h.labels())
	}
	if !slices.Contains(h.labels(), "Status") {
		t.Errorf("the details card lost its title: %v", h.labels())
	}
}

func checkVariantChrome(t *testing.T, h *harness, size image.Point, withNav bool) {
	t.Helper()
	labels := h.labels()
	wants := []string{"Working", "The queue is full"}
	if withNav {
		wants = append(wants, "local, Connected", "lab, Offline")
	}
	for _, want := range wants {
		if !slices.Contains(labels, want) {
			t.Errorf("no %q: %v", want, labels)
		}
	}
	for _, want := range []string{"gpt-test", "Approval ask", "Sandbox off", "Context 50% used", menuLabel, "Dismiss"} {
		n, ok := h.button(want)
		if !ok {
			t.Errorf("no %q control: %v", want, labels)
			continue
		}
		if b := n.Desc.Bounds; b.Min.X < 0 || b.Max.X > size.X || b.Empty() {
			t.Errorf("%q at %v leaves the %v window", want, b, size)
		}
	}
}
