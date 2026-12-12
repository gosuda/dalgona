package rpc

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"reflect"
	"strings"
	"testing"
)

func TestLedgerTopologyMethodConstants(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		MethodBtwAsk:          "dalgona/btw/ask",
		MethodUndoFiles:       "dalgona/thread/undoFiles",
		MethodHandoff:         "dalgona/thread/handoff",
		MethodTopologyRead:    "dalgona/topology/read",
		MethodTopologyUpdated: "dalgona/topology/updated",
		MethodRecipeRun:       "dalgona/recipe/run",
		MethodThreadExport:    "dalgona/thread/export",
		MethodBugBundle:       "dalgona/bug/bundle",
		MethodLSPQuery:        "dalgona/lsp/query",
	}
	for got, want := range cases {
		if got != want {
			t.Fatalf("method = %q, want %q", got, want)
		}
	}
}

func TestLedgerTopologyDTOsRoundTrip(t *testing.T) {
	t.Parallel()
	assertLedgerWireRoundTrip(t, BtwAskParams{ThreadID: "thr-1", Question: "why?"}, `"threadId":"thr-1"`, `"question":"why?"`)
	assertLedgerWireRoundTrip(t, BtwAskResult{Answer: "because", Model: "smol"}, `"answer":"because"`, `"model":"smol"`)
	assertLedgerWireRoundTrip(t, UndoFilesParams{ThreadID: "thr-1", DryRun: true}, `"threadId":"thr-1"`, `"dryRun":true`)
	assertLedgerWireRoundTrip(t, UndoFileEntry{Path: "a.go", RestoredSHA: strings.Repeat("a", 64)}, `"path":"a.go"`, `"restoredSha":"`)
	assertLedgerWireRoundTrip(t, UndoFilesResult{
		TurnID: "turn-2",
		Files:  []UndoFileEntry{{Path: "a.go", RestoredSHA: strings.Repeat("a", 64)}},
	}, `"turnId":"turn-2"`, `"restoredSha":"`)
	assertLedgerWireRoundTrip(t, HandoffParams{ThreadID: "thr-1", Goal: "finish"}, `"threadId":"thr-1"`, `"goal":"finish"`)
	assertLedgerWireRoundTrip(t, HandoffResult{NewThreadID: "thr-2", Brief: "summary"}, `"newThreadId":"thr-2"`, `"brief":"summary"`)
	node := TopologyNode{
		ID:         "w1",
		Label:      "worker-1",
		Role:       "worker",
		Model:      "fast",
		State:      "running",
		Needs:      []string{"root"},
		Writes:     []string{"a.go"},
		Summary:    "working",
		DurationMs: 120,
	}
	edge := TopologyEdge{From: "root", To: "w1", Kind: "spawn"}
	assertLedgerWireRoundTrip(t, node, `"id":"w1"`, `"durationMs":120`)
	assertLedgerWireRoundTrip(t, edge, `"from":"root"`, `"to":"w1"`, `"kind":"spawn"`)
	assertLedgerWireRoundTrip(t, TopologyReadParams{ThreadID: "thr-1"}, `"threadId":"thr-1"`)
	assertLedgerWireRoundTrip(t, TopologyReadResult{
		Recipe:      "swarm",
		ActiveCount: 1,
		DoneCount:   2,
		FailedCount: 0,
		D2Source:    "a -> b",
		Nodes:       []TopologyNode{node},
		Edges:       []TopologyEdge{edge},
	}, `"activeCount":1`, `"doneCount":2`, `"d2Source":"a -> b"`, `"durationMs":120`)
	topoUpdated := TopologyUpdatedNotification{
		ThreadID:    "thr-1",
		Recipe:      "swarm",
		ActiveCount: 1,
		DoneCount:   2,
		FailedCount: 0,
		D2Source:    "a -> b",
		Nodes:       []TopologyNode{node},
		Edges:       []TopologyEdge{edge},
	}
	assertLedgerWireRoundTrip(t, topoUpdated, `"threadId":"thr-1"`, `"activeCount":1`, `"d2Source":"a -> b"`)
	assertLedgerSchemaValid(t, "dalgona.topology.updated.json", topoUpdated)
	recipeParams := RecipeRunParams{
		ThreadID:    "thr-1",
		Target:      "boost",
		Prompt:      "audit rpc contracts",
		Args:        jsontext.Value(`{"workers":4}`),
		Cwd:         "/work",
		OperationID: "op-1",
	}
	assertLedgerWireRoundTrip(t, recipeParams, `"target":"boost"`, `"prompt":"audit rpc contracts"`, `"args":{"workers":4}`)
	assertLedgerSchemaValid(t, "dalgona.recipe.run.params.json", recipeParams)
	recipeResult := RecipeRunResult{
		RunID:    "run-boost-1",
		ThreadID: "thr-1",
		Target:   "boost",
		Status:   RecipeRunStatusStarted,
	}
	assertLedgerWireRoundTrip(t, recipeResult, `"runId":"run-boost-1"`, `"status":"started"`)
	assertLedgerSchemaValid(t, "dalgona.recipe.run.result.json", recipeResult)
	assertLedgerWireRoundTrip(t, ThreadExportParams{ThreadID: "thr-1", Format: "markdown"}, `"threadId":"thr-1"`, `"format":"markdown"`)
	assertLedgerWireRoundTrip(t, ThreadExportResult{Content: "# Export", Filename: "thr-1.md"}, `"content":"# Export"`, `"filename":"thr-1.md"`)
	assertLedgerWireRoundTrip(t, BugBundleParams{ThreadID: "thr-1", Submit: true, Note: "repro"}, `"threadId":"thr-1"`, `"submit":true`, `"note":"repro"`)
	assertLedgerWireRoundTrip(t, BugBundleResult{BundlePath: "/tmp/b.tgz", IssueURL: "https://example.test/1", RedactedCount: 3}, `"bundlePath":"/tmp/b.tgz"`, `"issueUrl":"https://example.test/1"`, `"redactedCount":3`)
	assertLedgerWireRoundTrip(t, LSPQueryParams{Cwd: "/work", Op: "hover", Path: "a.go", Line: 10, Col: 4}, `"op":"hover"`, `"line":10`, `"col":4`)
	loc := LSPLocation{Path: "a.go", Line: 10, Col: 1, Text: "func Foo()"}
	assertLedgerWireRoundTrip(t, loc, `"path":"a.go"`, `"line":10`, `"col":1`)
	assertLedgerWireRoundTrip(t, LSPQueryResult{
		Available:   true,
		Hover:       "func Foo()",
		Locations:   []LSPLocation{loc},
		Diagnostics: []string{"unused var"},
	}, `"available":true`, `"hover":"func Foo()"`, `"locations":[`, `"diagnostics":["unused var"]`)
}

