package daltoki

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func TestNodeThreadSpecSetsReadOnlyAndProfile(t *testing.T) {
	t.Parallel()
	plan := nodeThreadSpec(NodeRun{Node: orchestrate.Node{ID: "plan"}})
	if !plan.ReadOnly || !plan.DisableThreadSearch || plan.Profile != "" {
		t.Fatalf("plan spec = %+v", plan)
	}
	fix := nodeThreadSpec(NodeRun{
		Node:      orchestrate.Node{ID: "fix", Profile: "hashline-light", Writes: []string{"."}},
		Workspace: "/work", Model: "model",
	})
	if fix.ReadOnly || !fix.DisableThreadSearch || fix.Profile != "hashline-light" {
		t.Fatalf("fix spec = %+v", fix)
	}
	if fix.Cwd != "/work" || fix.Model != "model" {
		t.Fatalf("fix routing = %+v", fix)
	}
}
