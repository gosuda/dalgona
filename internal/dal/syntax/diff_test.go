package syntax

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func buildFortyLineGoFunc(op string, padDelta int) []byte {
	var b strings.Builder
	b.WriteString("package logic\n\n")
	b.WriteString("func EvaluateLimit(value, limit int) int {\n")
	b.WriteString("\ttotal := 0\n")
	for i := 1; i <= 34; i++ {
		if i == 18 {
			fmt.Fprintf(&b, "\tif value %s limit {\n", op)
			b.WriteString("\t\ttotal += limit\n")
			b.WriteString("\t}\n")
			continue
		}
		fmt.Fprintf(&b, "\ttotal += %d\n", i+padDelta)
	}
	b.WriteString("\treturn total\n")
	b.WriteString("}\n")
	return []byte(b.String())
}

func TestDiffFileNegativeControlOperatorMutationNeverCollapses(t *testing.T) {
	t.Parallel()
	pre := buildFortyLineGoFunc("<=", 0)
	postSingle := buildFortyLineGoFunc("<", 0)
	parses := 0
	summary, err := diffFileWith(t.Context(), diffRequest{
		path:         "logic.go",
		pre:          pre,
		post:         postSingle,
		changedLines: 2,
	}, func() { parses++ })
	if err != nil {
		t.Fatalf("DiffFile single-line mutation: %v", err)
	}
	if parses > 2 {
		t.Fatalf("parses = %d, want <= 2", parses)
	}
	if summary.HasStructuralDelta() {
		t.Fatalf("single-line operator mutation produced structural delta: %+v", summary)
	}
	if summary.CollapseBody {
		t.Fatalf("CollapseBody = true for single-line operator mutation, want false")
	}

	postLargeBody := buildFortyLineGoFunc("<", 100)
	summaryLarge, err := DiffFile(t.Context(), "logic.go", pre, postLargeBody, 68)
	if err != nil {
		t.Fatalf("DiffFile large intra-function mutation: %v", err)
	}
	if summaryLarge.HasStructuralDelta() {
		t.Fatalf("large intra-function mutation produced structural delta: %+v", summaryLarge)
	}
	if summaryLarge.CollapseBody {
		t.Fatalf("CollapseBody = true when structural delta is empty (changedLines=68), want false")
	}
}

func TestDiffFileMultiSymbolRefactorCollapsesAboveThreshold(t *testing.T) {
	t.Parallel()
	pre := []byte(`package service

import "io"

type Store struct{}

func (s *Store) Put(key string) error {
	_ = io.EOF
	return legacyWrite(key)
}

func legacyWrite(key string) error {
	return nil
}
`)
	post := []byte(`package service

import (
	"context"
	"fmt"
)

type Store struct{}

func (s *Store) Put(ctx context.Context, key string, value []byte) error {
	if err := validateKey(key); err != nil {
		return err
	}
	return writeRecord(ctx, key, value)
}

func validateKey(key string) error {
	if key == "" {
		return fmt.Errorf("empty key")
	}
	return nil
}

func writeRecord(ctx context.Context, key string, value []byte) error {
	_ = ctx
	_ = key
	_ = value
	return nil
}
`)
	parses := 0
	atCap, err := diffFileWith(t.Context(), diffRequest{
		path:         "service.go",
		pre:          pre,
		post:         post,
		changedLines: AdaptiveCollapseThreshold,
	}, func() { parses++ })
	if err != nil {
		t.Fatalf("DiffFile at threshold: %v", err)
	}
	if parses != 2 {
		t.Fatalf("parses = %d, want 2", parses)
	}
	if atCap.CollapseBody {
		t.Fatalf("CollapseBody = true at ChangedLines=%d, want false", AdaptiveCollapseThreshold)
	}

	overCap, err := DiffFile(t.Context(), "service.go", pre, post, AdaptiveCollapseThreshold+1)
	if err != nil {
		t.Fatalf("DiffFile above threshold: %v", err)
	}
	requireRefactorSummary(t, overCap)
}

func requireRefactorSummary(t *testing.T, overCap DiffSummary) {
	t.Helper()
	if !overCap.CollapseBody {
		t.Fatalf("CollapseBody = false for multi-symbol refactor above threshold: %+v", overCap)
	}
	if !slices.Equal(overCap.ImportsAdded, []string{"context", "fmt"}) {
		t.Fatalf("ImportsAdded = %v, want [context fmt]", overCap.ImportsAdded)
	}
	if !slices.Equal(overCap.ImportsRemoved, []string{"io"}) {
		t.Fatalf("ImportsRemoved = %v, want [io]", overCap.ImportsRemoved)
	}
	for _, wantCall := range []string{"legacyWrite", "validateKey", "writeRecord"} {
		if !slices.Contains(overCap.CallsChanged, wantCall) {
			t.Fatalf("CallsChanged = %v, missing %q", overCap.CallsChanged, wantCall)
		}
	}
	requireSymbolDelta(t, overCap.Symbols, "Store.Put", SymbolSignature)
	requireSymbolDelta(t, overCap.Symbols, "validateKey", SymbolAdded)
	requireSymbolDelta(t, overCap.Symbols, "writeRecord", SymbolAdded)
	requireSymbolDelta(t, overCap.Symbols, "legacyWrite", SymbolRemoved)
}

