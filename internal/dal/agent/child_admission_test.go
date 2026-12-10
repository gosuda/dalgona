package agent

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestChildDepthGuardOwnsBothEntryPoints(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	parent := h.start()
	child, err := h.host.startSession(t.Context(), ThreadSpec{Parent: parent.ID()}, "nested-child")
	if err != nil {
		t.Fatal(err)
	}
	_, direct := child.spawnChild(t.Context(), "direct", TaskRequest{Prompt: "nested"})
	_, script := child.StartChild(t.Context(), "script", TaskRequest{Prompt: "nested"})
	for _, err := range []error{direct, script} {
		if !errors.Is(err, errNestedSpawn) {
			t.Fatalf("nested spawn = %v, want %v", err, errNestedSpawn)
		}
	}
	if runningChildren(child) != 0 || len(spawnedChildren(h.events(child.ID()))) != 0 {
		t.Fatal("nested spawn reserved a slot or wrote child.spawned")
	}
}

func TestRunWideSubagentStartBudgetExhaustion(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) { h.cfg.Config.MaxSubagentStarts = 2 })
	h.model.route = func([]byte) (response, bool) { return yieldData("done", `"done"`), true }
	parent := h.start()
	seedSpawnCalls(t, h, parent, "budget", 6)
	results := launchBudgetBatch(t, parent)
	if got := len(spawnedChildren(h.events(parent.ID()))); got != 2 {
		t.Fatalf("durable starts = %d, want 2", got)
	}
	assertBudgetResults(t, results)
	assertBudgetReuse(t, h, parent)
}

func assertBudgetResults(t *testing.T, results []error) {
	t.Helper()
	succeeded, exhausted := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			succeeded++
		case strings.Contains(err.Error(), "subagent budget exhausted: 2 of 2 starts used"):
			exhausted++
		default:
			t.Fatalf("admission = %v", err)
		}
	}
	if succeeded != 2 || exhausted != 4 {
		t.Fatalf("successful/exhausted = %d/%d, want 2/4", succeeded, exhausted)
	}
}

func assertBudgetReuse(t *testing.T, h *harness, parent *Thread) {
	t.Helper()
	before := spawnedChildren(h.events(parent.ID()))
	for _, child := range before {
		id, err := parent.journalChild(t.Context(), child.CallID, "unused", ThreadSpec{Runner: "local"})
		if err != nil || id != child.ChildID {
			t.Fatalf("reusing child = %q, %v", id, err)
		}
	}
	if len(spawnedChildren(h.events(parent.ID()))) != len(before) {
		t.Fatal("reopening existing children charged starts")
	}
}

func TestInvalidChildPromptConsumesNoStart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	parent := h.start()
	_, direct := parent.spawnChild(t.Context(), "direct", TaskRequest{})
	_, script := parent.StartChild(t.Context(), "script", TaskRequest{})
	for _, err := range []error{direct, script} {
		if err == nil || err.Error() != "task needs a prompt" {
			t.Fatalf("empty prompt = %v", err)
		}
	}
	if len(spawnedChildren(h.events(parent.ID()))) != 0 || runningChildren(parent) != 0 {
		t.Fatal("invalid creation consumed a start or slot")
	}
}

func requireFirstTurnBudget(t *testing.T, h *harness, parent *Thread) {
	t.Helper()
	firstOut := completedOutputs(h.events(parent.ID()))
	succeeded, exhausted := 0, 0
	for _, id := range []string{"b0", "b1", "b2"} {
		switch {
		case firstOut[id].OK:
			succeeded++
		case strings.Contains(firstOut[id].Output, "subagent budget exhausted: 2 of 2 starts used"):
			exhausted++
		default:
			t.Fatalf("%s = %+v", id, firstOut[id])
		}
	}
	if succeeded != 2 || exhausted != 1 {
		t.Fatalf("first turn succeeded/exhausted = %d/%d, want 2/1", succeeded, exhausted)
	}
	if got := len(spawnedChildren(h.events(parent.ID()))); got != 2 {
		t.Fatalf("durable starts after first turn = %d, want 2", got)
	}
}

func TestNewRootTurnResetsSubagentBudget(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDalgona
		h.cfg.Config.MaxSubagentStarts = 2
	})
	h.model.route = func(raw []byte) (response, bool) {
		if strings.Contains(string(raw), `"name":"yield"`) {
			return yieldData("done", `"done"`), true
		}
		return response{}, false
	}
	h.model.push(
		calls(
			call{id: "b0", name: "task", args: `{"prompt":"child task 0"}`},
			call{id: "b1", name: "task", args: `{"prompt":"child task 1"}`},
			call{id: "b2", name: "task", args: `{"prompt":"child task 2"}`},
		),
		text("first done"),
		calls(call{id: "n0", name: "task", args: `{"prompt":"child task next"}`}),
		text("second done"),
	)
	parent := h.start()
	h.submit(parent, "first turn")
	h.waitIdle(parent)
	requireFirstTurnBudget(t, h, parent)

	h.submit(parent, "second turn")
	h.waitIdle(parent)
	secondOut := completedOutputs(h.events(parent.ID()))
	if !secondOut["n0"].OK {
		t.Fatalf("first start of new root turn failed: %+v", secondOut["n0"])
	}
	if got := len(spawnedChildren(h.events(parent.ID()))); got != 3 {
		t.Fatalf("durable starts after second turn = %d, want 3", got)
	}
}

func launchBudgetBatch(t *testing.T, parent *Thread) []error {
	t.Helper()
	results := make([]error, 6)
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() {
			callID := fmt.Sprintf("budget-%d", i)
			req := TaskRequest{Prompt: "child"}
			if i%2 == 0 {
				_, results[i] = parent.spawnChild(t.Context(), callID, req)
			} else {
				_, results[i] = parent.StartChild(t.Context(), callID, req)
			}
		})
	}
	group.Wait()
	return results
}
