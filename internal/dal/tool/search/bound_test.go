package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundMainSearchCeiling(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	data := []byte("hit\n" + strings.Repeat("x\n", ((16<<20)-4)/2))
	path := filepath.Join(root, "boundary.txt")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	result := runMain(t, `{"mode":"grep","pattern":"hit","path":"boundary.txt"}`)
	if !strings.HasPrefix(result.Text, "boundary.txt:1: hit\n") {
		t.Fatalf("exact ceiling output = %q, want first-line match", result.Text)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	result = runMain(t, `{"mode":"grep","pattern":"hit","path":"boundary.txt"}`)
	if result.Text != "No matches for hit" {
		t.Fatalf("over ceiling output = %q, want no matches", result.Text)
	}
}
