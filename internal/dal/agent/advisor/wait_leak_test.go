package advisor

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type advisorBlockTool struct {
	started chan struct{}
	release chan struct{}
}

func (a advisorBlockTool) Spec() tool.Spec {
	return tool.Spec{Name: "block_advisor", Description: "blocks advisor thread", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (advisorBlockTool) Class() tool.Class { return tool.ClassRead }

func (a advisorBlockTool) Run(ctx context.Context, _ tool.Call, _ tool.Env) (tool.Result, error) {
	close(a.started)
	<-ctx.Done()
	<-a.release
	return tool.Result{Output: []byte("done"), OK: true}, nil
}

func TestWaitTurnEndStopsCleanlyWhenChildClosesDuringWorkerDrain(t *testing.T) {
	t.Parallel()
	blocker := advisorBlockTool{started: make(chan struct{}), release: make(chan struct{})}
	h := newHarness(t, nil)
	child := startThread(t, h, agent.ThreadSpec{
		Overrides: agent.Overrides{Tools: []tool.Tool{blocker}},
	})
	h.model.push(rolePrimary, calls(call{id: "b1", name: "block_advisor", args: `{}`}), text("done"))
	if err := child.Submit(t.Context(), agent.Input{Kind: agent.InputPrompt, Text: "block"}); err != nil {
		t.Fatalf("submit child: %v", err)
	}
	<-blocker.started

	waitErr := make(chan error, 1)
	go func() { waitErr <- waitTurnEnd(t.Context(), child) }()
	h.waitFor("subscriber attached", func() bool {
		st, err := child.Status()
		return err == nil && st.Subscribers == 1
	})

	closeErr := make(chan error, 1)
	go func() { closeErr <- child.Close() }()
	h.waitFor("child entering closing", func() bool {
		st, err := child.Status()
		return err != nil || st.Closing
	})
	close(blocker.release)

	if err := <-closeErr; err != nil {
		t.Fatalf("child close: %v", err)
	}
	if err := <-waitErr; !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("waitTurnEnd err = %v, want agent.ErrClosed", err)
	}
}

func TestWaitTurnEndPreservesTimeoutAndRuntimeCloseCauses(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	child := startThread(t, h, agent.ThreadSpec{})
	if err := child.Append(t.Context(), event.TurnStarted{TurnID: "t-wait"}); err != nil {
		t.Fatalf("seed turn: %v", err)
	}

	timeoutCtx, cancelTimeout := context.WithTimeout(t.Context(), 15*time.Millisecond)
	defer cancelTimeout()
	if err := waitTurnEnd(timeoutCtx, child); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout waitTurnEnd err = %v, want DeadlineExceeded", err)
	}

	cancelCtx, cancelCause := context.WithCancelCause(t.Context())
	defer cancelCause(nil)
	errCh := make(chan error, 1)
	go func() { errCh <- waitTurnEnd(cancelCtx, child) }()
	h.waitFor("subscriber attached before runtime stop", func() bool {
		st, err := child.Status()
		return err == nil && st.Subscribers == 1
	})
	cancelCause(errRuntimeClosed)
	if err := <-errCh; !errors.Is(err, errRuntimeClosed) {
		t.Fatalf("runtime close waitTurnEnd err = %v, want errRuntimeClosed", err)
	}
}
