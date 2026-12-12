package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type spawnResult struct {
	id  string
	err error
}

func seedSpawnCalls(t *testing.T, h *harness, parent *Thread, prefix string, n int) {
	t.Helper()
	starts := make([]event.Event, 0, n)
	for i := range n {
		starts = append(starts, event.ToolStarted{
			CallID: fmt.Sprintf("%s-%d", prefix, i),
			TurnID: "turn-seed",
			Tool:   "task",
			Args:   jsontext.Value(`{}`),
			Class:  "agent",
		})
	}
	if err := parent.Append(h.t.Context(), append([]event.Event{event.TurnStarted{TurnID: "turn-seed"}}, starts...)...); err != nil {
		t.Fatal(err)
	}
}

func awaitArrivals(t *testing.T, h *harness, n int) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for range n {
		select {
		case <-h.model.arrived:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(10 * time.Second)
		case <-timer.C:
			t.Fatalf("model arrivals timed out waiting for %d", n)
		}
	}
}

func collectSpawn(t *testing.T, out <-chan spawnResult) spawnResult {
	t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("spawn did not return")
		return spawnResult{}
	}
}

func collectIDs(t *testing.T, out <-chan spawnResult, n int, ids map[string]bool) {
	t.Helper()
	for range n {
		r := collectSpawn(t, out)
		if r.err != nil {
			t.Fatalf("StartChild: %v", r.err)
		}
		ids[r.id] = true
	}
}

func (g *slotGroup) active() int {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	return len(g.refs)
}

func (g *slotGroup) waiting() int {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	return len(g.waiters)
}

func (g *slotGroup) hasWaiters() bool { return g.waiting() > 0 }

func runningChildren(parent *Thread) int { return parent.slots().active() }

