package rpc

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"maps"
	"reflect"
	"slices"
	"testing"
)

func TestFlowASTMethodNames(t *testing.T) {
	t.Parallel()
	if MethodFlowQuery != "dalgona/flow/query" {
		t.Fatalf("MethodFlowQuery = %q, want %q", MethodFlowQuery, "dalgona/flow/query")
	}
	if MethodSymbolSearch != "dalgona/symbol/search" {
		t.Fatalf("MethodSymbolSearch = %q, want %q", MethodSymbolSearch, "dalgona/symbol/search")
	}
}

func assertWireRoundTrip[T Encoder](t *testing.T, value T, wantKeys []string) jsontext.Value {
	t.Helper()
	wireRaw, err := Marshal(value)
	if err != nil {
		t.Fatalf("Marshal(%T): %v", value, err)
	}
	jsonRaw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(%T): %v", value, err)
	}
	if string(wireRaw) != string(jsonRaw) {
		t.Fatalf("%T wire=%s != json=%s", value, wireRaw, jsonRaw)
	}
	var members map[string]any
	if err := json.Unmarshal(wireRaw, &members); err != nil {
		t.Fatalf("unmarshal keys %T: %v", value, err)
	}
	gotKeys := slices.Sorted(maps.Keys(members))
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("%T keys = %v, want %v (json=%s)", value, gotKeys, wantKeys, wireRaw)
	}
	var decoded T
	if err := json.Unmarshal(wireRaw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(%T): %v", value, err)
	}
	if !reflect.DeepEqual(decoded, value) {
		t.Fatalf("%T roundtrip =\n%+v\nwant\n%+v", value, decoded, value)
	}
	return wireRaw
}

func TestFlowASTPopulatedRoundTrips(t *testing.T) {
	t.Parallel()
	delta := ASTSymbolDelta{
		Kind:            "method",
		Name:            "Store.Put",
		Change:          "signature",
		SignatureBefore: "func (s *Store) Put(k string) error",
		SignatureAfter:  "func (s *Store) Put(k string, v []byte) error",
		Line:            42,
	}
	assertWireRoundTrip(t, delta, []string{"change", "kind", "line", "name", "signatureAfter", "signatureBefore"})

	summary := ASTDiffSummary{
		Path:           "internal/store/store.go",
		Language:       "go",
		ChangedLines:   31,
		CollapseBody:   true,
		Symbols:        []ASTSymbolDelta{delta},
		ImportsAdded:   []string{"context"},
		ImportsRemoved: []string{"io"},
		CallsChanged:   []string{"Validate", "Write"},
	}
	assertWireRoundTrip(t, summary, []string{"callsChanged", "changedLines", "collapseBody", "importsAdded", "importsRemoved", "language", "path", "symbols"})

	caller := FlowCaller{
		Path:    "cmd/server/main.go",
		Line:    18,
		Symbol:  "main",
		Updated: false,
		Snippet: "err := store.Put(key, body)",
	}
	assertWireRoundTrip(t, caller, []string{"line", "path", "snippet", "symbol", "updated"})

	flowParams := FlowQueryParams{ThreadID: "th-1", Symbol: "Store.Put", Path: "internal/store/store.go"}
	assertWireRoundTrip(t, flowParams, []string{"path", "symbol", "threadId"})

	flowResult := FlowQueryResult{
		Symbols: []string{"Store.Put"},
		Updated: []FlowCaller{{
			Path:    "internal/store/store_test.go",
			Line:    9,
			Symbol:  "TestPut",
			Updated: true,
			Snippet: "s.Put(\"a\", data)",
		}},
		Untouched: []FlowCaller{caller},
	}
	assertWireRoundTrip(t, flowResult, []string{"symbols", "untouched", "updated"})

	searchParams := SymbolSearchParams{Cwd: "/work/repo", Query: "Store.Put", Limit: 25}
	assertWireRoundTrip(t, searchParams, []string{"cwd", "limit", "query"})

	match := SymbolMatch{Name: "Store.Put", Kind: "method", Path: "internal/store/store.go", Line: 42, EndLine: 68}
	assertWireRoundTrip(t, match, []string{"endLine", "kind", "line", "name", "path"})

	searchResult := SymbolSearchResult{Symbols: []SymbolMatch{match}}
	assertWireRoundTrip(t, searchResult, []string{"symbols"})
}

