//go:build gui

package panel

import (
	"context"
	"errors"
	"image"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/semantic"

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
			{ID: "plan", Label: "Planner", Role: "plan", State: "done", Model: "claude-sonnet-4", DurationMs: 12_000, Summary: "Spec ready"},
			{ID: "build", Label: "Builder", Role: "code", State: "working", Model: "gpt-5.4", Needs: []string{"plan"}, Writes: []string{"a.go"}, DurationMs: 95_000, Summary: "Editing"},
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

func openAgentsGraphWithResult(t *testing.T, fn compileTopologyFn, res rpc.TopologyReadResult) *harness {
	t.Helper()
	h := openAgentsWithResult(t, fn, res)
	h.click("Graph")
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

func TestAgentsPanelDefaultCardsTabIsWaveGroupedAndZeroFPS(t *testing.T) {
	var compileCalls atomic.Int32
	fn := func(context.Context, string, figure.Theme) (*figure.List, error) {
		compileCalls.Add(1)
		return &figure.List{Width: 120, Height: 80}, nil
	}
	res := rpc.TopologyReadResult{
		Recipe:      "swarm",
		ActiveCount: 2,
		DoneCount:   2,
		FailedCount: 1,
		D2Source:    "a -> b\n",
		Nodes: []rpc.TopologyNode{
			{ID: "n1", Label: "Scout", Role: "research", Model: "claude-haiku-4", State: "completed", DurationMs: 450, Summary: "Mapped tree"},
			{ID: "n2", Label: "Planner", Role: "plan", Model: "claude-sonnet-4", State: "working", Needs: []string{"n1"}, DurationMs: 12_000, Summary: "Drafting"},
			{ID: "n3", Label: "Tester", Role: "verify", Model: "gpt-5.4", State: "error", Needs: []string{"n2"}, Writes: []string{"a_test.go"}, DurationMs: 95_000, Summary: "Race detected"},
			{ID: "n4", Label: "Waiter", State: "pending", Needs: []string{"n2"}, DurationMs: 3_720_000},
			{ID: "n5", Label: "StoppedNode", State: "cancelled"},
			{ID: "n6", Label: "OfflineNode", State: "offline"},
			{ID: "n7", Label: "DeclinedNode", State: "declined"},
			{ID: "n8", Label: "ReadyNode", State: "idle"},
		},
	}
	h := openAgentsWithResult(t, fn, res)
	if compileCalls.Load() != 0 {
		t.Fatalf("default Cards tab compiled D2 %d times, want 0", compileCalls.Load())
	}
	h.want(
		"Wave 1 (5)",
		"Wave 2 (1)",
		"Wave 3 (2)",
		"Done · 450 ms",
		"Working · 12s",
		"Failed · 1m 35s",
		"Waiting · 1h 02m",
		"Stopped",
		"Offline",
		"Declined",
		"Ready",
		"needs n2 · writes a_test.go",
	)
	assertZeroIdleWakeups(t, h, 3)
}

func TestAgentsPanelCardsNeverClaimReadinessForMissingOrUnsupportedStates(t *testing.T) {
	h := openAgentsWithResult(t, nil, rpc.TopologyReadResult{
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", DurationMs: 450},
			{ID: "build", Label: "Builder", State: "unrecognized", DurationMs: 12_000},
		},
	})
	h.want("Unknown · 450 ms", "Unknown · 12s")
	h.reject("Ready · 450 ms", "Ready · 12s")
}

func TestAgentsPanelNarrowGraphTabUsesUnicodeWaveLaneFallback(t *testing.T) {
	var compileCalls atomic.Int32
	fn := func(context.Context, string, figure.Theme) (*figure.List, error) {
		compileCalls.Add(1)
		return &figure.List{Width: 120, Height: 80}, nil
	}
	h := newHarness(t)
	h.size = image.Pt(400, 1600)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.panels.agents.compile = fn
	h.open(shell.Route{Panel: "agents", Thread: threadA})
	h.answer(h.call(rpc.MethodTopologyRead), sampleTopologyResult("plan -> build\n"))
	h.click("Graph")

	if compileCalls.Load() != 0 {
		t.Fatalf("narrow <480dp viewport compiled D2 %d times, want 0", compileCalls.Load())
	}
	h.want("Graph view requires at least 480dp width; showing wave lanes.", "W1 └─ [Done] Planner", "W2 └─ [Working] Builder")
	assertZeroIdleWakeups(t, h, 3)
}

func TestAgentsPanelGraphUsesFourDesignPalettes(t *testing.T) {
	gotCh := make(chan figure.Theme, 4)
	fn := func(_ context.Context, _ string, pal figure.Theme) (*figure.List, error) {
		gotCh <- pal
		return &figure.List{Width: 120, Height: 80}, nil
	}
	themes := []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay}
	palettes := make([]figure.Theme, 0, len(themes))
	for _, name := range themes {
		h := openAgentsWithResult(t, fn, sampleTopologyResult("plan -> build\n"))
		h.panels.agents.tab = agentsTabGraph
		h.panels.agents.startCompile(h.testSceneFor(name), "k-"+nameString(name), "plan -> build\n")
		select {
		case pal := <-gotCh:
			if pal != figurePalette(name.Palette()) {
				t.Fatalf("palette mismatch for %v: got %+v", name, pal)
			}
			palettes = append(palettes, pal)
		case <-time.After(2 * time.Second):
			t.Fatalf("compile did not run for %v", name)
		}
		h.panels.agents.compiler.wg.Wait()
	}
	for i := range palettes {
		for j := i + 1; j < len(palettes); j++ {
			if palettes[i] == palettes[j] {
				t.Fatalf("palettes %d and %d are not distinct", i, j)
			}
		}
	}
}

