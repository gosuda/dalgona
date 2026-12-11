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
		Node:      orchestrate.Node{ID: "fix", EditStyle: "hashline-light", Writes: []string{"."}},
		Workspace: "/work", Model: "model",
	})
	if fix.ReadOnly || !fix.DisableThreadSearch || fix.Profile != "hashline-light" {
		t.Fatalf("fix spec = %+v", fix)
	}
	if fix.Cwd != "/work" || fix.Model != "model" {
		t.Fatalf("fix routing = %+v", fix)
	}
}

func TestNodeThreadSpecSetsUntrustedWorkspace(t *testing.T) {
	t.Parallel()
	plan := nodeThreadSpec(NodeRun{Node: orchestrate.Node{ID: "plan"}})
	fix := nodeThreadSpec(NodeRun{Node: orchestrate.Node{ID: "fix", Writes: []string{"."}}})
	if plan.UntrustedWorkspace || fix.UntrustedWorkspace {
		t.Fatalf("trusted specs marked untrusted: plan=%+v fix=%+v", plan, fix)
	}
	untrusted := nodeThreadSpec(NodeRun{
		Node:               orchestrate.Node{ID: "audit"},
		Workspace:          "/pr",
		Model:              "model",
		UntrustedWorkspace: true,
	})
	if !untrusted.ReadOnly || !untrusted.UntrustedWorkspace || !untrusted.DisableThreadSearch {
		t.Fatalf("untrusted spec = %+v", untrusted)
	}
}
