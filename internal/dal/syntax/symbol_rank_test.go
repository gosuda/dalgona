package syntax

import "testing"

func TestSearchSymbolsRanksLateTrigramAndExactHitsBeforeLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"a.go":          "package p\nfunc AbcdeX() {}\n",
		"z.go":          "package p\nfunc AbcdefX() {}\n",
		"zz/archive.go": "package p\nfunc Export() {}\n",
	})
	for query, want := range map[string]string{"abcdefg": "AbcdefX", "abcdefX": "AbcdefX", "archive": "Export"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			matches, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: query, Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			requireSymbolOrder(t, matches, []string{want})
		})
	}
}
