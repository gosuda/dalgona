package agent

import (
	"context"
	json "encoding/json/v2"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestSubmitAutoNeverSplitsUTF8AtJudgeByteLimit(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"low", "low", "low"}}
	h := newHarness(t, judge.configure, withPresetModel)
	thread := h.start()
	prefix := strings.Repeat("x", 1998)
	for _, suffix := range []string{"a", "é", "한"} {
		submitEffort(t, thread, prefix+suffix, "auto")
		h.waitIdle(thread)
	}
	for i, want := range []string{prefix + "a", prefix + "é", prefix} {
		if i >= len(judge.states) {
			t.Fatalf("missing judge state for %d-byte task", 1999+i)
		}
		var state map[string]string
		if err := json.Unmarshal([]byte(judge.states[i]), &state); err != nil {
			t.Fatal(err)
		}
		if got := state["task"]; got != want {
			t.Errorf("%d-byte task: judge received %d bytes, want %d intact bytes", 1999+i, len(got), len(want))
		}
	}
}

func TestClearContextInvalidJudgeCannotReuseDiscardedPick(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"high", "max"}}
	h := newHarness(t, judge.configure, withPresetModel)
	thread := h.start()
	submitEffort(t, thread, "complex task", "auto")
	h.waitIdle(thread)
	if got := reasoningEffort(h.model.request(0)); got != "high" {
		t.Fatalf("prior pick = %v, want high", got)
	}
	if err := thread.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	submitEffort(t, thread, "new task", "auto")
	h.waitIdle(thread)
	if len(judge.states) != 2 || !strings.Contains(judge.states[1], "new task") {
		t.Fatalf("new task did not reach judge: %v", judge.states)
	}
	if got := reasoningEffort(h.model.request(1)); got != "medium" {
		t.Fatalf("invalid choice after clear yielded %v, want fresh default medium", got)
	}
}

func TestInterruptDoesNotAdmitSecondJudgeWhileFirstIgnoresCancellation(t *testing.T) {
	t.Parallel()
	entered, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var occupied atomic.Bool
	h := newHarness(t, withPresetModel, func(h *harness) {
		h.cfg.EffortJudge = func(context.Context, string) (decide.Client, string, error) {
			if occupied.Swap(true) {
				return &effortJudge{answers: []string{"low"}}, "judge", nil
			}
			close(entered)
			<-release
			close(exited)
			return nil, "", context.Canceled
		}
	})
	thread := h.start()
	submitEffort(t, thread, "held task", "auto")
	<-entered
	defer func() {
		close(release)
		<-exited
	}()
	thread.Interrupt()
	h.waitIdle(thread)
	submitEffort(t, thread, "replacement task", "auto")
	h.waitIdle(thread)
	if got := reasoningEffort(h.model.request(0)); got != "medium" {
		t.Fatalf("replacement while judge occupied used %v, want fallback medium", got)
	}
}
