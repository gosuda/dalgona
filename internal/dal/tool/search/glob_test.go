package search

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestRecursiveGlobMatchesRootAndNestedFiles(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writeSearchFixture(t, root, "a.go", "package main\n")
	writeSearchFixture(t, root, "src/a.go", "package src\n")
	writeSearchFixture(t, root, "src/nested/a.go", "package nested\n")
	writeSearchFixture(t, root, "a.txt", "text\n")
	writeSearchFixture(t, root, "src/a.txt", "text\n")

	gotFind := runMain(t, `{"mode":"find","pattern":"**/*.go"}`).Text
	wantFind := "a.go\nsrc/a.go\nsrc/nested/a.go"
	if gotFind != wantFind {
		t.Fatalf("find **/*.go = %q, want %q", gotFind, wantFind)
	}

	gotSelect, err := Select(t.Context(), root, ".", "**/*.go", []string{".go", ".txt"})
	if err != nil {
		t.Fatal(err)
	}
	wantSelect := []string{"a.go", "src/a.go", "src/nested/a.go"}
	if !slices.Equal(gotSelect, wantSelect) {
		t.Fatalf("Select **/*.go = %v, want %v", gotSelect, wantSelect)
	}
}

func TestRootAnchoredIgnoreRule(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writeSearchFixture(t, root, ".gitignore", "/drop.log\n")
	writeSearchFixture(t, root, "drop.log", "root\n")
	writeSearchFixture(t, root, "sub/drop.log", "nested\n")
	writeSearchFixture(t, root, "keep.log", "keep\n")

	if got := runMain(t, `{"mode":"find","pattern":"*.log"}`).Text; got != "keep.log\nsub/drop.log" {
		t.Fatalf("find with root-anchored ignore = %q, want %q", got, "keep.log\nsub/drop.log")
	}

	var rules IgnoreRules
	rules.Add(root, "/drop.log\n")
	if !rules.Ignored(filepath.Join(root, "drop.log"), false) {
		t.Fatal("root file was not ignored")
	}
	if rules.Ignored(filepath.Join(root, "sub", "drop.log"), false) {
		t.Fatal("anchored rule ignored nested file")
	}
}
