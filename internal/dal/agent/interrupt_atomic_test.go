package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type gatedInterruptTool struct {
	entered chan string
	release chan struct{}
}

func (g gatedInterruptTool) Spec() tool.Spec {
	return tool.Spec{Name: "hold", Description: "blocks until released or cancelled", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (gatedInterruptTool) Class() tool.Class { return tool.ClassRead }

func (g gatedInterruptTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	select {
	case g.entered <- call.ID:
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}
	select {
	case <-g.release:
		return tool.Result{Output: []byte("released " + call.ID), OK: true}, nil
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}
}

func awaitRunningTurn(t *testing.T, thread *Thread, entered <-chan string, wantCall string) Status {
	t.Helper()
	if got := <-entered; got != wantCall {
		t.Fatalf("entered call = %q, want %s", got, wantCall)
	}
	status, err := thread.Status()
	if err != nil || !status.Busy || status.Turn == "" {
		t.Fatalf("running status = %+v, %v", status, err)
	}
	return status
}

func requireStaleInterruptRefused(t *testing.T, thread *Thread, staleTurn, currentTurn string) {
	t.Helper()
	if err := thread.InterruptTurn(t.Context(), staleTurn); !errors.Is(err, ErrTurnNotRunning) {
		t.Fatalf("InterruptTurn(stale) = %v, want ErrTurnNotRunning", err)
	}
	stillRunning, err := thread.Status()
	if err != nil || !stillRunning.Busy || stillRunning.Turn != currentTurn || !stillRunning.AutoContinue {
		t.Fatalf("stale InterruptTurn changed running turn: %+v, %v", stillRunning, err)
	}
}

func requireTurnInterrupted(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	h.waitIdle(thread)
	if status := lastTurn(h.events(thread.ID())).Status; status != statusInterrupted {
		t.Fatalf("turn status = %q, want interrupted", status)
	}
}

func TestInterruptTurnIsAtomic(t *testing.T) {
	t.Parallel()
	entered := make(chan string, 4)
	release1 := make(chan struct{})
	gate := &gatedInterruptTool{entered: entered, release: release1}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{gate}
	})
	h.model.push(
		calls(call{id: "c1", name: "hold", args: `{}`}),
		text("first done"),
		calls(call{id: "c2", name: "hold", args: `{}`}),
		calls(call{id: "c3", name: "hold", args: `{}`}),
	)
	thread := h.start()

	h.submit(thread, "first turn")
	firstStatus := awaitRunningTurn(t, thread, entered, "c1")
	close(release1)
	h.waitIdle(thread)

	gate.release = make(chan struct{})
	h.submit(thread, "second turn")
	secondStatus := awaitRunningTurn(t, thread, entered, "c2")
	if secondStatus.Turn == firstStatus.Turn {
		t.Fatalf("second turn reused turn id %q", firstStatus.Turn)
	}
	requireStaleInterruptRefused(t, thread, firstStatus.Turn, secondStatus.Turn)

	if err := thread.InterruptTurn(t.Context(), secondStatus.Turn); err != nil {
		t.Fatalf("InterruptTurn(current) = %v", err)
	}
	requireTurnInterrupted(t, h, thread)
	if err := thread.InterruptTurn(t.Context(), secondStatus.Turn); !errors.Is(err, ErrTurnNotRunning) {
		t.Fatalf("InterruptTurn(idle) = %v, want ErrTurnNotRunning", err)
	}

	h.submit(thread, "third turn")
	_ = awaitRunningTurn(t, thread, entered, "c3")
	thread.Interrupt()
	requireTurnInterrupted(t, h, thread)
}
