package syntax

import "testing"

func TestSearchSymbolsDoesNotLoseExactByteFitOrSpendPastIt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const source = "package p\nfunc Café() {}\n"
	writeWorkspaceFiles(t, root, map[string]string{"a.go": source, "b.go": source})
	for _, tc := range []struct {
		budget int64
		paths  []string
	}{
		{51, []string{"a.go"}},
		{52, []string{"a.go", "b.go"}},
		{53, []string{"a.go", "b.go"}},
	} {
		got, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: "CAFÉ", MaxBytes: tc.budget})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(tc.paths) {
			t.Fatalf("%d bytes admitted %+v, want Café in %v", tc.budget, got, tc.paths)
		}
		for i, path := range tc.paths {
			if got[i].Name != "Café" || got[i].Path != path {
				t.Fatalf("%d bytes: hit %d = %+v, want Café in %s", tc.budget, i, got[i], path)
			}
		}
	}
}
