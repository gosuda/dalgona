package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	exectool "github.com/gosuda/dalgona/internal/dal/tool/exec"
)

func TestAdvisorAskExecFallsBackToDecider(t *testing.T) {
	t.Parallel()
	counter := &countingDecider{}
	h := newHarness(t, withApproval(config.ApprovalAsk), func(h *harness) { h.cfg.Decider = counter })
	parent := h.start()
	child, err := h.host.Start(h.t.Context(), ThreadSpec{
		Parent: parent.ID(), Advisor: "advisor", Tools: []tool.Tool{exectool.New()}, System: "advisor",
	})
	if err != nil {
		t.Fatal(err)
	}
	updates := child.Subscribe()
	defer child.Unsubscribe(updates)
	w := &worker{t: child, turnID: "t", settings: Settings{Approval: config.ApprovalAsk, Sandbox: config.SandboxOff}}
	ctx, cancel := context.WithTimeout(h.t.Context(), 2*time.Second)
	defer cancel()
	v := w.decide(ctx, gateCall{
		call: event.ToolCall{ID: "c", Name: "exec"}, class: tool.ClassExec, command: "go version",
	}, "req-1")
	if !v.allow {
		t.Fatalf("verdict = %+v", v)
	}
	if counter.calls.Load() != 1 {
		t.Fatalf("decider calls = %d, want 1", counter.calls.Load())
	}
}

func TestAdvisorAskExecDeclinesWithoutDecider(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	parent := h.start()
	child, err := h.host.Start(h.t.Context(), ThreadSpec{
		Parent: parent.ID(), Advisor: "advisor", Tools: []tool.Tool{exectool.New()}, System: "advisor",
	})
	if err != nil {
		t.Fatal(err)
	}
	childUpdates, parentUpdates := child.Subscribe(), parent.Subscribe()
	defer child.Unsubscribe(childUpdates)
	defer parent.Unsubscribe(parentUpdates)
	w := &worker{t: child, turnID: "t", settings: Settings{Approval: config.ApprovalAsk, Sandbox: config.SandboxOff}}
	ctx, cancel := context.WithTimeout(h.t.Context(), 2*time.Second)
	defer cancel()
	v := w.decide(ctx, gateCall{
		call: event.ToolCall{ID: "c", Name: "exec"}, class: tool.ClassExec, command: "go version",
	}, "req-1")
	if v.allow || v.by != "decider" || !strings.Contains(v.reason, "no decider is configured") {
		t.Fatalf("verdict = %+v, want a decline by the missing decider", v)
	}
	requireNoApprovalPrompt(t, "advisor thread", childUpdates)
	requireNoApprovalPrompt(t, "parent thread", parentUpdates)
}

func requireNoApprovalPrompt(t *testing.T, who string, updates <-chan Update) {
	t.Helper()
	quiet := time.After(100 * time.Millisecond)
	for {
		select {
		case update := <-updates:
			if update.Kind == UpdateApproval {
				t.Fatalf("%s received an approval prompt: %+v", who, update)
			}
		case <-quiet:
			return
		}
	}
}
