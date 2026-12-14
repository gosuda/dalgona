package syntax

import (
	"fmt"
	"testing"
)

func TestSearchSymbolsAdmitsDirectHitsBeforeUnrelatedFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	files := map[string]string{"z.go": "package p\nfunc UniqueWidgetBuilder() {}\n"}
	for i := range defaultWorkspaceMaxParseFiles {
		files[fmt.Sprintf("a%03d.go", i)] = "package p\nfunc Other() {}\n"
	}
	writeWorkspaceFiles(t, root, files)
	for _, query := range []SymbolQuery{
		{Root: root, Query: "UniqueWidgetBuilder"},
		{Root: root, Query: "Z.GO", MaxBytes: 48},
	} {
		matches, err := SearchSymbols(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		requireSymbolOrder(t, matches, []string{"UniqueWidgetBuilder"})
	}
}

func TestSearchSymbolsPathTieKeepsEarlierMethod(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"archive.go": "package p\nfunc (s Store) Open() {}\nfunc Close() {}\n",
		"store.go":   "package p\ntype Store struct{}\n",
	})
	matches, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: "archive", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	requireSymbolOrder(t, matches, []string{"Store.Open"})
}