func requireSymbolDelta(t *testing.T, deltas []SymbolDelta, name string, change SymbolChange) {
	t.Helper()
	for _, d := range deltas {
		if d.Name == name && d.Change == change {
			return
		}
	}
	t.Fatalf("symbols %+v missing %s (%s)", deltas, name, change)
}

func TestDiffFileNonGraphAndUnknownNeverCollapseAndZeroParse(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		lang string
	}{
		{"notes.md", "markdown"},
		{"app.js", "javascript"},
		{"style.css", "css"},
		{"plain.txt", ""},
	}
	for _, tc := range cases {
		parses := 0
		summary, err := diffFileWith(t.Context(), diffRequest{
			path:         tc.path,
			pre:          []byte("old\n"),
			post:         []byte("new\n"),
			changedLines: 100,
		}, func() { parses++ })
		if err != nil {
			t.Fatalf("DiffFile(%s): %v", tc.path, err)
		}
		if parses != 0 {
			t.Fatalf("DiffFile(%s) parses = %d, want 0", tc.path, parses)
		}
		if summary.Language != tc.lang {
			t.Fatalf("DiffFile(%s) language = %q, want %q", tc.path, summary.Language, tc.lang)
		}
		if summary.CollapseBody {
			t.Fatalf("DiffFile(%s) CollapseBody = true, want false", tc.path)
		}
	}
}

func TestDiffFileAllGraphLanguagesBodyEditsStayZeroDelta(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		pre  string
		post string
	}{
		{
			path: "calc.ts",
			pre:  "export class Calc {\n  check(x: number): boolean {\n    return x <= 10;\n  }\n}\n",
			post: "export class Calc {\n  check(x: number): boolean {\n    return x < 10;\n  }\n}\n",
		},
		{
			path: "calc.py",
			pre:  "class Calc:\n    def check(self, x: int) -> bool:\n        return x <= 10\n",
			post: "class Calc:\n    def check(self, x: int) -> bool:\n        return x < 10\n",
		},
		{
			path: "calc.rs",
			pre:  "pub fn check(x: i32) -> bool {\n    x <= 10\n}\n",
			post: "pub fn check(x: i32) -> bool {\n    x < 10\n}\n",
		},
		{
			path: "Calc.java",
			pre:  "class Calc {\n    boolean check(int x) {\n        return x <= 10;\n    }\n}\n",
			post: "class Calc {\n    boolean check(int x) {\n        return x < 10;\n    }\n}\n",
		},
	}
	for _, tc := range cases {
		summary, err := DiffFile(t.Context(), tc.path, []byte(tc.pre), []byte(tc.post), 50)
		if err != nil {
			t.Fatalf("DiffFile(%s): %v", tc.path, err)
		}
		if summary.HasStructuralDelta() {
			t.Fatalf("DiffFile(%s) produced unexpected delta: %+v", tc.path, summary)
		}
		if summary.CollapseBody {
			t.Fatalf("DiffFile(%s) CollapseBody = true, want false", tc.path)
		}
	}
}

func TestDiffFileSyntaxErrorAndCancellation(t *testing.T) {
	t.Parallel()
	pre := []byte("package p\nfunc f() {}\n")
	broken := []byte("package p\nfunc g( {\n")
	summary, err := DiffFile(t.Context(), "broken.go", pre, broken, 40)
	if err != nil {
		t.Fatalf("DiffFile broken syntax: %v", err)
	}
	if summary.CollapseBody {
		t.Fatalf("CollapseBody = true with syntax errors, want false")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := DiffFile(ctx, "a.go", pre, []byte("package p\nfunc g() {}\n"), 30); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled DiffFile err = %v, want context.Canceled", err)
	}
}

func TestDiffFileCreateAndDeleteUseSingleParse(t *testing.T) {
	t.Parallel()
	src := []byte("package p\nfunc Added() {}\n")
	parses := 0
	created, err := diffFileWith(t.Context(), diffRequest{
		path:         "new.go",
		pre:          nil,
		post:         src,
		changedLines: 30,
	}, func() { parses++ })
	if err != nil {
		t.Fatalf("created DiffFile: %v", err)
	}
	if parses != 1 {
		t.Fatalf("create parses = %d, want 1", parses)
	}
	requireSymbolDelta(t, created.Symbols, "Added", SymbolAdded)
	if !created.CollapseBody {
		t.Fatalf("created CollapseBody = false, want true")
	}

	parses = 0
	deleted, err := diffFileWith(t.Context(), diffRequest{
		path:         "old.go",
		pre:          src,
		post:         nil,
		changedLines: 30,
	}, func() { parses++ })
	if err != nil {
		t.Fatalf("deleted DiffFile: %v", err)
	}
	if parses != 1 {
		t.Fatalf("delete parses = %d, want 1", parses)
	}
	requireSymbolDelta(t, deleted.Symbols, "Added", SymbolRemoved)
}
