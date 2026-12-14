package rpcserver

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool/search"
)

type fuzzyFile struct {
	Root      string   `json:"root"`
	Path      string   `json:"path"`
	FileName  string   `json:"file_name"`
	MatchType string   `json:"match_type"`
	Score     uint32   `json:"score"`
	Indices   []uint32 `json:"indices"`
}

type fuzzyReply struct {
	Files []fuzzyFile `json:"files"`
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func fuzzyPaths(files []fuzzyFile) []string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	return paths
}

func TestFuzzyFileSearchRanksAndHonoursGitignore(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"docs/serve.md":         "x",
		"internal/rpc/serve.go": "x",
		"ignored/serve.go":      "x",
		".gitignore":            "ignored/\n",
	})

	var reply fuzzyReply
	c.ok("fuzzyFileSearch", map[string]any{"query": "serve", "roots": []string{root}}, &reply)

	if want := []string{"docs/serve.md", "internal/rpc/serve.go"}; !slices.Equal(fuzzyPaths(reply.Files), want) {
		t.Fatalf("paths=%v, want %v", fuzzyPaths(reply.Files), want)
	}
	first, second := reply.Files[0], reply.Files[1]
	if first.Root != root || first.FileName != "serve.md" || first.MatchType != "file" {
		t.Fatalf("first match=%+v", first)
	}
	if first.Score != 41000 {
		t.Fatalf("score=%d, want 41000", first.Score)
	}
	if want := []uint32{5, 6, 7, 8, 9}; !slices.Equal(first.Indices, want) {
		t.Fatalf("indices=%v, want %v", first.Indices, want)
	}
	if second.Score != 41000 {
		t.Fatalf("second score=%d, want 41000", second.Score)
	}
	if want := []uint32{13, 14, 15, 16, 17}; !slices.Equal(second.Indices, want) {
		t.Fatalf("second indices=%v, want %v", second.Indices, want)
	}
}

func TestFuzzyFileSearchBreaksTiesByFieldPathAndRoot(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	roots := []string{t.TempDir(), t.TempDir()}
	slices.Sort(roots)
	writeTree(t, roots[0], map[string]string{"a/other": "", "b/a": "", "c/a": "", "d/a.txt": ""})
	writeTree(t, roots[1], map[string]string{"b/a": ""})
	want := []string{"b/a", "b/a", "c/a", "d/a.txt", "a/other"}
	for _, order := range [][]string{roots, {roots[1], roots[0]}} {
		var reply fuzzyReply
		c.ok("fuzzyFileSearch", map[string]any{"query": "a", "roots": order}, &reply)
		if !slices.Equal(fuzzyPaths(reply.Files), want) || reply.Files[0].Root != roots[0] || reply.Files[1].Root != roots[1] {
			t.Fatalf("unstable field, path or root order: %+v", reply.Files)
		}
	}
}

func TestFuzzyFileSearchReusesWalk(t *testing.T) {
	walks := 0
	files := fuzzyFiles
	now := fuzzyNow
	fuzzyFiles = func(root string, limit int) ([]string, error) {
		walks++
		return search.Files(root, limit)
	}
	clock := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	fuzzyNow = func() time.Time { return clock }
	t.Cleanup(func() {
		fuzzyFiles = files
		fuzzyNow = now
	})

	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	root := t.TempDir()
	writeTree(t, root, map[string]string{"a/serve.go": "x"})

	query := func() {
		var reply fuzzyReply
		c.ok("fuzzyFileSearch", map[string]any{"query": "serve", "roots": []string{root}}, &reply)
	}
	query()
	query()
	if walks != 1 {
		t.Fatalf("walks=%d after two requests in one window, want 1", walks)
	}
	clock = clock.Add(6 * time.Second)
	query()
	if walks != 2 {
		t.Fatalf("walks=%d after the window ended, want 2", walks)
	}
}

func TestFuzzyFileSearchSupersededTokenAnswersEmpty(t *testing.T) {
	previous := fuzzyFiles
	started := make(chan struct{})
	release := make(chan struct{})
	notify := sync.OnceFunc(func() { close(started) })
	big := t.TempDir()
	small := t.TempDir()
	writeTree(t, big, map[string]string{"a/serve.go": "x", "b/serve.go": "x"})
	writeTree(t, small, map[string]string{"serve.go": "x"})
	fuzzyFiles = func(root string, limit int) ([]string, error) {
		if root == big {
			notify()
			<-release
		}
		return search.Files(root, limit)
	}
	t.Cleanup(func() { fuzzyFiles = previous })

	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	finished := make(chan message, 1)
	go func() {
		finished <- c.call("fuzzyFileSearch", map[string]any{"query": "serve", "roots": []string{big}, "cancellationToken": "tok"})
	}()
	<-started
	var fresh fuzzyReply
	c.ok("fuzzyFileSearch", map[string]any{"query": "serve", "roots": []string{small}, "cancellationToken": "tok"}, &fresh)
	if len(fresh.Files) != 1 {
		t.Fatalf("superseding search returned %+v, want the small-root match", fresh.Files)
	}
	close(release)
	select {
	case m := <-finished:
		if m.Error != nil {
			t.Fatalf("superseded search failed: %d %s", m.Error.Code, m.Error.Message)
		}
		var superseded fuzzyReply
		if err := json.Unmarshal(m.Result, &superseded); err != nil {
			t.Fatal(err)
		}
		if len(superseded.Files) != 0 {
			t.Fatalf("superseded search returned %+v, want no files", superseded.Files)
		}
	case <-time.After(waitLimit):
		t.Fatal("superseded search did not answer")
	}

	var none fuzzyReply
	c.ok("fuzzyFileSearch", map[string]any{"query": "zzzz", "roots": []string{small}}, &none)
	if len(none.Files) != 0 {
		t.Fatalf("non-matching query returned %+v, want no files", none.Files)
	}
}
