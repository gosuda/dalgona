package agent

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	exectool "github.com/gosuda/dalgona/internal/dal/tool/exec"
)

func TestAdvisorAskExecFallsBackToDecider(t *testing.T) {
	t.Parallel()
	counter := &countingDecider{}
	h := newHarness(t, withApproval(config.ApprovalAsk), func(h *harness) {
		h.cfg.Decider = counter
		h.cfg.Config.Sandbox.Mode = config.SandboxOff
	})
	h.model.push(calls(call{id: "c", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
	parent := h.start()
	child, err := h.host.Start(t.Context(), ThreadSpec{
		Parent: parent.ID(), Advisor: "advisor", Tools: []tool.Tool{exectool.New()}, System: "advisor",
	})
	if err != nil {
		t.Fatal(err)
	}
	h.submit(child, "check command")
	h.waitIdle(child)
	events := h.events(child.ID())
	if counter.calls.Load() != 1 {
		t.Fatalf("decider calls = %d, want 1", counter.calls.Load())
	}
	if !completedOutputs(events)["c"].OK {
		t.Fatalf("advisor exec completion = %+v, want OK", completedOutputs(events)["c"])
	}
	if res := resolutions(events)["c"]; res.Decision != "accept" {
		t.Fatalf("advisor exec resolution = %+v, want accept", res)
	}
}

func TestAdvisorAskExecDeclinesWithoutDecider(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk), func(h *harness) {
		h.cfg.Config.Sandbox.Mode = config.SandboxOff
	})
	h.model.push(calls(call{id: "c", name: "exec", args: `{"command":"echo ok"}`}), text("done"))
	parent := h.start()
	child, err := h.host.Start(t.Context(), ThreadSpec{
		Parent: parent.ID(), Advisor: "advisor", Tools: []tool.Tool{exectool.New()}, System: "advisor",
	})
	if err != nil {
		t.Fatal(err)
	}
	childUpdates, parentUpdates := child.Subscribe(), parent.Subscribe()
	defer child.Unsubscribe(childUpdates)
	defer parent.Unsubscribe(parentUpdates)
	h.submit(child, "check command")
	h.waitIdle(child)
	events := h.events(child.ID())
	if started(events, "c") {
		t.Fatal("advisor exec started without decider")
	}
	res := resolutions(events)["c"]
	if res.Decision != "decline" || res.By != "decider" || !strings.Contains(res.Reason, "no decider is configured") {
		t.Fatalf("resolution = %+v, want decline by missing decider", res)
	}
	requireNoApprovalPrompt(t, "advisor thread", childUpdates)
	requireNoApprovalPrompt(t, "parent thread", parentUpdates)
}

func requireNoApprovalPrompt(t *testing.T, who string, updates <-chan Update) {
	t.Helper()
	for {
		select {
		case update, ok := <-updates:
			if !ok {
				return
			}
			if update.Kind == UpdateApproval {
				t.Fatalf("%s received an approval prompt: %+v", who, update)
			}
		default:
			return
		}
	}
}
