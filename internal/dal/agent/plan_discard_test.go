package agent

import (
	"context"
	"encoding/json/jsontext"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type discardFakeTool struct {
	discards *atomic.Int64
	applied  *atomic.Int64
	onPlan   func()
	files    []tool.FileChange
	applyErr error
	applyRes tool.Result
}

func (d *discardFakeTool) Spec() tool.Spec {
	return tool.Spec{Name: "discardfake", Description: "fake editor", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (d *discardFakeTool) Class() tool.Class { return tool.ClassEdit }

func (d *discardFakeTool) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	return tool.Result{Output: []byte("run"), OK: true}, nil
}

func (d *discardFakeTool) Plan(context.Context, tool.Call, tool.Env) (tool.Plan, error) {
	if d.onPlan != nil {
		d.onPlan()
	}
	return tool.Plan{
		Files: d.files,
		Apply: func(context.Context) (tool.Result, error) {
			d.applied.Add(1)
			if d.applyErr != nil {
				return d.applyRes, d.applyErr
			}
			return tool.Result{Output: []byte("ok"), OK: true}, nil
		},
		Discard: func() { d.discards.Add(1) },
	}, nil
}

func TestDeclinedPlanIsDiscarded(t *testing.T) {
	t.Parallel()
	var discards, applied atomic.Int64
	h := newHarness(t, withApproval(config.ApprovalAsk), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{&discardFakeTool{discards: &discards, applied: &applied}}, nil
		}
	})
	events := runCalls(t, h, call{id: "d1", name: "discardfake", args: `{}`})
	if got := discards.Load(); got != 1 {
		t.Fatalf("discards = %d, want 1", got)
	}
	if got := applied.Load(); got != 0 {
		t.Fatalf("applied = %d, want 0", got)
	}
	if resolved := resolutions(events)["d1"]; resolved.Decision != "decline" {
		t.Fatalf("resolution = %+v, want decline", resolved)
	}
	if started(events, "d1") {
		t.Fatal("declined call journaled tool.started")
	}
}

func TestAcceptedPlanIsNotDiscarded(t *testing.T) {
	t.Parallel()
	var discards, applied atomic.Int64
	h := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{&discardFakeTool{discards: &discards, applied: &applied}}, nil
		}
	})
	events := runCalls(t, h, call{id: "a1", name: "discardfake", args: `{}`})
	if got := applied.Load(); got != 1 {
		t.Fatalf("applied = %d, want 1", got)
	}
	if got := discards.Load(); got != 0 {
		t.Fatalf("discards = %d, want 0", got)
	}
	if !started(events, "a1") {
		t.Fatal("accepted call did not journal tool.started")
	}
	if completed := completedOutputs(events)["a1"]; !completed.OK {
		t.Fatalf("completed = %+v, want OK", completed)
	}
}

func TestPlanDiscardOnApplyFailure(t *testing.T) {
	t.Parallel()
	var discards, applied atomic.Int64
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{&discardFakeTool{
				discards: &discards,
				applied:  &applied,
				applyErr: context.DeadlineExceeded,
			}}, nil
		}
	})
	events := runCalls(t, h, call{id: "f1", name: "discardfake", args: `{}`})
	if got := discards.Load(); got != 1 {
		t.Fatalf("discards = %d, want 1 after failed apply", got)
	}
	if completedOutputs(events)["f1"].OK {
		t.Fatal("failed apply reported OK")
	}
}

func TestDiscardPlanIsIdempotent(t *testing.T) {
	t.Parallel()
	var discards, applied atomic.Int64
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{&discardFakeTool{
				discards: &discards,
				applied:  &applied,
				applyErr: context.DeadlineExceeded,
				applyRes: tool.Result{Meta: jsontext.Value("{bad")},
			}}, nil
		}
	})
	events := runCalls(t, h, call{id: "i1", name: "discardfake", args: `{}`})
	if got := discards.Load(); got != 1 {
		t.Fatalf("discards = %d, want 1 after apply and completion failure", got)
	}
	if status := lastTurn(events).Status; status != statusFailed {
		t.Fatalf("turn status = %q, want failed", status)
	}
}

func TestAdmitGateErrorDiscardsPlan(t *testing.T) {
	t.Parallel()
	var discards, applied atomic.Int64
	var thread *Thread
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{&discardFakeTool{
				discards: &discards,
				applied:  &applied,
				onPlan: func() {
					thread.Interrupt()
					_, _ = thread.Status()
				},
			}}, nil
		}
	})
	h.model.push(calls(call{id: "g1", name: "discardfake", args: `{}`}), text("done"))
	thread = h.start()
	h.submit(thread, "cancel before gate")
	h.waitIdle(thread)
	if got := discards.Load(); got != 1 {
		t.Fatalf("discards = %d, want 1 after gate error", got)
	}
	if got := applied.Load(); got != 0 {
		t.Fatalf("applied = %d, want 0 after gate error", got)
	}
	if status := lastTurn(h.events(thread.ID())).Status; status != statusInterrupted {
		t.Fatalf("turn status = %q, want interrupted", status)
	}
}

func TestAdmitStartFailureDiscardsPlan(t *testing.T) {
	t.Parallel()
	var discards, applied atomic.Int64
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{&discardFakeTool{
				discards: &discards,
				applied:  &applied,
				files:    []tool.FileChange{{Path: "", PreSHA: "bad"}},
			}}, nil
		}
	})
	events := runCalls(t, h, call{id: "s1", name: "discardfake", args: `{}`})
	if got := discards.Load(); got != 1 {
		t.Fatalf("discards = %d, want 1 after start failure", got)
	}
	if got := applied.Load(); got != 0 {
		t.Fatalf("applied = %d, want 0 after start failure", got)
	}
	if status := lastTurn(events).Status; status != statusFailed {
		t.Fatalf("turn status = %q, want failed", status)
	}
}
