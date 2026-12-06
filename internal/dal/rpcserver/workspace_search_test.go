package rpcserver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func searchWorkspace(t *testing.T, w *workspaceWindow, workspaceID string, params map[string]any) workspaceSearchPage {
	t.Helper()
	params["workspaceId"] = workspaceID
	var page workspaceSearchPage
	w.must("dalgona/workspace/search", params, &page)
	return page
}

func matchedPaths(page workspaceSearchPage) []string {
	paths := make([]string, 0, len(page.Entries))
	for _, entry := range page.Entries {
		paths = append(paths, entry.Path)
	}
	return paths
}

func seedSearchTree(t *testing.T, root string) {
	t.Helper()
	files := map[string]string{
		"zq": "", "a/zq.txt": "", "b/zq.txt": "", "ü/zq.txt": "",
		"kept_kw.txt": "", "ignored_kw.txt": "", "excluded_kw.txt": "", ".git/kw.txt": "",
		".gitignore": "ignored_kw.txt\n", ".git/info/exclude": "excluded_kw.txt\n",
	}
	for index := range 55 {
		files[fmt.Sprintf("many/f%02d", index)] = ""
	}
	writeTree(t, root, files)
	linkOutside(t, root)
	outside, err := os.Readlink(filepath.Join(root, "escape"))
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, outside, map[string]string{"kw.txt": ""})
}

func checkSearchBounds(t *testing.T, w *workspaceWindow, workspaceID string) {
	t.Helper()
	search := func(params map[string]any) error {
		params["workspaceId"] = workspaceID
		return w.call("dalgona/workspace/search", params, nil)
	}
	refusedWith(t, search(map[string]any{"query": strings.Repeat("a", 1025)}), rpc.ErrorInvalidParams)
	refusedWith(t, search(map[string]any{"query": "z\x00q"}), rpc.ErrorInvalidParams)
	refusedWith(t, search(map[string]any{"query": "zq", "limit": 51}), rpc.ErrorInvalidParams)
	if page := searchWorkspace(t, w, workspaceID, map[string]any{"query": strings.Repeat("a", 1024)}); len(page.Entries) != 0 || page.Incomplete {
		t.Fatalf("a 1024-byte query returned %+v, want no matches from a complete scan", page)
	}
}

func checkSearchOrder(t *testing.T, w *workspaceWindow, workspaceID string) {
	t.Helper()
	page := searchWorkspace(t, w, workspaceID, map[string]any{"query": "zq"})
	if got := matchedPaths(page); page.Incomplete || page.NextCursor != "" || !slices.Equal(got, []string{"zq", "a/zq.txt", "b/zq.txt", "ü/zq.txt"}) {
		t.Fatalf("search for zq returned %v (incomplete %v), want the exact name zq, then equal-score paths sorted by path", got, page.Incomplete)
	}
	for index := 1; index < len(page.Entries); index++ {
		if page.Entries[index].Score > page.Entries[index-1].Score {
			t.Fatalf("score of %s rises above the entry before it in %+v", page.Entries[index].Path, page.Entries)
		}
	}
	if spans := page.Entries[3].Matches; !slices.Equal(spans, []workspaceSpan{{Start: "3", End: "5"}}) {
		t.Fatalf("spans %+v in ü/zq.txt, want the byte range 3 to 5", spans)
	}
	wide := searchWorkspace(t, w, workspaceID, map[string]any{"query": "üq"})
	if len(wide.Entries) != 1 || !slices.Equal(wide.Entries[0].Matches, []workspaceSpan{{Start: "0", End: "2"}, {Start: "4", End: "5"}}) {
		t.Fatalf("search for üq returned %+v, want ü/zq.txt with byte ranges 0 to 2 and 4 to 5", wide.Entries)
	}
}

func checkSearchPages(t *testing.T, w *workspaceWindow, workspaceID string) {
	t.Helper()
	first := searchWorkspace(t, w, workspaceID, map[string]any{"query": "mn"})
	if len(first.Entries) != 50 || first.NextCursor == "" {
		t.Fatalf("default page holds %d entries with cursor %q, want 50 and a next cursor", len(first.Entries), first.NextCursor)
	}
	rest := searchWorkspace(t, w, workspaceID, map[string]any{"query": "mn", "cursor": first.NextCursor, "limit": 50})
	if len(rest.Entries) != 5 || rest.NextCursor != "" {
		t.Fatalf("second page holds %d entries with cursor %q, want the last 5", len(rest.Entries), rest.NextCursor)
	}
}

func TestWorkspaceSearchBoundsOrderAndExclusions(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		seedSearchTree(t, r.cwd)
		w := openWorkspaceWindow(t, r)
		workspaceID := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
		checkSearchBounds(t, w, workspaceID)
		checkSearchOrder(t, w, workspaceID)
		if got := matchedPaths(searchWorkspace(t, w, workspaceID, map[string]any{"query": "kw"})); !slices.Equal(got, []string{"kept_kw.txt"}) {
			t.Fatalf("search for kw returned %v, want only kept_kw.txt without ignored, .git, or symlinked paths", got)
		}
		checkSearchPages(t, w, workspaceID)
	})
}

func TestWorkspaceSearchReportsExhaustedVisitBudget(t *testing.T) {
	r := newRig(t, "")
	for _, dir := range []string{"a", "b"} {
		target := filepath.Join(r.cwd, dir)
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		seedNumberedFiles(t, target, 5001)
	}
	w := openWorkspaceWindow(t, r)
	workspaceID := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
	if page := searchWorkspace(t, w, workspaceID, map[string]any{"query": "f"}); !page.Incomplete {
		t.Fatalf("a scan over 10002 files reports %d matches as complete, want incomplete:true", len(page.Entries))
	}
}