func TestStartChildBoundsRunningChildren(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rel := make([]chan struct{}, 16)
	gates := make([]chan struct{}, 16)
	for i := range gates {
		rel[i] = make(chan struct{})
		gates[i] = make(chan struct{})
	}
	t.Cleanup(func() {
		closeOpenRels(rel)
	})
	var live atomic.Int64
	var peak atomic.Int64
	var next atomic.Int64
	h.model.route = func([]byte) (response, bool) {
		n := next.Add(1) - 1
		cur := live.Add(1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		var gate chan struct{}
		if n < int64(len(gates)) {
			gate = gates[n]
			release := rel[n]
			go func() {
				<-release
				live.Add(-1)
				close(gate)
			}()
		}
		return response{body: sseText("child done"), gate: gate}, true
	}
	parent := h.start()
	seedSpawnCalls(t, h, parent, "bound", 16)
	done := make(chan spawnResult, 16)
	started := make(chan struct{}, 16)
	for i := range 16 {
		go func() {
			started <- struct{}{}
			id, err := parent.StartChild(t.Context(), fmt.Sprintf("bound-%d", i), TaskRequest{Prompt: "child"})
			done <- spawnResult{id: id, err: err}
		}()
	}
	for range 16 {
		<-started
	}
	awaitArrivals(t, h, 4)
	checkBoundSaturated(t, parent, done, &peak)
	ids := make(map[string]bool, 16)
	collectIDs(t, done, 4, ids)
	for k := range 12 {
		close(rel[k])
		awaitArrivals(t, h, 1)
		checkBoundPeak(t, &peak)
	}
	closeOpenRels(rel)
	collectIDs(t, done, 12, ids)
	checkBoundComplete(t, ids, &peak)
	checkSlotHeldAfterReturn(t, h)
}

func checkSlotHeldAfterReturn(t *testing.T, h *harness) {
	t.Helper()
	h.model.route = nil
	h.model.push(response{body: text("child done").body, gate: holdGate(t)})
	probeParent := h.start()
	seedSpawnCalls(t, h, probeParent, "probe", 1)
	_ = fillChildren(t, probeParent, "probe", 1)
	if got := runningChildren(probeParent); got != 1 {
		t.Fatalf("running children = %d, want 1", got)
	}
}

func checkBoundSaturated(t *testing.T, parent *Thread, done <-chan spawnResult, peak *atomic.Int64) {
	t.Helper()
	if got := peak.Load(); got != 4 {
		t.Fatalf("concurrent children = %d, want 4", got)
	}
	if got := runningChildren(parent); got != 4 {
		t.Fatalf("running children = %d, want 4", got)
	}
	if got := len(done); got != 4 {
		t.Fatalf("returned spawns = %d, want 4", got)
	}
}

func checkBoundPeak(t *testing.T, peak *atomic.Int64) {
	t.Helper()
	if got := peak.Load(); got != 4 {
		t.Fatalf("concurrent children = %d, want 4", got)
	}
}

func checkBoundComplete(t *testing.T, ids map[string]bool, peak *atomic.Int64) {
	t.Helper()
	if got := peak.Load(); got != 4 {
		t.Fatalf("concurrent children = %d, want 4", got)
	}
	if len(ids) != 16 {
		t.Fatalf("children = %d, want 16", len(ids))
	}
}

func closeOpenRels(rel []chan struct{}) {
	for _, r := range rel {
		select {
		case <-r:
		default:
			close(r)
		}
	}
}

func holdGate(t *testing.T) chan struct{} {
	t.Helper()
	gate := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	return gate
}

func fillChildren(t *testing.T, parent *Thread, prefix string, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := range n {
		id, err := parent.StartChild(t.Context(), fmt.Sprintf("%s-%d", prefix, i), TaskRequest{Prompt: "child"})
		if err != nil {
			t.Fatalf("StartChild %s-%d: %v", prefix, i, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func closeChild(t *testing.T, h *harness, id string) {
	t.Helper()
	child, err := h.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatalf("resume child: %v", err)
	}
	if err := child.Close(); err != nil {
		t.Fatalf("close child: %v", err)
	}
}

func startSignaledChild(t *testing.T, parent *Thread, callID string, out chan<- spawnResult, entered chan<- struct{}) {
	t.Helper()
	go func() {
		close(entered)
		id, err := parent.StartChild(t.Context(), callID, TaskRequest{Prompt: "child"})
		out <- spawnResult{id: id, err: err}
	}()
}

func TestStartChildCloseFreesSlot(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gate := holdGate(t)
	for range 5 {
		h.model.push(response{body: text("child done").body, gate: gate})
	}
	parent := h.start()
	seedSpawnCalls(t, h, parent, "close", 5)
	ids := fillChildren(t, parent, "close", 4)
	awaitArrivals(t, h, 4)
	if got := runningChildren(parent); got != 4 {
		t.Fatalf("running children = %d, want 4", got)
	}
	fifth := make(chan spawnResult, 1)
	entered := make(chan struct{})
	startSignaledChild(t, parent, "close-4", fifth, entered)
	<-entered
	if got := len(fifth); got != 0 {
		t.Fatalf("fifth spawn returned before the close, want it blocked")
	}
	closeChild(t, h, ids[0])
	r := collectSpawn(t, fifth)
	if r.err != nil || r.id == "" {
		t.Fatalf("fifth spawn = %q, %v, want a child id", r.id, r.err)
	}
}

func waitForSlotWaiters(t *testing.T, g *slotGroup, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if g.waiting() == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("slotGroup.waiting() = %d, want %d", g.waiting(), want)
}

func TestChildSlotStrictFIFOOrdering(t *testing.T) {
	t.Parallel()
	g := newSlotGroup()
	for i := range maxChildren {
		if err := g.take(t.Context(), fmt.Sprintf("init-%d", i)); err != nil {
			t.Fatalf("take init-%d: %v", i, err)
		}
	}
	const totalWaiters = 16
	granted := make(chan int, totalWaiters)
	release := make([]chan struct{}, totalWaiters)
	var wg sync.WaitGroup
	for i := range totalWaiters {
		release[i] = make(chan struct{})
		name := fmt.Sprintf("wait-%d", i)
		wg.Add(1)
		go func(idx int, child string, done <-chan struct{}) {
			defer wg.Done()
			if err := g.take(t.Context(), child); err != nil {
				t.Errorf("take %s: %v", child, err)
				return
			}
			granted <- idx
			<-done
			g.give(child)
		}(i, name, release[i])
		waitForSlotWaiters(t, g, i+1)
	}
	got := drainFIFOWaiters(t, g, granted, release, totalWaiters)
	wg.Wait()
	want := make([]int, totalWaiters)
	for i := range totalWaiters {
		want[i] = i
	}
	if !slices.Equal(got, want) {
		t.Fatalf("FIFO grant order = %v, want %v", got, want)
	}
	if g.active() != 0 || g.waiting() != 0 {
		t.Fatalf("final state active=%d waiting=%d, want 0/0", g.active(), g.waiting())
	}
}

func drainFIFOWaiters(t *testing.T, g *slotGroup, granted <-chan int, release []chan struct{}, total int) []int {
	t.Helper()
	got := make([]int, 0, total)
	for i := range maxChildren {
		g.give(fmt.Sprintf("init-%d", i))
		idx := recvInt(t, granted)
		got = append(got, idx)
		if g.active() > maxChildren {
			t.Fatalf("active slots = %d, exceeds %d", g.active(), maxChildren)
		}
	}
	for i := range total {
		close(release[got[i]])
		if len(got) < total {
			idx := recvInt(t, granted)
			got = append(got, idx)
			if g.active() > maxChildren {
				t.Fatalf("active slots = %d, exceeds %d", g.active(), maxChildren)
			}
		}
	}
	return got
}

func recvInt(t *testing.T, ch <-chan int) int {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for slot grant")
		return -1
	}
}

func TestChildSlotCancelVsGrantHandoffZeroLeak(t *testing.T) {
	t.Parallel()
	g := newSlotGroup()
	cancelErr := errors.New("cancel probe")
	for round := range 200 {
		runCancelVsGrantRound(t, g, round, cancelErr)
	}
	for i := range maxChildren {
		if err := g.take(t.Context(), fmt.Sprintf("verify-%d", i)); err != nil {
			t.Fatalf("post-race take verify-%d: %v", i, err)
		}
	}
	if got := g.active(); got != maxChildren {
		t.Fatalf("post-race active = %d, want %d", got, maxChildren)
	}
	for i := range maxChildren {
		g.give(fmt.Sprintf("verify-%d", i))
	}
	if g.active() != 0 || g.waiting() != 0 {
		t.Fatalf("final active=%d waiting=%d, want 0/0", g.active(), g.waiting())
	}
}

func runCancelVsGrantRound(t *testing.T, g *slotGroup, round int, cancelErr error) {
	t.Helper()
	takeRoundHolders(t, g, round)
	ctxA, cancelA := context.WithCancelCause(t.Context())
	defer cancelA(nil)
	errA := make(chan error, 1)
	errB := make(chan error, 1)
	childA := fmt.Sprintf("cancel-%d", round)
	childB := fmt.Sprintf("next-%d", round)
	go func() { errA <- g.take(ctxA, childA) }()
	waitForSlotWaiters(t, g, 1)
	go func() { errB <- g.take(t.Context(), childB) }()
	waitForSlotWaiters(t, g, 2)
	fireCancelAndGive(cancelA, cancelErr, g, fmt.Sprintf("hold-%d-0", round))
	checkCancelWaiterResult(t, g, childA, errA, cancelErr)
	if resB := recvErr(t, errB, "waiter B"); resB != nil {
		t.Fatalf("round %d waiter B err = %v, want nil", round, resB)
	}
	g.give(childB)
	for i := 1; i < maxChildren; i++ {
		g.give(fmt.Sprintf("hold-%d-%d", round, i))
	}
	if g.active() != 0 || g.waiting() != 0 {
		t.Fatalf("round %d leaked slot: active=%d waiting=%d", round, g.active(), g.waiting())
	}
}

func takeRoundHolders(t *testing.T, g *slotGroup, round int) {
	t.Helper()
	for i := range maxChildren {
		if err := g.take(t.Context(), fmt.Sprintf("hold-%d-%d", round, i)); err != nil {
			t.Fatalf("round %d take hold-%d: %v", round, i, err)
		}
	}
}

func fireCancelAndGive(cancelA context.CancelCauseFunc, cancelErr error, g *slotGroup, holder string) {
	start := make(chan struct{})
	go func() {
		<-start
		cancelA(cancelErr)
	}()
	go func() {
		<-start
		g.give(holder)
	}()
	close(start)
}

func checkCancelWaiterResult(t *testing.T, g *slotGroup, child string, errCh <-chan error, cancelErr error) {
	t.Helper()
	res := recvErr(t, errCh, "waiter A")
	if res == nil {
		g.give(child)
		return
	}
	if !errors.Is(res, cancelErr) {
		t.Fatalf("%s waiter A err = %v, want %v", child, res, cancelErr)
	}
}

func recvErr(t *testing.T, ch <-chan error, label string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		return nil
	}
}

func TestChildSlotCancelHeadDispatchesEligibleWaiter(t *testing.T) {
	t.Parallel()
	g := newSlotGroup()
	takeRoundHolders(t, g, 0)
	errW1 := make(chan error, 1)
	errW2 := make(chan error, 1)
	errW3 := make(chan error, 1)
	go func() { errW1 <- g.take(t.Context(), "child-e") }()
	waitForSlotWaiters(t, g, 1)
	ctxF, cancelF := context.WithCancelCause(t.Context())
	defer cancelF(nil)
	go func() { errW2 <- g.take(ctxF, "child-f") }()
	waitForSlotWaiters(t, g, 2)
	go func() { errW3 <- g.take(t.Context(), "child-e") }()
	waitForSlotWaiters(t, g, 3)
	g.give("hold-0-0")
	if err := recvErr(t, errW1, "waiter 1"); err != nil {
		t.Fatalf("waiter 1 err = %v, want nil", err)
	}
	cancelErr := errors.New("cancel head waiter")
	cancelF(cancelErr)
	if err := recvErr(t, errW2, "waiter 2"); !errors.Is(err, cancelErr) {
		t.Fatalf("waiter 2 err = %v, want %v", err, cancelErr)
	}
	if err := recvErr(t, errW3, "waiter 3"); err != nil {
		t.Fatalf("waiter 3 err = %v, want nil", err)
	}
	g.give("child-e")
	g.give("child-e")
	for i := 1; i < maxChildren; i++ {
		g.give(fmt.Sprintf("hold-0-%d", i))
	}
	if g.active() != 0 || g.waiting() != 0 {
		t.Fatalf("final active=%d waiting=%d, want 0/0", g.active(), g.waiting())
	}
}
