package agent

import (
	"testing"

	model "github.com/gosuda/dalgona/llm"
)

func TestExplicitEffortCacheWarning(t *testing.T) {
	t.Parallel()
	t.Run("unsafe", func(t *testing.T) {
		t.Parallel()
		checkEffortWarning(t, false)
	})
	t.Run("safe", func(t *testing.T) {
		t.Parallel()
		checkEffortWarning(t, true)
	})
}

func checkEffortWarning(t *testing.T, safe bool) {
	t.Helper()
	h := newHarness(t)
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test", CacheSafeEffort: safe, Efforts: []string{"low", "high"}}})
	thread := h.start()
	sub := thread.Subscribe()
	for i, level := range []string{"low", "low", "high", "low"} {
		submitEffort(t, thread, "answer", level)
		h.waitIdle(thread)
		if got := reasoningEffort(h.model.request(i)); !safe && got != level {
			t.Fatalf("turn %d sent %v, want %s", i, got, level)
		}
		warnings := drainWarnings(sub)
		if hasWarningContaining(warnings, "prompt cache") != (!safe && i == 2) {
			t.Fatalf("cache safe %t, turn %d, effort %s: warnings %v", safe, i, level, warnings)
		}
	}
	thread.Unsubscribe(sub)
	if err := thread.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := h.host.Resume(t.Context(), thread.ID())
	if err != nil {
		t.Fatal(err)
	}
	sub = resumed.Subscribe()
	submitEffort(t, resumed, "answer again", "high")
	h.waitIdle(resumed)
	if hasWarningContaining(drainWarnings(sub), "prompt cache") {
		t.Fatal("resume repeated the cache warning")
	}
	resumed.Unsubscribe(sub)
}
