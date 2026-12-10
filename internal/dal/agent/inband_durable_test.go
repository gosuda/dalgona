package agent

import (
	"context"
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type durableStub struct {
	fail error
}

func (durableStub) Spec() tool.Spec {
	return tool.Spec{Name: "durable", Description: "in-band durability probe", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (durableStub) Class() tool.Class { return tool.ClassAgent }

func (s durableStub) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	if s.fail != nil {
		return tool.Result{}, s.fail
	}
	return tool.Result{Output: []byte("done"), OK: true}, nil
}

func startInBandTurn(t *testing.T, thread *Thread) {
	t.Helper()
	if _, err := thread.appendEvents(t.Context(), event.TurnStarted{TurnID: "turn-test"}); err != nil {
		t.Fatalf("agent: start turn: %v", err)
	}
}

func inBandHarness(t *testing.T) (*harness, *Thread, *worker) {
	t.Helper()
	h := newHarness(t, func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{durableStub{}}, nil
		}
	})
	thread := h.start()
	startInBandTurn(t, thread)
	ts, err := thread.toolsFor(t.Context(), "openai/gpt-test")
	if err != nil {
		t.Fatalf("agent: tools: %v", err)
	}
	w := &worker{
		t:        thread,
		turnID:   "turn-test",
		settings: Settings{Approval: config.ApprovalYolo},
		tools:    ts,
		inBand:   newInBandCalls(),
	}
	return h, thread, w
}

func TestInBandHonorsCancel(t *testing.T) {
	t.Parallel()
	_, _, w := inBandHarness(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.Canceled)
	if _, err := w.inBandEvents(ctx, model.ToolCall{ID: "c1", Name: "durable", Args: jsontext.Value(`{}`)}); err == nil {
		t.Fatal("agent: in-band events ignored cancelled context")
	}
}