func nameString(n theme.Name) string {
	return string(rune('0' + n))
}

func (h *harness) testSceneFor(name theme.Name) *scene {
	env := h.env()
	env.Theme = name
	return &scene{env: env, frame: &h.panels.frame, out: &h.panels.out}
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

	h := openAgentsGraphWithResult(t, fn, sampleTopologyResult("direction: right\nplan -> build: needs\n"))

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background compile did not start")
	}
	h.want(topologyRenderingMsg)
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

	h := openAgentsGraphWithResult(t, fn, sampleTopologyResult("a -> b\n"))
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
	h := openAgentsGraphWithResult(t, fn, sampleTopologyResult("a -> b\n"))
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
	h := openAgentsGraphWithResult(t, fn, sampleTopologyResult("a -> b\n"))
	if !h.waitFrame(2*time.Second, func() bool { return h.panels.agents.compileErr != "" }) {
		t.Fatal("compile error did not surface")
	}
	h.want("Topology diagram fallback active: bad d2 graph", "W1 └─ [Done] Planner", "W2 └─ [Working] Builder")
	if h.panels.agents.viewer.Ready() {
		t.Fatal("viewer ready despite compile error")
	}
	assertZeroIdleWakeups(t, h, 3)
}

func TestAgentsPanelWaveGroupingExcludesRootAndMailEdges(t *testing.T) {
	res := rpc.TopologyReadResult{
		Recipe:      "swarm",
		ActiveCount: 3,
		Nodes: []rpc.TopologyNode{
			{ID: "root-node", Label: "Root Coordinator", Role: "root", State: "working"},
			{ID: "worker-a", Label: "Worker A", Role: "worker", State: "working"},
			{ID: "worker-b", Label: "Worker B", Role: "worker", State: "waiting"},
			{ID: "worker-c", Label: "Worker C", Role: "verify", State: "waiting"},
		},
		Edges: []rpc.TopologyEdge{
			{From: "root-node", To: "worker-a", Kind: "spawn"},
			{From: "worker-a", To: "worker-b", Kind: "mail"},
			{From: "worker-a", To: "worker-c", Kind: "needs"},
		},
	}
	h := openAgentsWithResult(t, nil, res)
	h.want("Wave 1 (2)", "Wave 2 (1)", "Worker A", "Worker B", "Worker C")
	h.reject("Root Coordinator", "root-node")

	h.click("Graph")
	if h.size.X >= 480 {
		h.size = image.Pt(400, 1600)
		h.settle()
	}
	h.want("W1 ├─ [Working] Worker A", "W1 └─ [Waiting] Worker B", "W2 └─ [Waiting] Worker C")
	h.reject("Root Coordinator")
}

func TestAgentsPanelOpenButtonRequiresRealThreadInView(t *testing.T) {
	realKey := state.ThreadKey{Endpoint: local, Thread: "worker-real"}
	res := rpc.TopologyReadResult{
		ActiveCount: 2,
		Nodes: []rpc.TopologyNode{
			{ID: "thread-missing", Label: "Missing Prefix Node", Role: "worker", State: "working"},
			{ID: "worker-real", Label: "Live Worker", Role: "worker", State: "working"},
		},
	}
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{
		idleThread(threadA, "Main"),
		idleThread(realKey, "Live Worker"),
	}
	h.thread = threadA
	h.open(shell.Route{Panel: "agents", Thread: threadA})
	h.answer(h.call(rpc.MethodTopologyRead), res)

	if n := countOpenButtons(h); n != 1 {
		t.Fatalf("Open button count = %d, want 1 (only live thread in view)", n)
	}
	h.click("Open")
	if len(h.navigated) != 1 || h.navigated[0] != realKey {
		t.Fatalf("navigated = %+v, want [%+v]", h.navigated, realKey)
	}
}

func countOpenButtons(h *harness) int {
	n := 0
	for _, node := range h.nodes {
		if node.Desc.Class == semantic.Button && node.Desc.Label == "Open" {
			n++
		}
	}
	return n
}
