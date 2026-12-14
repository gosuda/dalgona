//go:build gui

package shell

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func motionHarness(t *testing.T, moving bool, turn state.TurnView, active string) (*harness, *state.View) {
	h := newHarness(t)
	h.moving = moving
	key := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	snap := connectedView(manyRows(2)...)
	tv := openThread(key, "Thread 0", turn)
	tv.ActiveTurn = active
	snap.Threads = []*state.ThreadView{tv}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 0")
	for range 4 {
		h.frame(v)
	}
	return h, v
}

func TestWorkingTagRequestsFramesOnlyWhileMotionIsAllowed(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, true, running, "t1")
	if !h.has("Working") {
		t.Fatalf("no Working tag: %v", h.labels())
	}
	for i := range 3 {
		h.frame(v)
		if !h.animating() {
			t.Fatalf("frame %d of a running turn with motion allowed requested no next frame", i)
		}
	}
	still, sv := motionHarness(t, false, running, "t1")
	if !still.has("Working") {
		t.Fatalf("no Working tag under reduced motion: %v", still.labels())
	}
	still.frame(sv)
	if still.animating() {
		t.Error("reduced motion still requests animation frames for a running turn")
	}
}

func TestAnInactiveWindowKeepsOnlyTheOncePerSecondElapsedTick(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, true, running, "t1")
	h.inactive = true
	for i := range 3 {
		h.frame(v)
		if !h.has("Working") {
			t.Fatalf("no Working tag in an inactive window: %v", h.labels())
		}
		if h.animating() {
			t.Fatalf("frame %d of an inactive window requested an immediate next frame", i)
		}
		if want := h.now.Add(time.Second); !h.woke || !h.wake.Equal(want) {
			t.Fatalf("frame %d of an inactive window scheduled woke=%v at %v, want one frame at %v", i, h.woke, h.wake, want)
		}
	}
	h.inactive = false
	h.frame(v)
	if !h.animating() {
		t.Error("a window that became active again did not resume the breathing dot")
	}
}

func TestReducedMotionKeepsElapsedTextTicking(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, false, running, "t1")
	for i, want := range []string{"10s", "11s", "12s"} {
		h.inactive = i == 1
		h.now = time.Unix(1_800_000_000+int64(i), 0)
		h.frame(v)
		if !h.woke || !h.wake.Equal(h.now.Add(time.Second)) {
			t.Errorf("reduced motion clock scheduled %v, want one second after %v", h.wake, h.now)
		}
		if !h.has(want) {
			t.Fatalf("missing elapsed %q in %v", want, h.labels())
		}
	}
}

func TestWorkingTagThrottlesBreathToFortyMilliseconds(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, true, running, "t1")
	for i := range 3 {
		h.frame(v)
		want := h.now.Add(breathFrameInterval)
		if !h.woke || !h.wake.Equal(want) {
			t.Fatalf("frame %d scheduled woke=%v at %v, want throttled %v (%v)", i, h.woke, h.wake, want, breathFrameInterval)
		}
	}
	idle, iv := motionHarness(t, true, state.TurnView{ID: "t1", Status: "completed"}, "")
	idle.frame(iv)
	if idle.woke {
		t.Fatalf("settled idle thread requested wakeup at %v, want 0 idle FPS", idle.wake)
	}
}
