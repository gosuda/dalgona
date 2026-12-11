//go:build gui

package panel

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func sampleTopologyResult(d2 string) rpc.TopologyReadResult {
	return rpc.TopologyReadResult{
		Recipe:      "diamond",
		ActiveCount: 1,
		DoneCount:   1,
		D2Source:    d2,
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", State: "done", Model: "claude-sonnet-4"},
			{ID: "build", Label: "Builder", State: "working", Model: "gpt-5.4"},
		},
		Edges: []rpc.TopologyEdge{{From: "plan", To: "build", Kind: "needs"}},
	}
}

func openAgentsWithResult(t *testing.T, fn compileTopologyFn, res rpc.TopologyReadResult) *harness {
	t.Helper()
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.panels.agents.compile = fn
	h.open(shell.Route{Panel: "agents", Thread: threadA})
	call := h.call(rpc.MethodTopologyRead)
	h.answer(call, res)
	return h
}

func assertZeroIdleWakeups(t *testing.T, h *harness, frames int) {
	t.Helper()
	h.wait(theme.MotionEnter)
	_, _ = h.router.WakeupTime()
	for i := range frames {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("settled frame %d requested an idle wakeup at %v (now=%v)", i, wake, h.now)
		}
	}
}

func TestAgentsPanelBackgroundCompileShowsPlaceholderAndWakesOnce(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	fn := func(context.Context, string, figure.Theme) (*figure.List, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return &figure.List{Width: 120, Height: 80}, nil
	}

	h := openAgentsWithResult(t, fn, sampleTopologyResult("direction: right\nplan -> build: needs\n"))

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background compile did not start")
	}
	h.want(topologyRenderingMsg, "Planner", "Builder")
	if h.panels.agents.viewer.Ready() {
		t.Fatal("viewer became ready before background compile completed")
	}
	assertZeroIdleWakeups(t, h, 2)
	if got := calls.Load(); got != 1 {
		t.Fatalf("compile calls while pending = %d, want 1", got)
	}

	close(release)
	if !h.waitFrame(2*time.Second, h.panels.agents.viewer.Ready) {
		t.Fatal("viewer did not become ready after background compile finished")
	}
	h.want("Zoom out", "Zoom in", "Fit", "Drag to pan")
	h.reject(topologyRenderingMsg)
	assertZeroIdleWakeups(t, h, 3)
	if got := calls.Load(); got != 1 {
		t.Fatalf("total compile calls = %d, want 1", got)
	}
}

func TestAgentsPanelSingleWakeAndIdleAfterCompletion(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var wakes atomic.Int32

	fn := func(context.Context, string, figure.Theme) (*figure.List, error) {
		close(started)
		<-release
		return &figure.List{Width: 120, Height: 80}, nil
	}

	h := openAgentsWithResult(t, fn, sampleTopologyResult("a -> b\n"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background compile did not start")
	}
	if len(h.wakes) != 0 {
		t.Fatalf("wakes before compile finished = %d, want 0", len(h.wakes))
	}
	close(release)

	select {
	case <-h.wakes:
		wakes.Add(1)
	case <-time.After(2 * time.Second):
		t.Fatal("background compile did not invoke Wake once")
	}
	h.frame()
	if !h.panels.agents.viewer.Ready() {
		t.Fatal("viewer not ready on wake frame")
	}
	assertZeroIdleWakeups(t, h, 3)
	if got := int(wakes.Load()) + len(h.wakes); got != 1 {
		t.Fatalf("total wakes = %d, want 1", got)
	}
}

func assertCancelsInFlightCompile(t *testing.T, route shell.Route) {
	t.Helper()
	started := make(chan struct{})
	canceled := make(chan struct{})
	var startOnce atomic.Bool
	var cancelOnce atomic.Bool
	fn := func(ctx context.Context, _ string, _ figure.Theme) (*figure.List, error) {
		if startOnce.CompareAndSwap(false, true) {
			close(started)
		}
		<-ctx.Done()
		if cancelOnce.CompareAndSwap(false, true) {
			close(canceled)
		}
		return nil, ctx.Err()
	}
	h := openAgentsWithResult(t, fn, sampleTopologyResult("a -> b\n"))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("compile did not start")
	}
	comp := h.panels.agents.compiler
	if route.Thread == threadB {
		h.snap.Threads = append(h.snap.Threads, idleThread(threadB, "Other"))
		h.thread = threadB
	}
	h.open(route)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("route change did not cancel in-flight compile")
	}
	comp.wg.Wait()
	if len(h.wakes) != 0 {
		t.Fatalf("canceled compile invoked Wake %d times", len(h.wakes))
	}
	assertZeroIdleWakeups(t, h, 2)
}

func TestAgentsPanelReleaseAndOpenCancelInFlightCompile(t *testing.T) {
	t.Run("release", func(t *testing.T) {
		assertCancelsInFlightCompile(t, shell.Route{Panel: "usage", Thread: threadA})
	})
	t.Run("reopen", func(t *testing.T) {
		assertCancelsInFlightCompile(t, shell.Route{Panel: "agents", Thread: threadB})
	})
}

func TestAgentsPanelCompileErrorShowsFallbackAndStaysIdle(t *testing.T) {
	fn := func(context.Context, string, figure.Theme) (*figure.List, error) {
		return nil, errors.New("bad d2 graph")
	}
	h := openAgentsWithResult(t, fn, sampleTopologyResult("a -> b\n"))
	if !h.waitFrame(2*time.Second, func() bool { return h.panels.agents.compileErr != "" }) {
		t.Fatal("compile error did not surface")
	}
	h.want("Topology diagram fallback active: bad d2 graph")
	if h.panels.agents.viewer.Ready() {
		t.Fatal("viewer ready despite compile error")
	}
	assertZeroIdleWakeups(t, h, 3)
}
