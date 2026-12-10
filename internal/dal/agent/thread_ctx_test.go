package agent

import (
	"context"
	"encoding/json/jsontext"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type finishOnCancelTool struct {
	arrived *sync.WaitGroup
}

func (finishOnCancelTool) Spec() tool.Spec {
	return tool.Spec{Name: "finish_on_cancel", Description: "returns ok when cancelled", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (finishOnCancelTool) Class() tool.Class { return tool.ClassRead }

func (f finishOnCancelTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	f.arrived.Done()
	<-ctx.Done()
	return tool.Result{Output: []byte("finished " + call.ID), OK: true}, nil
}

func TestCompletedResultsSurviveCancelledContext(t *testing.T) {
	t.Parallel()
	var arrived sync.WaitGroup
	arrived.Add(2)
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{finishOnCancelTool{arrived: &arrived}}
	})
	h.model.push(
		calls(
			call{id: "c1", name: "finish_on_cancel", args: `{}`},
			call{id: "c2", name: "finish_on_cancel", args: `{}`},
		),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "batch cancel")
	arrived.Wait()
	thread.Interrupt()
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	for _, id := range []string{"c1", "c2"} {
		completed, ok := outputs[id]
		if !ok || !completed.OK || completed.Output != "finished "+id {
			t.Fatalf("agent: completed %s missing or wrong after cancelled append: %+v", id, outputs)
		}
	}
}
