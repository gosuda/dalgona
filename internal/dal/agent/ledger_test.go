package agent

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func TestBlockLedgerTracksUnboundedFilesCommandsErrorsTodosAndZeroLLMCalls(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 200_000}}
	})
	reads := make([]call, 0, 26)
	for i := range 26 {
		name := fmt.Sprintf("file_%02d.txt", i)
		h.write(name, "line1\nline2\n")
		reads = append(reads, call{id: "r" + strconv.Itoa(i), name: "read", args: `{"path":"` + name + `"}`})
	}
	h.model.push(
		calls(reads...),
		calls(call{id: "e1", name: "exec", args: `{"command":"echo ok-run"}`}),
		calls(call{id: "e2", name: "exec", args: `{"command":"echo fail-sig && exit 7"}`}),
		textWithInput("all tracked", 120_000),
	)
	thread := h.start()
	h.submit(thread, "scan many files and run commands")
	h.waitIdle(thread)

	if got := summarizerRequests(h); got != 0 {
		t.Fatalf("summarizer calls below 80%% occupancy = %d, want 0", got)
	}
	ledger, err := thread.Ledger(t.Context())
	if err != nil {
		t.Fatalf("Ledger: %v", err)
	}
	assertUnboundedBlockLedger(t, ledger)
}

func assertUnboundedBlockLedger(t *testing.T, ledger BlockLedger) {
	t.Helper()
	if len(ledger.ReadFiles) != 26 {
		t.Fatalf("ReadFiles len = %d, want 26 (unbounded)", len(ledger.ReadFiles))
	}
	if len(ledger.Commands) != 2 {
		t.Fatalf("Commands len = %d, want 2", len(ledger.Commands))
	}
	if !ledger.Commands[0].OK || ledger.Commands[0].ExitCode != 0 {
		t.Fatalf("command[0] = %+v, want exit 0 ok", ledger.Commands[0])
	}
	if ledger.Commands[1].OK || ledger.Commands[1].ExitCode != 7 {
		t.Fatalf("command[1] = %+v, want exit 7 fail", ledger.Commands[1])
	}
	if !slices.ContainsFunc(ledger.ErrorSignatures, func(s string) bool { return strings.Contains(s, "fail-sig") }) {
		t.Fatalf("ErrorSignatures = %v, want fail-sig", ledger.ErrorSignatures)
	}
}

func TestMergeBlockLedgersAlgebraicProperties(t *testing.T) {
	t.Parallel()
	a := BlockLedger{
		ReadFiles:       []string{"b.go", "a.go"},
		ModifiedFiles:   []string{"m1.go"},
		Commands:        []CommandOutcome{{CallID: "c1", Command: "go test", ExitCode: 0, OK: true}},
		ErrorSignatures: []string{"err-a"},
		Todos:           []event.TodoItem{{Text: "first", Status: "pending"}},
		BlobRefs:        []LedgerBlobRef{{CallID: "c1", SHA256: strings.Repeat("a", 64), Bytes: 10}},
	}
	b := BlockLedger{
		ReadFiles:       []string{"a.go", "c.go"},
		ModifiedFiles:   []string{"m2.go"},
		Commands:        []CommandOutcome{{CallID: "c1", Command: "go test", ExitCode: 0, OK: true}, {CallID: "c2", Command: "go vet", ExitCode: 1, OK: false}},
		ErrorSignatures: []string{"err-b", "err-a"},
		Todos:           []event.TodoItem{{Text: "first", Status: "done"}},
		BlobRefs:        []LedgerBlobRef{{CallID: "c1", SHA256: strings.Repeat("a", 64), Bytes: 10}},
	}
	merged := MergeBlockLedgers(a, b)
	if !slices.Equal(merged.ReadFiles, []string{"a.go", "b.go", "c.go"}) {
		t.Fatalf("ReadFiles = %v", merged.ReadFiles)
	}
	if !slices.Equal(merged.ModifiedFiles, []string{"m1.go", "m2.go"}) {
		t.Fatalf("ModifiedFiles = %v", merged.ModifiedFiles)
	}
	if len(merged.Commands) != 2 || len(merged.BlobRefs) != 1 {
		t.Fatalf("Commands=%d BlobRefs=%d, want 2 and 1", len(merged.Commands), len(merged.BlobRefs))
	}
	if len(merged.Todos) != 1 || merged.Todos[0].Status != "done" {
		t.Fatalf("Todos = %+v, want latest done", merged.Todos)
	}
	idem := MergeBlockLedgers(merged, merged)
	if !slices.Equal(idem.ReadFiles, merged.ReadFiles) || len(idem.Commands) != len(merged.Commands) {
		t.Fatalf("idempotence violated: %+v vs %+v", idem, merged)
	}
}

