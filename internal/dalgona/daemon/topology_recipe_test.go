package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func TestTopologyTrackerSubscribeFanOutUnsubscribeAndLockFree(t *testing.T) {
	t.Parallel()
	tracker := newTopologyTracker()
	var (
		mu       sync.Mutex
		gotA     []rpc.TopologyUpdatedNotification
		gotB     []rpc.TopologyUpdatedNotification
		gotOther []rpc.TopologyUpdatedNotification
	)
	var unsubB func()
	unsubA := tracker.Subscribe("t1", func(note rpc.TopologyUpdatedNotification) {
		if _, ok := tracker.lookup("t1"); !ok && note.Recipe != "" {
			t.Errorf("lookup failed inside callback for %+v", note)
		}
		mu.Lock()
		gotA = append(gotA, note)
		mu.Unlock()
	})
	unsubB = tracker.Subscribe("t1", func(note rpc.TopologyUpdatedNotification) {
		mu.Lock()
		gotB = append(gotB, note)
		mu.Unlock()
		unsubB()
	})
	unsubOther := tracker.Subscribe("t2", func(note rpc.TopologyUpdatedNotification) {
		mu.Lock()
		gotOther = append(gotOther, note)
		mu.Unlock()
	})
	defer unsubA()
	defer unsubOther()

	publishTopologySequence(tracker, "t1")
	unsubB()

	mu.Lock()
	defer mu.Unlock()
	assertTopologyFanOut(t, gotA, gotB, gotOther)
}

func publishTopologySequence(tracker *topologyTracker, threadID string) {
	tracker.record(threadID, orchestrate.TopologySnapshot{
		Recipe:      "boost",
		ActiveCount: 1,
		Nodes:       []orchestrate.TopologyNode{{ID: "n1", Label: "n1", Role: "explorer", State: "running"}},
	})
	tracker.record(threadID, orchestrate.TopologySnapshot{
		Recipe:    "boost",
		DoneCount: 1,
		Nodes:     []orchestrate.TopologyNode{{ID: "n1", Label: "n1", Role: "explorer", State: "done"}},
	})
	tracker.clear(threadID)
}

func assertTopologyFanOut(t *testing.T, gotA, gotB, gotOther []rpc.TopologyUpdatedNotification) {
	t.Helper()
	if len(gotA) != 3 {
		t.Fatalf("subscriber A received %d notifications, want 3: %+v", len(gotA), gotA)
	}
	if gotA[0].ThreadID != "t1" || gotA[0].ActiveCount != 1 {
		t.Fatalf("subscriber A[0] = %+v, want t1 activeCount=1", gotA[0])
	}
	if gotA[1].DoneCount != 1 || len(gotA[2].Nodes) != 0 {
		t.Fatalf("subscriber A sequence = %+v", gotA)
	}
	if len(gotB) != 1 {
		t.Fatalf("subscriber B received %d notifications after self-unsubscribe, want 1", len(gotB))
	}
	if len(gotOther) != 0 {
		t.Fatalf("subscriber on t2 received %d notifications, want 0", len(gotOther))
	}
}

func TestTopologyTrackerSubscribeConcurrentRace(t *testing.T) {
	t.Parallel()
	tracker := newTopologyTracker()
	var count atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 25 {
				unsub := tracker.Subscribe("race-thread", func(rpc.TopologyUpdatedNotification) {
					count.Add(1)
					_, _ = tracker.lookup("race-thread")
				})
				tracker.record("race-thread", orchestrate.TopologySnapshot{
					Recipe:      "swarm",
					ActiveCount: i % 3,
					Nodes:       []orchestrate.TopologyNode{{ID: "a", Label: "a", State: "running"}},
				})
				unsub()
			}
		})
	}
	wg.Wait()
	if count.Load() == 0 {
		t.Fatal("expected concurrent subscriber callbacks to fire")
	}
}

func newTestRecipeHost(t *testing.T) (*agent.Host, *Native) {
	t.Helper()
	home, userHome := t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product:   config.ProductDalgona,
		Logger:    slog.New(slog.DiscardHandler),
		Batteries: batteries.Load,
	})
	if err != nil {
		t.Fatalf("app.NewHost: %v", err)
	}
	native := NewNative(NativeOptions{
		Home:           home,
		Batteries:      batteries,
		Logger:         slog.New(slog.DiscardHandler),
		LoopbackAuth:   true,
		HomeOverridden: true,
	})
	t.Cleanup(func() {
		_ = native.Close()
		_ = closeHost()
	})
	return host, native
}

