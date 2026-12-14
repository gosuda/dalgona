package rpcserver

import (
	"cmp"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/completion"
)

func referenceFileRanking(paths []string, query string) fuzzyResponse {
	var matches fuzzyResponse
	for _, root := range []string{"/z", "/a"} {
		for batch := range slices.Chunk(paths, 1024) {
			candidates := make([]completion.Candidate, len(batch))
			for i, rel := range batch {
				candidates[i].Fields = []string{filepath.Base(rel), rel}
			}
			for _, hit := range completion.Rank(query, candidates, 0) {
				matches = append(matches, fuzzyMatch{root: root, path: batch[hit.Index], hit: hit})
			}
		}
	}
	slices.SortFunc(matches, func(a, b fuzzyMatch) int {
		return cmp.Or(cmp.Compare(b.hit.Score, a.hit.Score), cmp.Compare(a.hit.Field, b.hit.Field), cmp.Compare(a.path, b.path), cmp.Compare(a.root, b.root))
	})
	return matches[:min(len(matches), fuzzyResultLimit)]
}

func checkFileRanking(t *testing.T, paths []string, query string) {
	t.Helper()
	var got fuzzyResponse
	for _, root := range []string{"/z", "/a"} {
		next, err := got.rankFiles(t.Context(), query, root, paths, fuzzyResultLimit)
		if err != nil {
			t.Fatal(err)
		}
		got = next
	}
	want := referenceFileRanking(paths, query)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q over %d paths: rank, tie or highlight differs", query, len(paths))
	}
}

func TestFileRankingPreservesFieldsTiesAndHighlights(t *testing.T) {
	for _, size := range []int{17, 1051} {
		paths := []string{"cfg", "K.go", "c/f/g", "İ.go", "c/fG", "é/Çfg", "x/abc", "q/ſ.go"}
		for i := range size {
			paths = append(paths, fmt.Sprintf("%s/%04d/%s", []string{"CFG", "a", "c", "pkg"}[i%4], size-i, []string{"config.go", "cfg", "fG", "app", "ABC"}[i%5]))
		}
		for _, query := range []string{"c", "Cf", "cfg", "c/f", "g", "k", "i", "é", "Çfg", "s", "abcX", "zzz"} {
			checkFileRanking(t, paths, query)
		}
		for i := range 6 {
			checkFileRanking(t, paths, fmt.Sprintf("%04d", size-i))
		}
	}
}

func TestFileRankingReportsOriginalGraphemeIndices(t *testing.T) {
	for _, tc := range []struct {
		query, path string
		want        []int
	}{
		{"c", "é/Çfg", []int{2}},
		{"한", "a/한.go", []int{2, 3, 4}},
		{"한", "한/other", []int{0}},
	} {
		hits, err := fuzzyResponse(nil).rankFiles(t.Context(), tc.query, "/root", []string{tc.path}, fuzzyResultLimit)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].path != tc.path {
			t.Errorf("%q: want original path %q, got %+v", tc.query, tc.path, hits)
			continue
		}
		if got := hits[0].indices(); !slices.Equal(got, tc.want) {
			t.Errorf("%q in %q: indices %v, want %v", tc.query, tc.path, got, tc.want)
		}
	}
}

func TestFileRankingDoesNotAllocatePerMiss(t *testing.T) {
	ctx := t.Context()
	paths := slices.Repeat([]string{"internal/state.go"}, 1024)
	allocations := testing.AllocsPerRun(3, func() {
		hits, err := fuzzyResponse(nil).rankFiles(ctx, "absent", "/a", paths, fuzzyResultLimit)
		if err != nil || len(hits) != 0 {
			t.Fatalf("unexpected hits %v: %v", hits, err)
		}
	})
	if allocations >= 100 {
		t.Fatalf("1024 misses allocated %.0f objects", allocations)
	}
}

func BenchmarkCachedFileRanking(b *testing.B) {
	paths := make([]string, 50000)
	for i := range paths {
		paths[i] = fmt.Sprintf("internal/pkg%03d/%s_%05d.go", i%100, []string{"config", "app", "state", "file"}[i%4], i)
	}
	old := fuzzyLists
	defer func() { fuzzyLists = old }()
	fuzzyLists = &fuzzyListCache{entries: map[string]fuzzyListing{"/project": {at: time.Now().Add(time.Hour), paths: paths}}}
	p := fuzzyParams{roots: []string{"/project"}, query: "cfg"}
	for b.Loop() {
		hits, err := runFuzzy(b.Context(), p)
		if err != nil || len(hits) != 50 {
			b.Fatalf("%d: %v", len(hits), err)
		}
	}
}
