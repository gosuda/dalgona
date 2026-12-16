package syntax

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeWorkspaceFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

func TestQueryFlowPartitionsUpdatedAndUntouchedCallersAndTypeRefs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"store/store.go": `package store

type Record struct {
	ID string
}

func Save(r Record) error {
	return nil
}
`,
		"api/handler.go": `package api

import "example/store"

func HandleCreate(rec store.Record) error {
	return store.Save(rec)
}
`,
		"worker/sync.go": `package worker

import "example/store"

func SyncOne(r store.Record) error {
	return store.Save(r)
}
`,
		"cli/render.go": `package cli

import "example/store"

func FormatRecord(r store.Record) string {
	return r.ID
}
`,
		"node_modules/ignored.go": `package ignored

func Ignored() {
	Save()
}
`,
	})

	res, err := QueryFlow(t.Context(), FlowQuery{
		Root:          root,
		Symbols:       []string{"Save", "Record"},
		ModifiedPaths: []string{"store/store.go", "api/handler.go"},
	})
	if err != nil {
		t.Fatalf("QueryFlow: %v", err)
	}
	if res.Truncated {
		t.Fatalf("Truncated = true, want false")
	}
	if !slices.Equal(res.Symbols, []string{"Record", "Save"}) {
		t.Fatalf("Symbols = %v, want [Record Save]", res.Symbols)
	}
	wantUpdated := []FlowCaller{
		{Path: "api/handler.go", Line: 5, Symbol: "HandleCreate", Updated: true, Snippet: "func HandleCreate(rec store.Record) error {"},
		{Path: "api/handler.go", Line: 6, Symbol: "HandleCreate", Updated: true, Snippet: "return store.Save(rec)"},
		{Path: "store/store.go", Line: 7, Symbol: "Save", Updated: true, Snippet: "func Save(r Record) error {"},
	}
	if !slices.Equal(res.Updated, wantUpdated) {
		t.Fatalf("Updated =\n%+v\nwant\n%+v", res.Updated, wantUpdated)
	}
	wantUntouched := []FlowCaller{
		{Path: "cli/render.go", Line: 5, Symbol: "FormatRecord", Updated: false, Snippet: "func FormatRecord(r store.Record) string {"},
		{Path: "worker/sync.go", Line: 5, Symbol: "SyncOne", Updated: false, Snippet: "func SyncOne(r store.Record) error {"},
		{Path: "worker/sync.go", Line: 6, Symbol: "SyncOne", Updated: false, Snippet: "return store.Save(r)"},
	}
	if !slices.Equal(res.Untouched, wantUntouched) {
		t.Fatalf("Untouched =\n%+v\nwant\n%+v", res.Untouched, wantUntouched)
	}
}

func TestQueryFlowResolvesTargetPathAndBoundsScanBudget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	files := map[string]string{
		"pkg/core.go": "package pkg\n\ntype Engine struct{}\n\nfunc (e *Engine) Run() {}\n",
	}
	for i := range 6 {
		files[fmt.Sprintf("callers/c%02d.go", i)] = fmt.Sprintf("package callers\n\nfunc Call%02d(e *Engine) {\n\te.Run()\n}\n", i)
	}
	writeWorkspaceFiles(t, root, files)

	res, err := QueryFlow(t.Context(), FlowQuery{
		Root:          root,
		TargetPath:    "pkg/core.go",
		ModifiedPaths: []string{"pkg/core.go", "callers/c00.go"},
	})
	if err != nil {
		t.Fatalf("QueryFlow by TargetPath: %v", err)
	}
	if !slices.Equal(res.Symbols, []string{"Engine", "Engine.Run"}) {
		t.Fatalf("Symbols = %v, want [Engine Engine.Run]", res.Symbols)
	}
	wantUpdated := []FlowCaller{
		{Path: "callers/c00.go", Line: 3, Symbol: "Call00", Updated: true, Snippet: "func Call00(e *Engine) {"},
		{Path: "callers/c00.go", Line: 4, Symbol: "Call00", Updated: true, Snippet: "e.Run()"},
		{Path: "pkg/core.go", Line: 5, Symbol: "Engine.Run", Updated: true, Snippet: "func (e *Engine) Run() {}"},
	}
	if !slices.Equal(res.Updated, wantUpdated) {
		t.Fatalf("Updated =\n%+v\nwant\n%+v", res.Updated, wantUpdated)
	}
	if len(res.Untouched) != 10 {
		t.Fatalf("Untouched len = %d (%+v), want 10", len(res.Untouched), res.Untouched)
	}
	requireBoundedFlowChecks(t, root)
}