func TestLedgerTopologyNilSlicesEncodeAsEmptyArrays(t *testing.T) {
	t.Parallel()
	undoRaw, err := Marshal(UndoFilesResult{TurnID: "turn-1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(undoRaw) != `{"turnId":"turn-1","files":[]}` {
		t.Fatalf("UndoFilesResult nil Files = %s, want empty array", undoRaw)
	}
	topoRaw, err := Marshal(TopologyReadResult{D2Source: "direction: right"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(topoRaw), `"nodes":[]`) || !strings.Contains(string(topoRaw), `"edges":[]`) {
		t.Fatalf("TopologyReadResult nil slices = %s, want empty arrays", topoRaw)
	}
}

func TestTopologyUpdatedNilSlicesEncodeAsEmptyArrays(t *testing.T) {
	t.Parallel()
	updatedRaw, err := Marshal(TopologyUpdatedNotification{ThreadID: "thr-1", D2Source: "direction: right"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedRaw), `"nodes":[]`) || !strings.Contains(string(updatedRaw), `"edges":[]`) {
		t.Fatalf("TopologyUpdatedNotification nil slices = %s, want empty arrays", updatedRaw)
	}
	if err := validateDalgona(t, "dalgona.topology.updated.json", updatedRaw); err != nil {
		t.Fatalf("dalgona.topology.updated.json rejected empty arrays payload: %v", err)
	}
}

func assertLedgerSchemaValid(t *testing.T, schema string, value Encoder) {
	t.Helper()
	raw, err := Marshal(value)
	if err != nil {
		t.Fatalf("Marshal %T: %v", value, err)
	}
	if err := validateDalgona(t, schema, raw); err != nil {
		t.Fatalf("%s rejected %T %s: %v", schema, value, raw, err)
	}
}

func assertLedgerWireRoundTrip[T Encoder](t *testing.T, want T, fragments ...string) {
	t.Helper()
	wireRaw, err := Marshal(want)
	if err != nil {
		t.Fatalf("rpc.Marshal %T: %v", want, err)
	}
	jsonRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal %T: %v", want, err)
	}
	if string(wireRaw) != string(jsonRaw) || !jsontext.Value(wireRaw).IsValid() {
		t.Fatalf("%T encoder mismatch: wire=%s json=%s", want, wireRaw, jsonRaw)
	}
	text := string(wireRaw)
	for _, frag := range fragments {
		if !strings.Contains(text, frag) {
			t.Fatalf("%T json %s missing %q", want, text, frag)
		}
	}
	var got T
	if err := json.Unmarshal(wireRaw, &got, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("unmarshal %T: %v", want, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T round-trip:\ngot  %+v\nwant %+v", want, got, want)
	}
}
