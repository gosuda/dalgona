package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestAutoCompactionResumesOnlyAfterMarker(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.CompactionKeepTokens = 1
		h.cfg.Config.CompactionThreshold = 1e-9
		h.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 100_000_000}}
	})
	thread := h.start()
	run := func(prompt string, want int) {
		t.Helper()
		h.submit(thread, prompt)
		h.waitIdle(thread)
		if turn := lastTurn(h.events(thread.ID())); turn.Status != statusCompleted {
			t.Fatalf("%s: turn = %+v", prompt, turn)
		}
		if got := summarizerRequests(h); got != want {
			t.Fatalf("%s: summarizer requests = %d, want %d", prompt, got, want)
		}
	}
	large := distinctProse("summary-", 40000)
	h.model.push(text(large), text("first answer"), text("second answer"))
	run("one", 1)
	run("two", 1)
	if markers := compactionMarkers(h.events(thread.ID())); markers != 0 {
		t.Fatalf("compaction markers = %d, want 0", markers)
	}
	if err := thread.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.model.push(text(large), text("third answer"))
	run("three", 2)
}
