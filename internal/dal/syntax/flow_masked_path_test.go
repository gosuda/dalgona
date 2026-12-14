package syntax

import (
	"slices"
	"testing"
)

func TestQueryFlowMaskedPathRejectsLiteralCollisionAndSymbolOverride(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const masked = "src/{{secret:EDIT_PROBE_TOKEN}}/target.go"
	const normal = "src/plain/target.go"
	writeWorkspaceFiles(t, root, map[string]string{
		masked:      "package collision\nfunc Literal() {}\n",
		normal:      "package plain\nfunc Visible() {}\n",
		"caller.go": "package caller\nfunc Call() { Visible() }\n",
	})
	for _, symbols := range [][]string{nil, {"Visible"}} {
		q := FlowQuery{Root: root, Symbols: symbols, TargetPath: masked}
		got, err := QueryFlow(t.Context(), q)
		if err != nil || len(got.Symbols)+len(got.Updated)+len(got.Untouched) != 0 || got.Truncated {
			t.Errorf("masked path with symbols %v resolved: %+v, %v", symbols, got, err)
		}
		q.TargetPath = normal
		got, err = QueryFlow(t.Context(), q)
		if err != nil || !slices.Equal(got.Symbols, []string{"Visible"}) || len(got.Untouched) != 1 || got.Untouched[0].Path != "caller.go" {
			t.Errorf("normal path with symbols %v missed Visible or its caller: %+v, %v", symbols, got, err)
		}
	}
}
