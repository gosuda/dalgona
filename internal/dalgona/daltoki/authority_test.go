package daltoki

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/graph"
)

func TestNodeThreadSpecSetsReadOnlyAndProfile(t *testing.T) {
	t.Parallel()
	plan := nodeThreadSpec(NodeRun{Node: graph.Node{ID: "plan"}})
	if !plan.ReadOnly || plan.Profile != "" {
		t.Fatalf("plan spec = %+v", plan)
	}
	fix := nodeThreadSpec(NodeRun{
		Node:      graph.Node{ID: "fix", Profile: "hashline-light", Writes: []string{"."}},
		Workspace: "/work", Model: "model",
	})
	if fix.ReadOnly || fix.Profile != "hashline-light" {
		t.Fatalf("fix spec = %+v", fix)
	}
	if fix.Cwd != "/work" || fix.Model != "model" {
		t.Fatalf("fix routing = %+v", fix)
	}
}
