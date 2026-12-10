package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestDuplicateToolNamesRefusedBeforePublication(t *testing.T) {
	t.Parallel()
	duplicate := stubTool{name: "read", class: tool.ClassRead}
	h := newHarness(t, withToolsByModel([]tool.Tool{duplicate, duplicate}, nil))
	parent := h.start()
	for _, prompt := range []string{"first", "second"} {
		err := parent.Submit(t.Context(), Input{Kind: InputPrompt, Text: prompt})
		if err == nil || !strings.Contains(err.Error(), `duplicate tool name "read"`) {
			t.Fatalf("Submit(%q) = %v, want duplicate tool name error", prompt, err)
		}
	}
	if got := h.model.count(); got != 0 {
		t.Fatalf("model calls = %d, want 0 when duplicate registry is refused", got)
	}
}

func seedNarrowChild(t *testing.T, h *harness) string {
	t.Helper()
	h.model.route = func(raw []byte) (response, bool) {
		if strings.Contains(string(raw), `"name":"yield"`) {
			return yieldData("done", `"done"`), true
		}
		return response{}, false
	}
	h.model.push(
		calls(call{id: "t1", name: "task", args: `{"prompt":"seed child"}`}),
		text("parent done"),
	)
	parent := h.start()
	h.submit(parent, "spawn narrow child")
	h.waitIdle(parent)
	children := spawnedChildren(h.events(parent.ID()))
	if len(children) != 1 {
		t.Fatalf("spawned children = %+v, want 1", children)
	}
	return children[0].ChildID
}

func TestFixedChildToolsRespectParentCeiling(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Product = config.ProductDalgona
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{stubTool{name: "read", class: tool.ClassRead}}, nil
		}
	})
	childID := seedNarrowChild(t, h)
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	h.host = h.newHost()
	h.model.route = nil
	h.model.push(
		calls(
			call{id: "e1", name: "exec", args: `{"command":"echo nope"}`},
			call{id: "r1", name: "read", args: `{"path":"a.txt"}`},
		),
		text("child done"),
	)
	child, err := h.host.ResumeWith(t.Context(), childID, Overrides{Tools: []tool.Tool{
		stubTool{name: "read", class: tool.ClassRead},
		stubTool{name: "exec", class: tool.ClassExec},
		yieldTool{},
	}})
	if err != nil {
		t.Fatal(err)
	}
	beforeReq := h.model.count()
	h.submit(child, "try tools")
	h.waitIdle(child)
	offered := requestToolNames(h.model.request(beforeReq))
	if slices.Contains(offered, "exec") || !slices.Contains(offered, "read") {
		t.Fatalf("fixed child tools offered = %v, want read without exec", offered)
	}
	outputs := completedOutputs(h.events(childID))
	if outputs["e1"].OK || !strings.Contains(outputs["e1"].Output, "not found") || !outputs["r1"].OK {
		t.Fatalf("child outputs = e1:%+v r1:%+v", outputs["e1"], outputs["r1"])
	}
}