func TestPrunedOutputThreeLineStubAndLosslessRecallBlock(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.CompactionKeepTokens = 100000
		h.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 100_000_000}}
	})
	var body strings.Builder
	body.WriteString("HEADER_UNIQUE_FIRST_LINE\n")
	for i := range 200 {
		fmt.Fprintf(&body, "payload-row-%03d %s\n", i, strings.Repeat("z", 40))
	}
	h.write("big.txt", body.String())
	tailBody := strings.Repeat(strings.Repeat("y", 59)+"\n", 1000)
	tailReads := make([]call, 0, 4)
	for i := range 4 {
		name := fmt.Sprintf("tail_%d.txt", i)
		h.write(name, tailBody)
		tailReads = append(tailReads, call{id: fmt.Sprintf("r_tail_%d", i), name: "read", args: `{"path":"` + name + `"}`})
	}
	h.model.push(
		calls(call{id: "r_old", name: "read", args: `{"path":"big.txt"}`}),
		calls(tailReads...),
		text("read all"),
		failing(400, overflowBody),
		text("after prune"),
	)
	thread := h.start()
	h.submit(thread, "read big and tail")
	h.waitIdle(thread)

	journalPath := filepath.Join(h.home, "sessions", thread.ID(), "journal.jsonl")
	rawBefore := mustReadDisk(t, journalPath)

	h.submit(thread, "trigger overflow prune")
	h.waitIdle(thread)

	if rawAfter := mustReadDisk(t, journalPath); !strings.HasPrefix(rawAfter, rawBefore) {
		t.Fatal("journal was not strictly append-only during prune")
	}

	original := completedOutputs(h.events(thread.ID()))["r_old"].Output
	if original == "" {
		t.Fatal("missing r_old output")
	}
	wantSHA := snapshot.Digest([]byte(original))
	assertThreeLinePrunedStub(t, callOutputs(h.model.request(4))["r_old"], original, wantSHA)

	h.model.push(
		calls(call{id: "rc1", name: "recall_block", args: `{"sha256":"` + wantSHA + `"}`}),
		text("recalled ok"),
	)
	h.submit(thread, "recall pruned block")
	h.waitIdle(thread)
	if recalled := callOutputs(h.model.request(h.model.count() - 1))["rc1"]; recalled != original {
		t.Fatalf("recall_block output mismatch: len=%d want=%d", len(recalled), len(original))
	}
}

func assertThreeLinePrunedStub(t *testing.T, stub, original, wantSHA string) {
	t.Helper()
	lines := strings.Split(stub, "\n")
	if len(lines) != 3 {
		t.Fatalf("pruned stub lines = %d (%q), want 3", len(lines), stub)
	}
	if !strings.Contains(lines[0], "sha256="+wantSHA) {
		t.Fatalf("line 1 = %q, want sha256=%s", lines[0], wantSHA)
	}
	if !strings.Contains(lines[1], fmt.Sprintf("bytes=%d", len(original))) || !strings.Contains(lines[1], fmt.Sprintf("lines=%d", countOutputLines(original))) {
		t.Fatalf("line 2 = %q, want bytes and lines", lines[1])
	}
	if !strings.HasPrefix(lines[2], "first_line: ") {
		t.Fatalf("line 3 = %q, want first_line prefix", lines[2])
	}
}

func TestSecondCompactionFoldsPriorSummaryWithoutLedgerDuplication(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.CompactionKeepTokens = 1
		h.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 100_000_000}}
	})
	h.write("ledger.txt", "data\n")
	h.model.push(
		calls(call{id: "r1", name: "read", args: `{"path":"ledger.txt"}`}),
		textWithInput("first reply", 50000),
		textWithInput("second reply", 50000),
		text("FIRST_GEN_SUMMARY"),
		textWithInput("third reply", 50000),
		text("SECOND_GEN_SUMMARY"),
	)
	thread := h.start()
	h.submit(thread, "turn one")
	h.waitIdle(thread)
	h.submit(thread, "turn two")
	h.waitIdle(thread)
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatalf("first compact: %v", err)
	}
	h.submit(thread, "turn three")
	h.waitIdle(thread)
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatalf("second compact: %v", err)
	}
	assertSecondCompactionInput(t, h)
	ledger, err := thread.Ledger(t.Context())
	if err != nil {
		t.Fatalf("Ledger: %v", err)
	}
	if !slices.Contains(ledger.ReadFiles, "ledger.txt") {
		t.Fatalf("ReadFiles = %v, want ledger.txt preserved across compactions", ledger.ReadFiles)
	}
}

func assertSecondCompactionInput(t *testing.T, h *harness) {
	t.Helper()
	var inputs []string
	for i := range h.model.count() {
		req := h.model.request(i)
		if req["instructions"] == prompt.Compaction {
			inputs = append(inputs, strings.Join(userTexts(req), "\n"))
		}
	}
	if len(inputs) != 2 {
		t.Fatalf("compaction request count = %d, want 2", len(inputs))
	}
	second := inputs[1]
	if !strings.Contains(second, "turn three") {
		t.Fatalf("second compaction input missed turn three: %s", second)
	}
	if !strings.Contains(second, "<prior-summary>") || !strings.Contains(second, "FIRST_GEN_SUMMARY") {
		t.Fatalf("second compaction input dropped prior summary: %s", second)
	}
	if strings.Contains(second, "<ledger>") || strings.Contains(second, "</ledger>") {
		t.Fatalf("second compaction input duplicated prior ledger block: %s", second)
	}
}

func TestThreadSearchToolWrapsHostSearchThreads(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(text("remember xylophone protocol"))
	t1 := h.start()
	h.submit(t1, "discuss xylophone")
	h.waitIdle(t1)

	h.model.push(
		calls(call{id: "ts1", name: "thread_search", args: `{"query":"xylophone"}`}),
		text("found it"),
	)
	t2 := h.start()
	h.submit(t2, "find past notes")
	h.waitIdle(t2)
	got := callOutputs(h.model.request(h.model.count() - 1))["ts1"]
	if !strings.Contains(got, t1.ID()) || !strings.Contains(got, "xylophone") {
		t.Fatalf("thread_search output = %q, want thread %s and xylophone", got, t1.ID())
	}
}

func TestFormatPrunedStubShape(t *testing.T) {
	t.Parallel()
	stub := formatPrunedStub("exec", strings.Repeat("0", 64), 4096, 120, "line one\nline two")
	if lines := strings.Split(stub, "\n"); len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	if _, err := validateRecallSHA(strings.Repeat("a", 64)); err != nil {
		t.Fatalf("valid sha rejected: %v", err)
	}
	if _, err := validateRecallSHA("not-a-sha"); err == nil {
		t.Fatal("invalid sha accepted")
	}
}
