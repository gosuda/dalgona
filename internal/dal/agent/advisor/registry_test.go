package advisor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func startThread(t *testing.T, h *harness, spec agent.ThreadSpec) *agent.Thread {
	t.Helper()
	thread, err := h.host.Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	return thread
}

func attachConcurrently(t *testing.T, h *harness, registry *Registry, threads []*agent.Thread, callers int) []*Runtime {
	t.Helper()
	got := make([]*Runtime, callers*len(threads))
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			runtime, err := registry.Attach(t.Context(), h.host, threads[i%len(threads)])
			if err != nil {
				t.Error(err)
			}
			got[i] = runtime
		})
	}
	wg.Wait()
	return got
}

func assertOneRuntimePerThread(t *testing.T, registry *Registry, threads []*agent.Thread, got []*Runtime) {
	t.Helper()
	for i, runtime := range got {
		want := registry.Get(threads[i%len(threads)].ID())
		if runtime == nil || runtime != want {
			t.Fatalf("caller %d got runtime %p, registry holds %p", i, runtime, want)
		}
	}
	if got[0] == got[1] {
		t.Fatal("two threads share one runtime")
	}
}

func assertStopped(t *testing.T, runtime *Runtime, what string) {
	t.Helper()
	select {
	case <-runtime.done:
	default:
		t.Fatalf("%s left a runtime running", what)
	}
}

func assertClosedRegistry(t *testing.T, h *harness, registry *Registry, thread *agent.Thread) {
	t.Helper()
	if runtime := registry.Get(thread.ID()); runtime != nil {
		t.Fatalf("closed registry still returns %p", runtime)
	}
	if _, err := registry.Attach(t.Context(), h.host, thread); !errors.Is(err, ErrRegistryClosed) {
		t.Fatalf("attach after close: %v", err)
	}
	if err := registry.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestRegistryAttachesOncePerThreadAndClosesEveryRuntime(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	registry := NewRegistry()
	threads := []*agent.Thread{startThread(t, h, agent.ThreadSpec{}), startThread(t, h, agent.ThreadSpec{})}
	got := attachConcurrently(t, h, registry, threads, 8)
	assertOneRuntimePerThread(t, registry, threads, got)
	if err := registry.Close(); err != nil {
		t.Fatal(err)
	}
	for _, runtime := range got[:len(threads)] {
		assertStopped(t, runtime, "registry close")
	}
	assertClosedRegistry(t, h, registry, threads[0])
}

func reviewOnce(t *testing.T, h *harness, primary *agent.Thread, reviews int) {
	t.Helper()
	h.submit(primary, "work")
	h.model.waitRequests(roleAdvisor, reviews)
	h.waitFor("the advisor review to end", func() bool {
		return len(turnEnds(journalEvents(t, h.store, childOf(t, h.host, primary.ID())))) == reviews
	})
	h.waitIdle(primary)
}

func reopen(t *testing.T, h *harness, registry *Registry, child *agent.Thread) *agent.Thread {
	t.Helper()
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}
	if runtime := registry.Get(child.ID()); runtime != nil {
		t.Fatalf("registry returns runtime %p of a closed thread", runtime)
	}
	reopened, err := h.host.Resume(t.Context(), child.ID())
	if err != nil {
		t.Fatal(err)
	}
	return reopened
}

func TestRegistryReattachesAReopenedChildWithItsOptIn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	registry := NewRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	parent := startThread(t, h, agent.ThreadSpec{})
	child := startThread(t, h, agent.ThreadSpec{Parent: parent.ID()})
	seedTaskCall(t, parent, "child-call")
	if err := parent.Append(t.Context(), event.ChildSpawned{
		CallID: "child-call", ChildID: child.ID(), Runner: "local", Tools: []string{"read", "search", "yield"},
	}); err != nil {
		t.Fatal(err)
	}
	first, err := registry.AttachChild(t.Context(), h.host, child)
	if err != nil {
		t.Fatal(err)
	}
	assertState(t, first, StateIdle)
	reviewOnce(t, h, child, 1)
	reopened := reopen(t, h, registry, child)
	second, err := registry.Attach(t.Context(), h.host, reopened)
	if err != nil {
		t.Fatal(err)
	}
	if second == first || second.primary != reopened || registry.Get(child.ID()) != second {
		t.Fatalf("reattach kept runtime %p on primary %p, want a new runtime on %p", second, second.primary, reopened)
	}
	assertStopped(t, first, "reattach")
	assertEnabled(t, second)
	reviewOnce(t, h, reopened, 2)
}

func assertState(t *testing.T, runtime *Runtime, want State) {
	t.Helper()
	states, err := runtime.Status()
	if err != nil || len(states) != 1 || states[0].State != want {
		t.Fatalf("advisor states = %+v, err %v, want one %s", states, err, want)
	}
}

func assertEnabled(t *testing.T, runtime *Runtime) {
	t.Helper()
	states, err := runtime.Status()
	if err != nil || len(states) != 1 || states[0].State == StateDisabled {
		t.Fatalf("advisor states = %+v, err %v, want one enabled advisor", states, err)
	}
}

func TestAttach_failureClosesTheAdvisorThreadsItOpened(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(cfg *config.Config) {
		spec := config.AdvisorSpec{Review: config.AdvisorReviewAgentEnd, Interval: 1, Sync: config.AdvisorSyncOff, Enabled: true}
		cfg.Advisors = map[string]config.AdvisorSpec{"alpha": spec, "beta": spec}
	})
	thread, rt := h.start()
	h.submit(thread, "work")
	h.model.waitRequests(roleAdvisor, 2)
	ids := reviewedChildren(h, thread, "alpha", "beta")
	h.waitIdle(thread)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	copyRegularFiles(t, h.home, home)
	_, host := h.open(home)
	primary, err := host.Resume(t.Context(), thread.ID())
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(home, "sessions", ids["beta"], "journal.jsonl")
	if err = os.Rename(journalPath, journalPath+".moved"); err != nil {
		t.Fatal(err)
	}
	failed, err := Attach(t.Context(), host, primary, h.cfg)
	if err == nil {
		_ = failed.Close()
		t.Fatal("attach resumed an advisor thread whose journal is missing")
	}
	if !strings.Contains(err.Error(), "advisor: resume beta") {
		t.Fatalf("attach error = %v, want the beta resume failure", err)
	}
	if _, err := host.Resume(t.Context(), ids["alpha"]); !errors.Is(err, agent.ErrNeedsOverrides) {
		t.Fatalf("resume alpha after the failed attach = %v, want %v: the failed attach left alpha open", err, agent.ErrNeedsOverrides)
	}
	if err := os.Rename(journalPath+".moved", journalPath); err != nil {
		t.Fatal(err)
	}
	h.attach(host, primary)
}

func reviewedChildren(h *harness, primary *agent.Thread, names ...string) map[string]string {
	h.t.Helper()
	ids := make(map[string]string, len(names))
	h.waitFor("every advisor review to end", func() bool {
		for _, name := range names {
			id, ok := h.host.AdvisorChild(primary.ID(), name)
			if !ok || len(turnEnds(journalEvents(h.t, h.store, id))) != 1 {
				return false
			}
			ids[name] = id
		}
		return true
	})
	return ids
}
