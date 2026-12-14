package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestDeclinedToolExplainsReplacementInstruction(t *testing.T) {
	t.Parallel()
	entered := make(chan string, 1)
	release := make(chan struct{})
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{gatedSteerTool{name: "step_exec", class: tool.ClassExec, entered: entered, release: release}}
	})
	h.model.push(calls(call{id: "first", name: "step_exec", args: `{}`}, call{id: "second", name: "step_exec", args: `{}`}), text("redirected"))
	thread := h.start()
	h.submit(thread, "run two steps")
	<-entered
	err := thread.Submit(t.Context(), Input{Kind: InputSteer, Text: "change plan"})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	if got := completedOutputs(h.events(thread.ID()))["second"].Output; got != "Declined: replaced by your new instruction" {
		t.Fatalf("decline output: %q", got)
	}
}
