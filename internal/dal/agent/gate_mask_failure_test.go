package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestGateMaskFailureSkipsInjectedDecider(t *testing.T) {
	home := t.TempDir()
	store, err := auth.NewWithPatterns(home, []string{`token-[a-z]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	counter := &countingDecider{}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Decider = counter
	})
	w := worker{t: h.start()}
	breakAuthHome(t, home)
	gc := gateCall{class: tool.ClassExec, command: "echo token-abcdefgh"}
	v := w.gateAutomated(t.Context(), gc)
	if store.MaskError() == nil {
		t.Fatal("expected masking to fail")
	}
	if calls := counter.calls.Load(); calls != 0 || v.allow || v.decision != "decline" {
		t.Errorf("mask failure must decline before Decide: calls=%d decision=%q allow=%t", calls, v.decision, v.allow)
	}
}