func TestFlowASTEmptyAndOptionalFields(t *testing.T) {
	t.Parallel()
	assertWireRoundTrip(t, ASTSymbolDelta{
		Kind:   "function",
		Name:   "Check",
		Change: "added",
		Line:   5,
	}, []string{"change", "kind", "line", "name"})

	assertWireRoundTrip(t, FlowQueryParams{ThreadID: "th-2"}, []string{"threadId"})
	assertWireRoundTrip(t, SymbolSearchParams{Query: "Check"}, []string{"query"})

	emptySummaryRaw, err := Marshal(ASTDiffSummary{Path: "a.go", Language: "go"})
	if err != nil {
		t.Fatalf("Marshal empty ASTDiffSummary: %v", err)
	}
	wantSummary := `{"path":"a.go","language":"go","changedLines":0,"collapseBody":false,"symbols":[],"importsAdded":[],"importsRemoved":[],"callsChanged":[]}`
	if string(emptySummaryRaw) != wantSummary {
		t.Fatalf("empty ASTDiffSummary = %s, want %s", emptySummaryRaw, wantSummary)
	}

	emptyFlowRaw, err := Marshal(FlowQueryResult{})
	if err != nil {
		t.Fatalf("Marshal empty FlowQueryResult: %v", err)
	}
	wantFlow := `{"symbols":[],"updated":[],"untouched":[]}`
	if string(emptyFlowRaw) != wantFlow {
		t.Fatalf("empty FlowQueryResult = %s, want %s", emptyFlowRaw, wantFlow)
	}

	emptySearchRaw, err := Marshal(SymbolSearchResult{})
	if err != nil {
		t.Fatalf("Marshal empty SymbolSearchResult: %v", err)
	}
	if want := `{"symbols":[]}`; string(emptySearchRaw) != want {
		t.Fatalf("empty SymbolSearchResult = %s, want %s", emptySearchRaw, want)
	}
}

func TestFileChangeASTSummaryWireRoundTrip(t *testing.T) {
	t.Parallel()
	summary := &ASTDiffSummary{
		Path:           "internal/store/store.go",
		Language:       "go",
		ChangedLines:   28,
		CollapseBody:   true,
		Symbols:        []ASTSymbolDelta{{Kind: "method", Name: "Store.Put", Change: "signature", SignatureBefore: "Put(k string)", SignatureAfter: "Put(k string, v []byte)", Line: 42}},
		ImportsAdded:   []string{"context"},
		ImportsRemoved: []string{"io"},
		CallsChanged:   []string{"Write"},
	}
	item := Item{
		ID:     "fc-1",
		Type:   KindFileChange,
		Status: StatusCompleted,
		Changes: []FileChange{
			{Path: "internal/store/store.go", Kind: "update", Diff: "@@ -1 +1 @@\n", Additions: 14, Deletions: 14, ASTSummary: summary},
			{Path: "README.md", Kind: "update", Diff: "@@ -1 +1 @@\n", Additions: 1, Deletions: 1},
		},
	}
	raw, err := Marshal(item)
	if err != nil {
		t.Fatalf("Marshal item: %v", err)
	}
	var decoded Item
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal item: %v", err)
	}
	if len(decoded.Changes) != 2 {
		t.Fatalf("changes len = %d, want 2", len(decoded.Changes))
	}
	if !reflect.DeepEqual(decoded.Changes[0].ASTSummary, summary) {
		t.Fatalf("ASTSummary = %+v, want %+v", decoded.Changes[0].ASTSummary, summary)
	}
	if decoded.Changes[1].ASTSummary != nil {
		t.Fatalf("second change ASTSummary = %+v, want nil", decoded.Changes[1].ASTSummary)
	}
	patchNote := FileChangePatchUpdatedNotification{
		ThreadID: "th-1",
		TurnID:   "turn-1",
		ItemID:   "fc-1",
		Changes:  item.Changes,
	}
	noteRaw, err := Marshal(patchNote)
	if err != nil {
		t.Fatalf("Marshal patchUpdated: %v", err)
	}
	var decodedNote FileChangePatchUpdatedNotification
	if err = json.Unmarshal(noteRaw, &decodedNote); err != nil {
		t.Fatalf("Unmarshal patchUpdated: %v", err)
	}
	if !reflect.DeepEqual(decodedNote.Changes[0].ASTSummary, summary) {
		t.Fatalf("patchUpdated ASTSummary = %+v, want %+v", decodedNote.Changes[0].ASTSummary, summary)
	}
}