func requireBoundedFlowChecks(t *testing.T, root string) {
	t.Helper()
	bounded, err := QueryFlow(t.Context(), FlowQuery{
		Root:          root,
		Symbols:       []string{"Engine.Run"},
		ModifiedPaths: []string{"pkg/core.go"},
		MaxFiles:      2,
	})
	if err != nil {
		t.Fatalf("QueryFlow bounded: %v", err)
	}
	if !bounded.Truncated {
		t.Fatalf("bounded Truncated = false, want true when MaxFiles=2 over 7 matching files")
	}

	capped, err := QueryFlow(t.Context(), FlowQuery{
		Root:          root,
		Symbols:       []string{"Engine.Run"},
		ModifiedPaths: []string{"pkg/core.go"},
		MaxCallers:    3,
	})
	if err != nil {
		t.Fatalf("QueryFlow capped callers: %v", err)
	}
	if !capped.Truncated || len(capped.Untouched) != 3 {
		t.Fatalf("capped = %+v, want Truncated=true and 3 untouched callers", capped)
	}
}

func crowdedFlowSource() string {
	return "package fixture\nfunc Big() { Target(); " + strings.Repeat("x();", 50_000) + "}\n"
}

func TestQueryFlowDistinguishesEmptyAndStoppedTargets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"empty.go":   "package fixture\n",
		"crowded.go": crowdedFlowSource(),
	})
	for _, path := range []string{"empty.go", "missing.go", "crowded.go"} {
		got, err := QueryFlow(t.Context(), FlowQuery{Root: root, TargetPath: path})
		if err != nil || got.Truncated != (path == "crowded.go") || len(got.Symbols)+len(got.Updated)+len(got.Untouched) != 0 {
			t.Errorf("target %s: %+v, %v", path, got, err)
		}
	}
}

func TestQueryFlowKeepsCallersFromCompletedFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"small.go":   "package fixture\nfunc Caller() { Target() }\n",
		"crowded.go": crowdedFlowSource(),
	})
	got, err := QueryFlow(t.Context(), FlowQuery{Root: root, Symbols: []string{"Target"}})
	if err != nil || !got.Truncated || !slices.Equal(got.Symbols, []string{"Target"}) {
		t.Fatalf("partial scan: %+v, %v", got, err)
	}
	if len(got.Updated) != 0 || len(got.Untouched) != 1 || got.Untouched[0].Path != "small.go" {
		t.Fatalf("completed caller lost: %+v", got)
	}
}

func TestQueryFlowMultiLanguageAndSafetyGuards(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"web/client.ts": "export function fetchData(): void {}\nexport function loadPage(): void { fetchData(); }\n",
		"py/worker.py":  "def compute_score(x):\n    return x\n\ndef run():\n    return compute_score(1)\n",
		"rs/lib.rs":     "pub fn calc() -> i32 { 1 }\npub fn entry() -> i32 { calc() }\n",
		"java/App.java": "class App { void helper() {} void start() { helper(); } }\n",
	})
	cases := []struct {
		symbol     string
		wantPath   string
		wantSymbol string
	}{
		{"fetchData", "web/client.ts", "loadPage"},
		{"compute_score", "py/worker.py", "run"},
		{"calc", "rs/lib.rs", "entry"},
		{"helper", "java/App.java", "App.start"},
	}
	for _, tc := range cases {
		requireSingleUntouchedCaller(t, root, tc.symbol, tc.wantPath, tc.wantSymbol)
	}
	if _, err := QueryFlow(t.Context(), FlowQuery{Root: root, TargetPath: "../escape.go"}); err == nil {
		t.Fatal("QueryFlow accepted escaping TargetPath")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := QueryFlow(ctx, FlowQuery{Root: root, Symbols: []string{"fetchData"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled QueryFlow err = %v, want context.Canceled", err)
	}
}

func requireSingleUntouchedCaller(t *testing.T, root, symbol, wantPath, wantSymbol string) {
	t.Helper()
	res, err := QueryFlow(t.Context(), FlowQuery{Root: root, Symbols: []string{symbol}})
	if err != nil {
		t.Fatalf("QueryFlow(%s): %v", symbol, err)
	}
	if len(res.Untouched) != 1 || res.Untouched[0].Symbol != wantSymbol || res.Untouched[0].Path != wantPath {
		t.Fatalf("QueryFlow(%s) Untouched = %+v, want %s in %s", symbol, res.Untouched, wantSymbol, wantPath)
	}
}

func TestSearchSymbolsRanksExactPrefixSubstringAndRespectsLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"pkg/parse.go": `package pkg

type Parser struct{}

func Parse() {}

func parse() {}

func ParseStream() {}

func (p *Parser) ReParse() {}
`,
		"web/parse.ts": `export function parseJSON(): void {}
export function myParseHelper(): void {}
`,
		"node_modules/skip.ts": "export function Parse(): void {}\n",
	})

	matches, err := SearchSymbols(t.Context(), SymbolQuery{
		Root:  root,
		Query: "Parse",
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("SearchSymbols: %v", err)
	}
	wantOrder := []string{"Parse", "parse", "Parser", "ParseStream", "parseJSON", "Parser.ReParse", "myParseHelper"}
	requireSymbolOrder(t, matches, wantOrder)
	requireTopMatchLocation(t, matches[0])
	requireNoIgnoredPaths(t, matches)
	requireSymbolSearchLimitAndQualified(t, root)
}

