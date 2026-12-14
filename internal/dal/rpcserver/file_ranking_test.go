package rpcserver

import (
	"fmt"
	"slices"
	"testing"
)

func TestWorkspaceSearchPrefersBasenameBeforeLexicalPath(t *testing.T) {
	r := newRig(t, "")
	writeTree(t, r.cwd, map[string]string{"alpha/file": "", "z/alpha.go": "", "y/alpha.go": "", "x/alpha": ""})
	w := openWorkspaceWindow(t, r)
	id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
	page := searchWorkspace(t, w, id, map[string]any{"query": "alpha"})
	want := []string{"x/alpha", "y/alpha.go", "z/alpha.go", "alpha/file"}
	if got := matchedPaths(page); !slices.Equal(got, want) {
		t.Fatalf("workspace matches %v, want %v", got, want)
	}
}

func TestFileSearchRanksTrigramsBeforeCutoff(t *testing.T) {
	r := newRig(t, "")
	files := map[string]string{"z/very/deep/abcdef": "", "abcdef.go": "", "a_bc_def": "", "abc____def": "", "é/abcdXf": ""}
	for i := range 1030 {
		files[fmt.Sprintf("a_b_c_d_e_f%04d", i)] = ""
	}
	writeTree(t, r.cwd, files)
	want := []string{"z/very/deep/abcdef", "abcdef.go", "abc____def", "a_bc_def", "a_b_c_d_e_f0000"}
	t.Run("fuzzy", func(t *testing.T) {
		var reply fuzzyReply
		r.connect().ok("fuzzyFileSearch", map[string]any{"query": "abcdef", "roots": []string{r.cwd}}, &reply)
		if got := fuzzyPaths(reply.Files); len(got) != 50 || !slices.Equal(got[:len(want)], want) {
			t.Fatalf("top paths %v, want %v", got[:min(len(got), len(want))], want)
		}
	})
	t.Run("workspace", func(t *testing.T) {
		w := openWorkspaceWindow(t, r)
		id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
		page := searchWorkspace(t, w, id, map[string]any{"query": "abcdef", "limit": len(want)})
		if got := matchedPaths(page); !slices.Equal(got, want) {
			t.Fatalf("top paths %v, want %v", got, want)
		}
	})
}

func TestFileSearchHighlightsOverlapWithoutSubsequence(t *testing.T) {
	r := newRig(t, "")
	writeTree(t, r.cwd, map[string]string{"é/abcdXf": ""})
	var reply fuzzyReply
	r.connect().ok("fuzzyFileSearch", map[string]any{"query": "abcdef", "roots": []string{r.cwd}}, &reply)
	if len(reply.Files) != 1 || !slices.Equal(reply.Files[0].Indices, []uint32{2, 3, 4, 5}) {
		t.Errorf("overlap indices: %+v", reply.Files)
	}
	w := openWorkspaceWindow(t, r)
	id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
	page := searchWorkspace(t, w, id, map[string]any{"query": "abcdef"})
	if len(page.Entries) != 1 || !slices.Equal(page.Entries[0].Matches, []workspaceSpan{{Start: "3", End: "7"}}) {
		t.Errorf("overlap byte spans: %+v", page.Entries)
	}
}