func TestRecipeRunHookWorkspaceConfinement(t *testing.T) {
	host, native := newTestRecipeHost(t)
	workspace := t.TempDir()
	outside := t.TempDir()
	outsideStar := filepath.Join(outside, "escape.star")
	recipeBody := `plan = {"recipe": "custom", "nodes": [{"id": "a", "prompt": "hi"}]}`
	if err := os.WriteFile(outsideStar, []byte(recipeBody), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkStar := filepath.Join(workspace, "link.star")
	if err := os.Symlink(outsideStar, symlinkStar); err != nil {
		t.Fatal(err)
	}
	dirStar := filepath.Join(workspace, "dir.star")
	if err := os.Mkdir(dirStar, 0o700); err != nil {
		t.Fatal(err)
	}
	nonStar := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(nonStar, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	hook := native.RecipeRunHook(host)
	rejected := []struct {
		name   string
		target string
	}{
		{name: "empty", target: ""},
		{name: "parent-traversal", target: filepath.Join("..", filepath.Base(outside), "escape.star")},
		{name: "absolute-outside", target: outsideStar},
		{name: "symlink-escape", target: "link.star"},
		{name: "directory-star", target: "dir.star"},
		{name: "non-star", target: "notes.txt"},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			_, err := hook(t.Context(), rpc.RecipeRunParams{Target: tc.target, Cwd: workspace})
			if err == nil {
				t.Fatalf("expected RecipeRunHook to reject %q", tc.target)
			}
		})
	}
}

func TestRecipeRunHookDeterministicIDAndLiveTopology(t *testing.T) {
	host, native := newTestRecipeHost(t)
	workspace := t.TempDir()
	writeTwoNodeRecipeFile(t, filepath.Join(workspace, "two.star"))
	native.recipes.worker = stubRecipeWorker()

	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: workspace})
	if err != nil {
		t.Fatalf("host.Start: %v", err)
	}
	t.Cleanup(func() { _ = thread.Close() })

	opts := registeredServeOptions(t, native, host)
	doneCh := make(chan rpc.TopologyUpdatedNotification, 16)
	unsub := opts.TopologySubscribe(thread.ID(), func(note rpc.TopologyUpdatedNotification) {
		doneCh <- note
	})
	defer unsub()

	params := rpc.RecipeRunParams{
		ThreadID:    thread.ID(),
		Target:      "two.star",
		Prompt:      "audit cache",
		OperationID: "op-deterministic-1",
	}
	wantRunID := assertDeterministicRunID(t, thread.ID(), params)
	res, err := opts.RecipeRunHook(t.Context(), params)
	if err != nil {
		t.Fatalf("RecipeRunHook: %v", err)
	}
	if res.RunID != wantRunID || res.ThreadID != thread.ID() || res.Status != rpc.RecipeRunStatusStarted {
		t.Fatalf("RecipeRunResult = %+v, want runID=%q threadID=%q status=%q", res, wantRunID, thread.ID(), rpc.RecipeRunStatusStarted)
	}
	waitForRecipeTopologyDone(t, doneCh)
}

func writeTwoNodeRecipeFile(t *testing.T, path string) {
	t.Helper()
	recipeSrc := `
def build(spec):
    return {
        "recipe": "two",
        "nodes": [
            {"id": "plan", "role": "explorer", "prompt": spec.get("goal", "go")},
            {"id": "verify", "role": "reviewer", "prompt": "check", "needs": ["plan"]},
        ],
    }
`
	if err := os.WriteFile(path, []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func stubRecipeWorker() func(*agent.Thread, string) orchestrate.WorkerFunc {
	return func(_ *agent.Thread, _ string) orchestrate.WorkerFunc {
		return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			return orchestrate.WorkerOutput{Text: "ok:" + in.Node.ID, Model: "test-model"}, nil
		}
	}
}

func registeredServeOptions(t *testing.T, native *Native, host *agent.Host) rpcserver.ServeOptions {
	t.Helper()
	var opts rpcserver.ServeOptions
	native.Register(host, &opts)
	if opts.TopologySubscribe == nil {
		t.Fatal("native.Register did not wire TopologySubscribe")
	}
	if opts.RecipeRunHook == nil {
		t.Fatal("native.Register did not wire RecipeRunHook")
	}
	return opts
}

func assertDeterministicRunID(t *testing.T, threadID string, params rpc.RecipeRunParams) string {
	t.Helper()
	id1 := deterministicRecipeRunID(threadID, params)
	id2 := deterministicRecipeRunID(threadID, params)
	if id1 != id2 || !strings.HasPrefix(id1, "recipe-") {
		t.Fatalf("deterministic run IDs mismatch: %q vs %q", id1, id2)
	}
	return id1
}

func waitForRecipeTopologyDone(t *testing.T, ch <-chan rpc.TopologyUpdatedNotification) {
	t.Helper()
	var seen []rpc.TopologyUpdatedNotification
	deadline := time.After(5 * time.Second)
	for {
		select {
		case note := <-ch:
			seen = append(seen, note)
			if note.DoneCount == 2 && note.ActiveCount == 0 {
				assertSawActiveWave(t, seen)
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for recipe completion; seen=%+v", seen)
		}
	}
}

func assertSawActiveWave(t *testing.T, seen []rpc.TopologyUpdatedNotification) {
	t.Helper()
	if !slices.ContainsFunc(seen, func(n rpc.TopologyUpdatedNotification) bool { return n.ActiveCount > 0 }) {
		t.Fatalf("never observed active wave snapshot: %+v", seen)
	}
}