func requireSymbolOrder(t *testing.T, matches []SymbolMatch, want []string) {
	t.Helper()
	got := make([]string, len(matches))
	for i, m := range matches {
		got[i] = m.Name
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ranked names = %v, want %v (full=%+v)", got, want, matches)
	}
}

func requireTopMatchLocation(t *testing.T, top SymbolMatch) {
	t.Helper()
	want := SymbolMatch{Name: "Parse", Kind: kindFunction, Path: "pkg/parse.go", Line: 5, EndLine: 5}
	if top != want {
		t.Fatalf("top match = %+v, want %+v", top, want)
	}
}

func requireNoIgnoredPaths(t *testing.T, matches []SymbolMatch) {
	t.Helper()
	for _, m := range matches {
		if strings.HasPrefix(m.Path, "node_modules/") {
			t.Fatalf("skipped directory leaked into matches: %+v", m)
		}
	}
}

func requireSymbolSearchLimitAndQualified(t *testing.T, root string) {
	t.Helper()
	limited, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: "Parse", Limit: 2})
	if err != nil {
		t.Fatalf("SearchSymbols limited: %v", err)
	}
	requireSymbolOrder(t, limited, []string{"Parse", "parse"})

	qualified, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: "Parser.ReParse"})
	if err != nil {
		t.Fatalf("SearchSymbols qualified: %v", err)
	}
	if len(qualified) != 1 || qualified[0].Name != "Parser.ReParse" || qualified[0].Kind != kindMethod {
		t.Fatalf("qualified = %+v, want single method Parser.ReParse", qualified)
	}
}

func TestSearchSymbolsSkipsSymlinksAndHandlesEmptyQuery(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"a.go": "package a\nfunc Alpha() {}\n",
	})
	writeWorkspaceFiles(t, outside, map[string]string{
		"secret.go": "package secret\nfunc OutsideOnly() {}\n",
	})
	_ = os.Symlink(filepath.Join(outside, "secret.go"), filepath.Join(root, "link.go"))

	all, err := SearchSymbols(t.Context(), SymbolQuery{Root: root})
	if err != nil {
		t.Fatalf("SearchSymbols empty query: %v", err)
	}
	if len(all) != 1 || all[0].Name != "Alpha" || all[0].Path != "a.go" {
		t.Fatalf("all = %+v, want only Alpha in a.go", all)
	}
}

func TestQueryFlowAndSearchSymbolsRejectSymlinkedSubdirEscape(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"caller.go": "package app\n\nfunc Target() {}\n\nfunc Run() {\n\tTarget()\n}\n",
	})
	writeWorkspaceFiles(t, outside, map[string]string{
		"secret.go": "package secret\n\nfunc SecretLeak() {\n\tTarget()\n}\n",
	})
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	if res, err := QueryFlow(t.Context(), FlowQuery{Root: root, TargetPath: "escape/secret.go"}); err == nil {
		t.Fatalf("QueryFlow on symlinked subdir returned %+v, want error", res)
	}
	matches, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: "SecretLeak"})
	if err != nil {
		t.Fatalf("SearchSymbols: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("SearchSymbols leaked symlinked subdir matches = %+v", matches)
	}
}
