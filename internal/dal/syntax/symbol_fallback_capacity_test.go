package syntax

import "testing"

func TestSearchSymbolsBackfillsFuzzyMatchesOnlyInRemainingSlots(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"a.go": "package p\nfunc AbcdefX() {}\n",
		"z.go": "package p\nfunc Abcdefg() {}\n",
	})
	for _, tc := range []struct {
		slots int
		names []string
	}{
		{1, []string{"Abcdefg"}},
		{2, []string{"Abcdefg", "AbcdefX"}},
		{3, []string{"Abcdefg", "AbcdefX"}},
	} {
		got, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: "Abcdefg", MaxFiles: tc.slots})
		if err != nil {
			t.Fatal(err)
		}
		requireSymbolOrder(t, got, tc.names)
	}
}
